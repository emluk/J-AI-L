// Package sessions runs structured agent sessions (via agent adapters) inside
// workspace agent containers and manages agent authentication.
package sessions

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"agentws/internal/agents"
	"agentws/internal/docker"
	"agentws/internal/eventlog"
	"agentws/internal/terminal"
	"agentws/internal/workspace"
	"agentws/pkg/protocol"
)

// Workspaces is what sessions need from the workspace layer.
type Workspaces interface {
	Spec(id string) (*protocol.WorkspaceSpec, error)
	ProjectDir(id string) (string, error)
	AgentContainer(ctx context.Context, id string) (string, error)
	Start(id string) (*protocol.WorkspaceStatus, error)
	AuthVolume(p protocol.AuthProfileRef) string
}

// Terminals opens interactive terminals (used for the login flow).
type Terminals interface {
	Open(ctx context.Context, o terminal.Options) (*protocol.TermOpenResult, error)
}

type Manager struct {
	dk       *docker.Client
	ws       Workspaces
	terms    Terminals
	agents   agents.Registry
	events   eventlog.Emitter
	stateDir string

	mu        sync.Mutex
	live      map[string]*live
	exclusive func(sessionID string) bool
	onRemote  func(sessionID, state, detail string)
}

func New(dk *docker.Client, ws Workspaces, terms Terminals, reg agents.Registry, events eventlog.Emitter, stateDir string) (*Manager, error) {
	if err := os.MkdirAll(filepath.Join(stateDir, "auth"), 0o700); err != nil {
		return nil, err
	}
	return &Manager{dk: dk, ws: ws, terms: terms, agents: reg, events: events, stateDir: stateDir, live: map[string]*live{}}, nil
}

// SetExclusive installs a check that blocks structured sessions while another
// mode (Remote Control) owns the conversation, so inputs cannot race.
func (m *Manager) SetExclusive(fn func(sessionID string) bool) { m.exclusive = fn }

// SetRemoteObserver receives in-session Remote Control states.
func (m *Manager) SetRemoteObserver(fn func(sessionID, state, detail string)) { m.onRemote = fn }

type live struct {
	id, workspace, agent string
	sess                 agents.Session
	timeout              time.Duration

	mu     sync.Mutex
	timer  *time.Timer
	params protocol.SessionStartParams // current settings (mode/model change at runtime)
	launch string                      // permission mode the process was launched with
	remote bool                        // in-session Remote Control is on
}

func (l *live) settings() (protocol.SessionStartParams, string, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.params, l.launch, l.remote
}

func (l *live) arm(onTimeout func()) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.timer != nil {
		l.timer.Stop()
	}
	if l.timeout > 0 {
		l.timer = time.AfterFunc(l.timeout, onTimeout)
	}
}

func (l *live) disarm() {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.timer != nil {
		l.timer.Stop()
		l.timer = nil
	}
}

