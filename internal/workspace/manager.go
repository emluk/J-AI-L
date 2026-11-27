// Package workspace owns workspace registration, the agent container
// lifecycle, workspace containers and container templates on a worker.
package workspace

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"agentws/internal/docker"
	"agentws/internal/eventlog"
	"agentws/pkg/pathsafe"
	"agentws/pkg/protocol"
)

// Docker labels and naming conventions.
const (
	LabelManaged   = "aw.managed"
	LabelWorkspace = "aw.workspace"
	LabelRole      = "aw.role"
	LabelConfig    = "aw.config-hash"

	agentHome = "/home/agent"
)

var (
	idPattern      = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,40}$`)
	envKeyPattern  = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,127}$`)
	volumeName     = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,127}$`)
	projectSegment = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9._-]{0,127}$`)
	nonAlnum       = regexp.MustCompile(`[^a-z0-9]+`)
)

// ValidID reports whether id is a valid workspace id.
func ValidID(id string) bool { return idPattern.MatchString(id) }

type Config struct {
	Root         string // shared workspace root, e.g. /srv/ai-workspace
	State        string // worker state directory
	DockerSocket string
	AllowRootful bool // development only
	// SharedAuthVolume replaces aw-auth-<profile> for profiles with scope
	// "shared", e.g. the existing launcher's "claude-home" volume.
	SharedAuthVolume string
	// AuthVolumeLayout: "config" mounts the volume as CLAUDE_CONFIG_DIR,
	// "home" mounts it as the agent's home directory.
	AuthVolumeLayout string
}

func (c *Config) normalize() error {
	switch c.AuthVolumeLayout {
	case "":
		c.AuthVolumeLayout = "config"
	case "config", "home":
	default:
		return fmt.Errorf("auth volume layout must be config or home")
	}
	if c.SharedAuthVolume != "" && !volumeName.MatchString(c.SharedAuthVolume) {
		return fmt.Errorf("invalid shared auth volume name")
	}
	return nil
}

// Progress receives non-persisted progress lines (builds, pulls).
type Progress func(channel, line string)

type Manager struct {
	cfg        Config
	dk         *docker.Client
	events     eventlog.Emitter
	progress   Progress
	agentKnown func(string) bool
	log        *slog.Logger

	mu        sync.Mutex
	specs     map[string]*protocol.WorkspaceSpec
	stopHooks []func(ws string)
	building  map[string]chan struct{}
}

func New(cfg Config, dk *docker.Client, events eventlog.Emitter, progress Progress, agentKnown func(string) bool, log *slog.Logger) (*Manager, error) {
	if err := cfg.normalize(); err != nil {
		return nil, err
	}
	for _, d := range []string{cfg.Root, cfg.State, filepath.Join(cfg.State, "templates")} {
		if err := os.MkdirAll(d, 0o750); err != nil {
			return nil, err
		}
	}
	root, err := filepath.EvalSymlinks(cfg.Root)
	if err != nil {
		return nil, err
	}
	cfg.Root = root
	m := &Manager{cfg: cfg, dk: dk, events: events, progress: progress, agentKnown: agentKnown, log: log,
		specs: map[string]*protocol.WorkspaceSpec{}, building: map[string]chan struct{}{}}
	return m, m.load()
}

func (m *Manager) Config() Config         { return m.cfg }
func (m *Manager) Docker() *docker.Client { return m.dk }
func AgentContainerName(id string) string { return "aw-" + id + "-agent" }
func NetworkName(id string) string        { return "aw-net-" + id }
func composeProject(id string) string     { return "aw-" + id }

// OnAgentStop registers a hook run before a workspace's agent container is
// stopped, removed or found dead (sessions and terminals close themselves).
func (m *Manager) OnAgentStop(fn func(ws string)) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.stopHooks = append(m.stopHooks, fn)
}

func (m *Manager) agentStopping(ws string) {
	m.mu.Lock()
	hooks := append([]func(string){}, m.stopHooks...)
	m.mu.Unlock()
	for _, h := range hooks {
		h(ws)
	}
}

// ---- registry -----------------------------------------------------------------

func (m *Manager) statePath() string { return filepath.Join(m.cfg.State, "workspaces.json") }

