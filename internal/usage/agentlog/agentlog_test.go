package agentlog

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Synthetic fixtures modelled on Claude Code 2.x transcripts and Codex
// rollout files. They contain no real conversation content.

const claudeFixture = `{"type":"user","sessionId":"s-1","timestamp":"2026-11-01T10:00:00Z","message":{"role":"user","content":"secret prompt text"}}
{"type":"assistant","sessionId":"s-1","version":"2.1.300","cwd":"/srv/ai-workspace/demo","timestamp":"2026-11-01T10:00:05Z","requestId":"req_1","message":{"id":"msg_1","model":"claude-opus-5-5","content":[{"type":"text","text":"hello"}],"usage":{"input_tokens":10,"output_tokens":3,"cache_creation_input_tokens":1000,"cache_read_input_tokens":20000,"cache_creation":{"ephemeral_5m_input_tokens":400,"ephemeral_1h_input_tokens":600},"service_tier":"standard"}}}
{"type":"assistant","sessionId":"s-1","version":"2.1.300","cwd":"/srv/ai-workspace/demo","timestamp":"2026-11-01T10:00:06Z","requestId":"req_1","message":{"id":"msg_1","model":"claude-opus-5-5","content":[{"type":"tool_use","id":"t1","name":"Bash","input":{"command":"ls"}}],"usage":{"input_tokens":10,"output_tokens":42,"cache_creation_input_tokens":1000,"cache_read_input_tokens":20000}}}
{"type":"assistant","sessionId":"s-1","timestamp":"2026-11-01T10:00:07Z","message":{"id":"msg_x","model":"<synthetic>","usage":{"input_tokens":0,"output_tokens":0}}}
{"type":"assistant","sessionId":"s-1","timestamp":"2026-11-01T10:01:00Z","isSidechain":true,"agentId":"a1","message":{"id":"msg_2","model":"claude-haiku-5-5","usage":{"input_tokens":5,"output_tokens":7}}}
{not json "usage"
`

func write(t *testing.T, dir, rel, content string) string {
	t.Helper()
	p := filepath.Join(dir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestClaudeParsing(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "-srv-ai-workspace-demo/s-1.jsonl", claudeFixture)
	res, err := ReadFile(dir, "-srv-ai-workspace-demo/s-1.jsonl", ByAgent(AgentClaude), Checkpoint{}, DefaultLimits)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Records) != 3 || res.Invalid != 1 {
		t.Fatalf("records %d invalid %d skipped %d", len(res.Records), res.Invalid, res.Skipped)
	}
	r := res.Records[0]
	if r.Key != "anthropic:msg:msg_1" || *r.InputTokens != 10 || *r.CacheReadTokens != 20000 || *r.CacheWrite1h != 600 ||
		r.Model != "claude-opus-5-5" || r.AgentVersion != "2.1.300" || r.Dimensions["service_tier"] != "standard" {
		t.Fatalf("%+v", r)
	}
	// Repeated lines of the same message share the key (deduplicated later,
	// never summed); the later line carries the final output count.
	if res.Records[1].Key != r.Key || *res.Records[1].OutputTokens != 42 {
		t.Fatal("content-block lines must share the message key")
	}
	if res.Records[1].ReasoningTokens != nil {
		t.Fatal("unknown reasoning must stay unknown")
	}
	sub := res.Records[2]
	if !sub.Subagent || sub.ParentSessionID != "s-1" || sub.ExecutionID != "agent-a1" || sub.SessionID != "s-1" {
		t.Fatalf("subagent attribution: %+v", sub)
	}
	for _, rec := range res.Records {
		if strings.Contains(rec.Key+rec.Model+rec.SessionID, "secret") {
			t.Fatal("content leaked into a record")
		}
	}
}

