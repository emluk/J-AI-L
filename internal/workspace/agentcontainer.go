package workspace

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"

	"agentws/internal/docker"
	"agentws/pkg/pathsafe"
	"agentws/pkg/protocol"
)

func configHash(v any) string {
	b, _ := json.Marshal(v)
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:8])
}

func persistentVolume(ws, dir string) string {
	return "aw-" + ws + "-" + strings.Trim(nonAlnum.ReplaceAllString(strings.ToLower(dir), "-"), "-")
}

// agentContainerConfig builds the agent container definition. The project is
// mounted at the same path as on the host (Docker-outside-of-Docker) and the
// launcher conventions PROJECT_PATH and AI_NETWORK are provided.
func (m *Manager) agentContainerConfig(s *protocol.WorkspaceSpec, t *protocol.Template) *docker.ContainerConfig {
	proj := m.projectDir(s)
	net := NetworkName(s.ID)
	env := []string{
		"HOME=" + agentHome, "IS_SANDBOX=1", "DISABLE_AUTOUPDATER=1",
		"AW_WORKSPACE_ID=" + s.ID,
		"PROJECT_PATH=" + proj, "AI_NETWORK=" + net,
		"TERM=xterm-256color", "LANG=C.UTF-8",
	}
	authTarget := agentHome
	if m.cfg.AuthVolumeLayout == "config" {
		authTarget = agentHome + "/.claude"
		env = append(env, "CLAUDE_CONFIG_DIR="+authTarget)
	}
	merged := map[string]string{}
	for k, v := range t.Env {
		merged[k] = v
	}
	for k, v := range s.Env {
		merged[k] = v
	}
	keys := make([]string, 0, len(merged))
	for k := range merged {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		env = append(env, k+"="+merged[k])
	}
	mounts := []docker.Mount{
		{Type: "bind", Source: proj, Target: proj},
		{Type: "volume", Source: m.AuthVolume(s.Auth), Target: authTarget},
	}
	for _, d := range t.Persistent {
		mounts = append(mounts, docker.Mount{Type: "volume", Source: persistentVolume(s.ID, d), Target: d})
	}
	if s.AllowDocker {
		mounts = append(mounts, docker.Mount{Type: "bind", Source: m.cfg.DockerSocket, Target: "/var/run/docker.sock"})
		env = append(env, "DOCKER_HOST=unix:///var/run/docker.sock")
	}
	cfg := &docker.ContainerConfig{
		Image: t.Image, Cmd: []string{"sleep", "infinity"}, Env: env, WorkingDir: proj,
		User:     "0:0", // the unprivileged worker user under rootless Docker
		Hostname: "aw-" + s.ID,
		Labels:   map[string]string{LabelManaged: "1", LabelWorkspace: s.ID},
		HostConfig: docker.HostConfig{
			Mounts: mounts, NetworkMode: net, Init: true,
			SecurityOpt: []string{"no-new-privileges:true"},
			CapDrop:     []string{"NET_RAW", "SYS_PTRACE", "MKNOD", "AUDIT_WRITE"},
		},
	}
	cfg.HostConfig.RestartPolicy.Name = "unless-stopped"
	r := s.Resources
	if r.CPUs == 0 {
		r.CPUs = t.Resources.CPUs
	}
	if r.MemoryMB == 0 {
		r.MemoryMB = t.Resources.MemoryMB
	}
	if r.PidsLimit == 0 {
		r.PidsLimit = t.Resources.PidsLimit
	}
	if r.CPUs > 0 {
		cfg.HostConfig.NanoCPUs = int64(r.CPUs * 1e9)
	}
	if r.MemoryMB > 0 {
		cfg.HostConfig.Memory = r.MemoryMB << 20
	}
	if r.PidsLimit > 0 {
		p := r.PidsLimit
		cfg.HostConfig.PidsLimit = &p
	}
	if len(s.Network.PublishPorts) > 0 {
		cfg.ExposedPorts = map[string]struct{}{}
		cfg.HostConfig.PortBindings = map[string][]docker.PortBinding{}
		for _, p := range s.Network.PublishPorts {
			k := fmt.Sprintf("%d/tcp", p)
			cfg.ExposedPorts[k] = struct{}{}
			cfg.HostConfig.PortBindings[k] = []docker.PortBinding{{HostIP: "127.0.0.1", HostPort: fmt.Sprint(p)}}
		}
	}
	cfg.Labels[LabelConfig] = configHash(cfg)
	return cfg
}

