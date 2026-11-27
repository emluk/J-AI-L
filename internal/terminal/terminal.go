// Package terminal manages worker-owned interactive terminals. Terminals
// outlive controller connections: output is kept in a scrollback buffer so a
// GUI can detach and reattach. They never run under the desktop user.
package terminal

import (
	"context"
	"io"
	"os"
	"os/exec"
	"sync"
	"time"

	"github.com/creack/pty"

	"agentws/internal/browserbridge"
	"agentws/internal/docker"
	"agentws/internal/ids"
	"agentws/internal/rpc"
	"agentws/pkg/protocol"
)

const (
	maxTerminals   = 32
	scrollbackSize = 256 << 10
)

// Workspaces is what the terminal manager needs from the workspace layer.
type Workspaces interface {
	ProjectDir(id string) (string, error)
	AgentContainer(ctx context.Context, id string) (string, error)
	RequireDocker(ctx context.Context) error
	OwnedContainer(ctx context.Context, ws, cid string) (*docker.ContainerSummary, error)
}

// Sink receives terminal output for connected controllers.
type Sink func(*protocol.TermChunk)

// Options describe a terminal. Command, Env and the callbacks are internal and
// never accepted from the wire.
type Options struct {
	WorkspaceID string
	Target      string // agent | container | worker
	ContainerID string
	Command     []string
	Env         []string
	Cols, Rows  int
	Kind        string // shell | login | remote-control
	SessionID   string
	Title       string
	OnOutput    func([]byte)
	OnExit      func(code int)
}

type Manager struct {
	dk           *docker.Client
	ws           Workspaces
	sink         Sink
	dockerSocket string

	// PageURL adapts a page a program asked to open before it is offered to
	// the desktop (set by the composition root, e.g. for agent login flows).
	PageURL func(string) string

	mu    sync.Mutex
	terms map[string]*term
}

func New(dk *docker.Client, ws Workspaces, dockerSocket string, sink Sink) *Manager {
	return &Manager{dk: dk, ws: ws, sink: sink, dockerSocket: dockerSocket, terms: map[string]*term{}}
}

type term struct {
	info      protocol.TermInfo
	container string
	pidFile   string
	execID    string
	h         *docker.Hijacked
	ptmx      *os.File
	cmd       *exec.Cmd
	opts      Options

	mu     sync.Mutex
	buf    []byte
	offset int64 // stream offset at end of buf
	once   sync.Once
	urls   browserbridge.Filter // used only by pump
}

func (t *term) write(p []byte) error {
	if t.h != nil {
		_, err := t.h.Write(p)
		return err
	}
	_, err := t.ptmx.Write(p)
	return err
}

func (t *term) record(p []byte) int64 {
	t.mu.Lock()
	defer t.mu.Unlock()
	start := t.offset
	t.buf = append(t.buf, p...)
	if len(t.buf) > scrollbackSize {
		t.buf = append([]byte(nil), t.buf[len(t.buf)-scrollbackSize:]...)
	}
	t.offset += int64(len(p))
	return start
}

func clampSize(cols, rows int) (int, int) {
	if cols < 10 || cols > 1000 {
		cols = 80
	}
	if rows < 2 || rows > 500 {
		rows = 24
	}
	return cols, rows
}

func shell() []string {
	return []string{"sh", "-c", "if command -v bash >/dev/null 2>&1; then exec bash -l; else exec sh -l; fi"}
}

