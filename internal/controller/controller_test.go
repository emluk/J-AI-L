package controller

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"agentws/internal/secrets"
	"agentws/internal/storage"
	"agentws/internal/usage/store"
	"agentws/internal/worker"
	"agentws/internal/workspace"
	"agentws/pkg/protocol"
)

type fakeUI struct {
	mu       sync.Mutex
	events   []string
	confirm  bool
	asked    []string
	saveFile string
	openDir  string
}

func (u *fakeUI) Emit(name string, data any) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.events = append(u.events, name)
}
func (u *fakeUI) OpenDirectory(string) (string, error)    { return u.openDir, nil }
func (u *fakeUI) OpenFiles(string) ([]string, error)      { return nil, nil }
func (u *fakeUI) SaveFile(string, string) (string, error) { return u.saveFile, nil }
func (u *fakeUI) OpenURL(string)                          {}
func (u *fakeUI) Confirm(title, msg string) bool {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.asked = append(u.asked, title)
	return u.confirm
}

// setup starts a real worker (without Docker) on a Unix socket and a
// controller connected to it.
func setup(t *testing.T) (*App, *fakeUI, *worker.Worker) {
	t.Helper()
	base, err := os.MkdirTemp("", "awc")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(base) })
	sock := filepath.Join(base, "w.sock")
	w, err := worker.New(worker.Config{Socket: sock, Config: workspace.Config{Root: filepath.Join(base, "root"), State: filepath.Join(base, "state"),
		DockerSocket: filepath.Join(base, "no-docker.sock")}}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go w.ListenAndServe(ctx)
	for i := 0; i < 100; i++ {
		if _, err := os.Stat(sock); err == nil {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Setenv("AW_WORKER_SOCKET", sock)
	ui := &fakeUI{}
	app := New(ui, filepath.Join(base, "desktop"), secrets.Memory{})
	host := NewHost(app)
	if err := host.Startup(ctx); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { host.Shutdown(ctx) })
	deadline := time.Now().Add(5 * time.Second)
	for {
		envs, _ := app.ListEnvironments()
		if len(envs) == 1 && envs[0].State == "connected" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("worker not connected: %+v", envs)
		}
		time.Sleep(20 * time.Millisecond)
	}
	return app, ui, w
}

func TestControllerWorkspaceFilesAndSessions(t *testing.T) {
	app, ui, _ := setup(t)
	ws, err := app.CreateWorkspace(WorkspaceRequest{Name: "Demo", EnvironmentID: "env-local", Template: "base",
		Network: protocol.NetworkPolicy{Internet: true}, AllowDocker: true})
	if err != nil {
		t.Fatal(err)
	}
	if ws.ProjectDir == "" {
		t.Fatal("project dir not reported")
	}
	if err := app.WriteTextFile(ws.ID, "notes/todo.md", "# Todo\n"); err != nil {
		t.Fatal(err)
	}
	fp, err := app.ReadFile(ws.ID, "notes/todo.md")
	if err != nil || fp.Kind != "text" || fp.Text != "# Todo\n" {
		t.Fatalf("%v %+v", err, fp)
	}
	for _, bad := range []string{"../x", "/../../etc/passwd"} {
		if _, err := app.ReadFile(ws.ID, bad); err == nil {
			t.Errorf("read %q should fail", bad)
		}
	}
	// Destructive operations require native confirmation.
	ui.confirm = false
	if err := app.DeletePath(ws.ID, "notes/todo.md"); err != errCancelled {
		t.Fatalf("expected cancellation, got %v", err)
	}
	if _, err := app.ReadFile(ws.ID, "notes/todo.md"); err != nil {
		t.Fatal("file deleted without confirmation")
	}
	ui.confirm = true
	if err := app.DeletePath(ws.ID, "notes/todo.md"); err != nil {
		t.Fatal(err)
	}

	// Docker is unavailable, so the security validation fails critically and
	// agent launch is blocked rather than attempted.
	_, err = app.StartWorkspace(ws.ID)
	if err == nil || !strings.Contains(err.Error(), "[blocked]") {
		t.Fatalf("expected the security gate to block launch, got %v", err)
	}
	t.Setenv("AW_DEV_ALLOW_UNSAFE", "1")
	_, err = app.StartWorkspace(ws.ID)
	if err == nil || !strings.Contains(err.Error(), "[worker:docker_unavailable]") {
		t.Fatalf("expected worker docker error, got %v", err)
	}
	if _, err := app.CreateSession(ws.ID, SessionRequest{}); err == nil || strings.Contains(err.Error(), "[connection]") {
		t.Fatalf("session start should fail with worker error: %v", err)
	}

	// Validation endpoint reports the rootless/daemon checks.
	v, err := app.ValidateEnvironment("env-local")
	if err != nil || len(v.Checks) == 0 {
		t.Fatal(err)
	}
}

