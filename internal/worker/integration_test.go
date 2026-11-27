package worker

import (
	"context"
	"encoding/base64"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"os"
	"strings"
	"testing"
	"time"

	"agentws/internal/docker"
	"agentws/internal/preview"
	"agentws/internal/workspace"
	"agentws/pkg/protocol"
)

// Integration tests need a Docker daemon. They run only with AW_IT_DOCKER=1.
// On a rootful development daemon also set AW_IT_ALLOW_ROOTFUL=1.
//
//	AW_IT_DOCKER=1 go test ./worker -run Integration -v

const fakeClaude = `#!/bin/sh
sid=fake-session-1
echo '{"type":"system","subtype":"init","session_id":"'$sid'","model":"fake-model","cwd":"'$PWD'"}'
while IFS= read -r line; do
  case "$line" in
    *'"type":"user"'*)
      echo '{"type":"assistant","message":{"id":"m1","content":[{"type":"tool_use","id":"t1","name":"Write","input":{"file_path":"'$PWD'/hello.txt"}}]}}'
      echo hi > hello.txt
      echo '{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"t1","content":"File created successfully"}]}}'
      echo '{"type":"assistant","message":{"id":"m2","content":[{"type":"text","text":"pong"}]}}'
      echo '{"type":"result","subtype":"success","session_id":"'$sid'","is_error":false,"num_turns":1}' ;;
  esac
done
`

func integration(t *testing.T) (*Worker, *testClient) {
	if os.Getenv("AW_IT_DOCKER") != "1" {
		t.Skip("set AW_IT_DOCKER=1 to run Docker integration tests")
	}
	sock := docker.DefaultSocket()
	if _, err := os.Stat(sock); err != nil {
		sock = "/var/run/docker.sock"
	}
	return newTestWorker(t, sock, os.Getenv("AW_IT_ALLOW_ROOTFUL") == "1")
}

func TestIntegrationRootfulRejected(t *testing.T) {
	if os.Getenv("AW_IT_DOCKER") != "1" {
		t.Skip("set AW_IT_DOCKER=1")
	}
	w, tc := newTestWorker(t, "/var/run/docker.sock", false)
	if w.Workspaces.DockerInfo(context.Background()).Rootless {
		t.Skip("daemon is rootless")
	}
	tc.call(t, protocol.MWorkspaceUpsert, testSpec("itrej", "base"), nil)
	e := tc.call(t, protocol.MWorkspaceStart, protocol.WorkspaceRef{WorkspaceID: "itrej"}, nil)
	if e == nil || e.Code != protocol.ErrRootfulDocker {
		t.Fatalf("rootful daemon must be rejected by default, got %v", e)
	}
}

