package linux

import (
	"context"
	"fmt"
	"strings"

	"agentws/internal/provisioning"
	"agentws/internal/provisioning/state"
	"agentws/pkg/provision"
)

// Linger keeps the worker's systemd user manager running without a login.
type Linger struct{}

func (Linger) ID() string    { return "linger" }
func (Linger) Title() string { return "Persistent user services for the worker" }

func (Linger) Plan(_ context.Context, env *provisioning.Env) (provision.PlannedStep, error) {
	if _, err := env.Sys.Stat("/var/lib/systemd/linger/" + env.Opts.WorkerUser); err == nil {
		return provision.PlannedStep{Action: provision.ActionNone}, nil
	}
	return provision.PlannedStep{Action: provision.ActionCreate, Privileged: true, Changes: []string{"loginctl enable-linger " + env.Opts.WorkerUser}}, nil
}

func (Linger) Apply(ctx context.Context, env *provisioning.Env) error {
	_, err := run(ctx, env, "loginctl", "enable-linger", env.Opts.WorkerUser)
	return err
}

func (Linger) Uninstall(ctx context.Context, env *provisioning.Env, _ state.Entry) error {
	_, err := run(ctx, env, "loginctl", "disable-linger", env.Opts.WorkerUser)
	return err
}

const delegateContent = `# Installed by Agent Workspace: lets rootless Docker enforce CPU, memory and
# process limits for user services.
[Service]
Delegate=cpu cpuset io memory pids
`

// CgroupDelegation enables cgroup v2 controller delegation for user managers.
type CgroupDelegation struct{}

func (CgroupDelegation) ID() string    { return "cgroup-delegation" }
func (CgroupDelegation) Title() string { return "Resource limit delegation (cgroup v2)" }

func (CgroupDelegation) Plan(_ context.Context, env *provisioning.Env) (provision.PlannedStep, error) {
	if exists, eq := fileEquals(env, DelegateConf, delegateContent); eq {
		return provision.PlannedStep{Action: provision.ActionNone}, nil
	} else if exists {
		return provision.PlannedStep{Action: provision.ActionModify, Privileged: true, Changes: []string{"update " + DelegateConf}}, nil
	}
	return provision.PlannedStep{Action: provision.ActionCreate, Privileged: true, Changes: []string{"write " + DelegateConf, "systemctl daemon-reload"}}, nil
}

func (CgroupDelegation) Apply(ctx context.Context, env *provisioning.Env) error {
	if err := env.Sys.MkdirAll("/etc/systemd/system/user@.service.d", 0o755); err != nil {
		return err
	}
	if err := env.Sys.WriteFile(DelegateConf, []byte(delegateContent), 0o644); err != nil {
		return err
	}
	_, err := run(ctx, env, "systemctl", "daemon-reload")
	return err
}

func (CgroupDelegation) Uninstall(ctx context.Context, env *provisioning.Env, _ state.Entry) error {
	if err := env.Sys.Remove(DelegateConf); err != nil {
		return err
	}
	_, err := run(ctx, env, "systemctl", "daemon-reload")
	return err
}

// RootlessDocker sets up (or adopts) the worker's own rootless daemon. The
// system Docker daemon and other users' daemons are never touched.
type RootlessDocker struct{}

func (RootlessDocker) ID() string    { return "rootless-docker" }
func (RootlessDocker) Title() string { return "Dedicated rootless Docker daemon" }

func rootlessActive(ctx context.Context, env *provisioning.Env) (bool, string) {
	if out, err := userCtl(ctx, env, "is-active", "docker.service"); err != nil || strings.TrimSpace(out.Stdout) != "active" {
		return false, "not running"
	}
	out, err := dockerAs(ctx, env, "info", "--format", "{{json .SecurityOptions}}")
	if err != nil {
		return false, "daemon not reachable"
	}
	if !strings.Contains(out.Stdout, "rootless") {
		return false, "daemon at the worker's socket is not rootless"
	}
	return true, ""
}

func (RootlessDocker) Plan(ctx context.Context, env *provisioning.Env) (provision.PlannedStep, error) {
	if _, err := worker(env); err != nil {
		return provision.PlannedStep{Action: provision.ActionCreate, Privileged: true, Changes: []string{"install rootless Docker for " + env.Opts.WorkerUser}}, nil
	}
	if p, unknown := needsRoot(env); unknown {
		return p, nil
	}
	if ok, why := rootlessActive(ctx, env); ok {
		return provision.PlannedStep{Action: provision.ActionAdopt, Preexisting: true, Detail: "rootless daemon running"}, nil
	} else if strings.Contains(why, "not rootless") {
		return provision.PlannedStep{Action: provision.ActionManual, Detail: "the worker's Docker socket serves a rootful daemon; this is never reconfigured automatically"}, nil
	}
	switch rootlessMethod(env) {
	case "units":
		return provision.PlannedStep{Action: provision.ActionCreate, Privileged: true,
			Changes: []string{"enable the packaged rootless docker.socket/docker.service for " + env.Opts.WorkerUser}}, nil
	case "setuptool":
		return provision.PlannedStep{Action: provision.ActionCreate, Privileged: true,
			Changes: []string{"dockerd-rootless-setuptool.sh install (as " + env.Opts.WorkerUser + ")", "enable docker.service in the worker's user manager"}}, nil
	}
	return provision.PlannedStep{Action: provision.ActionManual, Detail: "rootless Docker tools are not installed yet (packages step)"}, nil
}

