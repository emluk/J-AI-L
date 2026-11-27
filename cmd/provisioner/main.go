// Command aw-provisioner installs, adopts, validates, repairs and uninstalls
// the Agent Workspace sandbox. It is a trusted installation component: it is
// started by the setup wizard through OS-native authorization (pkexec/sudo,
// UAC) or used headless, and is never reachable by agents.
//
//	aw-provisioner plan|install|adopt|validate|repair|uninstall [--json] [--config FILE|-]
//	aw-provisioner aur-build PACKAGE        (as your own user, never root)
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"

	"agentws/internal/provisioning"
	"agentws/internal/provisioning/arch"
	"agentws/internal/provisioning/guest"
	"agentws/internal/provisioning/linux"
	"agentws/internal/provisioning/macos"
	"agentws/internal/provisioning/state"
	"agentws/internal/provisioning/system"
	"agentws/internal/provisioning/validation"
	"agentws/internal/provisioning/wsl"
	"agentws/pkg/provision"
)

const (
	baseTemplate = "base"
	baseImage    = "agentws/base:0.1.0"
)

func main() {
	if len(os.Args) < 2 {
		usage()
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	cmd, args := os.Args[1], os.Args[2:]
	if cmd == "aur-build" {
		if len(args) != 1 {
			usage()
		}
		res, err := arch.BuildAUR(ctx, system.Real{}, args[0])
		if err != nil {
			fatal(err)
		}
		json.NewEncoder(os.Stdout).Encode(res)
		return
	}
	mode := provision.Mode(cmd)
	switch mode {
	case provision.ModePlan, provision.ModeInstall, provision.ModeAdopt, provision.ModeValidate, provision.ModeRepair, provision.ModeUninstall:
	default:
		usage()
	}
	fs := flag.NewFlagSet(cmd, flag.ExitOnError)
	asJSON := fs.Bool("json", false, "machine-readable progress on stdout")
	cfgPath := fs.String("config", "", "options file, or - for stdin")
	platform := fs.String("platform", detectPlatform(), "arch | linux-guest | wsl | macos")
	journal := fs.String("journal", state.DefaultPath, "journal file")
	workerBin := fs.String("worker-binary", linux.DefaultWorkerBin, "installed worker binary")
	desktopUser := fs.String("desktop-user", os.Getenv("SUDO_USER"), "desktop account (default: the invoking user)")
	approve := fs.String("approve", "", "comma-separated approvals for headless runs")
	fs.Parse(args)

	opts, err := loadOptions(*cfgPath)
	if err != nil {
		fatal(err)
	}
	if opts.DesktopUser == "" {
		opts.DesktopUser = *desktopUser
	}
	if opts.DesktopUser == "" {
		opts.DesktopUser = pkexecUser()
	}
	if *approve != "" {
		opts.Approvals = append(opts.Approvals, strings.Split(*approve, ",")...)
	}
	if err := opts.Normalize(); err != nil {
		fatal(err)
	}
	var rep provision.Reporter = humanReporter{}
	if *asJSON {
		rep = provision.NewJSONReporter(os.Stdout)
	}
	sys := system.Real{}
	// Only privileged runs read and write the root-owned journal.
	jpath := ""
	if sys.IsRoot() {
		jpath = *journal
		if err := os.MkdirAll(filepath.Dir(jpath), 0o755); err != nil {
			fatal(err)
		}
	}
	j, err := state.Load(sys, jpath)
	if err != nil {
		fatal(err)
	}
	env := &provisioning.Env{Sys: sys, Opts: *opts, Mode: mode, Journal: j, Report: rep, Values: map[string]string{"workerBinary": *workerBin}}
	steps, validator, err := assemble(*platform, env)
	if err != nil {
		fatal(err)
	}
	res, err := provisioning.Run(ctx, *platform, steps, validator, env)
	if err != nil {
		rep.Error(err)
		os.Exit(1)
	}
	if res != nil && !res.OK {
		os.Exit(3)
	}
}

func assemble(platform string, env *provisioning.Env) ([]provisioning.Step, provisioning.Validator, error) {
	self, _ := os.Executable()
	bundle := filepath.Join(filepath.Dir(self), "guest")
	guestBin := func(name string) string { return filepath.Join(bundle, name+"-linux-"+runtime.GOARCH) }
	switch platform {
	case "arch":
		return arch.Steps(baseTemplate, baseImage), arch.Validator(env.Values["workerBinary"]), nil
	case "linux-guest":
		return guest.Steps(baseTemplate, baseImage), validation.Linux{WorkerBinary: guest.GuestWorker, SocketPath: linux.SocketPath}, nil
	case "wsl":
		data := filepath.Join(os.Getenv("LOCALAPPDATA"), "AgentWorkspace", "wsl")
		return wsl.Steps(env, data, guestBin("aw-worker"), guestBin("aw-provisioner"), os.Getenv("USERNAME")), nil, nil
	case "macos":
		limactl := filepath.Join(filepath.Dir(self), "lima", "bin", "limactl")
		return macos.Steps(env, limactl, guestBin("aw-worker"), guestBin("aw-provisioner"), os.Getenv("USER")), nil, nil
	}
	return nil, nil, fmt.Errorf("unsupported platform %q", platform)
}

func detectPlatform() string {
	switch runtime.GOOS {
	case "windows":
		return "wsl"
	case "darwin":
		return "macos"
	}
	if _, err := os.Stat("/etc/arch-release"); err == nil {
		return "arch"
	}
	return "linux-guest"
}

func pkexecUser() string {
	if uid := os.Getenv("PKEXEC_UID"); uid != "" {
		if b, err := os.ReadFile("/etc/passwd"); err == nil {
			for _, l := range strings.Split(string(b), "\n") {
				if f := strings.Split(l, ":"); len(f) > 2 && f[2] == uid {
					return f[0]
				}
			}
		}
	}
	return ""
}

func loadOptions(path string) (*provision.Options, error) {
	var o provision.Options
	if path == "" {
		return &o, nil
	}
	var r io.Reader
	if path == "-" {
		r = os.Stdin
	} else {
		f, err := os.Open(path)
		if err != nil {
			return nil, err
		}
		defer f.Close()
		r = f
	}
	dec := json.NewDecoder(io.LimitReader(r, 1<<20))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&o); err != nil && !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("options: %w", err)
	}
	return &o, nil
}

