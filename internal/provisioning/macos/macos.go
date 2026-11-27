// Package macos provisions a dedicated Lima Linux VM on macOS (Apple
// Virtualization on Apple Silicon, QEMU on Intel). The VM has no host mounts,
// no SSH agent forwarding and no automatic port forwarding; projects live on
// the guest disk. Docker Desktop and unrelated VMs are never touched.
package macos

import (
	"context"
	"fmt"
	"regexp"
	"strings"

	"agentws/internal/provisioning"
	"agentws/internal/provisioning/guest"
	"agentws/internal/provisioning/state"
	"agentws/internal/provisioning/system"
	"agentws/pkg/provision"
)

const Instance = "agent-workspace"

// LimaConfig renders the VM definition. Mounts, agent forwarding and port
// forwarding are disabled explicitly; only approved previews are forwarded
// later through the worker transport.
func LimaConfig(arch, imageURL, sha string, cpus, memGiB, diskGiB int) string {
	vmType, limaArch := "vz", "aarch64"
	if arch == "amd64" {
		vmType, limaArch = "qemu", "x86_64"
	}
	return fmt.Sprintf(`# Managed by Agent Workspace.
vmType: %s
arch: %s
images:
  - location: %q
    arch: %s
    digest: "sha256:%s"
cpus: %d
memory: "%dGiB"
disk: "%dGiB"
mounts: []
mountType: null
ssh:
  localPort: 0
  loadDotSSHPubKeys: false
  forwardAgent: false
  forwardX11: false
containerd:
  system: false
  user: false
portForwards:
  - guestPortRange: [1, 65535]
    ignore: true
hostResolver:
  enabled: true
`, vmType, limaArch, imageURL, limaArch, sha, cpus, memGiB, diskGiB)
}

type Lima struct {
	Env     *provisioning.Env
	Limactl string
}

func (l Lima) run(ctx context.Context, stdin []byte, args ...string) (system.Output, error) {
	return l.Env.Sys.Run(ctx, system.Command{Path: l.Limactl, Args: args, Stdin: stdin})
}

// Run implements guest.Shell (root inside the VM).
func (l Lima) Run(ctx context.Context, stdin []byte, args ...string) (system.Output, error) {
	return l.run(ctx, stdin, append([]string{"shell", Instance, "sudo", "--non-interactive", "--"}, args...)...)
}

// Prerequisites checks hardware virtualization and the bundled limactl.
type Prerequisites struct{ Lima Lima }

func (Prerequisites) ID() string    { return "macos-prerequisites" }
func (Prerequisites) Title() string { return "Virtualization available" }

func (s Prerequisites) Plan(ctx context.Context, env *provisioning.Env) (provision.PlannedStep, error) {
	if out, err := env.Sys.Run(ctx, system.Command{Path: "sysctl", Args: []string{"-n", "kern.hv_support"}}); err != nil || strings.TrimSpace(out.Stdout) != "1" {
		return provision.PlannedStep{Action: provision.ActionManual, Detail: "hardware virtualization is unavailable; use a remote worker instead"}, nil
	}
	if fi, err := env.Sys.Stat(s.Lima.Limactl); err != nil || fi.Mode.Perm()&0o022 != 0 {
		return provision.PlannedStep{Action: provision.ActionManual, Detail: "the bundled limactl is missing or writable by others; reinstall the application"}, nil
	}
	return provision.PlannedStep{Action: provision.ActionNone}, nil
}

func (Prerequisites) Apply(context.Context, *provisioning.Env) error { return nil }

// VM creates (or adopts) and starts the dedicated VM.
type VM struct{ Lima Lima }

func (VM) ID() string    { return "macos-vm" }
func (VM) Title() string { return "Dedicated Linux VM " + Instance }

func (s VM) status(ctx context.Context) string {
	out, err := s.Lima.run(ctx, nil, "list", "--format", "{{.Status}}", Instance)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(out.Stdout)
}