func TestIncrementalReadPartialAndTruncation(t *testing.T) {
	dir := t.TempDir()
	lines := strings.SplitAfter(claudeFixture, "\n")
	p := write(t, dir, "p/s.jsonl", lines[0]+lines[1]+lines[2][:40]) // last line still being written
	a := ByAgent(AgentClaude)
	r1, err := ReadFile(dir, "p/s.jsonl", a, Checkpoint{}, DefaultLimits)
	if err != nil {
		t.Fatal(err)
	}
	if len(r1.Records) != 1 || !r1.Partial || r1.Offset != int64(len(lines[0]+lines[1])) {
		t.Fatalf("%+v", r1)
	}
	os.WriteFile(p, []byte(lines[0]+lines[1]+lines[2]+lines[4]), 0o644)
	r2, _ := ReadFile(dir, "p/s.jsonl", a, Checkpoint{Offset: r1.Offset, Head: r1.Head}, DefaultLimits)
	if len(r2.Records) != 2 || r2.Reset || r2.Partial {
		t.Fatalf("continuation: %+v", r2)
	}
	// Nothing new: nothing read.
	r3, _ := ReadFile(dir, "p/s.jsonl", a, Checkpoint{Offset: r2.Offset, Head: r2.Head}, DefaultLimits)
	if len(r3.Records) != 0 || r3.Reset {
		t.Fatalf("%+v", r3)
	}
	// Truncated and rewritten: detected, read from the start.
	os.WriteFile(p, []byte(lines[4]), 0o644)
	r4, _ := ReadFile(dir, "p/s.jsonl", a, Checkpoint{Offset: r2.Offset, Head: r2.Head}, DefaultLimits)
	if !r4.Reset || len(r4.Records) != 1 {
		t.Fatalf("truncation: %+v", r4)
	}
}

func TestOversizedLineIsSkipped(t *testing.T) {
	dir := t.TempDir()
	big := `{"type":"assistant","usage":"` + strings.Repeat("x", 4096) + "\"}\n"
	lines := strings.SplitAfter(claudeFixture, "\n")
	write(t, dir, "p/s.jsonl", big+lines[1])
	res, _ := ReadFile(dir, "p/s.jsonl", ByAgent(AgentClaude), Checkpoint{}, Limits{MaxLine: 1024, MaxBytes: 1 << 20})
	if res.Invalid != 1 || len(res.Records) != 1 {
		t.Fatalf("%+v", res)
	}
	// Byte budget: stops between lines and reports more.
	res, _ = ReadFile(dir, "p/s.jsonl", ByAgent(AgentClaude), Checkpoint{}, Limits{MaxLine: 1 << 20, MaxBytes: 10})
	if !res.More || len(res.Records) != 0 || res.Offset != int64(len(big)) {
		t.Fatalf("budget: %+v", res)
	}
}

const codexFixture = `{"timestamp":"2026-11-02T09:00:00Z","type":"session_meta","payload":{"id":"0199aaaa-bbbb-cccc-dddd-eeeeeeeeeeee","cwd":"/home/u/proj","cli_version":"0.60.1","model_provider":"openai"}}
{"timestamp":"2026-11-02T09:00:01Z","type":"turn_context","payload":{"model":"gpt-5.3-codex","cwd":"/home/u/proj"}}
{"timestamp":"2026-11-02T09:00:01Z","type":"response_item","payload":{"type":"message","content":[{"type":"input_text","text":"secret"}]}}
{"timestamp":"2026-11-02T09:00:05Z","type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"input_tokens":1000,"cached_input_tokens":600,"output_tokens":200,"reasoning_output_tokens":150,"total_tokens":1200}}}}
{"timestamp":"2026-11-02T09:00:05Z","type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"input_tokens":1000,"cached_input_tokens":600,"output_tokens":200,"reasoning_output_tokens":150,"total_tokens":1200}}}}
{"timestamp":"2026-11-02T09:00:06Z","type":"event_msg","payload":{"type":"token_count","info":null,"rate_limits":{}}}
{"timestamp":"2026-11-02T09:01:00Z","type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"input_tokens":2500,"cached_input_tokens":1800,"output_tokens":260,"reasoning_output_tokens":160,"total_tokens":2760}}}}
`

