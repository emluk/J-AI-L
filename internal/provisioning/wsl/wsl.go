// Package wsl provisions a dedicated WSL2 distribution on Windows. Existing
// distributions and Docker Desktop are never modified. Windows drives and
// Windows executable interop are disabled before anything else runs in it.
package wsl

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
	"unicode/utf16"

	"agentws/internal/provisioning"
	"agentws/internal/provisioning/guest"
	"agentws/internal/provisioning/state"
	"agentws/internal/provisioning/system"
	"agentws/pkg/provision"
)

const Distro = "AgentWorkspace"

// WSLConf hardens the distribution: no Windows drive automount, no Windows
// executable interop or PATH, systemd for the worker's user services.
const WSLConf = `# Managed by Agent Workspace.
[automount]
enabled = false
mountFsTab = false

[interop]
enabled = false
appendWindowsPath = false

[boot]
systemd = true
`

var guestUser = regexp.MustCompile(`[^a-z0-9_-]+`)

// GuestDesktopUser derives the in-distribution account the desktop connects as.
func GuestDesktopUser(windowsUser string) string {
	u := strings.Trim(guestUser.ReplaceAllString(strings.ToLower(windowsUser), "-"), "-")
	if u == "" || u == "claude" || u == "root" {
		u = "desktop"
	}
	if len(u) > 30 {
		u = u[:30]
	}
	return u
}

// decodeWSL decodes wsl.exe output, which is UTF-16LE on most Windows versions.
func decodeWSL(s string) string {
	b := []byte(s)
	if len(b) >= 2 && len(b)%2 == 0 && b[1] == 0 {
		u := make([]uint16, len(b)/2)
		for i := range u {
			u[i] = uint16(b[2*i]) | uint16(b[2*i+1])<<8
		}
		return string(utf16.Decode(u))
	}
	return s
}

func wslexe(ctx context.Context, env *provisioning.Env, stdin []byte, args ...string) (system.Output, error) {
	out, err := env.Sys.Run(ctx, system.Command{Path: "wsl.exe", Args: args, Stdin: stdin})
	out.Stdout, out.Stderr = decodeWSL(out.Stdout), decodeWSL(out.Stderr)
	return out, err
}

func distros(ctx context.Context, env *provisioning.Env) ([]string, error) {
	out, err := wslexe(ctx, env, nil, "--list", "--quiet")
	if err != nil {
		return nil, err
	}
	var l []string
	for _, line := range strings.Split(out.Stdout, "\n") {
		if s := strings.TrimSpace(strings.Trim(line, "\x00\r")); s != "" {
			l = append(l, s)
		}
	}
	return l, nil
}

// Shell runs commands as root inside the distribution.
type Shell struct{ Env *provisioning.Env }

func (s Shell) Run(ctx context.Context, stdin []byte, args ...string) (system.Output, error) {
	return s.Env.Sys.Run(ctx, system.Command{Path: "wsl.exe", Args: append([]string{"-d", Distro, "-u", "root", "--exec"}, args...), Stdin: stdin})
}

// Prerequisites checks that WSL2 is installed and usable.
type Prerequisites struct{}

func (Prerequisites) ID() string    { return "wsl-prerequisites" }
func (Prerequisites) Title() string { return "WSL2 available" }

func (Prerequisites) Plan(ctx context.Context, env *provisioning.Env) (provision.PlannedStep, error) {
	if _, err := env.Sys.LookPath("wsl.exe"); err != nil {
		return provision.PlannedStep{Action: provision.ActionManual, Detail: "WSL is not installed. Approve installing it (requires administrator rights and a restart), then resume setup."}, nil
	}
	if _, err := wslexe(ctx, env, nil, "--status"); err != nil {
		return provision.PlannedStep{Action: provision.ActionManual, Detail: "WSL is not ready (virtualization disabled or a restart is pending)."}, nil
	}
	return provision.PlannedStep{Action: provision.ActionNone}, nil
}

func (Prerequisites) Apply(context.Context, *provisioning.Env) error { return nil }

// Distribution imports the dedicated distribution from a verified image.
type Distribution struct{ DataDir string }

func (Distribution) ID() string    { return "wsl-distribution" }
func (Distribution) Title() string { return "Dedicated WSL2 distribution " + Distro }