func (s VM) Plan(ctx context.Context, env *provisioning.Env) (provision.PlannedStep, error) {
	switch st := s.status(ctx); st {
	case "Running":
		return provision.PlannedStep{Action: provision.ActionNone}, nil
	case "Stopped":
		return provision.PlannedStep{Action: provision.ActionModify, Changes: []string{"start VM " + Instance}}, nil
	}
	if env.Opts.ImageURL == "" || len(env.Opts.ImageSHA256) != 64 {
		return provision.PlannedStep{Action: provision.ActionManual, Detail: "a verified VM image (URL and SHA-256) for " + env.Sys.Arch() + " is required"}, nil
	}
	return provision.PlannedStep{Action: provision.ActionCreate, Changes: []string{
		fmt.Sprintf("create VM %s (%s, %d CPUs, %d GiB RAM, %d GiB disk; no host mounts, no port forwarding)", Instance, env.Sys.Arch(), cpus(env), mem(env), disk(env)),
		"start VM"}}, nil
}

func cpus(env *provisioning.Env) int { return max(env.Opts.VMCPUs, 4) }
func mem(env *provisioning.Env) int  { return max(env.Opts.VMMemoryGiB, 8) }
func disk(env *provisioning.Env) int { return max(env.Opts.VMDiskGiB, 64) }

func (s VM) Apply(ctx context.Context, env *provisioning.Env) error {
	if s.status(ctx) == "" {
		cfg := LimaConfig(env.Sys.Arch(), env.Opts.ImageURL, env.Opts.ImageSHA256, cpus(env), mem(env), disk(env))
		if _, err := s.Lima.run(ctx, []byte(cfg), "create", "--tty=false", "--name", Instance, "-"); err != nil {
			return err
		}
	}
	_, err := s.Lima.run(ctx, nil, "start", "--tty=false", Instance)
	return err
}

func (s VM) Uninstall(ctx context.Context, env *provisioning.Env, _ state.Entry) error {
	if _, err := s.Lima.run(ctx, nil, "stop", Instance); err != nil {
		env.Log("stopping VM: %v", err)
	}
	if !env.Opts.DeleteData {
		return provisioning.ErrPreserved // VM disk with projects and logins kept
	}
	_, err := s.Lima.run(ctx, nil, "delete", "--force", Instance)
	return err
}

var fingerprint = regexp.MustCompile(`SHA256:[A-Za-z0-9+/=]+`)

// HostKey records the VM's SSH host key fingerprint for transport pinning.
type HostKey struct{ Lima Lima }

func (HostKey) ID() string    { return "macos-hostkey" }
func (HostKey) Title() string { return "Pin VM identity" }

func (s HostKey) fingerprint(ctx context.Context) (string, error) {
	out, err := s.Lima.Run(ctx, nil, "ssh-keygen", "-lf", "/etc/ssh/ssh_host_ed25519_key.pub")
	if err != nil {
		return "", err
	}
	fp := fingerprint.FindString(out.Stdout)
	if fp == "" {
		return "", fmt.Errorf("no host key fingerprint in %q", out.Stdout)
	}
	return fp, nil
}

func (s HostKey) Plan(ctx context.Context, env *provisioning.Env) (provision.PlannedStep, error) {
	fp, err := s.fingerprint(ctx)
	if err != nil {
		return provision.PlannedStep{Action: provision.ActionCreate, Changes: []string{"record the VM host key"}}, nil
	}
	env.Values["hostKeySha256"] = fp
	return provision.PlannedStep{Action: provision.ActionNone, Detail: fp}, nil
}

func (s HostKey) Apply(ctx context.Context, env *provisioning.Env) error {
	fp, err := s.fingerprint(ctx)
	env.Values["hostKeySha256"] = fp
	return err
}

// Steps returns the macOS host plan.
func Steps(env *provisioning.Env, limactl, guestWorker, guestProvisioner, macUser string) []provisioning.Step {
	l := Lima{Env: env, Limactl: limactl}
	return []provisioning.Step{
		Prerequisites{Lima: l}, VM{Lima: l},
		guest.CopyBinaries{Shell: l, Worker: guestWorker, Provisnr: guestProvisioner},
		guest.Install{Shell: l, GuestOptions: func(e *provisioning.Env) provision.Options {
			o := e.Opts
			o.DesktopUser = macUser // Lima creates the host user's account in the guest
			o.Approvals = append(o.Approvals, "packages")
			return o
		}},
		HostKey{Lima: l},
	}
}
