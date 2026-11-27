package storage

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"agentws/pkg/protocol"
)

func open(t *testing.T) (*Store, string) {
	p := filepath.Join(t.TempDir(), "app.db")
	s, err := Open(p)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s, p
}

func TestMigrationsIdempotentAndVersioned(t *testing.T) {
	s, p := open(t)
	v, _ := s.SchemaVersion()
	if v != len(migrationFiles) {
		t.Fatalf("version %d", v)
	}
	s.Close()
	s2, err := Open(p)
	if err != nil {
		t.Fatal(err)
	}
	defer s2.Close()
	if v2, _ := s2.SchemaVersion(); v2 != v {
		t.Fatal("version changed on reopen")
	}
	// A database from a newer release must not be opened.
	s2.db.Exec(`INSERT INTO schema_migrations(version, applied_at) VALUES (999, 0)`)
	s2.Close()
	if _, err := Open(p); err == nil {
		t.Fatal("expected refusal to downgrade")
	}
}

func seed(t *testing.T, s *Store) {
	must := func(err error) {
		if err != nil {
			t.Fatal(err)
		}
	}
	must(s.PutEnvironment(&Environment{ID: "env1", Name: "local", Kind: "local", Config: json.RawMessage(`{}`)}))
	must(s.PutAuthProfile(&AuthProfile{ID: "auth1", Name: "Shared", Scope: "shared", Kind: "subscription"}))
	must(s.PutAgentProfile(&AgentProfile{ID: "ag1", Name: "Claude", Agent: "claude-code", PermissionMode: "default"}))
	must(s.PutWorkspace(&Workspace{ID: "ws1", Name: "W", EnvironmentID: "env1", Template: "base", AgentProfileID: "ag1", AuthProfileID: "auth1",
		Resources: protocol.Resources{CPUs: 2}, Network: protocol.NetworkPolicy{Internet: true}}))
	must(s.PutSession(&Session{ID: "s1", WorkspaceID: "ws1", Title: "First", Agent: "claude-code"}))
}

func TestEventsAndSessions(t *testing.T) {
	s, _ := open(t)
	seed(t, s)
	mk := func(seq uint64, typ protocol.EventType) *protocol.Event {
		return &protocol.Event{V: 1, ID: "e" + string(rune('a'+seq)), WorkspaceID: "ws1", SessionID: "s1", Seq: seq, TS: time.Now(), Type: typ, Payload: json.RawMessage(`{}`)}
	}
	if ok, _ := s.InsertEvent("env1", mk(1, protocol.UserMessage)); !ok {
		t.Fatal("not inserted")
	}
	if ok, _ := s.InsertEvent("env1", mk(1, protocol.UserMessage)); ok {
		t.Fatal("duplicate (replayed) event inserted twice")
	}
	s.InsertEvent("env1", mk(2, protocol.AssistantMessageDelta))
	s.InsertEvent("env1", mk(3, protocol.AssistantMessageCompleted))
	evs, _ := s.SessionEvents("s1", 0)
	if len(evs) != 2 {
		t.Fatalf("deltas must not be persisted: %d", len(evs))
	}
	e, _ := s.Environment("env1")
	if e.LastSeq != 3 {
		t.Fatalf("last seq %d", e.LastSeq)
	}
	s.UpdateSessionUsage("s1", 0.5, 1000, 200000)
	s.UpdateSessionUsage("s1", 0.25, 0, 0)
	x, _ := s.Session("s1")
	if x.CostUSD != 0.75 || x.ContextTokens != 1000 || x.ContextWindow != 200000 {
		t.Fatalf("%+v", x)
	}
	w, _ := s.Workspace("ws1")
	if w.Resources.CPUs != 2 || !w.Network.Internet {
		t.Fatalf("%+v", w)
	}
	if err := s.DeleteEnvironment("env1"); err == nil {
		t.Fatal("environment with workspaces must not be deletable")
	}
	s.DeleteWorkspace("ws1")
	if _, err := s.Session("s1"); err != ErrNotFound {
		t.Fatal("sessions should cascade")
	}
}

func TestRetention(t *testing.T) {
	s, _ := open(t)
	seed(t, s)
	old := &protocol.Event{V: 1, ID: "old", WorkspaceID: "ws1", SessionID: "s1", Seq: 1, TS: time.Now().Add(-100 * 24 * time.Hour), Type: protocol.UserMessage, Payload: json.RawMessage(`{}`)}
	cur := &protocol.Event{V: 1, ID: "new", WorkspaceID: "ws1", SessionID: "s1", Seq: 2, TS: time.Now(), Type: protocol.UserMessage, Payload: json.RawMessage(`{}`)}
	s.InsertEvent("env1", old)
	s.InsertEvent("env1", cur)
	n, err := s.Purge(context.Background(), 30*24*time.Hour)
	if err != nil || n != 1 {
		t.Fatal(n, err)
	}
}

func TestExposureScopes(t *testing.T) {
	s, _ := open(t)
	seed(t, s)
	for _, mode := range []string{"private", "lan", "vpn"} {
		if err := s.PutExposure(&PreviewExposure{WorkspaceID: "ws1", PreviewID: "ws1:web:5173-tcp", Mode: mode, Port: 5173}); err != nil {
			t.Fatalf("%s: %v", mode, err)
		}
	}
	if err := s.PutExposure(&PreviewExposure{WorkspaceID: "ws1", PreviewID: "ws1:web:5173-tcp", Mode: "public", Port: 5173}); err == nil {
		t.Fatal("unknown scope accepted")
	}
	es, err := s.Exposures("ws1")
	if err != nil || len(es) != 1 || es[0].Mode != "vpn" || es[0].Port != 5173 {
		t.Fatalf("%v %+v", err, es)
	}
}