// rootlessMethod: Arch's docker-rootless-extras ships user units; Docker's
// Debian packages ship dockerd-rootless-setuptool.sh.
func rootlessMethod(env *provisioning.Env) string {
	if _, err := env.Sys.Stat("/usr/lib/systemd/user/docker.service"); err == nil {
		if _, err := env.Sys.LookPath("dockerd-rootless.sh"); err == nil {
			return "units"
		}
	}
	if _, err := env.Sys.LookPath("dockerd-rootless-setuptool.sh"); err == nil {
		return "setuptool"
	}
	return ""
}

func (RootlessDocker) Apply(ctx context.Context, env *provisioning.Env) error {
	if _, err := userCtl(ctx, env, "start", "default.target"); err != nil {
		env.Log("starting the worker's user manager: %v", err)
	}
	u, err := worker(env)
	if err != nil {
		return err
	}
	if rootlessMethod(env) == "setuptool" {
		out, err := runAs(ctx, env, u.Name, "dockerd-rootless-setuptool.sh", "install", "--skip-iptables")
		env.Log("%s", strings.TrimSpace(out.Stdout))
		if err != nil {
			return fmt.Errorf("rootless setup failed: %w", err)
		}
	}
	_, err = userCtl(ctx, env, "enable", "--now", "docker.socket", "docker.service")
	return err
}

func (RootlessDocker) Uninstall(ctx context.Context, env *provisioning.Env, _ state.Entry) error {
	// Disables the daemon; images and volumes (including logins) are kept.
	_, err := userCtl(ctx, env, "disable", "--now", "docker.service")
	return err
}

// AuthVolume creates or adopts the persistent authentication volume.
type AuthVolume struct{}

func (AuthVolume) ID() string    { return "auth-volume" }
func (AuthVolume) Title() string { return "Persistent agent authentication volume" }

func (AuthVolume) Plan(ctx context.Context, env *provisioning.Env) (provision.PlannedStep, error) {
	if p, unknown := needsRoot(env); unknown {
		return p, nil
	}
	if _, err := dockerAs(ctx, env, "volume", "inspect", env.Opts.AuthVolume); err == nil {
		return provision.PlannedStep{Action: provision.ActionAdopt, Preexisting: true, Detail: "volume " + env.Opts.AuthVolume}, nil
	}
	return provision.PlannedStep{Action: provision.ActionCreate, Changes: []string{"docker volume create " + env.Opts.AuthVolume}}, nil
}

func (AuthVolume) Apply(ctx context.Context, env *provisioning.Env) error {
	_, err := dockerAs(ctx, env, "volume", "create", "--label", "aw.managed=1", env.Opts.AuthVolume)
	return err
}

func (AuthVolume) Uninstall(ctx context.Context, env *provisioning.Env, _ state.Entry) error {
	if !env.Opts.DeleteData {
		return provisioning.ErrPreserved
	}
	_, err := dockerAs(ctx, env, "volume", "rm", env.Opts.AuthVolume)
	return err
}

// AgentImage builds the pinned base agent image through the worker.
type AgentImage struct{ Template, Image string }

func (s AgentImage) ID() string    { return "agent-image" }
func (s AgentImage) Title() string { return "Pinned agent image (" + s.Image + ")" }

func (s AgentImage) Plan(ctx context.Context, env *provisioning.Env) (provision.PlannedStep, error) {
	if p, unknown := needsRoot(env); unknown {
		return p, nil
	}
	if _, err := dockerAs(ctx, env, "image", "inspect", s.Image); err == nil {
		return provision.PlannedStep{Action: provision.ActionNone}, nil
	}
	return provision.PlannedStep{Action: provision.ActionCreate, Changes: []string{"build " + s.Image + " (several minutes)"}}, nil
}

func (s AgentImage) Apply(ctx context.Context, env *provisioning.Env) error {
	u, err := worker(env)
	if err != nil {
		return err
	}
	out, err := env.Sys.Run(ctx, systemCommand(workerBinary(env), []string{"template", "build", s.Template}, u.Name, dockerHost(u)))
	env.Log("%s", lastLines(out.Stdout+out.Stderr, 20))
	return err
}

func lastLines(s string, n int) string {
	l := strings.Split(strings.TrimSpace(s), "\n")
	if len(l) > n {
		l = l[len(l)-n:]
	}
	return strings.Join(l, "\n")
}