func TestWorkspaceDefaultEffort(t *testing.T) {
	app, _, _ := setup(t)
	if _, err := app.CreateWorkspace(WorkspaceRequest{Name: "Bad", EnvironmentID: "env-local", Template: "base", Effort: "turbo"}); err == nil {
		t.Fatal("invalid effort level accepted")
	}
	ws, err := app.CreateWorkspace(WorkspaceRequest{Name: "Effort", EnvironmentID: "env-local", Template: "base", Model: "opus", Effort: "high"})
	if err != nil {
		t.Fatal(err)
	}
	ag, err := app.db.AgentProfile(ws.AgentProfileID)
	if err != nil || ag.Model != "opus" || ag.Effort != "high" {
		t.Fatalf("%v %+v", err, ag)
	}
	// New conversations inherit the workspace defaults (the start itself
	// fails without Docker, but the session is recorded).
	s, _ := app.CreateSession(ws.ID, SessionRequest{})
	if s == nil || s.Model != "opus" || s.Effort != "high" {
		t.Fatalf("session did not inherit defaults: %+v", s)
	}
	if _, err := app.UpdateWorkspace(ws.ID, WorkspaceRequest{Name: "Effort", Template: "base", Effort: "max"}); err != nil {
		t.Fatal(err)
	}
	if ag, _ := app.db.AgentProfile(ws.AgentProfileID); ag.Effort != "max" {
		t.Fatalf("effort not updated: %+v", ag)
	}
}

func TestEventsFromOtherEnvironmentAreDropped(t *testing.T) {
	app, ui, _ := setup(t)
	// A workspace assigned to another environment.
	app.db.PutEnvironment(&storage.Environment{ID: "env-other", Name: "o", Kind: "local", Config: json.RawMessage(`{"socket":"/nonexistent"}`)})
	app.db.PutWorkspace(&storage.Workspace{ID: "ws-victim", Name: "v", EnvironmentID: "env-other", Template: "base", AgentProfileID: "agent-claude", AuthProfileID: "auth-shared"})
	app.db.PutSession(&storage.Session{ID: "s-victim", WorkspaceID: "ws-victim", Title: "t", Agent: "claude-code"})
	ev := &protocol.Event{V: 1, ID: "e1", WorkspaceID: "ws-victim", SessionID: "s-victim", Seq: 999, TS: time.Now(),
		Type: protocol.AssistantMessageCompleted, Payload: json.RawMessage(`{"messageId":"m","text":"spoofed"}`)}
	// Only agent events count: background updates (environment state etc.)
	// may be emitted at any time.
	agentEvents := func() int {
		ui.mu.Lock()
		defer ui.mu.Unlock()
		n := 0
		for _, e := range ui.events {
			if e == "agent:event" {
				n++
			}
		}
		return n
	}
	before := agentEvents()
	app.handleEvent("env-local", ev)
	evs, _ := app.db.SessionEvents("s-victim", 0)
	if len(evs) != 0 {
		t.Fatal("event for another environment's workspace was stored")
	}
	if agentEvents() != before {
		t.Fatal("spoofed event forwarded to UI")
	}
	// The same event from the owning environment is accepted.
	app.handleEvent("env-other", ev)
	if evs, _ := app.db.SessionEvents("s-victim", 0); len(evs) != 1 {
		t.Fatal("legitimate event not stored")
	}
	if agentEvents() != before+1 {
		t.Fatal("legitimate event not forwarded to UI")
	}
}