func (m *Manager) load() error {
	b, err := os.ReadFile(m.statePath())
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	var specs []*protocol.WorkspaceSpec
	if err := json.Unmarshal(b, &specs); err != nil {
		return fmt.Errorf("corrupt workspace state: %w", err)
	}
	for _, s := range specs {
		m.specs[s.ID] = s
	}
	return nil
}

func (m *Manager) saveLocked() error {
	specs := make([]*protocol.WorkspaceSpec, 0, len(m.specs))
	for _, s := range m.specs {
		specs = append(specs, s)
	}
	sort.Slice(specs, func(i, j int) bool { return specs[i].ID < specs[j].ID })
	b, _ := json.MarshalIndent(specs, "", "  ")
	tmp := m.statePath() + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, m.statePath())
}

// IDs lists registered workspaces.
func (m *Manager) IDs() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]string, 0, len(m.specs))
	for id := range m.specs {
		out = append(out, id)
	}
	sort.Strings(out)
	return out
}

// Spec returns a copy of a registered workspace specification.
func (m *Manager) Spec(id string) (*protocol.WorkspaceSpec, error) {
	if !ValidID(id) {
		return nil, protocol.NewError(protocol.ErrBadRequest, "invalid workspace id")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.specs[id]
	if !ok {
		return nil, protocol.Errorf(protocol.ErrNotFound, "workspace %s is not registered on this worker", id)
	}
	cp := *s
	return &cp, nil
}

// ProjectDir returns the absolute project directory below the shared root.
func (m *Manager) ProjectDir(id string) (string, error) {
	s, err := m.Spec(id)
	if err != nil {
		return "", err
	}
	return m.projectDir(s), nil
}

func (m *Manager) projectDir(s *protocol.WorkspaceSpec) string {
	p := s.ProjectPath
	if p == "" {
		p = s.ID
	}
	return filepath.Join(m.cfg.Root, filepath.FromSlash(p))
}

// AuthVolume returns the Docker volume holding an auth profile's credentials.
func (m *Manager) AuthVolume(p protocol.AuthProfileRef) string {
	if p.Scope == "shared" && m.cfg.SharedAuthVolume != "" {
		return m.cfg.SharedAuthVolume
	}
	return "aw-auth-" + strings.ToLower(p.ID)
}

func validProjectPath(p string) error {
	c, err := pathsafe.MustBeChild(p)
	if err != nil || c != p {
		return protocol.NewError(protocol.ErrBadRequest, "project path must be a clean path relative to the workspace root")
	}
	for _, seg := range strings.Split(c, "/") {
		if !projectSegment.MatchString(seg) {
			return protocol.NewError(protocol.ErrBadRequest, "invalid project path segment "+seg)
		}
	}
	return nil
}

// resolveProjectDir creates (if needed) and resolves a project directory,
// refusing symbolic links that leave the workspace root.
func (m *Manager) resolveProjectDir(rel string) (string, error) {
	r, err := pathsafe.Open(m.cfg.Root)
	if err != nil {
		return "", err
	}
	defer r.Close()
	if err := r.MkdirAll(rel, 0o770); err != nil {
		return "", protocol.Errorf(protocol.ErrPathEscape, "project directory: %v", err)
	}
	abs, err := filepath.EvalSymlinks(filepath.Join(m.cfg.Root, filepath.FromSlash(rel)))
	if err != nil {
		return "", err
	}
	if _, ok := pathsafe.Rel(m.cfg.Root, abs); !ok {
		return "", protocol.NewError(protocol.ErrPathEscape, "project directory resolves outside the workspace root")
	}
	return abs, nil
}

// Projects lists the top-level directories of the shared root.
func (m *Manager) Projects() ([]protocol.ProjectDir, error) {
	ents, err := os.ReadDir(m.cfg.Root)
	if err != nil {
		return nil, err
	}
	used := map[string]string{}
	m.mu.Lock()
	for id, s := range m.specs {
		used[s.ProjectPath] = id
	}
	m.mu.Unlock()
	out := []protocol.ProjectDir{}
	for _, e := range ents {
		if e.IsDir() && projectSegment.MatchString(e.Name()) && !strings.HasPrefix(e.Name(), ".") {
			out = append(out, protocol.ProjectDir{Path: e.Name(), Assigned: used[e.Name()]})
		}
	}
	return out, nil
}

func validateSpec(s *protocol.WorkspaceSpec) error {
	bad := func(msg string) error { return protocol.NewError(protocol.ErrBadRequest, msg) }
	switch {
	case !ValidID(s.ID):
		return bad("workspace id must match " + idPattern.String())
	case s.Name == "" || len(s.Name) > 200:
		return bad("workspace name is required")
	case !protocol.ValidID(s.Template):
		return bad("invalid template")
	case s.ProjectPath != "" && validProjectPath(s.ProjectPath) != nil:
		return validProjectPath(s.ProjectPath)
	case !ValidID(strings.ToLower(s.Auth.ID)):
		return bad("invalid authentication profile id")
	case s.Resources.CPUs < 0 || s.Resources.CPUs > 256:
		return bad("cpu limit out of range")
	case s.Resources.MemoryMB < 0 || (s.Resources.MemoryMB > 0 && s.Resources.MemoryMB < 256):
		return bad("memory limit must be at least 256 MB")
	case s.Resources.PidsLimit < 0:
		return bad("pids limit out of range")
	}
	switch s.Auth.Scope {
	case "shared", "client", "workspace":
	default:
		return bad("auth scope must be shared, client or workspace")
	}
	switch s.Auth.Kind {
	case "subscription", "apikey":
	default:
		return bad("auth kind must be subscription or apikey")
	}
	for k := range s.Env {
		if !envKeyPattern.MatchString(k) {
			return bad("invalid environment variable name " + k)
		}
	}
	for _, p := range s.Network.PublishPorts {
		if p < 1 || p > 65535 {
			return bad("invalid port")
		}
	}
	return nil
}

// Upsert registers or updates a workspace.
func (m *Manager) Upsert(ctx context.Context, s protocol.WorkspaceSpec) (*protocol.WorkspaceStatus, error) {
	if err := validateSpec(&s); err != nil {
		return nil, err
	}
	if !m.agentKnown(s.Agent) {
		return nil, protocol.Errorf(protocol.ErrUnsupported, "agent %q is not supported by this worker", s.Agent)
	}
	if _, err := m.Template(s.Template); err != nil {
		return nil, err
	}
	if s.ProjectPath == "" {
		s.ProjectPath = s.ID
	}
	if _, err := m.resolveProjectDir(s.ProjectPath); err != nil {
		return nil, err
	}
	m.mu.Lock()
	m.specs[s.ID] = &s
	err := m.saveLocked()
	m.mu.Unlock()
	if err != nil {
		return nil, err
	}
	return m.Status(ctx, s.ID)
}

// ---- docker availability --------------------------------------------------------

func (m *Manager) DockerInfo(ctx context.Context) protocol.DockerInfo {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	di := protocol.DockerInfo{Socket: m.cfg.DockerSocket}
	info, err := m.dk.Info(ctx)
	if err != nil {
		di.Error = err.Error()
		return di
	}
	di.Available, di.Rootless, di.Version, di.CgroupVersion = true, info.Rootless(), info.ServerVersion, info.CgroupVersion
	return di
}

// RequireDocker returns an actionable error unless the daemon is usable and
// (by default) rootless.
func (m *Manager) RequireDocker(ctx context.Context) error {
	di := m.DockerInfo(ctx)
	if !di.Available {
		return &protocol.RPCError{Code: protocol.ErrDockerDown, Message: "Docker daemon is not reachable at " + di.Socket + ": " + di.Error,
			Hint: "Start the worker account's rootless daemon (systemctl --user start docker as the worker user) or run Setup → Repair"}
	}
	if !di.Rootless && !m.cfg.AllowRootful {
		return &protocol.RPCError{Code: protocol.ErrRootfulDocker, Message: "The configured Docker daemon is rootful; rootful daemons grant root-equivalent access and are rejected.",
			Hint: "Use the worker account's rootless daemon"}
	}
	return nil
}

// AgentContainer returns the running agent container or an actionable error.
func (m *Manager) AgentContainer(ctx context.Context, id string) (string, error) {
	if _, err := m.Spec(id); err != nil {
		return "", err
	}
	if err := m.RequireDocker(ctx); err != nil {
		return "", err
	}
	name := AgentContainerName(id)
	c, err := m.dk.ContainerInspect(ctx, name)
	if err != nil || !c.State.Running {
		return "", &protocol.RPCError{Code: protocol.ErrConflict, Message: "the agent container is not running", Hint: "Start the workspace environment first"}
	}
	return name, nil
}
