package usage

import (
	"bytes"
	"context"
	"encoding/csv"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"agentws/internal/usage/agentlog"
	"agentws/internal/usage/pricing"
	"agentws/internal/usage/store"
	"agentws/pkg/protocol"
)

// fakeHost simulates one worker whose agent volume is a local directory.
type fakeHost struct {
	mu     sync.Mutex
	vol    string // directory standing in for the worker's agent volume
	events []string
	reads  int
}

func (h *fakeHost) Environments() []string {
	if h.vol == "" {
		return nil
	}
	return []string{"env-local"}
}

func (h *fakeHost) UsageSources(ctx context.Context, env string) (*protocol.UsageSourcesResult, error) {
	files, err := agentlog.Walk(filepath.Join(h.vol, "projects"), agentlog.ByAgent(agentlog.AgentClaude), 0)
	if err != nil {
		return &protocol.UsageSourcesResult{}, nil
	}
	res := &protocol.UsageSourcesResult{}
	for _, f := range files {
		res.Sources = append(res.Sources, protocol.UsageSource{Volume: "claude-home", Path: "projects/" + f.Rel, Agent: agentlog.AgentClaude,
			Size: f.Size, MTime: f.MTime.UnixMilli()})
	}
	return res, nil
}

func (h *fakeHost) UsageRead(ctx context.Context, env string, p protocol.UsageReadParams) (*protocol.UsageReadResult, error) {
	h.mu.Lock()
	h.reads++
	h.mu.Unlock()
	r, err := agentlog.ReadFile(filepath.Join(h.vol, "projects"), strings.TrimPrefix(p.Path, "projects/"), agentlog.ByAgent(p.Agent),
		agentlog.Checkpoint{Offset: p.Offset, Head: p.Head, State: p.State}, agentlog.DefaultLimits)
	return &r, err
}

func (h *fakeHost) Attribute(env string, r *protocol.UsageRecord) Attribution {
	if strings.HasPrefix(r.Cwd, "/srv/ai-workspace/demo") {
		return Attribution{WorkspaceID: "ws-demo", WorkspaceName: "Demo", AppSessionID: "s-app", AuthType: store.AuthSub}
	}
	return Attribution{AuthType: store.AuthUnknown}
}

func (h *fakeHost) Notify(name string, data any) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.events = append(h.events, name)
}

func line(msg, model, cwd, ts string, in, out int) string {
	return `{"type":"assistant","sessionId":"sess-1","version":"2.1.300","cwd":"` + cwd + `","timestamp":"` + ts + `","message":{"id":"` + msg +
		`","model":"` + model + `","content":[{"type":"text","text":"PRIVATE"}],"usage":{"input_tokens":` + itoa(int64(in)) + `,"output_tokens":` + itoa(int64(out)) +
		`,"cache_creation_input_tokens":0,"cache_read_input_tokens":0}}}` + "\n"
}

func writeFile(t *testing.T, p, s string) {
	t.Helper()
	os.MkdirAll(filepath.Dir(p), 0o755)
	if err := os.WriteFile(p, []byte(s), 0o644); err != nil {
		t.Fatal(err)
	}
}