// TestBoundSurface guards against accidentally exposing dangerous methods to
// the frontend: every exported method of App is reviewed in this list.
func TestBoundSurface(t *testing.T) {
	allowed := map[string]bool{}
	for _, m := range strings.Fields(`AddLocalEnvironment AddSSHEnvironment AddWSLEnvironment ArchiveWorkspace AttachDrop AuthStatus
		BuildTemplate CancelSession CloneRepository CloseTerminal Compose ContainerAction ContainerLogs CreateAuthProfile CreateSession
		CreateWorkspace DeletePath DeleteSession DeleteWorkspace DownloadFile EnvironmentStats ExportArtifacts ExportDiagnostics
		ForwardPort GetLogs GetSession GetSessionEvents GetSettings GetWorkspace GitCommit GitCreateBranch GitDiff GitLog GitStage
		GitStatus ImportProject ListArtifacts ListAuthProfiles ListContainers ListDir ListEnvironments ListForwards ListSessions
		ListTemplates ListWorkspaces Login Logout Mkdir OpenExternalURL OpenInEditor OpenTerminal PickAttachments PullImage ReadFile
		RebuildWorkspace ReconnectEnvironment RemoveEnvironment RenamePath RenameSession RespondPermission ResumeSession SaveTemplate
		SendPrompt SetAPIKey SetPermissionMode SetSessionModel SetSessionEffort StartWorkspace StopAllServices StopForward StopSession StopWorkspace
		SyncWorkspace TerminalInput TerminalResize TrustHostKey UpdateSettings UpdateWorkspace UploadDrop UploadFiles UploadFolder ValidateEnvironment
		PrepareSigning SignCommits GetPushTarget SetPushTarget PushBranch SetGitIdentity
		WriteTextFile ListPreviews ListNetworkInterfaces CheckPreviewPort DiagnosePreview ExposePreview OpenPreview
		StartRemoteControl StopRemoteControl RemoteControlStatus RemoteControlLink ListTerminals AttachTerminal
		AddMacVMEnvironment SetupInfo SetupPlan SetupApply SetupBuildAUR
		GetUsageSettings UpdateUsageSettings AddUsageDirectory UsageOverview UsageGroups UsageRecords UsageFacets UsageDiagnostics
		SessionUsage WorkspaceUsage ListModelPricing SaveModelPricing DeleteModelPricing ResetModelPricing ImportModelPricing
		ExportModelPricing RecalculateUsageCosts ListSubscriptions SaveSubscription DeleteSubscription CompareSubscription
		ListBudgets SaveBudget DeleteBudget StartUsageImport CancelUsageImport ListUsageImports ExportUsage DeleteUsage
		BackupUsage RestoreUsage UsageAgents`) {
		allowed[m] = true
	}
	typ := reflect.TypeOf(&App{})
	for i := 0; i < typ.NumMethod(); i++ {
		name := typ.Method(i).Name
		if !allowed[name] {
			t.Errorf("unreviewed method %s is exposed to the frontend", name)
		}
		lname := strings.ToLower(name)
		for _, bad := range []string{"exec", "shell", "command", "run", "startup", "shutdown", "drop" + "ped", "register"} {
			if strings.Contains(lname, bad) {
				t.Errorf("method %s looks like a generic execution or lifecycle hook", name)
			}
		}
	}
}