// Start starts (or resumes) a structured session.
func (m *Manager) Start(p protocol.SessionStartParams) (map[string]any, error) {
	if !protocol.ValidID(p.SessionID) {
		return nil, protocol.NewError(protocol.ErrBadRequest, "invalid session id")
	}
	if m.exclusive != nil && m.exclusive(p.SessionID) {
		return nil, &protocol.RPCError{Code: protocol.ErrConflict, Message: "this conversation is running in Remote Control mode",
			Hint: "Stop Remote Control to continue in the structured chat"}
	}
	m.mu.Lock()
	if l, ok := m.live[p.SessionID]; ok {
		m.mu.Unlock()
		return map[string]any{"sessionId": l.id, "providerSessionId": l.sess.ProviderSessionID(), "alreadyRunning": true}, nil
	}
	m.mu.Unlock()

	spec, err := m.ws.Spec(p.WorkspaceID)
	if err != nil {
		return nil, err
	}
	if p.Agent == "" {
		p.Agent = spec.Agent
	}
	ad, ok := m.agents[p.Agent]
	if !ok {
		return nil, protocol.Errorf(protocol.ErrUnsupported, "agent %q is not supported", p.Agent)
	}
	ctx := context.Background()
	name, err := m.ensureAgent(ctx, spec.ID)
	if err != nil {
		return nil, err
	}
	dir, _ := m.ws.ProjectDir(spec.ID)
	env, err := m.AgentEnv(spec)
	if err != nil {
		return nil, err
	}
	dockerNote := noDockerPrompt
	if spec.AllowDocker {
		dockerNote = fmt.Sprintf(dockerPromptTemplate, workspace.NetworkName(spec.ID), spec.ID)
	}
	l := &live{id: p.SessionID, workspace: spec.ID, agent: p.Agent, params: p, launch: p.PermissionMode}
	if spec.Resources.TurnTimeoutSec > 0 {
		l.timeout = time.Duration(spec.Resources.TurnTimeoutSec) * time.Second
	}
	emit := func(t protocol.EventType, payload any) {
		if t == protocol.SessionCompleted {
			l.disarm()
		}
		m.events.Emit(spec.ID, p.SessionID, t, payload)
	}
	onRemote := func(state, detail string) {
		if m.onRemote != nil {
			m.onRemote(p.SessionID, state, detail)
		}
	}
	sess, err := ad.Start(ctx, &dockerRunner{dk: m.dk, container: name}, agents.StartOptions{
		SessionID: p.SessionID, Model: p.Model, PermissionMode: p.PermissionMode, Effort: p.Effort, ResumeID: p.ResumeProviderID,
		Cwd: dir, Env: env, SystemPrompt: fmt.Sprintf(systemPromptTemplate, spec.Name, dir, dockerNote),
		OnRemoteState: onRemote,
	}, emit)
	if err != nil {
		return nil, &protocol.RPCError{Code: protocol.ErrInternal, Message: "starting agent failed: " + err.Error()}
	}
	l.sess = sess
	m.mu.Lock()
	m.live[p.SessionID] = l
	m.mu.Unlock()
	go func() {
		<-sess.Done()
		l.disarm()
		m.mu.Lock()
		if m.live[p.SessionID] == l {
			delete(m.live, p.SessionID)
		}
		m.mu.Unlock()
		if _, _, remote := l.settings(); remote {
			onRemote("disconnected", "the conversation's agent process ended")
		}
	}()
	return map[string]any{"sessionId": p.SessionID, "providerSessionId": p.ResumeProviderID}, nil
}

// ensureAgent returns the running agent container, starting it if needed.
func (m *Manager) ensureAgent(ctx context.Context, ws string) (string, error) {
	if name, err := m.ws.AgentContainer(ctx, ws); err == nil {
		return name, nil
	}
	if _, err := m.ws.Start(ws); err != nil {
		return "", err
	}
	return m.ws.AgentContainer(ctx, ws)
}

// AgentEnv returns per-process environment for agent processes (API keys are
// passed to the process, not baked into the container).
func (m *Manager) AgentEnv(spec *protocol.WorkspaceSpec) ([]string, error) {
	if spec.Auth.Kind != "apikey" {
		return nil, nil
	}
	key, err := m.readAPIKey(spec.Auth.ID)
	if err != nil || key == "" {
		return nil, nil
	}
	return []string{"ANTHROPIC_API_KEY=" + key}, nil
}

func (m *Manager) with(id string, fn func(*live) error) error {
	m.mu.Lock()
	l, ok := m.live[id]
	m.mu.Unlock()
	if !ok {
		return &protocol.RPCError{Code: protocol.ErrNotFound, Message: "session is not running", Hint: "resume the session"}
	}
	return fn(l)
}

var attachName = regexp.MustCompile(`[^A-Za-z0-9._-]+`)

const maxAttachment = 20 << 20

