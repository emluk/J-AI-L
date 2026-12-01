// Package worker composes the worker subsystems and serves the protocol to
// controllers over Unix sockets or stdio. It contains no feature logic.
package worker

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"os/user"
	"path/filepath"
	"runtime"
	"sync"

	"encoding/json"

	"agentws/internal/agents"
	"agentws/internal/agents/claude"
	"agentws/internal/docker"
	"agentws/internal/eventlog"
	"agentws/internal/filesystem"
	"agentws/internal/git"
	"agentws/internal/preview"
	"agentws/internal/remotecontrol"
	"agentws/internal/rpc"
	"agentws/internal/security"
	"agentws/internal/sessions"
	"agentws/internal/terminal"
	"agentws/internal/usagescan"
	"agentws/internal/workspace"
	"agentws/pkg/protocol"
)

var Version = "0.4.0-dev"

type Config struct {
	workspace.Config
	Socket      string
	SocketGroup string
	SocketMode  os.FileMode // 0600 (default) or 0660 when access is granted by a directory ACL
	AllowedUIDs []int
}

type Worker struct {
	cfg    Config
	log    *slog.Logger
	events *eventlog.Log
	router *rpc.Router
	agents agents.Registry

	Workspaces *workspace.Manager
	Sessions   *sessions.Manager
	Terminals  *terminal.Manager
	Previews   *preview.Service
	Remote     *remotecontrol.Manager
	Validator  *security.Validator

	mu    sync.Mutex
	conns map[*clientConn]struct{}
}

func New(cfg Config, log *slog.Logger) (*Worker, error) {
	if os.Geteuid() == 0 {
		return nil, errors.New("refusing to run as root: the worker must run under a dedicated unprivileged account")
	}
	if err := os.MkdirAll(cfg.State, 0o750); err != nil {
		return nil, err
	}
	events, err := eventlog.Open(filepath.Join(cfg.State, "events.jsonl"), 20000)
	if err != nil {
		return nil, err
	}
	w := &Worker{cfg: cfg, log: log, events: events, router: rpc.NewRouter(), conns: map[*clientConn]struct{}{},
		agents: agents.Registry{claude.Name: claude.Adapter{}}}
	dk := docker.New(cfg.DockerSocket)

	if w.Workspaces, err = workspace.New(cfg.Config, dk, events, w.progress, func(a string) bool { _, ok := w.agents[a]; return ok }, log); err != nil {
		return nil, err
	}
	files := filesystem.New(w.Workspaces)
	w.Terminals = terminal.New(dk, w.Workspaces, cfg.DockerSocket, w.terminalOutput)
	w.Terminals.PageURL = claude.DesktopLoginURL // Claude's localhost login callback is unreachable from the desktop
	if w.Sessions, err = sessions.New(dk, w.Workspaces, w.Terminals, w.agents, events, cfg.State); err != nil {
		return nil, err
	}
	w.Previews = preview.New(w.Workspaces, events, cfg.State)
	w.Remote = remotecontrol.New(w.Workspaces, w.Sessions, w.Terminals, events, remotecontrol.DockerProber(dk))
	w.Validator = security.NewValidator(dk, w.Workspaces)
	w.Sessions.SetExclusive(w.Remote.Active)
	w.Sessions.SetRemoteObserver(w.Remote.OnSessionState)
	w.Workspaces.OnAgentStop(func(ws string) {
		w.Sessions.CloseWorkspace(ws)
		w.Remote.CloseWorkspace(ws)
		w.Terminals.CloseWorkspace(ws)
	})

	rpc.Handle(w.router, protocol.MWorkerHello, func(ctx context.Context, _ rpc.Empty) (any, error) { return w.hello(ctx), nil })
	rpc.Handle(w.router, protocol.MEventsReplay, func(_ context.Context, p protocol.ReplayParams) (any, error) {
		return events.Replay(p.AfterSeq, p.Limit), nil
	})
	for _, svc := range []interface{ Register(*rpc.Router) }{
		w.Workspaces, files, git.New(dk, w.Workspaces, files), w.Terminals, w.Sessions, w.Previews, w.Remote, w.Validator,
		usagescan.New(dk, w.Workspaces),
	} {
		svc.Register(w.router)
	}
	events.Subscribe(func(e *protocol.Event) {
		w.broadcast(&protocol.Frame{T: protocol.FrameEvent, V: protocol.Version, Event: e})
	})
	return w, nil
}

// Router exposes the method table (tests and diagnostics).
func (w *Worker) Router() *rpc.Router { return w.router }

// Run starts background loops (Docker events, preview reconciliation).
func (w *Worker) Run(ctx context.Context) {
	go w.Workspaces.Watch(ctx)
	go w.Previews.Run(ctx)
}

func (w *Worker) hello(ctx context.Context) protocol.Hello {
	name := ""
	if u, err := user.Current(); err == nil {
		name = u.Username
	}
	caps := w.agents.Capabilities()
	for k, c := range caps {
		c.RemoteControl = "probe"
		caps[k] = c
	}
	return protocol.Hello{
		ProtocolVersion: protocol.Version, WorkerVersion: Version,
		OS: runtime.GOOS + "/" + runtime.GOARCH, User: name, UID: os.Getuid(),
		Docker: w.Workspaces.DockerInfo(ctx), Agents: caps, LastSeq: w.events.LastSeq(),
	}
}

// progress streams non-persisted build/pull output to controllers.
func (w *Worker) progress(channel, line string) {
	w.broadcast(&protocol.Frame{T: protocol.FrameTerminal, Term: &protocol.TermChunk{TermID: channel, Data: []byte(line + "\r\n")}})
}

func (w *Worker) terminalOutput(c *protocol.TermChunk) {
	w.broadcast(&protocol.Frame{T: protocol.FrameTerminal, Term: c})
}

// Shutdown stops agent processes and releases terminals. Development
// services and agent containers intentionally keep running.
func (w *Worker) Shutdown() {
	w.Sessions.Shutdown()
	w.Terminals.Shutdown()
	w.events.Close()
}

func marshal(v any) ([]byte, error) { return json.Marshal(v) }