// Open starts a terminal.
func (m *Manager) Open(ctx context.Context, o Options) (*protocol.TermOpenResult, error) {
	dir, err := m.ws.ProjectDir(o.WorkspaceID)
	if err != nil {
		return nil, err
	}
	m.mu.Lock()
	n := len(m.terms)
	m.mu.Unlock()
	if n >= maxTerminals {
		return nil, protocol.NewError(protocol.ErrConflict, "too many open terminals")
	}
	if o.Kind == "" {
		o.Kind = "shell"
	}
	cols, rows := clampSize(o.Cols, o.Rows)
	t := &term{opts: o, info: protocol.TermInfo{TermID: ids.NewWithPrefix("term-", 10), WorkspaceID: o.WorkspaceID, SessionID: o.SessionID, Kind: o.Kind, Title: o.Title}}
	var out io.Reader
	switch o.Target {
	case "agent", "container":
		wd := ""
		if o.Target == "agent" {
			if t.container, err = m.ws.AgentContainer(ctx, o.WorkspaceID); err != nil {
				return nil, err
			}
			wd = dir
			if t.info.Title == "" {
				t.info.Title = "agent"
			}
		} else {
			if err := m.ws.RequireDocker(ctx); err != nil {
				return nil, err
			}
			c, err := m.ws.OwnedContainer(ctx, o.WorkspaceID, o.ContainerID)
			if err != nil {
				return nil, err
			}
			t.container = c.ID
			if t.info.Title == "" && len(c.Names) > 0 {
				t.info.Title = c.Names[0][1:]
			}
		}
		cmd := o.Command
		if cmd == nil {
			cmd = shell()
		}
		env := append([]string{"TERM=xterm-256color"}, o.Env...)
		if o.Target == "agent" {
			// Pages programs want to open (e.g. the login page) are offered
			// on the desktop instead; see browserbridge.
			if err := browserbridge.Install(ctx, m.dk.Run, t.container); err == nil {
				env = append(env, browserbridge.Env...)
			}
		}
		t.pidFile = "/tmp/aw-" + t.info.TermID + ".pid"
		size := [2]uint{uint(rows), uint(cols)}
		t.execID, err = m.dk.ExecCreate(ctx, t.container, &docker.ExecConfig{Cmd: docker.WithPIDFile(t.pidFile, cmd), Tty: true,
			WorkingDir: wd, AttachStdin: true, AttachStdout: true, AttachStderr: true, ConsoleSize: &size,
			Env: env})
		if err != nil {
			return nil, err
		}
		if t.h, err = m.dk.ExecStart(context.Background(), t.execID, true); err != nil {
			return nil, err
		}
		out = t.h
	case "worker":
		sh := "/bin/bash"
		if _, err := os.Stat(sh); err != nil {
			sh = "/bin/sh"
		}
		t.cmd = exec.Command(sh, "-l")
		t.cmd.Dir = dir
		// A minimal environment: nothing inherited from the controller.
		t.cmd.Env = []string{"HOME=" + os.Getenv("HOME"), "USER=" + os.Getenv("USER"), "PATH=/usr/local/bin:/usr/bin:/bin",
			"TERM=xterm-256color", "LANG=C.UTF-8", "DOCKER_HOST=unix://" + m.dockerSocket, "XDG_RUNTIME_DIR=" + os.Getenv("XDG_RUNTIME_DIR")}
		if t.ptmx, err = pty.StartWithSize(t.cmd, &pty.Winsize{Cols: uint16(cols), Rows: uint16(rows)}); err != nil {
			return nil, err
		}
		out = t.ptmx
		if t.info.Title == "" {
			t.info.Title = "worker"
		}
	default:
		return nil, protocol.NewError(protocol.ErrBadRequest, "target must be agent, container or worker")
	}
	m.mu.Lock()
	m.terms[t.info.TermID] = t
	m.mu.Unlock()
	go m.pump(t, out)
	return &protocol.TermOpenResult{TermID: t.info.TermID, Title: t.info.Title}, nil
}

func (m *Manager) pump(t *term, r io.Reader) {
	buf := make([]byte, 32<<10)
	for {
		n, err := r.Read(buf)
		if n > 0 {
			data, urls := t.urls.Write(buf[:n])
			m.output(t, data)
			for _, u := range urls {
				if m.PageURL != nil {
					u = m.PageURL(u)
				}
				m.sink(&protocol.TermChunk{TermID: t.info.TermID, OpenURL: u})
			}
		}
		if err != nil {
			break
		}
	}
	m.output(t, t.urls.Flush())
	code := 0
	if t.cmd != nil {
		t.cmd.Wait()
		if t.cmd.ProcessState != nil {
			code = t.cmd.ProcessState.ExitCode()
		}
	} else if st, err := m.dk.ExecInspect(context.Background(), t.execID); err == nil {
		code = st.ExitCode
	}
	m.release(t)
	if t.opts.OnExit != nil {
		t.opts.OnExit(code)
	}
	m.sink(&protocol.TermChunk{TermID: t.info.TermID, Exited: true, Code: code})
}

func (m *Manager) output(t *term, data []byte) {
	if len(data) == 0 {
		return
	}
	data = append([]byte(nil), data...)
	off := t.record(data)
	if t.opts.OnOutput != nil {
		t.opts.OnOutput(data)
	}
	m.sink(&protocol.TermChunk{TermID: t.info.TermID, Offset: off, Data: data})
}