func (m *Manager) Prompt(p protocol.PromptParams) error {
	if strings.TrimSpace(p.Text) == "" && len(p.Attachments) == 0 {
		return protocol.NewError(protocol.ErrBadRequest, "empty prompt")
	}
	return m.with(p.SessionID, func(l *live) error {
		if l.sess.Busy() {
			return protocol.NewError(protocol.ErrConflict, "the agent is still working on the previous prompt")
		}
		caps := m.agents[l.agent].Capabilities()
		var images []protocol.Attachment
		var refs []string
		text := p.Text
		dir, err := m.ws.ProjectDir(l.workspace)
		if err != nil {
			return err
		}
		for _, a := range p.Attachments {
			if len(a.Data) > maxAttachment {
				return protocol.NewError(protocol.ErrBadRequest, "attachment too large: "+a.Name)
			}
			if caps.Images && isImage(a.MediaType) {
				images = append(images, a)
				refs = append(refs, a.Name)
				continue
			}
			rel, err := saveAttachment(dir, a)
			if err != nil {
				return err
			}
			refs = append(refs, rel)
			text += "\n\nAttached file: @" + rel
		}
		m.events.Emit(l.workspace, l.id, protocol.UserMessage, protocol.UserMsg{Text: p.Text, Attachments: refs})
		l.arm(func() {
			m.events.Emit(l.workspace, l.id, protocol.Error, protocol.ErrorPayload{Code: protocol.ErrTimeout, Kind: protocol.FailureAgent,
				Message: fmt.Sprintf("Turn exceeded the execution timeout of %s and was cancelled.", l.timeout)})
			l.sess.Cancel()
		})
		if err := l.sess.Prompt(text, images); err != nil {
			l.disarm()
			return err
		}
		return nil
	})
}

// saveAttachment stores a non-image attachment in the project under .aw/attachments.
func saveAttachment(dir string, a protocol.Attachment) (string, error) {
	name := attachName.ReplaceAllString(path.Base(a.Name), "_")
	if name == "" || name == "." || name == ".." {
		name = "attachment"
	}
	rel := path.Join(".aw", "attachments", time.Now().Format("20060102-150405")+"-"+name)
	root, err := os.OpenRoot(dir)
	if err != nil {
		return "", err
	}
	defer root.Close()
	if err := root.MkdirAll(path.Dir(rel), 0o750); err != nil {
		return "", err
	}
	return rel, root.WriteFile(rel, a.Data, 0o640)
}

func isImage(mt string) bool {
	switch mt {
	case "image/png", "image/jpeg", "image/gif", "image/webp":
		return true
	}
	return false
}

func (m *Manager) Cancel(id string) error {
	return m.with(id, func(l *live) error { return l.sess.Cancel() })
}

// SetMode changes the permission mode. Modes the running process cannot
// enter (bypass) restart it, resuming the conversation in the new mode.
func (m *Manager) SetMode(p protocol.PermissionModeParams) error {
	return m.with(p.SessionID, func(l *live) error {
		err := l.sess.SetPermissionMode(context.Background(), p.Mode)
		if errors.Is(err, agents.ErrRestartRequired) {
			if _, _, remote := l.settings(); remote && p.Mode == "bypassPermissions" {
				return &protocol.RPCError{Code: protocol.ErrConflict, Message: "Bypass permissions is not available while Remote Control is on",
					Hint: "Claude Code does not offer Remote Control in that mode. Stop Remote Control first."}
			}
			return m.restart(l, func(sp *protocol.SessionStartParams) { sp.PermissionMode = p.Mode })
		}
		if err == nil {
			l.mu.Lock()
			l.params.PermissionMode = p.Mode
			l.mu.Unlock()
		}
		return err
	})
}

// SetModel switches the model of a running session without restarting it.
// (A session that is not running picks up the model when it starts.)
func (m *Manager) SetModel(p protocol.SessionModelParams) error {
	return m.with(p.SessionID, func(l *live) error {
		if err := l.sess.SetModel(context.Background(), p.Model); err != nil {
			return err
		}
		l.mu.Lock()
		l.params.Model = p.Model
		l.mu.Unlock()
		return nil
	})
}

// SetEffort restarts a running session with the new effort level (the agent
// takes it at launch), resuming the conversation.
func (m *Manager) SetEffort(p protocol.SessionEffortParams) error {
	err := m.with(p.SessionID, func(l *live) error {
		return m.restart(l, func(sp *protocol.SessionStartParams) { sp.Effort = p.Effort })
	})
	var re *protocol.RPCError
	if errors.As(err, &re) && re.Code == protocol.ErrNotFound {
		return nil // not running: the new level applies when it starts
	}
	return err
}

