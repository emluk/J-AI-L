package worker

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"agentws/internal/workspace"
	"agentws/pkg/protocol"
)

type testClient struct {
	c    *protocol.Conn
	n    atomic.Uint64
	resp chan *protocol.Frame
	evts chan *protocol.Event
	term chan *protocol.TermChunk
}

func newTestWorker(t *testing.T, dockerSock string, allowRootful bool) (*Worker, *testClient) {
	t.Helper()
	base := t.TempDir()
	cfg := Config{Config: workspace.Config{Root: filepath.Join(base, "root"), State: filepath.Join(base, "state"), DockerSocket: dockerSock, AllowRootful: allowRootful}}
	w, err := New(cfg, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	a, b := net.Pipe()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(func() { cancel(); a.Close() })
	go w.ServeConn(ctx, protocol.NewConn(b))
	tc := &testClient{c: protocol.NewConn(a), resp: make(chan *protocol.Frame, 16), evts: make(chan *protocol.Event, 1024), term: make(chan *protocol.TermChunk, 1024)}
	go func() {
		for {
			f, err := tc.c.Read()
			if err != nil {
				return
			}
			switch f.T {
			case protocol.FrameResponse:
				tc.resp <- f
			case protocol.FrameEvent:
				select {
				case tc.evts <- f.Event:
				default:
				}
			case protocol.FrameTerminal:
				select {
				case tc.term <- f.Term:
				default:
				}
			}
		}
	}()
	return w, tc
}

func (tc *testClient) call(t *testing.T, method string, params any, out any) *protocol.RPCError {
	t.Helper()
	raw, _ := json.Marshal(params)
	id := tc.n.Add(1)
	if err := tc.c.Write(&protocol.Frame{T: protocol.FrameRequest, ID: id, Method: method, Params: raw}); err != nil {
		t.Fatal(err)
	}
	select {
	case f := <-tc.resp:
		if f.ID != id {
			t.Fatalf("response id mismatch %d != %d", f.ID, id)
		}
		if f.Error != nil {
			return f.Error
		}
		if out != nil {
			if err := json.Unmarshal(f.Result, out); err != nil {
				t.Fatal(err)
			}
		}
		return nil
	case <-time.After(60 * time.Second):
		t.Fatalf("timeout calling %s", method)
		return nil
	}
}

func testSpec(id, template string) protocol.WorkspaceSpec {
	return protocol.WorkspaceSpec{ID: id, Name: "Test " + id, Template: template, Agent: "claude-code",
		Auth: protocol.AuthProfileRef{ID: "shared-default", Scope: "shared", Kind: "subscription"}}
}

func TestRPCFilesystemBoundaries(t *testing.T) {
	w, tc := newTestWorker(t, "/nonexistent/docker.sock", false)
	if e := tc.call(t, protocol.MWorkspaceUpsert, testSpec("ws1", "base"), nil); e != nil {
		t.Fatal(e)
	}
	// A secret next to the workspace root and a symlink pointing at it.
	root := w.Workspaces.Config().Root
	secret := filepath.Join(filepath.Dir(root), "secret.txt")
	os.WriteFile(secret, []byte("TOPSECRET"), 0o600)
	proj, _ := w.Workspaces.ProjectDir("ws1")
	os.Symlink(secret, filepath.Join(proj, "leak"))
	os.Symlink("/etc", filepath.Join(proj, "etc"))

	write := protocol.FsWriteParams{WorkspaceID: "ws1", Path: "src/main.go", Data: []byte("package main\n"), Truncate: true, Final: true}
	if e := tc.call(t, protocol.MFsWrite, write, nil); e != nil {
		t.Fatal(e)
	}
	var rd protocol.FsReadResult
	if e := tc.call(t, protocol.MFsRead, protocol.FsReadParams{WorkspaceID: "ws1", Path: "/src/main.go"}, &rd); e != nil || string(rd.Data) != "package main\n" || !rd.EOF {
		t.Fatalf("read: %v %q", e, rd.Data)
	}
	var list []protocol.FileEntry
	if e := tc.call(t, protocol.MFsList, protocol.FsPath{WorkspaceID: "ws1", Path: ""}, &list); e != nil || len(list) != 3 {
		t.Fatalf("list: %v %+v", e, list)
	}

	escapes := []struct {
		method string
		params any
	}{
		{protocol.MFsRead, protocol.FsReadParams{WorkspaceID: "ws1", Path: "../../secret.txt"}},
		{protocol.MFsRead, protocol.FsReadParams{WorkspaceID: "ws1", Path: "leak"}},
		{protocol.MFsRead, protocol.FsReadParams{WorkspaceID: "ws1", Path: "etc/passwd"}},
		{protocol.MFsList, protocol.FsPath{WorkspaceID: "ws1", Path: "etc"}},
		{protocol.MFsWrite, protocol.FsWriteParams{WorkspaceID: "ws1", Path: "leak", Data: []byte("x")}},
		{protocol.MFsWrite, protocol.FsWriteParams{WorkspaceID: "ws1", Path: "etc/evil", Data: []byte("x")}},
		{protocol.MFsDelete, protocol.FsPath{WorkspaceID: "ws1", Path: "/"}},
		{protocol.MFsDelete, protocol.FsPath{WorkspaceID: "ws1", Path: ".."}},
		{protocol.MFsRename, protocol.FsRenameParams{WorkspaceID: "ws1", From: "src", To: "../stolen"}},
		{protocol.MFsMkdir, protocol.FsPath{WorkspaceID: "ws1", Path: "etc/newdir"}},
		{protocol.MFsRead, protocol.FsReadParams{WorkspaceID: "../ws1", Path: "src/main.go"}},
	}
	for _, c := range escapes {
		if e := tc.call(t, c.method, c.params, nil); e == nil {
			t.Errorf("%s %+v: expected error", c.method, c.params)
		}
	}
	if b, _ := os.ReadFile(secret); string(b) != "TOPSECRET" {
		t.Fatal("secret modified")
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(root), "stolen")); err == nil {
		t.Fatal("rename escaped workspace")
	}
	// Deleting the symlink removes the link, not the target.
	if e := tc.call(t, protocol.MFsDelete, protocol.FsPath{WorkspaceID: "ws1", Path: "leak"}, nil); e != nil {
		t.Fatal(e)
	}
	if _, err := os.Stat(secret); err != nil {
		t.Fatal("symlink target was deleted")
	}
}