// Start ensures image, network, volumes and the agent container are running.
func (m *Manager) Start(id string) (*protocol.WorkspaceStatus, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
	defer cancel()
	if err := m.RequireDocker(ctx); err != nil {
		return nil, err
	}
	s, err := m.Spec(id)
	if err != nil {
		return nil, err
	}
	t, err := m.Template(s.Template)
	if err != nil {
		return nil, err
	}
	if ok, _ := m.dk.ImageExists(ctx, t.Image); !ok {
		m.progress("build:"+t.Name, "Image "+t.Image+" not found; building template "+t.Name)
		if err := m.BuildTemplate(ctx, t.Name, false); err != nil {
			return nil, &protocol.RPCError{Code: protocol.ErrContainerStart, Message: "building agent image failed: " + err.Error(), Hint: "See Builds in the bottom panel"}
		}
	}
	// Internal (no egress) only when internet access is disabled. This is a
	// Docker-level setting an agent with Docker access can change; host-level
	// enforcement is provided by `aw-worker netpolicy`.
	if _, err := m.dk.NetworkEnsure(ctx, docker.NetworkCreate{Name: NetworkName(s.ID), Driver: "bridge", Internal: !s.Network.Internet,
		Labels: map[string]string{LabelManaged: "1", LabelWorkspace: s.ID}}); err != nil {
		return nil, err
	}
	if err := m.dk.VolumeEnsure(ctx, m.AuthVolume(s.Auth), map[string]string{LabelManaged: "1", "aw.auth-profile": s.Auth.ID}); err != nil {
		return nil, err
	}
	for _, d := range t.Persistent {
		if err := m.dk.VolumeEnsure(ctx, persistentVolume(s.ID, d), map[string]string{LabelManaged: "1", LabelWorkspace: s.ID}); err != nil {
			return nil, err
		}
	}
	cfg := m.agentContainerConfig(s, t)
	name := AgentContainerName(s.ID)
	cur, err := m.dk.ContainerInspect(ctx, name)
	switch {
	case err == nil && cur.Config.Labels[LabelConfig] != cfg.Labels[LabelConfig]:
		m.log.Info("agent container configuration changed; recreating", "workspace", id)
		m.agentStopping(id)
		if err := m.dk.ContainerRemove(ctx, name, true); err != nil {
			return nil, err
		}
		fallthrough
	case docker.IsNotFound(err):
		if _, err := m.dk.ContainerCreate(ctx, name, cfg); err != nil {
			return nil, &protocol.RPCError{Code: protocol.ErrContainerStart, Message: err.Error()}
		}
	case err != nil:
		return nil, err
	}
	if err := m.dk.ContainerStart(ctx, name); err != nil {
		return nil, &protocol.RPCError{Code: protocol.ErrContainerStart, Message: err.Error(),
			Hint: "Check resource limits and that cgroup v2 delegation is enabled for the worker user"}
	}
	for _, cmd := range t.Startup {
		if _, se, code, err := m.dk.Run(ctx, name, []string{"sh", "-c", cmd}, m.projectDir(s), nil, nil); err != nil || code != 0 {
			m.log.Warn("template startup command failed", "workspace", id, "code", code, "stderr", se, "err", err)
		}
	}
	return m.Status(ctx, id)
}

// Stop stops the agent container; development services keep running.
func (m *Manager) Stop(id string) error {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	if _, err := m.Spec(id); err != nil {
		return err
	}
	m.agentStopping(id)
	return m.dk.ContainerStop(ctx, AgentContainerName(id), 10)
}