func TestCodexCumulativeCounters(t *testing.T) {
	dir := t.TempDir()
	rel := "2026/11/02/rollout-2026-11-02T09-00-00-0199aaaa-bbbb-cccc-dddd-eeeeeeeeeeee.jsonl"
	write(t, dir, rel, codexFixture)
	a := ByAgent(AgentCodex)
	res, err := ReadFile(dir, rel, a, Checkpoint{}, DefaultLimits)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Records) != 2 {
		t.Fatalf("got %d records (duplicate totals must not count twice)", len(res.Records))
	}
	r1, r2 := res.Records[0], res.Records[1]
	if *r1.InputTokens != 400 || *r1.CacheReadTokens != 600 || *r1.OutputTokens != 200 || *r1.ReasoningTokens != 150 || r1.Model != "gpt-5.3-codex" {
		t.Fatalf("first: in %d cached %d out %d", *r1.InputTokens, *r1.CacheReadTokens, *r1.OutputTokens)
	}
	if *r2.InputTokens != 300 || *r2.CacheReadTokens != 1200 || *r2.OutputTokens != 60 || *r2.ReasoningTokens != 10 {
		t.Fatalf("delta: in %d cached %d out %d r %d", *r2.InputTokens, *r2.CacheReadTokens, *r2.OutputTokens, *r2.ReasoningTokens)
	}
	if r1.Total() != 1200 || r2.Total() != 1560 {
		t.Fatalf("reasoning must not be added to output: %d %d", r1.Total(), r2.Total())
	}
	if r1.SessionID != "0199aaaa-bbbb-cccc-dddd-eeeeeeeeeeee" || r1.AgentVersion != "0.60.1" {
		t.Fatalf("%+v", r1)
	}
	// Continuing from a checkpoint in the middle keeps the previous totals.
	lines := strings.SplitAfter(codexFixture, "\n")
	mid := int64(len(strings.Join(lines[:5], "")))
	first, _ := ReadFile(dir, rel, a, Checkpoint{}, Limits{MaxLine: 1 << 20, MaxBytes: mid})
	cont, _ := ReadFile(dir, rel, a, Checkpoint{Offset: first.Offset, Head: first.Head, State: first.State}, DefaultLimits)
	if len(cont.Records) != 1 || cont.Records[0].Key != r2.Key || *cont.Records[0].InputTokens != 300 {
		t.Fatalf("resume from state: %+v", cont.Records)
	}
	// A counter restart (resumed session in a new process) is a new baseline.
	p := codexAdapter{}.NewParser(rel, first.State)
	recs, ok, _ := p.Line([]byte(`{"timestamp":"2026-11-02T10:00:00Z","type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"input_tokens":50,"cached_input_tokens":0,"output_tokens":5,"reasoning_output_tokens":0,"total_tokens":55}}}}`))
	if !ok || *recs[0].InputTokens != 50 {
		t.Fatalf("reset: %+v", recs)
	}
}

func TestWalkDoesNotFollowSymlinks(t *testing.T) {
	dir := t.TempDir()
	outside := t.TempDir()
	write(t, outside, "secret/s.jsonl", claudeFixture)
	write(t, dir, "p/ok.jsonl", claudeFixture)
	write(t, dir, "p/notes.txt", "x")
	if err := os.Symlink(filepath.Join(outside, "secret"), filepath.Join(dir, "link")); err != nil {
		t.Skip("symlinks unavailable")
	}
	os.Symlink(filepath.Join(outside, "secret", "s.jsonl"), filepath.Join(dir, "p", "l.jsonl"))
	files, err := Walk(dir, ByAgent(AgentClaude), 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 1 || files[0].Rel != "p/ok.jsonl" {
		t.Fatalf("%+v", files)
	}
	for _, rel := range []string{"link/s.jsonl", "p/l.jsonl", "../x.jsonl", "/etc/passwd"} {
		if _, err := ReadFile(dir, rel, ByAgent(AgentClaude), Checkpoint{}, DefaultLimits); err == nil {
			t.Errorf("%s must not be readable", rel)
		}
	}
}

func TestDiscover(t *testing.T) {
	env := map[string]string{"CODEX_HOME": "/opt/codex"}
	roots := Discover(Env{Home: "/home/u", Getenv: func(k string) string { return env[k] }, DirStat: func(string) bool { return true }})
	want := []string{"/home/u/.claude/projects", "/home/u/.config/claude/projects", "/opt/codex/sessions", "/opt/codex/archived_sessions"}
	if len(roots) != len(want) {
		t.Fatalf("%+v", roots)
	}
	for i, r := range roots {
		if r.Dir != filepath.FromSlash(want[i]) {
			t.Errorf("%d: %s", i, r.Dir)
		}
	}
	if roots[2].Installation != roots[3].Installation || roots[0].Installation == roots[1].Installation {
		t.Fatal("installation ids")
	}
	env = map[string]string{"CLAUDE_CONFIG_DIR": "/a, ~/b"}
	roots = Discover(Env{Home: "/home/u", Getenv: func(k string) string { return env[k] }, DirStat: func(string) bool { return false }})
	if roots[0].Dir != filepath.FromSlash("/a/projects") || roots[1].Dir != filepath.FromSlash("/home/u/b/projects") || roots[0].Exists {
		t.Fatalf("%+v", roots)
	}
}