type humanReporter struct{}

func (humanReporter) Plan(p *provision.Plan) {
	fmt.Printf("Plan (%s, %s):\n", p.Platform, p.Mode)
	for _, s := range p.Steps {
		fmt.Printf("  %-8s %s", s.Action, s.Title)
		if s.Approval != "" {
			fmt.Printf("  [needs --approve %s]", s.Approval)
		}
		fmt.Println()
		for _, c := range s.Changes {
			fmt.Println("           - " + c)
		}
		if s.Detail != "" {
			fmt.Println("           " + s.Detail)
		}
	}
}
func (humanReporter) Step(s provision.StepStatus) {
	if s.State != provision.StateRunning {
		fmt.Printf("[%s] %s %s\n", s.State, s.ID, s.Message)
	}
}
func (humanReporter) Log(l string)    { fmt.Println("    " + l) }
func (humanReporter) Error(err error) { fmt.Fprintln(os.Stderr, "error:", err) }
func (humanReporter) Result(r *provision.Result) {
	for _, c := range r.Checks {
		fmt.Printf("  %-4s %s %s\n", c.Status, c.Title, c.Detail)
	}
	fmt.Println("ok:", r.OK)
}

func usage() {
	fmt.Fprintln(os.Stderr, "usage: aw-provisioner plan|install|adopt|validate|repair|uninstall [--json] [--config FILE|-] [--approve a,b]\n       aw-provisioner aur-build PACKAGE")
	os.Exit(2)
}

func fatal(err error) {
	fmt.Fprintln(os.Stderr, "aw-provisioner:", err)
	os.Exit(1)
}