func (m *Manager) Rebuild(id string) (*protocol.WorkspaceStatus, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
	defer cancel()
	s, err := m.Spec(id)
	if err != nil {
		return nil, err
	}
	if err := m.RequireDocker(ctx); err != nil {
		return nil, err
	}
	m.agentStopping(id)
	if err := m.dk.ContainerRemove(ctx, AgentContainerName(id), true); err != nil {
		return nil, err
	}
	if err := m.BuildTemplate(ctx, s.Template, false); err != nil {
		return nil, err
	}
	return m.Start(id)
}

// Delete unregisters a workspace. Files and volumes are only removed on request.
func (m *Manager) Delete(ctx context.Context, p protocol.WorkspaceDeleteParams) error {
	s, err := m.Spec(p.WorkspaceID)
	if err != nil {
		return err
	}
	m.agentStopping(s.ID)
	if m.RequireDocker(ctx) == nil {
		m.dk.ContainerRemove(ctx, AgentContainerName(s.ID), true)
		if p.DeleteVolumes {
			if t, err := m.Template(s.Template); err == nil {
				for _, d := range t.Persistent {
					m.dk.VolumeRemove(ctx, persistentVolume(s.ID, d))
				}
			}
			if s.Auth.Scope == "workspace" {
				m.dk.VolumeRemove(ctx, m.AuthVolume(s.Auth))
			}
		}
		m.dk.NetworkRemove(ctx, NetworkName(s.ID)) // fails while services still use it
	}
	if p.DeleteFiles {
		dir := m.projectDir(s)
		if rel, ok := pathsafe.Rel(m.cfg.Root, dir); !ok || rel == "." {
			return protocol.NewError(protocol.ErrPathEscape, "refusing to delete outside the workspace root")
		}
		if err := os.RemoveAll(dir); err != nil {
			return fmt.Errorf("removing project files: %w (files owned by service containers may need removal from inside a container)", err)
		}
	}
	m.mu.Lock()
	delete(m.specs, s.ID)
	err = m.saveLocked()
	m.mu.Unlock()
	return err
}

func (m *Manager) Status(ctx context.Context, id string) (*protocol.WorkspaceStatus, error) {
	s, err := m.Spec(id)
	if err != nil {
		return nil, err
	}
	dir := m.projectDir(s)
	st := &protocol.WorkspaceStatus{WorkspaceID: id, ProjectDir: dir, State: "absent", DiskBytes: dirSize(dir, 200000)}
	if t, err := m.Template(s.Template); err == nil {
		st.Image = t.Image
	}
	if m.RequireDocker(ctx) != nil {
		st.State = "docker-unavailable"
		return st, nil
	}
	st.ImagePresent, _ = m.dk.ImageExists(ctx, st.Image)
	if c, err := m.dk.ContainerInspect(ctx, AgentContainerName(id)); err == nil {
		st.State, st.AgentContainer = c.State.Status, c.ID
		if n, ok := c.NetworkSettings.Networks[NetworkName(id)]; ok {
			st.NetworkID = n.NetworkID
		}
	}
	return st, nil
}

func dirSize(root string, maxFiles int) int64 {
	var total int64
	n := 0
	filepath.WalkDir(root, func(_ string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if n++; n > maxFiles {
			return filepath.SkipAll
		}
		if i, err := d.Info(); err == nil && i.Mode().IsRegular() {
			total += i.Size()
		}
		return nil
	})
	return total
}

func (m *Manager) Stats(ctx context.Context) (*protocol.EnvStats, error) {
	if err := m.RequireDocker(ctx); err != nil {
		return nil, err
	}
	info, err := m.dk.Info(ctx)
	if err != nil {
		return nil, err
	}
	st := &protocol.EnvStats{Containers: info.Containers, Running: info.ContainersRunning, Images: info.Images,
		WorkspaceDisk: dirSize(m.cfg.Root, 500000)}
	st.Volumes, _ = m.dk.VolumeCount(ctx)
	var fsst syscall.Statfs_t
	if syscall.Statfs(m.cfg.Root, &fsst) == nil {
		st.FreeDisk = int64(fsst.Bavail) * int64(fsst.Bsize)
	}
	return st, nil
}
