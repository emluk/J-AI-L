package workspace

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"agentws/internal/docker"
	"agentws/pkg/pathsafe"
	"agentws/pkg/protocol"
)

var (
	databaseImages = []string{"postgres", "mysql", "mariadb", "mongo", "redis", "valkey", "sqlserver", "mssql", "cockroach", "clickhouse",
		"elasticsearch", "opensearch", "cassandra", "couchdb", "neo4j", "influxdb", "timescale"}
	infraImages = []string{"nginx", "traefik", "caddy", "haproxy", "envoy", "minio", "rabbitmq", "kafka", "zookeeper", "nats", "mailhog",
		"mailpit", "localstack", "keycloak", "vault", "consul", "prometheus", "grafana", "jaeger", "otel"}
	scpLikeGitURL = regexp.MustCompile(`^[A-Za-z0-9._-]+@[A-Za-z0-9.-]+:[A-Za-z0-9._/~-]+$`)
)

// Classify derives a container role from its image and non-agent labels.
func Classify(image string, labels map[string]string) string {
	switch r := labels[LabelRole]; r {
	case "application", "database", "infrastructure":
		return r
	}
	img := strings.ToLower(image)
	for _, k := range databaseImages {
		if strings.Contains(img, k) {
			return "database"
		}
	}
	for _, k := range infraImages {
		if strings.Contains(img, k) {
			return "infrastructure"
		}
	}
	return "application"
}

// RoleOf classifies a workspace container. The "agent" role comes from the
// worker-assigned container name, never from labels an agent could set.
func RoleOf(ws, name, image string, labels map[string]string) string {
	if strings.TrimPrefix(name, "/") == AgentContainerName(ws) {
		return "agent"
	}
	return Classify(image, labels)
}

// Containers returns the workspace's containers as found in Docker: labelled,
// in its compose project, or attached to its network.
func (m *Manager) Containers(ctx context.Context, id string) ([]docker.ContainerSummary, error) {
	seen := map[string]docker.ContainerSummary{}
	for _, f := range []map[string][]string{
		{"label": {LabelWorkspace + "=" + id}},
		{"label": {"com.docker.compose.project=" + composeProject(id)}},
		{"network": {NetworkName(id)}},
	} {
		cs, err := m.dk.ContainerList(ctx, f)
		if err != nil {
			if docker.IsNotFound(err) {
				continue
			}
			return nil, err
		}
		for _, c := range cs {
			seen[c.ID] = c
		}
	}
	out := make([]docker.ContainerSummary, 0, len(seen))
	for _, c := range seen {
		out = append(out, c)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Created < out[j].Created })
	return out, nil
}

func ContainerName(c docker.ContainerSummary) string {
	if len(c.Names) > 0 {
		return strings.TrimPrefix(c.Names[0], "/")
	}
	return c.ID[:12]
}

func (m *Manager) ListContainers(ctx context.Context, id string) ([]protocol.ContainerInfo, error) {
	if err := m.ready(ctx, id); err != nil {
		return nil, err
	}
	cs, err := m.Containers(ctx, id)
	if err != nil {
		return nil, err
	}
	out := make([]protocol.ContainerInfo, len(cs))
	var wg sync.WaitGroup
	for i, c := range cs {
		name := ContainerName(c)
		ci := protocol.ContainerInfo{ID: c.ID, Name: name, Image: c.Image, State: c.State, Status: c.Status,
			Role: RoleOf(id, name, c.Image, c.Labels), Labels: c.Labels, Created: time.Unix(c.Created, 0)}
		for _, p := range c.Ports {
			if p.PublicPort > 0 {
				ci.Ports = append(ci.Ports, fmt.Sprintf("%s:%d->%d/%s", p.IP, p.PublicPort, p.PrivatePort, p.Type))
			}
		}
		out[i] = ci
		if c.State != "running" {
			continue
		}
		wg.Add(1)
		go func(i int, cid string) {
			defer wg.Done()
			sctx, cancel := context.WithTimeout(ctx, 4*time.Second)
			defer cancel()
			if st, err := m.dk.ContainerStats(sctx, cid); err == nil {
				out[i].CPUPerc, out[i].MemBytes, out[i].MemLimit, out[i].Pids = st.CPUPerc, st.MemBytes, st.MemLimit, st.Pids
			}
			if ins, err := m.dk.ContainerInspect(sctx, cid); err == nil && ins.State.Health != nil {
				out[i].Health = ins.State.Health.Status
			}
		}(i, c.ID)
	}
	wg.Wait()
	return out, nil
}

// ready checks that the workspace exists and Docker is usable.
func (m *Manager) ready(ctx context.Context, id string) error {
	if _, err := m.Spec(id); err != nil {
		return err
	}
	return m.RequireDocker(ctx)
}

