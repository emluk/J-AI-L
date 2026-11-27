// Package security implements the worker's security configuration checks
// and host-level network policy generation.
package security

import (
	"context"
	"fmt"
	"net"
	"os"
	"os/user"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"agentws/internal/docker"
	"agentws/internal/rpc"
	"agentws/internal/workspace"
	"agentws/pkg/protocol"
)

// Workspaces is what the validator needs from the workspace layer.
type Workspaces interface {
	Config() workspace.Config
	DockerInfo(ctx context.Context) protocol.DockerInfo
	IDs() []string
	ProjectDir(id string) (string, error)
}

type Validator struct {
	dk *docker.Client
	ws Workspaces
}

func NewValidator(dk *docker.Client, ws Workspaces) *Validator { return &Validator{dk: dk, ws: ws} }

// Register exposes env.validate.
func (w *Validator) Register(r *rpc.Router) {
	rpc.Handle(r, protocol.MEnvValidate, func(ctx context.Context, _ rpc.Empty) (any, error) { return w.Validate(ctx), nil })
}

// Validate runs the security configuration checks. Checks that depend on
// settings the agent could change through its Docker socket are marked
// advisory: they describe the current state, not a tamper-proof guarantee.
func (w *Validator) Validate(ctx context.Context) protocol.ValidateResult {
	cfg := w.ws.Config()
	var res protocol.ValidateResult
	add := func(id, title, status, detail string, advisory bool) {
		res.Checks = append(res.Checks, protocol.CheckResult{ID: id, Title: title, Status: status, Detail: detail, Advisory: advisory})
	}

	// 1. Account
	if os.Geteuid() == 0 {
		add("worker.uid", "Worker runs unprivileged", "fail", "The worker is running as root.", false)
	} else {
		add("worker.uid", "Worker runs unprivileged", "pass", fmt.Sprintf("uid %d", os.Geteuid()), false)
	}
	if groups, err := os.Getgroups(); err == nil {
		for _, g := range groups {
			if name := groupName(g); name == "docker" || name == "wheel" || name == "sudo" || name == "root" {
				add("worker.groups", "Worker has no privileged groups", "fail",
					"The worker account is a member of group "+name+". Remove it: membership grants root-equivalent access.", false)
			}
		}
	}

	// 2. Docker daemon
	di := w.ws.DockerInfo(ctx)
	switch {
	case !di.Available:
		add("docker.available", "Docker daemon reachable", "fail", di.Socket+": "+di.Error, false)
	case di.Rootless:
		add("docker.rootless", "Docker daemon is rootless", "pass", "Docker "+di.Version+" at "+di.Socket, false)
	case cfg.AllowRootful:
		add("docker.rootless", "Docker daemon is rootless", "warn",
			"The daemon is rootful and --allow-rootful-docker is set. This is unsafe outside development: agents with Docker access are root-equivalent.", false)
	default:
		add("docker.rootless", "Docker daemon is rootless", "fail", "The configured daemon is rootful and is rejected.", false)
	}
	if fi, err := os.Stat(cfg.DockerSocket); err == nil {
		if st, ok := fi.Sys().(*syscall.Stat_t); ok && int(st.Uid) != os.Getuid() {
			add("docker.socket.owner", "Docker socket owned by worker", "warn",
				fmt.Sprintf("%s is owned by uid %d, not the worker uid %d", cfg.DockerSocket, st.Uid, os.Getuid()), false)
		}
	}
	if di.Available {
		if di.CgroupVersion != "2" {
			add("docker.cgroup", "Resource limits enforceable", "warn", "cgroup v"+di.CgroupVersion+": CPU/memory/pids limits may be ignored by rootless Docker.", true)
		} else if info, err := w.dk.Info(ctx); err == nil && (!info.MemoryLimit || !info.PidsLimit) {
			add("docker.cgroup", "Resource limits enforceable", "warn",
				"cgroup v2 controllers are not delegated to the worker user; enable Delegate=cpu cpuset io memory pids for user@.service.", true)
		} else {
			add("docker.cgroup", "Resource limits enforceable", "pass", "cgroup v2 with delegated controllers. Limits on containers the agent creates itself are controlled by the agent.", true)
		}
	}

	// 3. Rootful Docker socket must be unreachable
	for _, sock := range []string{"/var/run/docker.sock", "/run/docker.sock"} {
		if sock == cfg.DockerSocket {
			continue
		}
		c, err := net.DialTimeout("unix", sock, time.Second)
		if err == nil {
			c.Close()
			add("docker.rootful.unreachable", "Rootful Docker socket unreachable", "fail",
				"The worker account can connect to "+sock+". Remove it from the docker group.", false)
		} else if !os.IsNotExist(unwrapErr(err)) {
			add("docker.rootful.unreachable", "Rootful Docker socket unreachable", "pass", sock+": "+shortErr(err), false)
		}
	}

	// 4. Other users' home directories must be unreadable.
	{
		home, _ := os.UserHomeDir()
		readable := []string{}
		entries, _ := os.ReadDir("/home")
		cands := []string{"/root"}
		for _, e := range entries {
			cands = append(cands, filepath.Join("/home", e.Name()))
		}
		for _, d := range cands {
			if d == home || strings.HasPrefix(cfg.Root, d+"/") || d == cfg.Root {
				continue
			}
			if f, err := os.Open(d); err == nil {
				if _, err := f.Readdirnames(1); err == nil {
					readable = append(readable, d)
				}
				f.Close()
			}
			for _, secret := range []string{".ssh/id_rsa", ".ssh/id_ed25519", ".aws/credentials", ".config/gcloud", ".gnupg"} {
				if f, err := os.Open(filepath.Join(d, secret)); err == nil {
					f.Close()
					readable = append(readable, filepath.Join(d, secret))
				}
			}
		}
		if len(readable) > 0 {
			add("host.homes", "Other users' home directories are private", "fail",
				"The worker can read: "+strings.Join(readable, ", ")+". Run `chmod 700` on these directories.", false)
		} else {
			add("host.homes", "Other users' home directories are private", "pass", "No other home directory is listable by the worker account.", false)
		}
	}

	// 5. Inherited credentials in the worker environment.
	leaks := []string{}
	for _, k := range []string{"SSH_AUTH_SOCK", "GPG_AGENT_INFO", "AWS_ACCESS_KEY_ID", "AWS_SECRET_ACCESS_KEY", "GOOGLE_APPLICATION_CREDENTIALS",
		"AZURE_CLIENT_SECRET", "GITHUB_TOKEN", "GH_TOKEN", "DBUS_SESSION_BUS_ADDRESS", "WAYLAND_DISPLAY", "DISPLAY"} {
		v := os.Getenv(k)
		if v == "" || (k == "DBUS_SESSION_BUS_ADDRESS" && ownSessionBus(v, os.Getuid())) {
			continue // the worker account's own user bus is not the desktop session
		}
		leaks = append(leaks, k)
	}
	if len(leaks) > 0 {
		add("worker.env", "No desktop credentials in worker environment", "warn",
			"Set in the worker environment: "+strings.Join(leaks, ", ")+". These are never forwarded to agents, but indicate the worker shares the desktop session.", false)
	} else {
		add("worker.env", "No desktop credentials in worker environment", "pass", "", false)
	}

	// 6. Agent container mounts.
	if di.Available {
		for _, id := range w.ws.IDs() {
			w.validateAgentContainer(ctx, id, add)
		}
	}

	// 7. WSL2 isolation (Windows).
	if isWSL() {
		if _, err := os.Stat("/proc/sys/fs/binfmt_misc/WSLInterop"); err == nil {
			add("wsl.interop", "Windows interop disabled", "fail",
				"Windows executables can be launched from WSL. Set [interop] enabled=false in /etc/wsl.conf.", false)
		} else {
			add("wsl.interop", "Windows interop disabled", "pass", "", false)
		}
		if ents, err := os.ReadDir("/mnt"); err == nil {
			for _, e := range ents {
				if len(e.Name()) == 1 {
					if f, err := os.Open(filepath.Join("/mnt", e.Name())); err == nil {
						f.Close()
						add("wsl.drives", "Windows drives not mounted", "fail",
							"/mnt/"+e.Name()+" is accessible. Set [automount] enabled=false in /etc/wsl.conf.", false)
					}
				}
			}
		}
		if b, err := os.ReadFile("/etc/wsl.conf"); err == nil && strings.Contains(string(b), "appendWindowsPath") && !strings.Contains(strings.ReplaceAll(string(b), " ", ""), "appendWindowsPath=false") {
			add("wsl.path", "Windows PATH not appended", "warn", "Set [interop] appendWindowsPath=false.", false)
		}
	}

	// 8. Shared workspace root (working directory).
	w.validateRoot(cfg.Root, add)

	// 9. Other WSL distributions are reachable through /mnt/wsl.
	if isWSL() {
		if ents, err := os.ReadDir("/mnt/wsl"); err == nil && len(ents) > 0 {
			add("wsl.distros", "Other WSL distributions not reachable", "warn",
				"/mnt/wsl is shared between all WSL distributions on this machine; do not place secrets there.", false)
		}
	}

	// 10. Disclosures.
	add("disclosure.docker", "Docker socket access", "info",
		"Workspaces with Docker access can control every container, image and volume of the worker account and read any file the worker account can read. "+
			"Workspace networks are not a security boundary between projects that share this daemon; use separate worker accounts or remote workers for stronger isolation.", true)
	add("disclosure.network", "Network policy enforcement", "info",
		"Internet/LAN restrictions configured per workspace are applied as Docker network settings, which agents with Docker access can change. "+
			"For tamper-proof enforcement install the host firewall rules from `aw-worker netpolicy` (matched on the worker uid, outside the agent's control).", true)
	return res
}

