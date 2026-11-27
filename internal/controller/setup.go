package controller

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"agentws/internal/logs"
	"agentws/internal/provisioning/arch"
	"agentws/internal/transport/macvm"
	"agentws/pkg/provision"
)

// The setup wizard drives the trusted provisioner. The desktop stays
// unprivileged: changes run through OS-native authorization (pkexec on
// Linux) of a fixed, root-owned provisioner binary with options on stdin.

type SetupInfo struct {
	Platform        string            `json:"platform"`
	Provisioner     string            `json:"provisioner"`
	Available       bool              `json:"available"`
	Reason          string            `json:"reason,omitempty"`
	NeedsElevation  bool              `json:"needsElevation"`
	DesktopUser     string            `json:"desktopUser"`
	HasEnvironments bool              `json:"hasEnvironments"`
	Defaults        provision.Options `json:"defaults"`
}

type AURPackage struct {
	File   string `json:"file"`
	SHA256 string `json:"sha256"`
}

type SetupOptions struct {
	WorkerUser    string                `json:"workerUser"`
	WorkspaceRoot string                `json:"workspaceRoot"`
	AuthVolume    string                `json:"authVolume"`
	Approvals     []string              `json:"approvals"`
	AUR           map[string]AURPackage `json:"aur"`
	DeleteAccount bool                  `json:"deleteAccount"`
	DeleteData    bool                  `json:"deleteData"`
	ImageURL      string                `json:"imageUrl"`
	ImageSHA256   string                `json:"imageSha256"`
}

func platform() string {
	switch runtime.GOOS {
	case "windows":
		return "wsl"
	case "darwin":
		return "macos"
	}
	if _, err := os.Stat("/etc/arch-release"); err == nil {
		return "arch"
	}
	return "linux"
}

// provisionerPath returns the trusted provisioner binary.
func provisionerPath() string {
	if runtime.GOOS == "linux" {
		if p := os.Getenv("AW_PROVISIONER"); p != "" && filepath.IsAbs(p) {
			return p // development builds
		}
		return "/usr/lib/agent-workspace/aw-provisioner"
	}
	self, _ := os.Executable()
	name := "aw-provisioner"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	return filepath.Join(filepath.Dir(self), name)
}