// OwnedContainer resolves a container id within a workspace.
func (m *Manager) OwnedContainer(ctx context.Context, ws, cid string) (*docker.ContainerSummary, error) {
	if cid == "" || strings.ContainsAny(cid, "/?#") {
		return nil, protocol.NewError(protocol.ErrBadRequest, "invalid container id")
	}
	cs, err := m.Containers(ctx, ws)
	if err != nil {
		return nil, err
	}
	for _, c := range cs {
		if c.ID == cid || (len(cid) >= 12 && strings.HasPrefix(c.ID, cid)) {
			return &c, nil
		}
	}
	return nil, protocol.NewError(protocol.ErrForbidden, "container does not belong to this workspace")
}

func (m *Manager) ContainerAction(ctx context.Context, p protocol.ContainerActionParams) error {
	if err := m.ready(ctx, p.WorkspaceID); err != nil {
		return err
	}
	c, err := m.OwnedContainer(ctx, p.WorkspaceID, p.ContainerID)
	if err != nil {
		return err
	}
	if RoleOf(p.WorkspaceID, ContainerName(*c), c.Image, c.Labels) == "agent" && p.Action != "start" {
		m.agentStopping(p.WorkspaceID)
	}
	switch p.Action {
	case "start":
		return m.dk.ContainerStart(ctx, c.ID)
	case "stop":
		return m.dk.ContainerStop(ctx, c.ID, 10)
	case "restart":
		return m.dk.ContainerRestart(ctx, c.ID)
	case "remove":
		return m.dk.ContainerRemove(ctx, c.ID, true)
	}
	return protocol.NewError(protocol.ErrBadRequest, "unknown action")
}

// StopAll stops every container of the workspace, including the agent.
func (m *Manager) StopAll(ctx context.Context, id string) (map[string]any, error) {
	if err := m.ready(ctx, id); err != nil {
		return nil, err
	}
	m.agentStopping(id)
	cs, err := m.Containers(ctx, id)
	if err != nil {
		return nil, err
	}
	stopped, errs := 0, []string{}
	for _, c := range cs {
		if c.State != "running" {
			continue
		}
		if err := m.dk.ContainerStop(ctx, c.ID, 10); err != nil {
			errs = append(errs, err.Error())
		} else {
			stopped++
		}
	}
	return map[string]any{"stopped": stopped, "errors": errs}, nil
}

func (m *Manager) ContainerLogs(ctx context.Context, p protocol.ContainerLogsParams) (string, error) {
	if err := m.ready(ctx, p.WorkspaceID); err != nil {
		return "", err
	}
	c, err := m.OwnedContainer(ctx, p.WorkspaceID, p.ContainerID)
	if err != nil {
		return "", err
	}
	if p.Tail <= 0 || p.Tail > 10000 {
		p.Tail = 500
	}
	return m.dk.ContainerLogs(ctx, c.ID, p.Tail, false)
}

// Compose runs `docker compose` for a workspace-relative compose file.
func (m *Manager) Compose(ctx context.Context, p protocol.ComposeParams, up bool) (map[string]string, error) {
	if err := m.ready(ctx, p.WorkspaceID); err != nil {
		return nil, err
	}
	s, _ := m.Spec(p.WorkspaceID)
	proj := m.projectDir(s)
	rel, err := pathsafe.Clean(p.File)
	if err != nil || rel == "." {
		return nil, protocol.NewError(protocol.ErrPathEscape, "invalid compose file path")
	}
	abs, err := filepath.EvalSymlinks(filepath.Join(proj, rel))
	if err != nil {
		return nil, protocol.NewError(protocol.ErrNotFound, "compose file not found inside the workspace")
	}
	if fi, err := os.Stat(abs); err != nil || !fi.Mode().IsRegular() {
		return nil, protocol.NewError(protocol.ErrNotFound, "compose file not found inside the workspace")
	}
	if _, ok := pathsafe.Rel(proj, abs); !ok {
		return nil, protocol.NewError(protocol.ErrPathEscape, "compose file escapes the workspace")
	}
	args := []string{"compose", "-f", abs, "-p", composeProject(p.WorkspaceID)}
	if up {
		args = append(args, "up", "-d", "--remove-orphans")
	} else {
		args = append(args, "down")
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Minute)
	defer cancel()
	env := []string{"AI_NETWORK=" + NetworkName(p.WorkspaceID), "PROJECT_PATH=" + proj}
	if cli, err := exec.LookPath("docker"); err == nil {
		cmd := exec.CommandContext(ctx, cli, args...)
		cmd.Dir = filepath.Dir(abs)
		cmd.Env = append(env, "DOCKER_HOST=unix://"+m.cfg.DockerSocket, "PATH=/usr/local/bin:/usr/bin:/bin", "HOME="+os.Getenv("HOME"))
		out, err := cmd.CombinedOutput()
		if err != nil {
			return nil, fmt.Errorf("docker compose failed: %v\n%s", err, tail(string(out), 4000))
		}
		return map[string]string{"output": tail(string(out), 16000)}, nil
	}
	if !s.AllowDocker {
		return nil, protocol.NewError(protocol.ErrUnsupported, "docker CLI is not installed on the worker host and the workspace has no Docker access")
	}
	name, err := m.AgentContainer(ctx, p.WorkspaceID)
	if err != nil {
		return nil, err
	}
	so, se, code, err := m.dk.Run(ctx, name, append([]string{"docker"}, args...), filepath.Dir(abs), env, nil)
	if err != nil || code != 0 {
		return nil, fmt.Errorf("docker compose failed (%d): %v\n%s", code, err, tail(se, 4000))
	}
	return map[string]string{"output": tail(so+se, 16000)}, nil
}