func newSvc(t *testing.T, h *fakeHost, home string) *Service {
	t.Helper()
	s, err := Open(filepath.Join(t.TempDir(), "usage.db"), h, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	s.hostEnv = agentlog.Env{Home: home, Getenv: func(string) string { return "" }}
	ctx, cancel := context.WithCancel(context.Background())
	s.Start(ctx)
	t.Cleanup(func() { cancel(); s.Close() })
	return s
}

func total(t *testing.T, s *Service, f store.Filter) *store.Totals {
	t.Helper()
	tot, err := s.Store().Overview(f)
	if err != nil {
		t.Fatal(err)
	}
	return tot
}

func TestContainerCollectionAndReprocessing(t *testing.T) {
	vol := t.TempDir()
	h := &fakeHost{vol: vol}
	s := newSvc(t, h, t.TempDir())
	p := filepath.Join(vol, "projects", "-srv-ai-workspace-demo", "sess-1.jsonl")
	writeFile(t, p, line("msg_1", "claude-opus-5-5", "/srv/ai-workspace/demo", "2026-11-20T10:00:00Z", 1000, 100))
	ctx := context.Background()
	st := s.SyncEnvironment(ctx, "env-local", store.SourceLog, nil)
	if st.Imported != 1 || st.Errors != 0 {
		t.Fatalf("%+v", st)
	}
	tot := total(t, s, store.Filter{Workspaces: []string{"ws-demo"}})
	if tot.Records != 1 || tot.TotalTokens != 1100 || tot.CostNanos != 1000*4000+100*20000 {
		t.Fatalf("%+v", tot)
	}
	// Unchanged files are not read again; reprocessing never adds usage.
	reads := h.reads
	s.SyncEnvironment(ctx, "env-local", store.SourceLog, nil)
	if h.reads != reads {
		t.Fatal("unchanged file was read again")
	}
	s.Store().DeleteCheckpoints("env:env-local", "")
	st = s.SyncEnvironment(ctx, "env-local", store.SourceImport, nil)
	if st.Duplicates != 1 || st.Imported != 0 || total(t, s, store.Filter{}).TotalTokens != 1100 {
		t.Fatalf("reprocessing changed totals: %+v", st)
	}
	// Appended usage is read incrementally.
	f, _ := os.OpenFile(p, os.O_APPEND|os.O_WRONLY, 0)
	f.WriteString(line("msg_2", "claude-unknown-model", "/srv/ai-workspace/demo", "2026-11-20T10:05:00Z", 5, 5))
	f.Close()
	os.Chtimes(p, time.Now(), time.Now().Add(time.Second))
	s.SyncEnvironment(ctx, "env-local", store.SourceLog, nil)
	tot = total(t, s, store.Filter{})
	if tot.Records != 2 || tot.Unpriced != 1 {
		t.Fatalf("unknown model must be unpriced, not free: %+v", tot)
	}
}

func TestLiveAndSessionFileAreReconciled(t *testing.T) {
	vol := t.TempDir()
	h := &fakeHost{vol: vol}
	s := newSvc(t, h, t.TempDir())
	at, _ := time.Parse(time.RFC3339, "2026-11-20T10:00:00Z")
	// Claude Code streams the same message once per content block.
	for _, out := range []int64{3, 100} {
		s.Live(LiveRecord{EnvironmentID: "env-local", WorkspaceID: "ws-demo", WorkspaceName: "Demo", AppSessionID: "s-app", Agent: "claude-code",
			AuthType: store.AuthSub, At: at, Usage: protocol.Usage{MessageID: "msg_1", Model: "claude-opus-5-5", ProviderSessionID: "sess-1",
				InputTokens: 1000, OutputTokens: out}})
	}
	// Subagent usage is attributed to the same conversation.
	s.Live(LiveRecord{EnvironmentID: "env-local", WorkspaceID: "ws-demo", AppSessionID: "s-app", Agent: "claude-code", At: at,
		Usage: protocol.Usage{MessageID: "msg_sub", Model: "claude-haiku-5-5", ProviderSessionID: "sess-1", ParentToolUseID: "tool_1", InputTokens: 10, OutputTokens: 10}})
	s.Flush()
	writeFile(t, filepath.Join(vol, "projects", "-srv-ai-workspace-demo", "sess-1.jsonl"),
		line("msg_1", "claude-opus-5-5", "/srv/ai-workspace/demo", "2026-11-20T10:00:00Z", 1000, 100))
	s.SyncEnvironment(context.Background(), "env-local", store.SourceLog, nil)
	tot := total(t, s, store.Filter{AppSessionID: "s-app"})
	if tot.Records != 2 || tot.TotalTokens != 1120 {
		t.Fatalf("live and file usage must not add up: %+v", tot)
	}
	g, _, _ := s.Store().Groups(store.Filter{}, "execution", store.Page{})
	if len(g) != 2 {
		t.Fatalf("parent and subagent usage not distinguished: %+v", g)
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if !strings.Contains(strings.Join(h.events, ","), EventChanged) {
		t.Fatal("no change notification")
	}
}

func TestHostMonitoringOptInAndDisable(t *testing.T) {
	home := t.TempDir()
	h := &fakeHost{}
	s := newSvc(t, h, home)
	claude := filepath.Join(home, ".claude", "projects", "-home-u-proj", "sess-1.jsonl")
	writeFile(t, claude, line("msg_h1", "claude-sonnet-5-5", "/home/u/proj", "2026-11-21T09:00:00Z", 100, 10))
	codex := filepath.Join(home, ".codex", "sessions", "2026", "11", "21", "rollout-2026-11-21T09-00-00-0199aaaa-bbbb-cccc-dddd-eeeeeeeeeeee.jsonl")
	writeFile(t, codex, `{"timestamp":"2026-11-21T09:00:00Z","type":"session_meta","payload":{"id":"0199aaaa-bbbb-cccc-dddd-eeeeeeeeeeee","cwd":"/home/u/proj","cli_version":"0.60.1"}}
{"timestamp":"2026-11-21T09:00:01Z","type":"turn_context","payload":{"model":"gpt-5.3-codex"}}
{"timestamp":"2026-11-21T09:00:05Z","type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"input_tokens":1000,"cached_input_tokens":600,"output_tokens":200,"reasoning_output_tokens":150,"total_tokens":1200}}}}
`)
	if s.Settings().HostMonitoring || s.HostActive() {
		t.Fatal("host monitoring must be off by default")
	}
	time.Sleep(50 * time.Millisecond)
	if total(t, s, store.Filter{}).Records != 0 {
		t.Fatal("host files read without opt-in")
	}
	set := s.Settings()
	set.HostMonitoring = true
	set.HostAuth = map[string]string{agentlog.AgentClaude: store.AuthSub}
	if err := s.SetSettings(set); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for total(t, s, store.Filter{Environments: []string{store.EnvHost}}).Records < 2 && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	tot := total(t, s, store.Filter{Environments: []string{store.EnvHost}})
	if tot.Records != 2 {
		t.Fatalf("host usage not collected: %+v", tot)
	}
	recs, _, _ := s.Store().Records(store.Filter{Agents: []string{agentlog.AgentClaude}}, store.Page{})
	if recs[0].WorkspaceID != "" || recs[0].SourceProjectName != "proj" || recs[0].AuthType != store.AuthSub || recs[0].SourceInstallationID == "" {
		t.Fatalf("host attribution: %+v", recs[0])
	}
	// Disabling stops host access immediately and keeps the history.
	set.HostMonitoring = false
	s.SetSettings(set)
	if s.HostActive() {
		t.Fatal("host monitoring still running")
	}
	f, _ := os.OpenFile(claude, os.O_APPEND|os.O_WRONLY, 0)
	f.WriteString(line("msg_h2", "claude-sonnet-5-5", "/home/u/proj", "2026-11-21T09:10:00Z", 1, 1))
	f.Close()
	time.Sleep(100 * time.Millisecond)
	if total(t, s, store.Filter{}).Records != 2 {
		t.Fatal("history lost or host read after disabling")
	}
	// Re-enabling resumes without duplicates.
	set.HostMonitoring = true
	s.SetSettings(set)
	deadline = time.Now().Add(5 * time.Second)
	for total(t, s, store.Filter{}).Records < 3 && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if n := total(t, s, store.Filter{}).Records; n != 3 {
		t.Fatalf("after re-enabling: %d records", n)
	}
	// Separate deletion of host usage.
	if n, _ := s.Delete(store.DeleteScope{Environment: store.EnvHost}); n != 3 {
		t.Fatalf("deleted %d", n)
	}
	d := s.Diagnostics()
	if len(d.HostRoots) != 4 {
		t.Fatalf("host roots: %+v", d.HostRoots)
	}
}

func TestHistoricalImport(t *testing.T) {
	home := t.TempDir()
	h := &fakeHost{}
	s := newSvc(t, h, home)
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "projects", "p", "a.jsonl"), line("msg_i1", "claude-opus-5-5", "/x/p", "2026-10-01T09:00:00Z", 10, 10)+"{broken \"usage\"\n")
	run := func(req ImportRequest) ImportProgress {
		id, err := s.StartImport(req)
		if err != nil {
			t.Fatal(err)
		}
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			for _, p := range s.Imports() {
				if p.ID == id && p.State != "running" {
					return p
				}
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatal("import did not finish")
		return ImportProgress{}
	}
	p := run(ImportRequest{Directory: dir})
	if p.State != "done" || p.Imported != 1 || p.Invalid != 1 {
		t.Fatalf("%+v", p)
	}
	recs, _, _ := s.Store().Records(store.Filter{}, store.Page{})
	if recs[0].CollectionSource != store.SourceImport || recs[0].TS != time.Date(2026, 10, 1, 9, 0, 0, 0, time.UTC).UnixMilli() {
		t.Fatalf("original timestamp / source: %+v", recs[0])
	}
	// Idempotent: a second import of everything finds only duplicates.
	s.Store().DeleteCheckpoints("host", "")
	p = run(ImportRequest{Directory: dir})
	if p.Imported != 0 || p.Duplicates != 1 {
		t.Fatalf("%+v", p)
	}
	if _, n, _ := s.Store().Incomplete(10); n == 0 {
		t.Fatal("session with invalid records not flagged")
	}
	if _, err := s.StartImport(ImportRequest{}); err == nil {
		t.Fatal("empty import accepted")
	}
	if _, err := s.StartImport(ImportRequest{Directory: "relative/dir"}); err == nil {
		t.Fatal("relative directory accepted")
	}
	// The import never modified the source.
	b, _ := os.ReadFile(filepath.Join(dir, "projects", "p", "a.jsonl"))
	if !strings.Contains(string(b), "PRIVATE") {
		t.Fatal("source changed")
	}
	// No conversation content reaches the database.
	var buf bytes.Buffer
	s.ExportRecords(&buf, store.Filter{}, "json")
	if strings.Contains(buf.String(), "PRIVATE") {
		t.Fatal("content leaked into stored usage")
	}
}

func TestSubscriptionPeriodsAndComparison(t *testing.T) {
	sub := Subscription{Interval: "monthly", CycleStart: "2026-01-31"}
	for at, want := range map[string]string{
		"2026-02-15": "2026-01-31/2026-02-28", "2026-02-28": "2026-02-28/2026-03-31", "2026-03-30": "2026-02-28/2026-03-31",
		"2026-12-31": "2026-12-31/2027-01-31", "2025-06-01": "2025-05-31/2025-06-30",
	} {
		d, _ := time.ParseInLocation("2006-01-02", at, time.Local)
		a, b := sub.Period(d.Add(12 * time.Hour))
		if got := a.Format("2006-01-02") + "/" + b.Format("2006-01-02"); got != want {
			t.Errorf("%s: %s want %s", at, got, want)
		}
	}
	y := Subscription{Interval: "yearly", CycleStart: "2024-02-29"}
	a, b := y.Period(time.Date(2026, 6, 1, 0, 0, 0, 0, time.Local))
	if a.Format("2006-01-02") != "2026-02-28" || b.Format("2006-01-02") != "2027-02-28" {
		t.Errorf("yearly: %s %s", a, b)
	}

	h := &fakeHost{}
	s := newSvc(t, h, t.TempDir())
	now := time.Date(2026, 11, 16, 12, 0, 0, 0, time.Local)
	saved, err := s.SaveSubscription(Subscription{Provider: "anthropic", Name: "Max", Price: "100", Currency: "USD", Interval: "monthly", CycleStart: "2026-11-01"})
	if err != nil {
		t.Fatal(err)
	}
	for d := 1; d <= 15; d++ {
		ts := time.Date(2026, 11, d, 10, 0, 0, 0, time.Local)
		// 1M Opus 5.5 output tokens = $20 per day.
		s.Store().Insert([]*store.Record{{Key: "k" + itoa(int64(d)), TS: ts.UnixMilli(), Provider: "anthropic", Agent: "claude-code", Model: "claude-opus-5-5",
			InputTokens: p(0), OutputTokens: p(1_000_000), AuthType: store.AuthSub, ExecutionEnvironment: store.EnvContainer}}, s.Price)
	}
	c, err := s.Compare(saved.ID, now, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	if c.APIEquivalentNanos != 300e9 || c.SubscriptionNanos != 100e9 || c.SavingsNanos != 200e9 || c.Ratio != 3 {
		t.Fatalf("%+v", c)
	}
	be := time.UnixMilli(c.BreakEven)
	if be.Day() != 5 || c.ProjectedNanos < 575e9 || c.ProjectedNanos > 585e9 { // $300 over 15.5 of 30 days
		t.Fatalf("break-even %s, projected %d", be, c.ProjectedNanos)
	}
	host, _ := s.Compare(saved.ID, now, false, []string{store.EnvHost})
	if host.APIEquivalentNanos != 0 {
		t.Fatal("environment scope ignored")
	}
	eur := saved
	eur.Currency = "EUR"
	s.SaveSubscription(eur)
	c, _ = s.Compare(saved.ID, now, false, nil)
	if c.Comparable || c.Ratio != 0 {
		t.Fatal("different currencies must not be compared")
	}
	if _, err := s.SaveSubscription(Subscription{Provider: "x", Name: "n", Price: "-5", Currency: "USD", Interval: "monthly", CycleStart: "2026-01-01"}); err == nil {
		t.Fatal("negative price accepted")
	}

	// Budgets: thresholds notify once per period, never block anything.
	bud, err := s.SaveBudget(Budget{Name: "Monthly", Metric: "api_equivalent", Limit: "200", Period: "month", Thresholds: []int{80, 50, 100}})
	if err != nil {
		t.Fatal(err)
	}
	if alerts := s.CheckBudgets(); len(alerts) != 3 {
		t.Fatalf("%+v", alerts)
	}
	if alerts := s.CheckBudgets(); len(alerts) != 0 {
		t.Fatal("alerts repeated")
	}
	st := s.BudgetStatuses()
	if st[0].Budget.ID != bud.ID || st[0].Percent < 149 || st[0].Percent > 151 {
		t.Fatalf("%+v", st)
	}
	if _, err := s.SaveBudget(Budget{Name: "API", Metric: "api_cost", Limit: "10", Period: "month", Thresholds: []int{100}}); err != nil {
		t.Fatal(err)
	}
	for _, bs := range s.BudgetStatuses() {
		if bs.Budget.Metric == "api_cost" && bs.Used != 0 {
			t.Fatal("subscription usage counted as API expenditure")
		}
	}
}

func p(v int64) *int64 { return &v }

func TestExportsAndPricingRecalculation(t *testing.T) {
	s := newSvc(t, &fakeHost{}, t.TempDir())
	s.Store().Insert([]*store.Record{{Key: "a", TS: time.Now().UnixMilli(), Provider: "anthropic", Agent: "claude-code", Model: "=cmd|' /C calc'!A0",
		InputTokens: p(1), OutputTokens: p(1)}, {Key: "b", TS: time.Now().UnixMilli(), Provider: "anthropic", Agent: "claude-code",
		Model: "claude-opus-5-5", InputTokens: p(1_000_000), OutputTokens: p(0)}}, s.Price)
	var buf bytes.Buffer
	n, err := s.ExportRecords(&buf, store.Filter{}, "csv")
	if err != nil || n != 2 {
		t.Fatal(n, err)
	}
	rows, _ := csv.NewReader(&buf).ReadAll()
	if len(rows) != 3 || strings.HasPrefix(rows[1][4], "=") {
		t.Fatalf("formula injection not neutralized: %v", rows[1])
	}
	if rows[1][17] != "" || rows[1][20] != "" {
		t.Fatal("unknown values exported as zero")
	}
	buf.Reset()
	if _, err := s.ExportGroups(&buf, store.Filter{}, "model", "json"); err != nil || !strings.Contains(buf.String(), "claude-opus-5-5") {
		t.Fatal(err)
	}
	// A pricing change does not alter stored costs until recalculated.
	before := total(t, s, store.Filter{}).CostNanos
	if err := s.SetOverrides(append(s.Overrides(), pricing.Entry{Provider: "anthropic", Model: "claude-opus-5-5", Rates: pricing.Rates{Input: "8", Output: "40"}})); err != nil {
		t.Fatal(err)
	}
	if total(t, s, store.Filter{}).CostNanos != before {
		t.Fatal("pricing change silently altered history")
	}
	s.Recalculate()
	if after := total(t, s, store.Filter{}).CostNanos; after != 2*before {
		t.Fatalf("recalculated %d, before %d", after, before)
	}
}
