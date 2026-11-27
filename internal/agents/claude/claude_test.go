package claude

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"agentws/internal/agents"
	"agentws/pkg/protocol"
)

// fakeProc plays back a scripted stream and records what the adapter writes.
type fakeProc struct {
	stdinR  *io.PipeReader
	stdinW  *io.PipeWriter
	stdoutR *io.PipeReader
	stdoutW *io.PipeWriter
	exit    chan int
}

func newFake() *fakeProc {
	f := &fakeProc{exit: make(chan int, 1)}
	f.stdinR, f.stdinW = io.Pipe()
	f.stdoutR, f.stdoutW = io.Pipe()
	return f
}

func (f *fakeProc) Stdin() io.WriteCloser { return f.stdinW }
func (f *fakeProc) Stdout() io.Reader     { return f.stdoutR }
func (f *fakeProc) Stderr() io.Reader     { return strings.NewReader("") }
func (f *fakeProc) Wait() (int, error)    { return <-f.exit, nil }
func (f *fakeProc) Kill() error           { f.stdoutW.Close(); f.exit <- 137; return nil }

type fakeRunner struct {
	p   *fakeProc
	cmd []string
}

func (r *fakeRunner) Start(_ context.Context, cmd, _ []string, _ string) (agents.Process, error) {
	r.cmd = cmd
	return r.p, nil
}

type recorder struct {
	mu  sync.Mutex
	evs []rec
}

type rec struct {
	t protocol.EventType
	p json.RawMessage
}

func (r *recorder) emit(t protocol.EventType, p any) {
	b, _ := json.Marshal(p)
	r.mu.Lock()
	r.evs = append(r.evs, rec{t, b})
	r.mu.Unlock()
}

func (r *recorder) types() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []string
	for _, e := range r.evs {
		out = append(out, string(e.t))
	}
	return out
}

const script = `{"type":"system","subtype":"init","session_id":"sess-123","model":"claude-opus","tools":["Bash","Write"],"permissionMode":"default","cwd":"/w/p"}
{"type":"stream_event","event":{"type":"message_start","message":{"id":"msg_1"}}}
{"type":"stream_event","event":{"type":"content_block_start","index":0,"content_block":{"type":"text"}}}
{"type":"stream_event","event":{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"Hel"}}}
{"type":"stream_event","event":{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"lo"}}}
{"type":"assistant","message":{"id":"msg_1","model":"claude-opus","content":[{"type":"text","text":"Hello"}],"usage":{"input_tokens":10,"output_tokens":2,"cache_read_input_tokens":100}}}
{"type":"assistant","message":{"id":"msg_1","content":[{"type":"tool_use","id":"toolu_1","name":"Write","input":{"file_path":"/w/p/src/a.go","content":"x"}}]}}
{"type":"control_request","request_id":"req-1","request":{"subtype":"can_use_tool","tool_name":"Write","input":{"file_path":"/w/p/src/a.go","content":"x"},"tool_use_id":"toolu_1"}}
{"type":"user","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"toolu_1","content":"File created successfully at: /w/p/src/a.go"}]}}
{"type":"assistant","message":{"id":"msg_2","content":[{"type":"tool_use","id":"toolu_2","name":"Bash","input":{"command":"false"}}]}}
{"type":"user","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"toolu_2","content":[{"type":"text","text":"exit 1"}],"is_error":true}]}}
{"type":"assistant","message":{"id":"msg_3","content":[{"type":"tool_use","id":"toolu_3","name":"Edit","input":{"file_path":"/etc/passwd"}}]}}
{"type":"user","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"toolu_3","content":"ok"}]}}
{"type":"result","subtype":"success","session_id":"sess-123","is_error":false,"duration_ms":1200,"num_turns":3,"result":"done","total_cost_usd":0.01,"usage":{"input_tokens":10,"output_tokens":20},"modelUsage":{"claude-opus":{"contextWindow":200000}}}
`

