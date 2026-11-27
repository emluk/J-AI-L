// Package remotecontrol runs Claude Code's native Remote Control for a
// conversation, in one of two modes:
//
//   - session: Remote Control is switched on inside the conversation's own
//     agent process. The application and the phone/web client share one
//     conversation and both can send messages.
//   - terminal (fallback for agents that cannot do the above): an interactive
//     `claude --remote-control` process in a worker-owned terminal. The
//     structured chat is stopped and blocked while it runs, so inputs cannot
//     race; both resume the same provider session.
//
// The session link grants access to the sandboxed session; it is kept in
// memory only and never written to events or logs.
package remotecontrol

import (
	"context"
	"errors"
	"regexp"
	"strings"
	"sync"
	"time"

	"agentws/internal/agents"
	"agentws/internal/eventlog"
	"agentws/internal/rpc"
	"agentws/internal/terminal"
	"agentws/pkg/protocol"
)

type Workspaces interface {
	Spec(id string) (*protocol.WorkspaceSpec, error)
	AgentContainer(ctx context.Context, id string) (string, error)
	Start(id string) (*protocol.WorkspaceStatus, error)
}

type Sessions interface {
	Stop(id string) error
	AgentEnv(spec *protocol.WorkspaceSpec) ([]string, error)
	EnableRemote(ctx context.Context, p protocol.RemoteStartParams) (*agents.RemoteLink, error)
	DisableRemote(ctx context.Context, sessionID string) error
}

type Terminals interface {
	Open(ctx context.Context, o terminal.Options) (*protocol.TermOpenResult, error)
	Close(id string) error
}

// Prober reports whether the agent CLI in a container supports Remote Control.
type Prober func(ctx context.Context, container string) (supported bool, detail string)

type Manager struct {
	ws       Workspaces
	sessions Sessions
	terms    Terminals
	events   eventlog.Emitter
	probe    Prober

	mu     sync.Mutex
	active map[string]*remote // by session id
	cache  map[string]probeResult
}

type probeResult struct {
	ok     bool
	detail string
}

type remote struct {
	ws, session, termID string
	mode                string // session | terminal
	state, detail       string
	link                string
	recent              []byte
}

func New(ws Workspaces, sessions Sessions, terms Terminals, events eventlog.Emitter, probe Prober) *Manager {
	return &Manager{ws: ws, sessions: sessions, terms: terms, events: events, probe: probe,
		active: map[string]*remote{}, cache: map[string]probeResult{}}
}