func TestSafeLocalName(t *testing.T) {
	cases := map[string]string{"a/b/report.pdf": "report.pdf", "../../.bashrc": "bashrc", "x/..": "download", "a/con:x?.txt": "con_x_.txt"}
	for in, want := range cases {
		if got := safeLocalName(in); got != want {
			t.Errorf("%q: got %q want %q", in, got, want)
		}
	}
}

func TestPreviewURL(t *testing.T) {
	ok := map[string]int{"127.0.0.1": 3000, "::1": 5173, "192.168.1.20": 8080, "100.92.10.4": 3000}
	for h, p := range ok {
		if u, err := previewURL(h, p); err != nil || !strings.HasPrefix(u, "http://") {
			t.Errorf("%s:%d -> %q %v", h, p, u, err)
		}
	}
	for _, h := range []string{"8.8.8.8", "example.com", "javascript:alert(1)", "127.0.0.1/../x"} {
		if _, err := previewURL(h, 80); err == nil {
			t.Errorf("%q must be rejected", h)
		}
	}
	if _, err := previewURL("127.0.0.1", 70000); err == nil {
		t.Error("invalid port accepted")
	}
}

func TestExternalURL(t *testing.T) {
	if u, err := externalURL("https://claude.ai/oauth/authorize?code=true&state=x"); err != nil || u != "https://claude.ai/oauth/authorize?code=true&state=x" {
		t.Fatalf("%q %v", u, err)
	}
	for _, bad := range []string{"", "file:///etc/passwd", "javascript:alert(1)", "https://u:p@h/", "https://h/\x1b[0m", "https://h/ x", "/relative"} {
		if _, err := externalURL(bad); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
}

func TestUploadFolder(t *testing.T) {
	app, ui, _ := setup(t)
	ws, err := app.CreateWorkspace(WorkspaceRequest{Name: "Upload", EnvironmentID: "env-local", Template: "base"})
	if err != nil {
		t.Fatal(err)
	}
	// Cancelling the dialog uploads nothing.
	if n, err := app.UploadFolder(ws.ID, ""); n != 0 || err != nil {
		t.Fatalf("cancelled dialog: %d %v", n, err)
	}
	src := filepath.Join(t.TempDir(), "data")
	for p, c := range map[string]string{"a.txt": "A", "sub/b.txt": "B", "node_modules/skip.js": "x"} {
		os.MkdirAll(filepath.Dir(filepath.Join(src, p)), 0o755)
		if err := os.WriteFile(filepath.Join(src, p), []byte(c), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	os.Symlink("/etc/passwd", filepath.Join(src, "link"))
	ui.openDir = src
	n, err := app.UploadFolder(ws.ID, "in")
	if err != nil || n != 2 {
		t.Fatalf("upload: %d %v", n, err)
	}
	for p, want := range map[string]string{"in/data/a.txt": "A", "in/data/sub/b.txt": "B"} {
		if fp, err := app.ReadFile(ws.ID, p); err != nil || fp.Text != want {
			t.Errorf("%s: %v %+v", p, err, fp)
		}
	}
	for _, p := range []string{"in/data/node_modules/skip.js", "in/data/link"} {
		if _, err := app.ReadFile(ws.ID, p); err == nil {
			t.Errorf("%s should not have been uploaded", p)
		}
	}
	if _, err := app.UploadFolder(ws.ID, "../outside"); err == nil {
		t.Error("destination outside the project accepted")
	}
}

func TestUsageSurvivesWorkspaceDeletion(t *testing.T) {
	app, ui, _ := setup(t)
	ws, err := app.CreateWorkspace(WorkspaceRequest{Name: "Usage", EnvironmentID: "env-local", Template: "base", Network: protocol.NetworkPolicy{Internet: true}})
	if err != nil {
		t.Fatal(err)
	}
	s, _ := app.CreateSession(ws.ID, SessionRequest{Title: "Chat A"})
	send := func(seq uint64, msg string, out int) {
		app.handleEvent("env-local", &protocol.Event{V: 1, ID: fmt.Sprintf("u%d", seq), WorkspaceID: ws.ID, SessionID: s.ID, Seq: seq, TS: time.Now(),
			Type: protocol.UsageUpdated, Payload: json.RawMessage(fmt.Sprintf(`{"inputTokens":1000,"outputTokens":%d,"messageId":%q,"model":"claude-opus-5-5","providerSessionId":"p-1"}`, out, msg))})
	}
	send(500, "msg_1", 5)
	send(501, "msg_1", 50) // same message, later content block
	send(502, "msg_2", 10)
	app.usage.Flush()
	u, err := app.SessionUsage(s.ID)
	if err != nil || u.Records != 2 || u.TotalTokens != 2060 || u.Model != "claude-opus-5-5" || u.AuthType != "subscription" {
		t.Fatalf("%v %+v", err, u)
	}
	g, err := app.UsageGroups(store.Filter{}, "conversation", store.Page{})
	if err != nil || len(g.Groups) != 1 || !strings.HasPrefix(g.Groups[0].Label, "Chat A") {
		t.Fatalf("%v %+v", err, g)
	}
	ui.confirm = true
	if err := app.DeleteWorkspace(ws.ID, false, false); err != nil {
		t.Fatal(err)
	}
	wu, err := app.WorkspaceUsage(ws.ID)
	if err != nil || wu.Lifetime.Records != 2 {
		t.Fatalf("usage lost with the workspace: %v %+v", err, wu)
	}
	g, _ = app.UsageGroups(store.Filter{}, "conversation", store.Page{})
	if !strings.HasPrefix(g.Groups[0].Label, "Deleted conversation") || !strings.Contains(g.Groups[0].Label, "Usage") {
		t.Fatalf("%+v", g.Groups[0])
	}
	// Destructive usage operations need native confirmation; extra host
	// directories cannot be injected by the frontend.
	ui.confirm = false
	if _, err := app.DeleteUsage(store.DeleteScope{All: true}); err != errCancelled {
		t.Fatal("delete without confirmation")
	}
	set, _ := app.GetUsageSettings()
	set.ExtraDirs = []string{"/etc"}
	if err := app.UpdateUsageSettings(set); err == nil {
		t.Fatal("directory added without the picker")
	}
	set.ExtraDirs = nil
	set.HostMonitoring = true
	if err := app.UpdateUsageSettings(set); err != errCancelled {
		t.Fatal("host monitoring enabled without confirmation")
	}
}

// An empty usage database must not send null lists to the UI: the settings
// panel crashed on extraDirs: null.
func TestUsageResultsHaveNoNullLists(t *testing.T) {
	app, _, _ := setup(t)
	check := func(name string, v any, err error) {
		t.Helper()
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		b, _ := json.Marshal(v)
		if bytes.Contains(b, []byte("null")) {
			t.Errorf("%s returned null: %s", name, b)
		}
	}
	s, err := app.GetUsageSettings()
	check("GetUsageSettings", s, err)
	g, err := app.UsageGroups(store.Filter{}, "conversation", store.Page{})
	check("UsageGroups", g, err)
	r, err := app.UsageRecords(store.Filter{}, store.Page{})
	check("UsageRecords", r, err)
	o, err := app.UsageOverview(store.Filter{})
	check("UsageOverview", o, err)
	fa, err := app.UsageFacets()
	check("UsageFacets", fa, err)
	d, err := app.UsageDiagnostics()
	check("UsageDiagnostics", d, err)
	su, err := app.ListSubscriptions()
	check("ListSubscriptions", su, err)
	bu, err := app.ListBudgets()
	check("ListBudgets", bu, err)
	im, err := app.ListUsageImports()
	check("ListUsageImports", im, err)
}
