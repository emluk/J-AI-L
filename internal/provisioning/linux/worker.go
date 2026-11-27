package linux

import (
	"context"
	"fmt"
	"strings"

	"agentws/internal/provisioning"
	"agentws/internal/provisioning/state"
	"agentws/internal/provisioning/system"
	"agentws/pkg/provision"
)

func systemCommand(prog string, args []string, user, host string) system.Command {
	return system.Command{Path: prog, Args: args, User: user, Env: []string{"DOCKER_HOST=" + host}}
}

// WorkerBinary verifies the worker binary is installed in a trusted,
// root-owned location. The provisioner never installs binaries from
// user-writable directories.
type WorkerBinary struct{}

func (WorkerBinary) ID() string    { return "worker-binary" }
func (WorkerBinary) Title() string { return "Worker binary in a trusted location" }

func (WorkerBinary) Plan(_ context.Context, env *provisioning.Env) (provision.PlannedStep, error) {
	p := workerBinary(env)
	fi, err := env.Sys.Stat(p)
	if err != nil {
		return provision.PlannedStep{Action: provision.ActionManual, Detail: p + " is missing; install the agent-workspace package"}, nil
	}
	if fi.UID != 0 || fi.Mode.Perm()&0o022 != 0 {
		return provision.PlannedStep{Action: provision.ActionManual, Detail: p + " must be owned by root and not writable by others"}, nil
	}
	return provision.PlannedStep{Action: provision.ActionNone, Detail: p}, nil
}

func (WorkerBinary) Apply(context.Context, *provisioning.Env) error { return nil }

// WorkerConfig writes the worker's environment file and the socket directory
// definition. Socket access for the desktop user is granted by a default ACL
// on the socket directory plus the worker's peer-UID allow-list, so no group
// membership (and no re-login) is needed.
type WorkerConfig struct{}

func (WorkerConfig) ID() string    { return "worker-config" }
func (WorkerConfig) Title() string { return "Worker configuration and restricted socket" }

func (WorkerConfig) files(env *provisioning.Env) (string, string, error) {
	d, err := env.Sys.LookupUser(env.Opts.DesktopUser)
	if err != nil {
		return "", "", err
	}
	envFile := strings.Join([]string{
		"# Managed by Agent Workspace provisioning.",
		"AW_ROOT=" + env.Opts.WorkspaceRoot,
		"AW_WORKER_SOCKET=" + SocketPath,
		"AW_SOCKET_MODE=0660",
		fmt.Sprintf("AW_ALLOW_UIDS=%d", d.UID),
		"AW_SHARED_AUTH_VOLUME=" + env.Opts.AuthVolume,
		"AW_AUTH_VOLUME_LAYOUT=" + authLayout(env),
	}, "\n") + "\n"
	tmpfiles := fmt.Sprintf("# Managed by Agent Workspace provisioning.\nd %s 0750 %s %s -\na+ %s - - - - u:%s:rx,d:u:%s:rw\n",
		SocketDir, env.Opts.WorkerUser, env.Opts.WorkerUser, SocketDir, env.Opts.DesktopUser, env.Opts.DesktopUser)
	return envFile, tmpfiles, nil
}

func authLayout(env *provisioning.Env) string {
	if l := env.Values["authLayout"]; l != "" {
		return l
	}
	return "config"
}

func (s WorkerConfig) Plan(_ context.Context, env *provisioning.Env) (provision.PlannedStep, error) {
	envFile, tmpfiles, err := s.files(env)
	if err != nil {
		return provision.PlannedStep{}, err
	}
	env.Values["socket"] = SocketPath
	e1, eq1 := fileEquals(env, WorkerEnvFile, envFile)
	e2, eq2 := fileEquals(env, TmpfilesConf, tmpfiles)
	switch {
	case eq1 && eq2:
		return provision.PlannedStep{Action: provision.ActionNone}, nil
	case e1 || e2:
		return provision.PlannedStep{Action: provision.ActionModify, Privileged: true, Changes: []string{"update " + WorkerEnvFile + " and " + TmpfilesConf}}, nil
	}
	return provision.PlannedStep{Action: provision.ActionCreate, Privileged: true,
		Changes: []string{"write " + WorkerEnvFile, "write " + TmpfilesConf + " (socket directory " + SocketDir + ", access for " + env.Opts.DesktopUser + " only)"}}, nil
}

func (s WorkerConfig) Apply(ctx context.Context, env *provisioning.Env) error {
	envFile, tmpfiles, err := s.files(env)
	if err != nil {
		return err
	}
	if err := env.Sys.MkdirAll(ConfigDir, 0o755); err != nil {
		return err
	}
	if err := env.Sys.WriteFile(WorkerEnvFile, []byte(envFile), 0o644); err != nil {
		return err
	}
	if err := env.Sys.WriteFile(TmpfilesConf, []byte(tmpfiles), 0o644); err != nil {
		return err
	}
	_, err = run(ctx, env, "systemd-tmpfiles", "--create", TmpfilesConf)
	return err
}

func (WorkerConfig) Uninstall(_ context.Context, env *provisioning.Env, _ state.Entry) error {
	env.Sys.Remove(TmpfilesConf)
	return env.Sys.Remove(WorkerEnvFile)
}