func (s Distribution) Plan(ctx context.Context, env *provisioning.Env) (provision.PlannedStep, error) {
	l, err := distros(ctx, env)
	if err != nil {
		return provision.PlannedStep{}, err
	}
	for _, d := range l {
		if d == Distro {
			return provision.PlannedStep{Action: provision.ActionAdopt, Preexisting: env.Journal.Get("wsl-distribution") == nil, Detail: "existing " + Distro}, nil
		}
	}
	if env.Opts.ImageURL == "" || len(env.Opts.ImageSHA256) != 64 {
		return provision.PlannedStep{Action: provision.ActionManual, Detail: "a verified distribution image (URL and SHA-256) is required"}, nil
	}
	return provision.PlannedStep{Action: provision.ActionCreate, Changes: []string{"download " + env.Opts.ImageURL + " (sha256 " + env.Opts.ImageSHA256 + ")",
		"wsl --import " + Distro + " " + s.DataDir}}, nil
}

func (s Distribution) Apply(ctx context.Context, env *provisioning.Env) error {
	img := filepath.Join(s.DataDir, "rootfs.tar")
	if err := download(ctx, env, env.Opts.ImageURL, img, env.Opts.ImageSHA256); err != nil {
		return err
	}
	_, err := wslexe(ctx, env, nil, "--import", Distro, filepath.Join(s.DataDir, "disk"), img, "--version", "2")
	env.Sys.Remove(img)
	return err
}

func (Distribution) Uninstall(ctx context.Context, env *provisioning.Env, _ state.Entry) error {
	if !env.Opts.DeleteData {
		return provisioning.ErrPreserved
	}
	_, err := wslexe(ctx, env, nil, "--unregister", Distro)
	return err
}

// download fetches a file and verifies its digest before it is used.
func download(ctx context.Context, env *provisioning.Env, url, dst, sha string) error {
	if !strings.HasPrefix(url, "https://") {
		return errors.New("images must be downloaded over https")
	}
	if err := env.Sys.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		return err
	}
	if _, err := env.Sys.Run(ctx, system.Command{Path: "curl.exe", Args: []string{"-fsSL", "-o", dst, url}}); err != nil {
		return err
	}
	b, err := env.Sys.ReadFile(dst)
	if err != nil {
		return err
	}
	if got := system.SHA256(b); !strings.EqualFold(got, sha) {
		env.Sys.Remove(dst)
		return fmt.Errorf("image digest %s does not match the pinned %s", got, sha)
	}
	return nil
}

// Hardening writes wsl.conf and restarts the distribution.
type Hardening struct{}

func (Hardening) ID() string    { return "wsl-hardening" }
func (Hardening) Title() string { return "Disable Windows drives and interop" }

func (Hardening) Plan(ctx context.Context, env *provisioning.Env) (provision.PlannedStep, error) {
	sh := Shell{Env: env}
	out, err := sh.Run(ctx, nil, "cat", "/etc/wsl.conf")
	if err == nil && strings.TrimSpace(out.Stdout) == strings.TrimSpace(WSLConf) {
		if _, err := sh.Run(ctx, nil, "test", "-e", "/proc/sys/fs/binfmt_misc/WSLInterop"); err != nil {
			return provision.PlannedStep{Action: provision.ActionNone}, nil
		}
	}
	return provision.PlannedStep{Action: provision.ActionModify, Changes: []string{"write /etc/wsl.conf (automount, interop and Windows PATH disabled; systemd enabled)", "restart " + Distro}}, nil
}

func (Hardening) Apply(ctx context.Context, env *provisioning.Env) error {
	sh := Shell{Env: env}
	if _, err := sh.Run(ctx, []byte(WSLConf), "sh", "-c", "cat > /etc/wsl.conf"); err != nil {
		return err
	}
	_, err := wslexe(ctx, env, nil, "--terminate", Distro)
	return err
}

// Steps returns the Windows host plan.
func Steps(env *provisioning.Env, dataDir, guestWorker, guestProvisioner, windowsUser string) []provisioning.Step {
	sh := Shell{Env: env}
	return []provisioning.Step{
		Prerequisites{}, Distribution{DataDir: dataDir}, Hardening{},
		guest.CopyBinaries{Shell: sh, Worker: guestWorker, Provisnr: guestProvisioner},
		guest.Install{Shell: sh, GuestOptions: func(e *provisioning.Env) provision.Options {
			o := e.Opts
			o.DesktopUser = GuestDesktopUser(windowsUser)
			o.Approvals = append(o.Approvals, "packages")
			e.Values["wslUser"] = o.DesktopUser
			return o
		}},
	}
}
