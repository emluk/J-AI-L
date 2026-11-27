package remotecontrol

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"

	"agentws/internal/agents"
	"agentws/internal/terminal"
	"agentws/pkg/protocol"
)

type fakeWS struct{}

func (fakeWS) Spec(id string) (*protocol.WorkspaceSpec, error) {
	return &protocol.WorkspaceSpec{ID: id, Auth: protocol.AuthProfileRef{Kind: "subscription"}}, nil
}
func (fakeWS) AgentContainer(context.Context, string) (string, error) { return "aw-ws1-agent", nil }
func (fakeWS) Start(string) (*protocol.WorkspaceStatus, error)        { return nil, nil }

// fakeSessions: inSession selects whether the agent supports in-session
// Remote Control (otherwise the terminal fallback is used).
type fakeSessions struct {
	stopped   []string
	inSession bool
	enabled   []protocol.RemoteStartParams
	disabled  []string
}

func (f *fakeSessions) Stop(id string) error                               { f.stopped = append(f.stopped, id); return nil }
func (f *fakeSessions) AgentEnv(*protocol.WorkspaceSpec) ([]string, error) { return nil, nil }
func (f *fakeSessions) EnableRemote(_ context.Context, p protocol.RemoteStartParams) (*agents.RemoteLink, error) {
	if !f.inSession {
		return nil, agents.ErrUnsupported
	}
	f.enabled = append(f.enabled, p)
	return &agents.RemoteLink{SessionURL: "https://claude.ai/code/session_XYZ789"}, nil
}
func (f *fakeSessions) DisableRemote(_ context.Context, id string) error {
	f.disabled = append(f.disabled, id)
	return nil
}

type fakeTerms struct {
	opts   terminal.Options
	closed []string
}

func (f *fakeTerms) Open(_ context.Context, o terminal.Options) (*protocol.TermOpenResult, error) {
	f.opts = o
	return &protocol.TermOpenResult{TermID: "term-1"}, nil
}
func (f *fakeTerms) Close(id string) error { f.closed = append(f.closed, id); return nil }

type events struct {
	mu   sync.Mutex
	list []protocol.Event
}

func (e *events) Emit(ws, sess string, t protocol.EventType, p any) protocol.Event {
	b, _ := json.Marshal(p)
	ev := protocol.Event{WorkspaceID: ws, SessionID: sess, Type: t, Payload: b}
	e.mu.Lock()
	e.list = append(e.list, ev)
	e.mu.Unlock()
	return ev
}

func TestRemoteControlLifecycle(t *testing.T) {
	sess, terms, ev := &fakeSessions{}, &fakeTerms{}, &events{}
	m := New(fakeWS{}, sess, terms, ev, func(context.Context, string) (bool, string) { return true, "Claude Code 2.1" })
	st, err := m.Start(context.Background(), protocol.RemoteStartParams{WorkspaceID: "ws1", SessionID: "s1", ResumeProviderID: "prov-1"})
	if err != nil || st.State != "connecting" {
		t.Fatal(st, err)
	}
	if len(sess.stopped) != 1 || !m.Active("s1") {
		t.Fatal("structured session must be stopped and remote mode active")
	}
	if got := strings.Join(terms.opts.Command, " "); got != "claude --remote-control --resume prov-1" {
		t.Fatalf("command %q", got)
	}
	link := "https://claude.ai/code/session_ABC123"
	terms.opts.OnOutput([]byte("\x1b[1mRemote Control active:\x1b[0m " + link + "\r\n"))
	if s, _ := m.Status("s1"); s.State != "connected" || !s.HasLink {
		t.Fatalf("status %+v", s)
	}
	l, err := m.Link("s1")
	if err != nil || l["link"] != link {
		t.Fatal(l, err)
	}
	for _, e := range ev.list {
		if strings.Contains(string(e.Payload), "session_ABC123") {
			t.Fatalf("link leaked into event %s: %s", e.Type, e.Payload)
		}
	}
	// A crash reports a failure with the link redacted.
	terms.opts.OnOutput([]byte("fatal: lost connection to " + link + "\r\n"))
	terms.opts.OnExit(1)
	s, _ := m.Status("s1")
	if s.State != "failed" || strings.Contains(s.Detail, "ABC123") || m.Active("s1") {
		t.Fatalf("after crash: %+v", s)
	}
}