func TestRPCRejectsUnknownAndInvalid(t *testing.T) {
	_, tc := newTestWorker(t, "/nonexistent/docker.sock", false)
	if e := tc.call(t, "shell.exec", map[string]string{"cmd": "id"}, nil); e == nil || e.Code != protocol.ErrUnsupported {
		t.Fatalf("unknown method: %v", e)
	}
	// Terminal "command" is internal-only and not accepted from the wire.
	if e := tc.call(t, protocol.MTermOpen, map[string]any{"workspaceId": "x", "target": "agent", "Command": []string{"id"}}, nil); e == nil || e.Code != protocol.ErrBadRequest {
		t.Fatalf("unknown field should be rejected: %v", e)
	}
	bad := []protocol.WorkspaceSpec{
		testSpec("../evil", "base"), testSpec("UPPER", "base"), testSpec("ok", "../../etc"),
		func() protocol.WorkspaceSpec {
			s := testSpec("ok", "base")
			s.Env = map[string]string{"A=B": "x"}
			return s
		}(),
		func() protocol.WorkspaceSpec { s := testSpec("ok", "base"); s.Agent = "unknown"; return s }(),
		func() protocol.WorkspaceSpec { s := testSpec("ok", "base"); s.Auth.Scope = "global"; return s }(),
	}
	for _, s := range bad {
		if e := tc.call(t, protocol.MWorkspaceUpsert, s, nil); e == nil {
			t.Errorf("expected rejection for %+v", s)
		}
	}
}

func TestDockerUnavailableIsActionable(t *testing.T) {
	_, tc := newTestWorker(t, "/nonexistent/docker.sock", false)
	tc.call(t, protocol.MWorkspaceUpsert, testSpec("ws2", "base"), nil)
	e := tc.call(t, protocol.MWorkspaceStart, protocol.WorkspaceRef{WorkspaceID: "ws2"}, nil)
	if e == nil || e.Code != protocol.ErrDockerDown || e.Hint == "" {
		t.Fatalf("expected docker_unavailable with hint, got %v", e)
	}
	var hello protocol.Hello
	if e := tc.call(t, protocol.MWorkerHello, nil, &hello); e != nil || hello.ProtocolVersion != protocol.Version || hello.Docker.Available {
		t.Fatalf("hello: %v %+v", e, hello)
	}
	if _, ok := hello.Agents["claude-code"]; !ok {
		t.Fatal("claude-code capabilities missing")
	}
}