func TestNormalization(t *testing.T) {
	f := newFake()
	r := &fakeRunner{p: f}
	var rc recorder
	lines := make(chan map[string]any, 16)
	go func() {
		sc := bufio.NewScanner(f.stdinR)
		for sc.Scan() {
			var m map[string]any
			json.Unmarshal(sc.Bytes(), &m)
			lines <- m
		}
	}()
	readIn := func() map[string]any {
		select {
		case m := <-lines:
			return m
		case <-time.After(3 * time.Second):
			t.Fatal("no stdin line")
			return nil
		}
	}
	sess, err := Adapter{}.Start(context.Background(), r, agents.StartOptions{SessionID: "s1", Cwd: "/w/p", PermissionMode: "default"}, rc.emit)
	if err != nil {
		t.Fatal(err)
	}
	if m := readIn(); m["type"] != "control_request" {
		t.Fatalf("expected initialize, got %v", m)
	}
	go func() {
		if err := sess.Prompt("hi", nil); err != nil {
			t.Error(err)
		}
	}()
	if m := readIn(); m["type"] != "user" {
		t.Fatalf("expected user message, got %v", m)
	}
	first, rest, _ := strings.Cut(script, "\n{\"type\":\"user\"")
	rest = "{\"type\":\"user\"" + rest
	go io.WriteString(f.stdoutW, first+"\n")

	waitFor(t, func() bool { return contains(rc.types(), "permission.requested") })
	go sess.RespondPermission("req-1", true, "", nil)
	resp := readIn()
	inner := resp["response"].(map[string]any)["response"].(map[string]any)
	if resp["type"] != "control_response" || inner["behavior"] != "allow" || inner["updatedInput"] == nil {
		t.Fatalf("bad permission response %v", resp)
	}
	go io.WriteString(f.stdoutW, rest)
	waitFor(t, func() bool { return contains(rc.types(), "session.completed") })

	want := []string{
		"session.started", "assistant.message.delta", "assistant.message.delta",
		"assistant.message.completed", "usage.updated", "tool.started",
		"permission.requested", "permission.resolved", "tool.completed", "file.created",
		"tool.started", "tool.failed", "tool.started", "tool.completed",
		"usage.updated", "session.completed",
	}
	got := rc.types()
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("events:\n got %v\nwant %v", got, want)
	}
	if sess.ProviderSessionID() != "sess-123" {
		t.Fatal("provider session id not captured")
	}
	if sess.Busy() {
		t.Fatal("session should be idle after result")
	}
	// file.created path must be workspace-relative; /etc/passwd edit produces no file event.
	for _, e := range rc.evs {
		if e.t == protocol.FileCreated && !strings.Contains(string(e.p), `"path":"src/a.go"`) {
			t.Fatalf("bad file event %s", e.p)
		}
		if e.t == protocol.UsageUpdated && strings.Contains(string(e.p), `"cumulative":true`) && !strings.Contains(string(e.p), `"contextWindow":200000`) {
			t.Fatalf("context window missing: %s", e.p)
		}
	}

	// Cancel sends an interrupt control request.
	go sess.Cancel()
	if m := readIn(); m["type"] != "control_request" || m["request"].(map[string]any)["subtype"] != "interrupt" {
		t.Fatalf("expected interrupt, got %v", m)
	}

	// Process exit with error surfaces a session.failed.
	f.stdoutW.Close()
	f.exit <- 1
	waitFor(t, func() bool { return contains(rc.types(), "session.failed") })
	<-sess.Done()
}

func TestResumeArgsAndValidation(t *testing.T) {
	args, err := BuildArgs(agents.StartOptions{ResumeID: "abc-123", Model: "sonnet", PermissionMode: "plan"})
	if err != nil {
		t.Fatal(err)
	}
	j := strings.Join(args, " ")
	for _, want := range []string{"--resume abc-123", "--model sonnet", "--permission-mode plan", "--input-format stream-json", "--permission-prompt-tool stdio"} {
		if !strings.Contains(j, want) {
			t.Errorf("missing %q in %s", want, j)
		}
	}
	for _, bad := range []agents.StartOptions{{ResumeID: "a;rm -rf /"}, {Model: "--dangerously-skip-permissions"}, {PermissionMode: "yolo"}} {
		if _, err := BuildArgs(bad); err == nil {
			t.Errorf("expected error for %+v", bad)
		}
	}
}

func TestResumedAndUnknownControl(t *testing.T) {
	var rc recorder
	f := newFake()
	s := NewSession(f, agents.StartOptions{ResumeID: "sess-9", Cwd: "/w"}, rc.emit)
	go func() { io.Copy(io.Discard, f.stdinR) }()
	s.HandleLine([]byte(`{"type":"system","subtype":"init","session_id":"sess-9"}`))
	s.HandleLine([]byte(`{"type":"system","subtype":"init","session_id":"sess-9"}`))
	s.HandleLine([]byte(`{"type":"control_request","request_id":"r2","request":{"subtype":"hook_callback"}}`))
	s.HandleLine([]byte(`{"type":"result","subtype":"error_during_execution","is_error":true,"result":"Invalid API key · Please run /login"}`))
	got := strings.Join(rc.types(), ",")
	if got != "session.resumed,usage.updated,error,session.completed" {
		t.Fatal(got)
	}
}

func contains(xs []string, x string) bool {
	for _, v := range xs {
		if v == x {
			return true
		}
	}
	return false
}

func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("timeout waiting for condition")
}

func TestDesktopLoginURL(t *testing.T) {
	auto := "https://claude.ai/oauth/authorize?code=true&client_id=c&response_type=code&redirect_uri=http%3A%2F%2Flocalhost%3A45831%2Fcallback&scope=user%3Ainference&code_challenge=x&code_challenge_method=S256&state=s"
	got := DesktopLoginURL(auto)
	u, _ := url.Parse(got)
	q := u.Query()
	if u.Host != "claude.ai" || q.Get("redirect_uri") != manualRedirect || q.Get("state") != "s" || q.Get("code_challenge") != "x" || q.Get("code") != "true" {
		t.Fatalf("rewritten: %s", got)
	}
	for _, keep := range []string{
		"https://example.com/oauth/authorize?redirect_uri=http%3A%2F%2Flocalhost%3A1%2Fcallback", // not Claude
		"https://claude.ai/oauth/authorize?redirect_uri=https%3A%2F%2Fplatform.claude.com%2Foauth%2Fcode%2Fcallback",
		"https://claude.ai/settings",
		"http://claude.ai/oauth/authorize?redirect_uri=http%3A%2F%2Flocalhost%3A1%2Fcallback",
	} {
		if DesktopLoginURL(keep) != keep {
			t.Errorf("changed %s", keep)
		}
	}
}