func tail(s string, n int) string {
	if len(s) > n {
		return s[len(s)-n:]
	}
	return s
}

// Clone clones a repository into an empty project inside the agent container,
// so no desktop Git credentials are involved.
func (m *Manager) Clone(ctx context.Context, p protocol.CloneParams) (map[string]string, error) {
	u, err := url.Parse(p.URL)
	if strings.HasPrefix(p.URL, "-") || (!scpLikeGitURL.MatchString(p.URL) &&
		(err != nil || (u.Scheme != "https" && u.Scheme != "ssh" && u.Scheme != "git") || u.Host == "")) {
		return nil, protocol.NewError(protocol.ErrBadRequest, "repository URL must use https, ssh or git")
	}
	name, err := m.AgentContainer(ctx, p.WorkspaceID)
	if err != nil {
		return nil, err
	}
	dir, _ := m.ProjectDir(p.WorkspaceID)
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if e.Name() != ".aw" {
			return nil, protocol.NewError(protocol.ErrConflict, "the project directory is not empty")
		}
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Minute)
	defer cancel()
	_, se, code, err := m.dk.Run(ctx, name, []string{"git", "clone", "--", p.URL, "."}, dir, []string{"GIT_TERMINAL_PROMPT=0"}, nil)
	if err != nil || code != 0 {
		return nil, fmt.Errorf("git clone failed: %v %s", err, tail(se, 2000))
	}
	return map[string]string{"output": tail(se, 4000)}, nil
}

// Watch converts Docker container lifecycle events into protocol events until
// ctx ends, reconnecting with backoff.
func (m *Manager) Watch(ctx context.Context) {
	backoff := time.Second
	for ctx.Err() == nil {
		err := m.streamEvents(ctx)
		if ctx.Err() != nil {
			return
		}
		m.log.Warn("docker event stream ended", "err", err)
		m.events.Emit("", "", protocol.EnvironmentStatus, protocol.EnvStatus{Healthy: false, Docker: "unavailable", Message: fmt.Sprint(err)})
		select {
		case <-ctx.Done():
			return
		case <-time.After(backoff):
		}
		backoff = min(backoff*2, 30*time.Second)
	}
}

func (m *Manager) streamEvents(ctx context.Context) error {
	if err := m.RequireDocker(ctx); err != nil {
		return err
	}
	m.events.Emit("", "", protocol.EnvironmentStatus, protocol.EnvStatus{Healthy: true, Docker: "ok"})
	body, err := m.dk.Events(ctx, map[string][]string{"type": {"container"}, "event": {"start", "die"}})
	if err != nil {
		return err
	}
	defer body.Close()
	sc := bufio.NewScanner(body)
	sc.Buffer(make([]byte, 0, 64<<10), 1<<20)
	for sc.Scan() {
		var ev struct {
			Action string
			Actor  struct {
				ID         string
				Attributes map[string]string
			}
		}
		if json.Unmarshal(sc.Bytes(), &ev) != nil {
			continue
		}
		attrs := ev.Actor.Attributes
		ws := attrs[LabelWorkspace]
		if p := attrs["com.docker.compose.project"]; ws == "" && strings.HasPrefix(p, "aw-") {
			ws = strings.TrimPrefix(p, "aw-")
		}
		if _, err := m.Spec(ws); err != nil {
			continue
		}
		pl := protocol.ContainerEvent{ContainerID: ev.Actor.ID, Name: attrs["name"], Image: attrs["image"], Role: RoleOf(ws, attrs["name"], attrs["image"], attrs)}
		switch ev.Action {
		case "start":
			m.events.Emit(ws, "", protocol.ContainerStarted, pl)
		case "die":
			if code := attrs["exitCode"]; code != "" && code != "0" && code != "143" && code != "137" {
				pl.Error = "exited with code " + code
				m.events.Emit(ws, "", protocol.ContainerFailed, pl)
			} else {
				m.events.Emit(ws, "", protocol.ContainerStopped, pl)
			}
			if pl.Role == "agent" {
				m.agentStopping(ws)
			}
		}
	}
	return sc.Err()
}