func TestUnsupportedIsReported(t *testing.T) {
	ev := &events{}
	m := New(fakeWS{}, &fakeSessions{}, &fakeTerms{}, ev, func(context.Context, string) (bool, string) { return false, "too old" })
	_, err := m.Start(context.Background(), protocol.RemoteStartParams{WorkspaceID: "ws1", SessionID: "s1"})
	if re, ok := err.(*protocol.RPCError); !ok || re.Code != protocol.ErrUnsupported {
		t.Fatalf("expected unsupported, got %v", err)
	}
	if len(ev.list) != 1 || !strings.Contains(string(ev.list[0].Payload), `"unsupported"`) {
		t.Fatalf("events %+v", ev.list)
	}
}

func TestStopClosesTerminal(t *testing.T) {
	terms := &fakeTerms{}
	m := New(fakeWS{}, &fakeSessions{}, terms, &events{}, func(context.Context, string) (bool, string) { return true, "" })
	m.Start(context.Background(), protocol.RemoteStartParams{WorkspaceID: "ws1", SessionID: "s1"})
	m.Stop("s1")
	if len(terms.closed) != 1 || m.Active("s1") {
		t.Fatal("stop must close the terminal and leave remote mode")
	}
	if _, err := m.Start(context.Background(), protocol.RemoteStartParams{WorkspaceID: "ws1", SessionID: "s1", Model: "--dangerous"}); err == nil {
		t.Fatal("option injection via model must be rejected")
	}
}

func TestInSessionRemoteControl(t *testing.T) {
	sess, terms, ev := &fakeSessions{inSession: true}, &fakeTerms{}, &events{}
	m := New(fakeWS{}, sess, terms, ev, func(context.Context, string) (bool, string) { return true, "" })
	st, err := m.Start(context.Background(), protocol.RemoteStartParams{WorkspaceID: "ws1", SessionID: "s1", PermissionMode: "acceptEdits"})
	if err != nil || st.Mode != "session" || st.State != "connecting" || !st.HasLink {
		t.Fatal(st, err)
	}
	if len(sess.stopped) != 0 || m.Active("s1") || terms.opts.Command != nil {
		t.Fatal("in-session Remote Control must not stop or block the chat, nor open a terminal")
	}
	if len(sess.enabled) != 1 || sess.enabled[0].PermissionMode != "acceptEdits" {
		t.Fatalf("enable params %+v", sess.enabled)
	}
	m.OnSessionState("s1", "connected", "")
	if s, _ := m.Status("s1"); s.State != "connected" {
		t.Fatalf("status %+v", s)
	}
	if l, _ := m.Link("s1"); l["link"] != "https://claude.ai/code/session_XYZ789" {
		t.Fatal(l)
	}
	m.OnSessionState("s1", "failed", "bridge lost https://claude.ai/code/session_XYZ789")
	s, _ := m.Status("s1")
	if s.State != "failed" || s.HasLink || strings.Contains(s.Detail, "XYZ789") {
		t.Fatalf("after failure %+v", s)
	}
	for _, e := range ev.list {
		if strings.Contains(string(e.Payload), "XYZ789") {
			t.Fatalf("link leaked into event %s: %s", e.Type, e.Payload)
		}
	}
	// Restart and stop: Stop switches it off inside the session.
	if _, err := m.Start(context.Background(), protocol.RemoteStartParams{WorkspaceID: "ws1", SessionID: "s1"}); err != nil {
		t.Fatal(err)
	}
	if err := m.Stop("s1"); err != nil || len(sess.disabled) != 1 || len(terms.closed) != 0 {
		t.Fatalf("stop: %v disabled=%v closed=%v", err, sess.disabled, terms.closed)
	}
	// Late states from the process do not revive a stopped session.
	m.OnSessionState("s1", "connecting", "")
	if s, _ := m.Status("s1"); s.State != "disconnected" {
		t.Fatalf("revived: %+v", s)
	}
}