var (
	linkPattern = regexp.MustCompile(`https://claude\.ai/[^\s\x1b\x07"'<>]+`)
	ansi        = regexp.MustCompile(`\x1b\[[0-9;?]*[ -/]*[@-~]|\x1b\][^\x07\x1b]*(?:\x07|\x1b\\)|\x1b[@-Z\\-_]`)
	modelName   = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._\[\]-]{0,99}$`)
)

// Redact removes Remote Control links and terminal escapes from text.
func Redact(s string) string {
	return linkPattern.ReplaceAllString(ansi.ReplaceAllString(s, ""), "[remote-control link]")
}

func live(r *remote) bool { return r.state == "connecting" || r.state == "connected" }

// Active reports whether a conversation is in the terminal fallback mode,
// which owns the conversation exclusively (the structured chat is blocked).
func (m *Manager) Active(sessionID string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.active[sessionID]
	return ok && r.mode == "terminal" && live(r)
}

func (m *Manager) snapshot(r *remote) protocol.RemoteControlState {
	return protocol.RemoteControlState{SessionID: r.session, State: r.state, Mode: r.mode, TermID: r.termID, HasLink: r.link != "", Detail: r.detail}
}

func (m *Manager) emit(r *remote, t protocol.EventType) {
	m.events.Emit(r.ws, r.session, t, m.snapshot(r))
}

func (m *Manager) supported(ctx context.Context, container string) probeResult {
	m.mu.Lock()
	res, ok := m.cache[container]
	m.mu.Unlock()
	if ok {
		return res
	}
	pctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	res.ok, res.detail = m.probe(pctx, container)
	m.mu.Lock()
	m.cache[container] = res
	m.mu.Unlock()
	return res
}

// Start switches a conversation into Remote Control mode.
func (m *Manager) Start(ctx context.Context, p protocol.RemoteStartParams) (*protocol.RemoteControlState, error) {
	if !protocol.ValidID(p.SessionID) || (p.ResumeProviderID != "" && !protocol.ValidID(p.ResumeProviderID)) {
		return nil, protocol.NewError(protocol.ErrBadRequest, "invalid session id")
	}
	if p.Model != "" && p.Model != "default" && !modelName.MatchString(p.Model) {
		return nil, protocol.NewError(protocol.ErrBadRequest, "invalid model name")
	}
	m.mu.Lock()
	cur, ok := m.active[p.SessionID]
	running := ok && live(cur)
	m.mu.Unlock()
	if running {
		st, _ := m.Status(p.SessionID)
		return st, nil
	}
	spec, err := m.ws.Spec(p.WorkspaceID)
	if err != nil {
		return nil, err
	}
	// Preferred: inside the conversation's own process.
	r := &remote{ws: spec.ID, session: p.SessionID, mode: "session", state: "connecting"}
	m.mu.Lock()
	m.active[p.SessionID] = r
	m.mu.Unlock()
	link, err := m.sessions.EnableRemote(ctx, p)
	switch {
	case err == nil:
		m.mu.Lock()
		r.link = link.SessionURL
		if r.link == "" {
			r.link = link.ConnectURL
		}
		st := m.snapshot(r)
		m.mu.Unlock()
		m.emit(r, protocol.RemoteControlStatus)
		return &st, nil
	case !errors.Is(err, agents.ErrUnsupported):
		m.mu.Lock()
		delete(m.active, p.SessionID)
		m.mu.Unlock()
		return nil, err
	}
	m.mu.Lock()
	delete(m.active, p.SessionID)
	m.mu.Unlock()
	return m.startTerminal(ctx, spec, p)
}

// OnSessionState receives in-session Remote Control states from the
// conversation's agent process.
func (m *Manager) OnSessionState(sessionID, state, detail string) {
	m.mu.Lock()
	r, ok := m.active[sessionID]
	if !ok || r.mode != "session" || (r.state == "disconnected" && state != "connected") {
		m.mu.Unlock()
		return
	}
	r.state, r.detail = state, Redact(detail)
	if state == "disconnected" || state == "failed" {
		r.link = ""
	}
	m.mu.Unlock()
	if state == "failed" {
		m.emit(r, protocol.RemoteControlFailed)
	}
	m.emit(r, protocol.RemoteControlStatus)
}

// startTerminal runs the fallback: an interactive Remote Control process.
func (m *Manager) startTerminal(ctx context.Context, spec *protocol.WorkspaceSpec, p protocol.RemoteStartParams) (*protocol.RemoteControlState, error) {
	container, err := m.ws.AgentContainer(ctx, spec.ID)
	if err != nil {
		if _, err := m.ws.Start(spec.ID); err != nil {
			return nil, err
		}
		if container, err = m.ws.AgentContainer(ctx, spec.ID); err != nil {
			return nil, err
		}
	}
	r := &remote{ws: spec.ID, session: p.SessionID, mode: "terminal"}
	if res := m.supported(ctx, container); !res.ok {
		r.state, r.detail = "unsupported", res.detail
		m.emit(r, protocol.RemoteControlStatus)
		return nil, &protocol.RPCError{Code: protocol.ErrUnsupported, Message: "the installed Claude Code does not support Remote Control", Hint: res.detail}
	}
	env, err := m.sessions.AgentEnv(spec)
	if err != nil {
		return nil, err
	}
	if err := m.sessions.Stop(p.SessionID); err != nil {
		return nil, err
	}
	cmd := []string{"claude", "--remote-control"}
	if p.ResumeProviderID != "" {
		cmd = append(cmd, "--resume", p.ResumeProviderID)
	}
	if p.Model != "" && p.Model != "default" {
		cmd = append(cmd, "--model", p.Model)
	}
	r.state = "connecting"
	m.mu.Lock()
	m.active[p.SessionID] = r
	m.mu.Unlock()
	res, err := m.terms.Open(ctx, terminal.Options{
		WorkspaceID: spec.ID, Target: "agent", Command: cmd, Env: env, Cols: 120, Rows: 36,
		Kind: "remote-control", SessionID: p.SessionID, Title: "Remote Control",
		OnOutput: func(b []byte) { m.observe(r, b) },
		OnExit:   func(code int) { m.exited(r, code) },
	})
	if err != nil {
		m.mu.Lock()
		delete(m.active, p.SessionID)
		m.mu.Unlock()
		return nil, err
	}
	m.mu.Lock()
	r.termID = res.TermID
	st := m.snapshot(r)
	m.mu.Unlock()
	m.emit(r, protocol.RemoteControlStatus)
	return &st, nil
}

// observe scans output for the provider-generated session link.
func (m *Manager) observe(r *remote, b []byte) {
	m.mu.Lock()
	r.recent = append(r.recent, b...)
	if len(r.recent) > 8192 {
		r.recent = r.recent[len(r.recent)-8192:]
	}
	found := ""
	if r.link == "" {
		found = linkPattern.FindString(string(r.recent))
	}
	if found != "" {
		r.link, r.state = strings.TrimRight(found, ".,;)"), "connected"
	}
	m.mu.Unlock()
	if found != "" {
		m.emit(r, protocol.RemoteControlStatus)
	}
}

func (m *Manager) exited(r *remote, code int) {
	m.mu.Lock()
	if r.state == "disconnected" {
		m.mu.Unlock()
		return
	}
	tailText := Redact(string(r.recent))
	if len(tailText) > 1500 {
		tailText = tailText[len(tailText)-1500:]
	}
	r.link = ""
	if code == 0 {
		r.state, r.detail = "disconnected", "Remote Control session ended"
	} else {
		r.state, r.detail = "failed", strings.TrimSpace(tailText)
	}
	failed := code != 0
	m.mu.Unlock()
	if failed {
		m.emit(r, protocol.RemoteControlFailed)
	}
	m.emit(r, protocol.RemoteControlStatus)
}

// Stop ends Remote Control; the conversation continues in the application.
func (m *Manager) Stop(sessionID string) error {
	m.mu.Lock()
	r, ok := m.active[sessionID]
	if ok {
		r.state, r.link, r.detail = "disconnected", "", "stopped by user"
	}
	m.mu.Unlock()
	if !ok {
		return nil
	}
	if r.mode == "session" {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		if err := m.sessions.DisableRemote(ctx, sessionID); err != nil {
			m.emit(r, protocol.RemoteControlStatus)
			return err
		}
	}
	if r.termID != "" {
		m.terms.Close(r.termID)
	}
	m.emit(r, protocol.RemoteControlStatus)
	return nil
}

func (m *Manager) Status(sessionID string) (*protocol.RemoteControlState, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.active[sessionID]
	if !ok {
		return &protocol.RemoteControlState{SessionID: sessionID, State: "disconnected"}, nil
	}
	st := m.snapshot(r)
	return &st, nil
}

// Link returns the sensitive session link for display to the user.
func (m *Manager) Link(sessionID string) (map[string]string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.active[sessionID]
	if !ok || r.link == "" {
		return nil, protocol.NewError(protocol.ErrNotFound, "no Remote Control link available")
	}
	return map[string]string{"link": r.link}, nil
}

// CloseWorkspace marks a workspace's Remote Control sessions as disconnected
// (their processes end with the agent container) and forgets probe results.
func (m *Manager) CloseWorkspace(ws string) {
	m.mu.Lock()
	var list []*remote
	for _, r := range m.active {
		if r.ws == ws && r.state != "disconnected" {
			r.state, r.link, r.detail = "disconnected", "", "agent container stopped"
			list = append(list, r)
		}
	}
	m.cache = map[string]probeResult{}
	m.mu.Unlock()
	for _, r := range list {
		m.emit(r, protocol.RemoteControlStatus)
	}
}

// Register exposes Remote Control operations.
func (m *Manager) Register(r *rpc.Router) {
	rpc.Handle(r, protocol.MRemoteStart, func(ctx context.Context, p protocol.RemoteStartParams) (any, error) { return m.Start(ctx, p) })
	rpc.Handle(r, protocol.MRemoteStop, func(_ context.Context, p protocol.SessionRef) (any, error) { return nil, m.Stop(p.SessionID) })
	rpc.Handle(r, protocol.MRemoteStatus, func(_ context.Context, p protocol.SessionRef) (any, error) { return m.Status(p.SessionID) })
	rpc.Handle(r, protocol.MRemoteLink, func(_ context.Context, p protocol.SessionRef) (any, error) { return m.Link(p.SessionID) })
}
