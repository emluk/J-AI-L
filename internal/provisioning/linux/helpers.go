// Package linux contains provisioning steps shared by Linux hosts (Arch) and
// the Linux guests used on Windows (WSL2) and macOS (VM).
package linux

import (
	"context"
	"fmt"
	"strings"

	"agentws/internal/provisioning"
	"agentws/internal/provisioning/system"
	"agentws/pkg/provision"
)

// Paths and names owned by the application.
const (
	ConfigDir        = "/etc/agent-workspace"
	WorkerEnvFile    = ConfigDir + "/worker.env"
	SocketDir        = "/run/agent-workspace"
	SocketPath       = SocketDir + "/worker.sock"
	TmpfilesConf     = "/etc/tmpfiles.d/agent-workspace.conf"
	DelegateConf     = "/etc/systemd/system/user@.service.d/agent-workspace-delegate.conf"
	DefaultWorkerBin = "/usr/lib/agent-workspace/aw-worker"
	ServiceName      = "aw-worker.service"
)

func run(ctx context.Context, env *provisioning.Env, prog string, args ...string) (system.Output, error) {
	return env.Sys.Run(ctx, system.Command{Path: prog, Args: args})
}

func runAs(ctx context.Context, env *provisioning.Env, user, prog string, args ...string) (system.Output, error) {
	return env.Sys.Run(ctx, system.Command{Path: prog, Args: args, User: user})
}

// userCtl runs `systemctl --user` for another user's manager.
func userCtl(ctx context.Context, env *provisioning.Env, args ...string) (system.Output, error) {
	return run(ctx, env, "systemctl", append([]string{"--no-ask-password", "--user", "-M", env.Opts.WorkerUser + "@"}, args...)...)
}

func worker(env *provisioning.Env) (*system.User, error) {
	u, err := env.Sys.LookupUser(env.Opts.WorkerUser)
	if err != nil {
		return nil, fmt.Errorf("worker account %s: %w", env.Opts.WorkerUser, err)
	}
	return u, nil
}

func dockerHost(u *system.User) string { return fmt.Sprintf("unix:///run/user/%d/docker.sock", u.UID) }

// dockerAs runs the docker CLI as the worker against its rootless daemon.
func dockerAs(ctx context.Context, env *provisioning.Env, args ...string) (system.Output, error) {
	u, err := worker(env)
	if err != nil {
		return system.Output{}, err
	}
	return env.Sys.Run(ctx, system.Command{Path: "docker", Args: args, User: u.Name, Env: []string{"DOCKER_HOST=" + dockerHost(u)}})
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

func fileEquals(env *provisioning.Env, path, want string) (exists, equal bool) {
	b, err := env.Sys.ReadFile(path)
	if err != nil {
		return false, false
	}
	return true, strings.TrimSpace(string(b)) == strings.TrimSpace(want)
}

func workerBinary(env *provisioning.Env) string {
	if b := env.Values["workerBinary"]; b != "" {
		return b
	}
	return DefaultWorkerBin
}

// needsRoot reports a step that cannot be inspected without authorization.
func needsRoot(env *provisioning.Env) (provision.PlannedStep, bool) {
	if env.Sys.IsRoot() {
		return provision.PlannedStep{}, false
	}
	return provision.PlannedStep{Action: provision.ActionUnknown, Detail: "inspecting the " + env.Opts.WorkerUser + " account requires authorization"}, true
}