func TestIntegrationLifecycle(t *testing.T) {
	w, tc := integration(t)
	ctx := context.Background()
	df := "FROM alpine:3.20\nRUN apk add --no-cache git bash\nRUN echo " +
		base64.StdEncoding.EncodeToString([]byte(fakeClaude)) + " | base64 -d > /usr/local/bin/claude && chmod +x /usr/local/bin/claude\n"
	if e := tc.call(t, protocol.MTemplateSave, protocol.Template{Name: "it-alpine", Title: "IT", Image: "agentws-it/alpine:test", Dockerfile: df}, nil); e != nil {
		t.Fatal(e)
	}
	spec := testSpec("itws", "it-alpine")
	spec.Auth = protocol.AuthProfileRef{ID: "it-auth", Scope: "workspace", Kind: "subscription"}
	spec.Resources = protocol.Resources{MemoryMB: 512, PidsLimit: 256}
	spec.Network.Internet = true // internal (no-internet) networks cannot publish preview ports
	t.Cleanup(func() {
		tc.call(t, protocol.MWorkspaceDelete, protocol.WorkspaceDeleteParams{WorkspaceID: "itws", DeleteFiles: true, DeleteVolumes: true}, nil)
		w.Workspaces.Docker().ContainerRemove(ctx, workspace.AgentContainerName("itws"), true)
	})
	if e := tc.call(t, protocol.MWorkspaceUpsert, spec, nil); e != nil {
		t.Fatal(e)
	}
	var st protocol.WorkspaceStatus
	if e := tc.call(t, protocol.MWorkspaceStart, protocol.WorkspaceRef{WorkspaceID: "itws"}, &st); e != nil {
		t.Fatal(e)
	}
	if st.State != "running" {
		t.Fatalf("state %s", st.State)
	}
	// Compatible host path: the project dir exists at the same path in the container.
	so, _, code, err := w.Workspaces.Docker().Run(ctx, workspace.AgentContainerName("itws"), []string{"sh", "-c", "pwd; ls -d $AW_PROJECT_DIR; test -e /var/run/docker.sock && echo SOCK; true"}, st.ProjectDir, nil, nil)
	if err != nil || code != 0 || !strings.Contains(so, st.ProjectDir) || strings.Contains(so, "SOCK") {
		t.Fatalf("container paths: %q %v %d", so, err, code)
	}

	var cs []protocol.ContainerInfo
	if e := tc.call(t, protocol.MContainerList, protocol.WorkspaceRef{WorkspaceID: "itws"}, &cs); e != nil || len(cs) != 1 || cs[0].Role != "agent" {
		t.Fatalf("containers: %v %+v", e, cs)
	}

	// Preview discovery: a sibling HTTP service published on loopback.
	dk := w.Workspaces.Docker()
	port := preview.SuggestPort(18080, func(p int) bool { return preview.PortFree(netip.MustParseAddr("127.0.0.1"), p) })
	svc, err := dk.ContainerCreate(ctx, "aw-itws-web", &docker.ContainerConfig{
		Image:        "agentws-it/alpine:test",
		Cmd:          []string{"sh", "-c", `while true; do printf 'HTTP/1.0 200 OK\r\nContent-Length: 2\r\n\r\nok' | nc -l -p 8080; done`},
		Labels:       map[string]string{workspace.LabelWorkspace: "itws", "com.docker.compose.service": "web"},
		ExposedPorts: map[string]struct{}{"8080/tcp": {}},
		HostConfig: docker.HostConfig{NetworkMode: workspace.NetworkName("itws"),
			PortBindings: map[string][]docker.PortBinding{"8080/tcp": {{HostIP: "127.0.0.1", HostPort: fmt.Sprint(port)}}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { dk.ContainerRemove(context.Background(), svc, true) })
	if err := dk.ContainerStart(ctx, svc); err != nil {
		t.Fatal(err)
	}
	var pv protocol.Preview
	deadline := time.After(20 * time.Second)
	for !pv.Ready {
		var pvs []protocol.Preview
		if e := tc.call(t, protocol.MPreviewList, protocol.WorkspaceRef{WorkspaceID: "itws"}, &pvs); e != nil {
			t.Fatal(e)
		}
		for _, p := range pvs {
			if p.Service == "web" {
				pv = p
			}
		}
		select {
		case <-deadline:
			t.Fatalf("preview not ready: %+v", pv)
		case <-time.After(300 * time.Millisecond):
		}
	}
	if pv.HostPort != port || pv.InternalPort != 8080 || pv.Protocol != "http" || pv.AllInterfaces || pv.Role != "application" {
		t.Fatalf("discovered preview: %+v", pv)
	}
	var checks []protocol.CheckResult
	if e := tc.call(t, protocol.MPreviewDiagnose, protocol.PreviewRef{WorkspaceID: "itws", PreviewID: pv.ID}, &checks); e != nil {
		t.Fatal(e)
	}
	for _, c := range checks {
		if strings.HasPrefix(c.ID, "unreachable.") && c.Status != "pass" {
			t.Errorf("loopback preview reachable on a LAN/VPN address: %+v", c)
		}
	}

	// Sharing on "my networks": one listener per private LAN/VPN address of
	// this host, each forwarding to the loopback-published service.
	var shared protocol.Preview
	if e := tc.call(t, protocol.MPreviewExpose, protocol.ExposeParams{WorkspaceID: "itws", PreviewID: pv.ID, Mode: "private"}, &shared); e != nil {
		t.Fatal(e)
	}
	ifaces, _ := preview.Interfaces()
	if want := len(preview.ScopeAddresses(ifaces, "private")); len(shared.Exposure.Endpoints) != want {
		t.Fatalf("endpoints %+v, want %d", shared.Exposure, want)
	}
	get := func(url string) (string, error) { // the nc test server restarts between requests
		var err error
		for range 20 {
			var resp *http.Response
			if resp, err = http.Get(url); err == nil {
				b, _ := io.ReadAll(resp.Body)
				resp.Body.Close()
				return string(b), nil
			}
			time.Sleep(150 * time.Millisecond)
		}
		return "", err
	}
	for _, ep := range shared.Exposure.Endpoints {
		if b, err := get(ep.URL); err != nil || b != "ok" {
			t.Fatalf("shared preview on %s: %q %v", ep.Address, b, err)
		}
	}
	var local protocol.Preview
	if e := tc.call(t, protocol.MPreviewExpose, protocol.ExposeParams{WorkspaceID: "itws", PreviewID: pv.ID, Mode: "local"}, &local); e != nil || local.Exposure != nil {
		t.Fatalf("withdraw: %v %+v", e, local.Exposure)
	}
	for _, ep := range shared.Exposure.Endpoints {
		if c, err := net.DialTimeout("tcp", net.JoinHostPort(ep.Address, fmt.Sprint(port)), 300*time.Millisecond); err == nil {
			c.Close()
			t.Fatalf("still reachable on %s after withdrawing", ep.Address)
		}
	}

	// Session: prompt → streamed events → file event.
	if e := tc.call(t, protocol.MSessionStart, protocol.SessionStartParams{WorkspaceID: "itws", SessionID: "s-it-1"}, nil); e != nil {
		t.Fatal(e)
	}
	if e := tc.call(t, protocol.MSessionPrompt, protocol.PromptParams{SessionID: "s-it-1", Text: "ping"}, nil); e != nil {
		t.Fatal(e)
	}
	seen := map[protocol.EventType]bool{}
	deadline = time.After(30 * time.Second)
	for !seen[protocol.SessionCompleted] {
		select {
		case ev := <-tc.evts:
			if ev.SessionID == "s-it-1" {
				if err := protocol.Validate(ev); err != nil {
					t.Fatalf("invalid event %s: %v", ev.Type, err)
				}
				seen[ev.Type] = true
			}
		case <-deadline:
			t.Fatalf("timed out; saw %v", seen)
		}
	}
	for _, want := range []protocol.EventType{protocol.SessionStarted, protocol.UserMessage, protocol.ToolStarted, protocol.ToolCompleted, protocol.FileCreated, protocol.AssistantMessageCompleted} {
		if !seen[want] {
			t.Errorf("missing %s (saw %v)", want, seen)
		}
	}
	var rd protocol.FsReadResult
	if e := tc.call(t, protocol.MFsRead, protocol.FsReadParams{WorkspaceID: "itws", Path: "hello.txt"}, &rd); e != nil || string(rd.Data) != "hi\n" {
		t.Fatalf("file written by agent not readable by worker: %v %q", e, rd.Data)
	}

	// Terminal round trip.
	var term protocol.TermOpenResult
	if e := tc.call(t, protocol.MTermOpen, protocol.TermOpenParams{WorkspaceID: "itws", Target: "agent", Cols: 80, Rows: 24}, &term); e != nil {
		t.Fatal(e)
	}
	// A program asking to open a page (as `claude /login` does via $BROWSER)
	// reaches the controller as an OpenURL, and the escape sequence does not
	// appear in the terminal output.
	cmd := "\"$BROWSER\" 'https://claude.ai/oauth/authorize?state=it' && echo opened-ok; exit\n"
	if e := tc.call(t, protocol.MTermInput, protocol.TermInputParams{TermID: term.TermID, Data: []byte(cmd)}, nil); e != nil {
		t.Fatal(e)
	}
	var out strings.Builder
	gotURL := ""
	deadline = time.After(20 * time.Second)
	for gotURL == "" || !strings.Contains(out.String(), "opened-ok\r\n") {
		select {
		case c := <-tc.term:
			if c.TermID == term.TermID {
				out.Write(c.Data)
				if c.OpenURL != "" {
					gotURL = c.OpenURL
				}
			}
		case <-deadline:
			t.Fatalf("no open-url request; url %q output %q", gotURL, out.String())
		}
	}
	if gotURL != "https://claude.ai/oauth/authorize?state=it" || strings.Contains(out.String(), "7770") {
		t.Fatalf("url %q output %q", gotURL, out.String())
	}

	// Git runs inside the container.
	var gs protocol.GitStatus
	if e := tc.call(t, protocol.MGitStatus, protocol.WorkspaceRef{WorkspaceID: "itws"}, &gs); e != nil || gs.IsRepo {
		t.Fatalf("git status: %v %+v", e, gs)
	}

	// Stop and restart the agent container; the session can be resumed.
	if e := tc.call(t, protocol.MWorkspaceStop, protocol.WorkspaceRef{WorkspaceID: "itws"}, nil); e != nil {
		t.Fatal(e)
	}
	if e := tc.call(t, protocol.MSessionPrompt, protocol.PromptParams{SessionID: "s-it-1", Text: "ping"}, nil); e == nil || e.Code != protocol.ErrNotFound {
		t.Fatalf("expected not running after stop, got %v", e)
	}
	if e := tc.call(t, protocol.MSessionStart, protocol.SessionStartParams{WorkspaceID: "itws", SessionID: "s-it-1", ResumeProviderID: "fake-session-1"}, nil); e != nil {
		t.Fatal(e)
	}
	resumed := false
	deadline = time.After(30 * time.Second)
	for !resumed {
		select {
		case ev := <-tc.evts:
			resumed = ev.SessionID == "s-it-1" && ev.Type == protocol.SessionResumed
		case <-deadline:
			t.Fatal("no session.resumed after restart")
		}
	}
}