func (w *Validator) validateAgentContainer(ctx context.Context, id string, add func(id, title, status, detail string, advisory bool)) {
	c, err := w.dk.ContainerInspect(ctx, workspace.AgentContainerName(id))
	if err != nil {
		return
	}
	raw := c.Mounts
	proj, _ := w.ws.ProjectDir(id)
	cfg := w.ws.Config()
	bad := []string{}
	dockerMounted := false
	for _, m := range raw {
		if m.Type != "bind" {
			continue
		}
		switch {
		case m.Source == proj:
		case m.Source == cfg.DockerSocket && m.Destination == "/var/run/docker.sock":
			dockerMounted = true
		default:
			bad = append(bad, m.Source+" -> "+m.Destination)
		}
	}
	title := "Agent container " + id + " has only expected mounts"
	if len(bad) > 0 {
		add("agent.mounts."+id, title, "fail", "Unexpected bind mounts: "+strings.Join(bad, ", "), false)
	} else {
		add("agent.mounts."+id, title, "pass", "Project directory, auth volume and (optionally) the rootless Docker socket only.", false)
	}
	// Probe from inside the running container: host home and rootful socket.
	if !c.State.Running {
		return
	}
	so, _, _, err := w.dk.Run(ctx, c.ID, []string{"sh", "-c", containerProbe(dockerMounted)}, "", nil, nil)
	if err != nil {
		return
	}
	if out := strings.TrimSpace(so); out != "" {
		add("agent.probe."+id, "Agent cannot reach host resources", "fail", "Found inside agent container: "+strings.ReplaceAll(out, "\n", ", "), false)
	} else {
		add("agent.probe."+id, "Agent cannot reach host resources", "pass", "No host home, rootful Docker socket or host credentials visible inside the container.", false)
	}
}