func desktopUser() string {
	if u, err := user.Current(); err == nil {
		name := u.Username
		if i := strings.LastIndexAny(name, `\`); i >= 0 {
			name = name[i+1:]
		}
		return name
	}
	return ""
}

func (a *App) SetupInfo() SetupInfo {
	info := SetupInfo{Platform: platform(), Provisioner: provisionerPath(), DesktopUser: desktopUser(), NeedsElevation: runtime.GOOS == "linux"}
	info.Defaults = provision.Options{DesktopUser: info.DesktopUser}
	info.Defaults.Normalize()
	if envs, _ := a.db.Environments(); len(envs) > 0 {
		info.HasEnvironments = true
	}
	fi, err := os.Stat(info.Provisioner)
	switch {
	case err != nil:
		info.Reason = "the provisioner is not installed (" + info.Provisioner + ")"
	case info.Platform == "linux":
		info.Reason = "automatic local setup supports Arch Linux; use adoption of an existing worker or a remote worker"
	case runtime.GOOS == "linux" && fi.Mode().Perm()&0o022 != 0 && os.Getenv("AW_PROVISIONER") == "":
		info.Reason = "the provisioner binary is writable by other users; reinstall the package"
	default:
		info.Available = true
	}
	return info
}

func (a *App) options(o SetupOptions) (*provision.Options, error) {
	po := &provision.Options{DesktopUser: desktopUser(), WorkerUser: o.WorkerUser, WorkspaceRoot: o.WorkspaceRoot, AuthVolume: o.AuthVolume,
		Approvals: o.Approvals, DeleteAccount: o.DeleteAccount, DeleteData: o.DeleteData, ImageURL: o.ImageURL, ImageSHA256: o.ImageSHA256}
	for name, p := range o.AUR {
		if po.AURPackageFile == nil {
			po.AURPackageFile, po.AURPackageSHA256 = map[string]string{}, map[string]string{}
		}
		po.AURPackageFile[name], po.AURPackageSHA256[name] = p.File, p.SHA256
	}
	return po, po.Normalize()
}

type runOutcome struct {
	plan   *provision.Plan
	result *provision.Result
	errMsg string
}

// runProvisioner executes the provisioner and relays its progress to the UI
// as "setup:progress" events.
func (a *App) runProvisioner(ctx context.Context, mode provision.Mode, privileged bool, opts *provision.Options) (*runOutcome, error) {
	info := a.SetupInfo()
	if !info.Available {
		return nil, errors.New(info.Reason)
	}
	in, _ := json.Marshal(opts)
	args := []string{string(mode), "--json", "--config", "-"}
	prog := info.Provisioner
	if privileged && runtime.GOOS == "linux" {
		pk, err := exec.LookPath("pkexec")
		if err != nil {
			return nil, errors.New("pkexec is not available; run `sudo " + info.Provisioner + " " + string(mode) + "` in a terminal instead")
		}
		args = append([]string{prog}, args...)
		prog = pk
	}
	cmd := exec.CommandContext(ctx, prog, args...)
	cmd.Stdin = strings.NewReader(string(in))
	cmd.Env = []string{"PATH=/usr/bin:/bin", "LANG=C.UTF-8"}
	if runtime.GOOS != "linux" {
		cmd.Env = append(os.Environ()[:0:0], minimalEnv()...)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	var stderr strings.Builder
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	out := &runOutcome{}
	log := a.logs.Get(logs.Controller)
	sc := bufio.NewScanner(stdout)
	sc.Buffer(make([]byte, 0, 64<<10), 4<<20)
	for sc.Scan() {
		m, err := provision.ParseMessage(sc.Bytes())
		if err != nil {
			continue
		}
		switch m.Type {
		case "plan":
			out.plan = m.Plan
		case "result":
			out.result = m.Result
		case "error":
			out.errMsg = m.Error
		}
		if m.Type == "step" || m.Type == "error" {
			log.Info("setup", "type", m.Type, "step", m.Step, "error", m.Error)
		}
		a.ui.Emit("setup:progress", m)
	}
	err = cmd.Wait()
	if out.plan == nil && out.result == nil && err != nil {
		msg := strings.TrimSpace(stderr.String())
		if code := cmd.ProcessState.ExitCode(); code == 126 || code == 127 {
			msg = "authorization was cancelled or denied"
		}
		return nil, fmt.Errorf("provisioner failed: %s", msg)
	}
	return out, nil
}

// SetupPlan previews the changes for a mode. With privileged=true the plan
// can inspect the worker account (requires authorization).
func (a *App) SetupPlan(mode string, privileged bool, o SetupOptions) (*provision.Plan, error) {
	opts, err := a.options(o)
	if err != nil {
		return nil, err
	}
	switch provision.Mode(mode) {
	case provision.ModeInstall, provision.ModeAdopt, provision.ModeRepair, provision.ModeUninstall:
	default:
		return nil, errors.New("invalid setup mode")
	}
	// The provisioner's plan command reports what the chosen mode would do.
	ctx, cancel := context.WithTimeout(a.ctx, 5*time.Minute)
	defer cancel()
	out, err := a.runProvisioner(ctx, provision.ModePlan, privileged, opts)
	if err != nil {
		return nil, err
	}
	if out.plan == nil {
		return nil, errors.New("the provisioner returned no plan: " + out.errMsg)
	}
	out.plan.Mode = provision.Mode(mode)
	return out.plan, nil
}

// SetupApply applies a mode after native confirmation of the approved changes.
func (a *App) SetupApply(mode string, o SetupOptions) (*provision.Result, error) {
	m := provision.Mode(mode)
	opts, err := a.options(o)
	if err != nil {
		return nil, err
	}
	var msg string
	switch m {
	case provision.ModeInstall, provision.ModeAdopt, provision.ModeRepair:
		approved := "none beyond the plan"
		if len(opts.Approvals) > 0 {
			approved = strings.Join(opts.Approvals, ", ")
		}
		msg = fmt.Sprintf("Set up the agent sandbox (%s)?\n\nWorker account: %s\nWorkspace: %s\nApproved changes: %s\n\nYou will be asked for administrator authorization.",
			mode, opts.WorkerUser, opts.WorkspaceRoot, approved)
	case provision.ModeUninstall:
		msg = "Remove the Agent Workspace worker service and configuration?\n\nProjects, Docker volumes (including logins) and the worker account are kept"
		if opts.DeleteAccount {
			msg += "\n⚠ The worker account will be DELETED"
		}
		if opts.DeleteData {
			msg += "\n⚠ Persistent data (volumes / VM disk / WSL distribution) will be DELETED"
		}
	case provision.ModeValidate:
	default:
		return nil, errors.New("invalid setup mode")
	}
	if msg != "" && !a.ui.Confirm("Agent Workspace setup", msg) {
		return nil, errCancelled
	}
	ctx, cancel := context.WithTimeout(a.ctx, 90*time.Minute)
	defer cancel()
	out, err := a.runProvisioner(ctx, m, m != provision.ModeValidate || runtime.GOOS == "linux", opts)
	if err != nil {
		return nil, err
	}
	if out.result == nil {
		return &provision.Result{OK: false}, errors.New(firstNonEmpty(out.errMsg, "setup stopped; see the step list"))
	}
	if out.result.OK && m != provision.ModeUninstall && m != provision.ModeValidate {
		if err := a.registerProvisioned(out.result); err != nil {
			return out.result, err
		}
	}
	return out.result, nil
}

func firstNonEmpty(s ...string) string {
	for _, x := range s {
		if x != "" {
			return x
		}
	}
	return ""
}

// registerProvisioned creates (or reconnects) the environment for the
// provisioned sandbox.
func (a *App) registerProvisioned(r *provision.Result) error {
	envs, _ := a.db.Environments()
	switch platform() {
	case "arch":
		for _, e := range envs {
			var c localConfig
			json.Unmarshal(e.Config, &c)
			if e.Kind == "local" && c.Socket == r.SocketPath {
				return a.ReconnectEnvironment(e.ID)
			}
		}
		_, err := a.AddLocalEnvironment("Local sandbox", r.SocketPath)
		return err
	case "macos":
		self, _ := os.Executable()
		cfg := macvm.Config{Instance: "agent-workspace", Limactl: filepath.Join(filepath.Dir(self), "lima", "bin", "limactl"),
			HostKeySHA256: r.Environment["hostKeySha256"], WorkerPath: "/usr/lib/agent-workspace/aw-worker"}
		_, err := a.AddMacVMEnvironment("Local VM", cfg)
		return err
	case "wsl":
		_, err := a.AddWSLEnvironment("Local WSL sandbox", "AgentWorkspace", r.Environment["wslUser"], "/usr/lib/agent-workspace/aw-worker")
		return err
	}
	return nil
}

// SetupBuildAUR builds an AUR dependency as the desktop user (never root) and
// returns its PKGBUILD and digest for review and approval.
func (a *App) SetupBuildAUR(pkg string) (*arch.BuildResult, error) {
	info := a.SetupInfo()
	if !info.Available {
		return nil, errors.New(info.Reason)
	}
	ctx, cancel := context.WithTimeout(a.ctx, 30*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, info.Provisioner, "aur-build", pkg)
	cmd.Env = append(minimalEnv(), "HOME="+os.Getenv("HOME"))
	out, err := cmd.Output()
	if err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			return nil, fmt.Errorf("AUR build failed: %s", strings.TrimSpace(string(ee.Stderr)))
		}
		return nil, err
	}
	var r arch.BuildResult
	if err := json.Unmarshal(out, &r); err != nil {
		return nil, err
	}
	return &r, nil
}

func minimalEnv() []string {
	var env []string
	for _, k := range []string{"PATH", "HOME", "USER", "LANG", "SystemRoot", "TEMP", "TMP", "USERPROFILE", "LOCALAPPDATA", "USERNAME"} {
		if v := os.Getenv(k); v != "" {
			env = append(env, k+"="+v)
		}
	}
	return env
}
