package claude

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"

	"agentws/internal/agents"
	"agentws/pkg/protocol"
)

// fakeClaude answers control requests the way Claude Code 2.1 does (shapes
// taken from a real session), and records user messages it receives.
type fakeClaude struct {
	s       *Session
	answers map[string]string // subtype -> response JSON (an "error:" prefix answers with an error)
	mu      sync.Mutex
	users   []map[string]any
}

func startFake(t *testing.T, o agents.StartOptions, emit agents.Emitter, answers map[string]string) *fakeClaude {
	t.Helper()
	f := newFake()
	fc := &fakeClaude{s: NewSession(f, o, emit), answers: answers}
	go func() {
		sc := bufio.NewScanner(f.stdinR)
		sc.Buffer(nil, 1<<20)
		for sc.Scan() {
			var m map[string]any
			json.Unmarshal(sc.Bytes(), &m)
			switch m["type"] {
			case "user":
				fc.mu.Lock()
				fc.users = append(fc.users, m)
				fc.mu.Unlock()
			case "control_request":
				id := m["request_id"].(string)
				sub := m["request"].(map[string]any)["subtype"].(string)
				ans, ok := answers[sub]
				var line string
				switch {
				case !ok:
					line = `{"type":"control_response","response":{"subtype":"error","request_id":"` + id + `","error":"unsupported","error_code":"unsupported_request"}}`
				case strings.HasPrefix(ans, "error:"):
					code, msg, _ := strings.Cut(strings.TrimPrefix(ans, "error:"), ":")
					line = `{"type":"control_response","response":{"subtype":"error","request_id":"` + id + `","error":"` + msg + `","error_code":"` + code + `"}}`
				default:
					line = `{"type":"control_response","response":{"subtype":"success","request_id":"` + id + `","response":` + ans + `}}`
				}
				fc.s.HandleLine([]byte(line))
			}
		}
	}()
	return fc
}

func TestInitializeReportsModelsAndEffort(t *testing.T) {
	var rc recorder
	s := NewSession(newFake(), agents.StartOptions{}, rc.emit)
	init := `{"models":[
	  {"value":"default","resolvedModel":"claude-opus-5-5","displayName":"Default (recommended)","supportsEffort":true,"supportedEffortLevels":["low","medium","high","xhigh","max"]},
	  {"value":"claude-opus-5","resolvedModel":"claude-opus-5","displayName":"Opus 5","supportsEffort":true,"supportedEffortLevels":["low","high","bogus"]},
	  {"value":"claude-haiku-4-5-20251001","displayName":"Haiku 4.5"},
	  {"value":"--evil","displayName":"x"}],
	  "remote_control_available":true,"claude_code_version":"2.1.331"}`
	s.HandleLine([]byte(`{"type":"control_response","response":{"subtype":"success","request_id":"` + s.initID + `","response":` + init + `}}`))
	if len(rc.evs) != 1 || rc.evs[0].t != protocol.SessionOptions {
		t.Fatalf("events %v", rc.types())
	}
	var o protocol.SessionOptionsPayload
	json.Unmarshal(rc.evs[0].p, &o)
	if len(o.Models) != 3 || o.Models[1].Label != "Opus 5" || strings.Join(o.Models[1].EffortLevels, ",") != "low,high" ||
		o.Models[2].EffortLevels != nil || !o.RemoteControl || o.AgentVersion != "2.1.331" || !contains(o.PermissionModes, "auto") {
		t.Fatalf("options %+v", o)
	}
}

func TestBypassNeedsRestartAndModeErrorsSurface(t *testing.T) {
	var rc recorder
	fc := startFake(t, agents.StartOptions{PermissionMode: "default"}, rc.emit, map[string]string{
		"set_permission_mode": `{"mode":"acceptEdits"}`,
	})
	ctx := context.Background()
	if err := fc.s.SetPermissionMode(ctx, "bypassPermissions"); !errors.Is(err, agents.ErrRestartRequired) {
		t.Fatalf("bypass from a non-bypass launch: %v", err)
	}
	if err := fc.s.SetPermissionMode(ctx, "acceptEdits"); err != nil {
		t.Fatal(err)
	}
	// A refusal is returned to the caller, not swallowed.
	fc.answers["set_permission_mode"] = "error:invalid_mode:mode not allowed by policy"
	if err := fc.s.SetPermissionMode(ctx, "auto"); err == nil || !strings.Contains(err.Error(), "policy") {
		t.Fatalf("refusal: %v", err)
	}
	fc.answers["set_permission_mode"] = "error:bypass_not_launched:Cannot set permission mode to bypassPermissions"
	launchedBypass := startFake(t, agents.StartOptions{PermissionMode: "bypassPermissions"}, rc.emit, fc.answers)
	if err := launchedBypass.s.SetPermissionMode(ctx, "bypassPermissions"); !errors.Is(err, agents.ErrRestartRequired) {
		t.Fatalf("bypass_not_launched must map to restart: %v", err)
	}
}

func TestSetModelAtRuntime(t *testing.T) {
	var rc recorder
	fc := startFake(t, agents.StartOptions{}, rc.emit, map[string]string{"set_model": `{"model":"claude-opus-5"}`})
	if err := fc.s.SetModel(context.Background(), "claude-opus-5"); err != nil {
		t.Fatal(err)
	}
	if err := fc.s.SetModel(context.Background(), "--dangerously-skip-permissions"); err == nil {
		t.Fatal("option injection accepted")
	}
}