// containerProbe lists host resources visible inside an agent container.
//
// Docker sockets are judged by the daemon behind them, not by path: when
// Docker access is allowed, the worker's rootless socket is mounted at
// /var/run/docker.sock, which is also /run/docker.sock wherever /var/run links
// to /run. A socket is reported when Docker access is not allowed at all, or
// when the daemon answering on it is not rootless. (If the image has no Docker
// CLI, the mount check above already verified the socket's source.)
func containerProbe(dockerAllowed bool) string {
	allowed := "0"
	if dockerAllowed {
		allowed = "1"
	}
	return `for p in /var/run/docker.sock.host /host /mnt/c /tmp/.X11-unix /run/user; do [ -e "$p" ] && echo "exists:$p"; done; ` +
		`for p in /var/run/docker.sock /run/docker.sock; do [ -S "$p" ] || continue; ` +
		`if [ ` + allowed + ` = 0 ]; then echo "docker-socket:$p"; continue; fi; ` +
		`command -v docker >/dev/null 2>&1 || continue; ` +
		`o=$(DOCKER_HOST="unix://$p" docker info --format '{{.SecurityOptions}}' 2>/dev/null) || continue; ` +
		`case "$o" in *rootless*) ;; *) echo "rootful-socket:$p" ;; esac; done; ` +
		`env | grep -E '^(SSH_AUTH_SOCK|DISPLAY|WAYLAND_DISPLAY|DBUS_SESSION_BUS_ADDRESS|AWS_|GOOGLE_|AZURE_|GH_TOKEN|GITHUB_TOKEN)=' | cut -d= -f1`
}

// ownSessionBus reports whether a D-Bus address is the given user's own
// systemd user bus (set for every user service), as opposed to a forwarded
// desktop session bus.
func ownSessionBus(addr string, uid int) bool {
	return addr == fmt.Sprintf("unix:path=/run/user/%d/bus", uid)
}

func isWSL() bool {
	b, err := os.ReadFile("/proc/sys/kernel/osrelease")
	return err == nil && strings.Contains(strings.ToLower(string(b)), "microsoft")
}

func unwrapErr(err error) error {
	if oe, ok := err.(*net.OpError); ok {
		if se, ok := oe.Err.(*os.SyscallError); ok {
			return se.Err
		}
		return oe.Err
	}
	return err
}

func shortErr(err error) string {
	return unwrapErr(err).Error()
}

func groupName(gid int) string {
	g, err := user.LookupGroupId(fmt.Sprint(gid))
	if err != nil {
		return ""
	}
	return g.Name
}