// WorkerService installs and starts the worker as a user service of the
// worker account. It does not depend on interactive shell startup files.
type WorkerService struct{}

func (WorkerService) ID() string    { return "worker-service" }
func (WorkerService) Title() string { return "Worker service" }

func serviceUnit(bin string) string {
	return `# Managed by Agent Workspace provisioning.
[Unit]
Description=Agent Workspace worker
After=docker.service
Wants=docker.service

[Service]
Type=simple
EnvironmentFile=` + WorkerEnvFile + `
Environment=DOCKER_HOST=unix://%t/docker.sock
WorkingDirectory=%h
ExecStart=` + bin + ` serve --log %h/.local/state/agentws/worker.log
Restart=on-failure
RestartSec=3
NoNewPrivileges=yes
UMask=0007

[Install]
WantedBy=default.target
`
}

func unitPath(u *system.User) string { return u.Home + "/.config/systemd/user/" + ServiceName }

func (WorkerService) Plan(ctx context.Context, env *provisioning.Env) (provision.PlannedStep, error) {
	u, err := worker(env)
	if err != nil {
		return provision.PlannedStep{Action: provision.ActionCreate, Privileged: true, Changes: []string{"install " + ServiceName}}, nil
	}
	if p, unknown := needsRoot(env); unknown {
		return p, nil
	}
	_, eq := fileEquals(env, unitPath(u), serviceUnit(workerBinary(env)))
	out, _ := userCtl(ctx, env, "is-active", ServiceName)
	if eq && strings.TrimSpace(out.Stdout) == "active" {
		return provision.PlannedStep{Action: provision.ActionNone}, nil
	}
	return provision.PlannedStep{Action: provision.ActionCreate, Privileged: true,
		Changes: []string{"install " + unitPath(u), "enable and start " + ServiceName + " for " + u.Name}}, nil
}

func (WorkerService) Apply(ctx context.Context, env *provisioning.Env) error {
	u, err := worker(env)
	if err != nil {
		return err
	}
	dirs := []string{u.Home + "/.config", u.Home + "/.config/systemd", u.Home + "/.config/systemd/user", u.Home + "/.local", u.Home + "/.local/state", u.Home + "/.local/state/agentws"}
	for _, d := range dirs {
		if err := env.Sys.MkdirAll(d, 0o750); err != nil {
			return err
		}
		env.Sys.Chown(d, u.UID, u.GID)
	}
	if err := env.Sys.WriteFile(unitPath(u), []byte(serviceUnit(workerBinary(env))), 0o644); err != nil {
		return err
	}
	env.Sys.Chown(unitPath(u), u.UID, u.GID)
	if _, err := userCtl(ctx, env, "daemon-reload"); err != nil {
		return err
	}
	if _, err := userCtl(ctx, env, "enable", ServiceName); err != nil {
		return err
	}
	_, err = userCtl(ctx, env, "restart", ServiceName)
	return err
}

func (WorkerService) Uninstall(ctx context.Context, env *provisioning.Env, _ state.Entry) error {
	u, err := worker(env)
	if err != nil {
		return nil
	}
	userCtl(ctx, env, "disable", "--now", ServiceName)
	return env.Sys.Remove(unitPath(u))
}

// Launcher reports an existing sandbox launcher; its conventions
// (PROJECT_PATH, AI_NETWORK, claude-home) are supported by the worker.
type Launcher struct{}

func (Launcher) ID() string    { return "launcher" }
func (Launcher) Title() string { return "Existing launcher compatibility" }

func (Launcher) Plan(_ context.Context, env *provisioning.Env) (provision.PlannedStep, error) {
	u, err := env.Sys.LookupUser(env.Opts.WorkerUser)
	if err != nil {
		return provision.PlannedStep{Action: provision.ActionNone, Detail: "no existing launcher"}, nil
	}
	if p, unknown := needsRoot(env); unknown {
		return p, nil
	}
	for _, p := range []string{u.Home + "/.local/bin/ai", u.Home + "/bin/ai", "/usr/local/bin/ai"} {
		if _, err := env.Sys.Stat(p); err == nil {
			return provision.PlannedStep{Action: provision.ActionAdopt, Preexisting: true,
				Detail: "found " + p + "; it keeps working alongside the worker (PROJECT_PATH, AI_NETWORK and the " + env.Opts.AuthVolume + " volume are shared)"}, nil
		}
	}
	return provision.PlannedStep{Action: provision.ActionNone, Detail: "no existing launcher"}, nil
}

func (Launcher) Apply(context.Context, *provisioning.Env) error { return nil }

// Steps returns the shared Linux steps in order, after platform package steps.
func Steps(baseTemplate, baseImage string) []provisioning.Step {
	return []provisioning.Step{
		Account{}, SubIDs{}, HomeIsolation{}, Linger{}, CgroupDelegation{}, RootlessDocker{},
		WorkspaceRoot{}, WorkerBinary{}, WorkerConfig{}, WorkerService{}, AuthVolume{},
		AgentImage{Template: baseTemplate, Image: baseImage}, Launcher{},
	}
}