func TestRemoteControlInSession(t *testing.T) {
	var rc recorder
	var states []string
	var smu sync.Mutex
	o := agents.StartOptions{OnRemoteState: func(st, _ string) { smu.Lock(); states = append(states, st); smu.Unlock() }}
	fc := startFake(t, o, rc.emit, map[string]string{
		"remote_control": `{"session_url":"https://claude.ai/code/session_01ABC","connect_url":"https://claude.ai/code?x=1","bridge_session_id":"cse_1"}`,
	})
	ctx := context.Background()
	// Asked before Claude answered initialize (a process just started for
	// Remote Control): the request waits instead of reporting "unsupported".
	type result struct {
		link *agents.RemoteLink
		err  error
	}
	got1 := make(chan result, 1)
	go func() { l, err := fc.s.RemoteControl(ctx, true); got1 <- result{l, err} }()
	fc.s.HandleLine([]byte(`{"type":"control_response","response":{"subtype":"success","request_id":"` + fc.s.initID + `","response":{"models":[],"remote_control_available":true}}}`))
	r := <-got1
	if r.err != nil || r.link.SessionURL != "https://claude.ai/code/session_01ABC" {
		t.Fatal(r.link, r.err)
	}
	fc.s.HandleLine([]byte(`{"type":"system","subtype":"bridge_state","state":"ready"}`))
	fc.s.HandleLine([]byte(`{"type":"system","subtype":"bridge_state","state":"connected","bridge_epoch":1}`))
	smu.Lock()
	got := strings.Join(states, ",")
	smu.Unlock()
	if got != "connecting,connected" {
		t.Fatal(got)
	}
	// The link never appears in events.
	for _, e := range rc.evs {
		if strings.Contains(string(e.p), "session_01ABC") {
			t.Fatalf("link in event %s", e.t)
		}
	}
}

func TestRemoteMessagesAndAnswersShowInChat(t *testing.T) {
	var rc recorder
	fc := startFake(t, agents.StartOptions{}, rc.emit, nil)
	if err := fc.s.Prompt("from the app", nil); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { fc.mu.Lock(); defer fc.mu.Unlock(); return len(fc.users) == 1 })
	fc.mu.Lock()
	ours := fc.users[0]["uuid"].(string)
	fc.mu.Unlock()
	// Claude echoes our prompt (ignored: already shown) and a phone message.
	fc.s.HandleLine([]byte(`{"type":"user","message":{"role":"user","content":[{"type":"text","text":"from the app"}]},"uuid":"` + ours + `","isReplay":true}`))
	fc.s.HandleLine([]byte(`{"type":"user","message":{"role":"user","content":"from the phone"},"uuid":"0000-phone","isReplay":true}`))
	// A permission prompt answered on the phone is withdrawn here.
	fc.s.HandleLine([]byte(`{"type":"control_request","request_id":"perm-1","request":{"subtype":"can_use_tool","tool_name":"Bash","input":{"command":"ls"}}}`))
	fc.s.HandleLine([]byte(`{"type":"control_cancel_request","request_id":"perm-1"}`))
	var users []protocol.UserMsg
	var resolved []protocol.Permission
	for _, e := range rc.evs {
		switch e.t {
		case protocol.UserMessage:
			var u protocol.UserMsg
			json.Unmarshal(e.p, &u)
			users = append(users, u)
		case protocol.PermissionResolved:
			var p protocol.Permission
			json.Unmarshal(e.p, &p)
			resolved = append(resolved, p)
		}
	}
	if len(users) != 1 || users[0].Text != "from the phone" || users[0].Origin != "remote" {
		t.Fatalf("user messages %+v", users)
	}
	if len(resolved) != 1 || resolved[0].Decision != "elsewhere" || resolved[0].ToolName != "Bash" {
		t.Fatalf("resolved %+v", resolved)
	}
	if err := fc.s.RespondPermission("perm-1", true, "", nil); err == nil {
		t.Fatal("answering a withdrawn prompt must fail")
	}
}

func TestEffortArgs(t *testing.T) {
	args, err := BuildArgs(agents.StartOptions{Effort: "xhigh", PermissionMode: "auto"})
	if err != nil || !strings.Contains(strings.Join(args, " "), "--effort xhigh") || !contains(args, "--replay-user-messages") {
		t.Fatal(args, err)
	}
	if _, err := BuildArgs(agents.StartOptions{Effort: "ludicrous"}); err == nil {
		t.Fatal("unknown effort accepted")
	}
}

func TestRemoteControlUnavailable(t *testing.T) {
	var rc recorder
	fc := startFake(t, agents.StartOptions{}, rc.emit, nil)
	fc.s.HandleLine([]byte(`{"type":"control_response","response":{"subtype":"success","request_id":"` + fc.s.initID + `","response":{"models":[]}}}`))
	if _, err := fc.s.RemoteControl(context.Background(), true); !errors.Is(err, agents.ErrUnsupported) {
		t.Fatalf("not offered by initialize: %v", err)
	}
}