// restart replaces a session's agent process with one using changed
// settings, resuming the same provider conversation.
func (m *Manager) restart(l *live, change func(*protocol.SessionStartParams)) error {
	p, _, remote := l.settings()
	if remote {
		return &protocol.RPCError{Code: protocol.ErrConflict, Message: "this change restarts the agent, which would disconnect Remote Control",
			Hint: "Stop Remote Control first, or change it from the Remote Control client."}
	}
	if l.sess.Busy() {
		return protocol.NewError(protocol.ErrConflict, "the agent is working; try again when the turn has finished")
	}
	change(&p)
	if id := l.sess.ProviderSessionID(); id != "" {
		p.ResumeProviderID = id
	}
	if err := m.Stop(l.id); err != nil {
		return err
	}
	_, err := m.Start(p)
	return err
}

// EnableRemote turns on Remote Control inside the conversation's own agent
// process (starting it if needed). It returns agents.ErrUnsupported when the
// running agent cannot do that.
func (m *Manager) EnableRemote(ctx context.Context, p protocol.RemoteStartParams) (*agents.RemoteLink, error) {
	start := protocol.SessionStartParams{WorkspaceID: p.WorkspaceID, SessionID: p.SessionID, Model: p.Model,
		PermissionMode: p.PermissionMode, Effort: p.Effort, ResumeProviderID: p.ResumeProviderID}
	if _, err := m.Start(start); err != nil {
		return nil, err
	}
	var link *agents.RemoteLink
	err := m.with(p.SessionID, func(l *live) error {
		cur, launch, _ := l.settings()
		if cur.PermissionMode == "bypassPermissions" {
			return &protocol.RPCError{Code: protocol.ErrConflict, Message: "Remote Control is not available in Bypass permissions mode",
				Hint: "Claude Code does not offer Remote Control in that mode. Choose another permission mode first."}
		}
		if launch == "bypassPermissions" {
			// Launched in bypass and switched away: Claude still refuses, so
			// continue in a process launched in the current mode.
			if err := m.restart(l, func(*protocol.SessionStartParams) {}); err != nil {
				return err
			}
			return errRetry
		}
		var err error
		link, err = l.sess.RemoteControl(ctx, true)
		if err == nil {
			l.mu.Lock()
			l.remote = true
			l.mu.Unlock()
		}
		return err
	})
	if errors.Is(err, errRetry) {
		return m.EnableRemote(ctx, p)
	}
	return link, err
}

var errRetry = errors.New("retry")

// DisableRemote turns in-session Remote Control off; the conversation goes on.
func (m *Manager) DisableRemote(ctx context.Context, sessionID string) error {
	err := m.with(sessionID, func(l *live) error {
		l.mu.Lock()
		l.remote = false
		l.mu.Unlock()
		_, err := l.sess.RemoteControl(ctx, false)
		return err
	})
	var re *protocol.RPCError
	if errors.As(err, &re) && re.Code == protocol.ErrNotFound {
		return nil
	}
	return err
}

func (m *Manager) RespondPermission(p protocol.PermissionResponse) error {
	return m.with(p.SessionID, func(l *live) error {
		return l.sess.RespondPermission(p.RequestID, p.Allow, p.Message, p.UpdatedInput)
	})
}

// Stop ends a session's agent process (the conversation can be resumed).
func (m *Manager) Stop(id string) error {
	m.mu.Lock()
	l, ok := m.live[id]
	delete(m.live, id)
	m.mu.Unlock()
	if !ok {
		return nil
	}
	return l.sess.Close()
}

// CloseWorkspace stops all sessions of a workspace.
func (m *Manager) CloseWorkspace(ws string) {
	m.mu.Lock()
	var list []*live
	for id, l := range m.live {
		if l.workspace == ws {
			list = append(list, l)
			delete(m.live, id)
		}
	}
	m.mu.Unlock()
	for _, l := range list {
		go l.sess.Close()
	}
}

// Shutdown stops all sessions.
func (m *Manager) Shutdown() {
	m.mu.Lock()
	list := make([]*live, 0, len(m.live))
	for _, l := range m.live {
		list = append(list, l)
	}
	m.live = map[string]*live{}
	m.mu.Unlock()
	for _, l := range list {
		l.sess.Close()
	}
}