func (m *Manager) release(t *term) {
	t.once.Do(func() {
		if t.h != nil {
			t.h.Close()
		}
		if t.ptmx != nil {
			t.ptmx.Close()
		}
		if t.cmd != nil && t.cmd.Process != nil {
			t.cmd.Process.Kill()
		}
	})
	m.mu.Lock()
	delete(m.terms, t.info.TermID)
	m.mu.Unlock()
}

func (m *Manager) get(id string) (*term, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	t, ok := m.terms[id]
	if !ok {
		return nil, protocol.NewError(protocol.ErrNotFound, "terminal not found")
	}
	return t, nil
}

func (m *Manager) Input(p protocol.TermInputParams) error {
	t, err := m.get(p.TermID)
	if err != nil {
		return err
	}
	if len(p.Data) > 1<<20 {
		return protocol.NewError(protocol.ErrBadRequest, "input too large")
	}
	return t.write(p.Data)
}

func (m *Manager) Resize(ctx context.Context, p protocol.TermResizeParams) error {
	t, err := m.get(p.TermID)
	if err != nil {
		return err
	}
	cols, rows := clampSize(p.Cols, p.Rows)
	if t.ptmx != nil {
		return pty.Setsize(t.ptmx, &pty.Winsize{Cols: uint16(cols), Rows: uint16(rows)})
	}
	return m.dk.ExecResize(ctx, t.execID, cols, rows)
}

// Close terminates the terminal's process (not just the stream).
func (m *Manager) Close(id string) error {
	t, err := m.get(id)
	if err != nil {
		return nil
	}
	if t.container != "" {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		m.dk.KillByPIDFile(ctx, t.container, t.pidFile)
	}
	m.release(t)
	return nil
}

// List returns open terminals, optionally for one workspace.
func (m *Manager) List(ws string) []protocol.TermInfo {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []protocol.TermInfo{}
	for _, t := range m.terms {
		if ws == "" || t.info.WorkspaceID == ws {
			out = append(out, t.info)
		}
	}
	return out
}

// Attach returns the scrollback and the stream offset at its end. Clients
// apply live chunks whose Offset is at or after that point.
func (m *Manager) Attach(id string) (*protocol.TermAttachResult, error) {
	t, err := m.get(id)
	if err != nil {
		return nil, err
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	return &protocol.TermAttachResult{Data: append([]byte(nil), t.buf...), Offset: t.offset}, nil
}

// CloseWorkspace releases the streams of a workspace's terminals (used when
// its agent container stops; the processes die with the container).
func (m *Manager) CloseWorkspace(ws string) {
	m.mu.Lock()
	var list []*term
	for _, t := range m.terms {
		if t.info.WorkspaceID == ws {
			list = append(list, t)
		}
	}
	m.mu.Unlock()
	for _, t := range list {
		m.release(t)
	}
}

// Shutdown releases all terminals.
func (m *Manager) Shutdown() {
	m.mu.Lock()
	var list []*term
	for _, t := range m.terms {
		list = append(list, t)
	}
	m.mu.Unlock()
	for _, t := range list {
		m.release(t)
	}
}

// Register exposes terminal operations. term.open only accepts the wire
// fields of TermOpenParams; commands are never taken from the controller.
func (m *Manager) Register(r *rpc.Router) {
	rpc.Handle(r, protocol.MTermOpen, func(ctx context.Context, p protocol.TermOpenParams) (any, error) {
		return m.Open(ctx, Options{WorkspaceID: p.WorkspaceID, Target: p.Target, ContainerID: p.ContainerID, Cols: p.Cols, Rows: p.Rows})
	})
	rpc.Handle(r, protocol.MTermInput, func(_ context.Context, p protocol.TermInputParams) (any, error) { return nil, m.Input(p) })
	rpc.Handle(r, protocol.MTermResize, func(ctx context.Context, p protocol.TermResizeParams) (any, error) { return nil, m.Resize(ctx, p) })
	rpc.Handle(r, protocol.MTermClose, func(_ context.Context, p protocol.TermRef) (any, error) { return nil, m.Close(p.TermID) })
	rpc.Handle(r, protocol.MTermList, func(_ context.Context, p protocol.WorkspaceRef) (any, error) { return m.List(p.WorkspaceID), nil })
	rpc.Handle(r, protocol.MTermAttach, func(_ context.Context, p protocol.TermRef) (any, error) { return m.Attach(p.TermID) })
}
