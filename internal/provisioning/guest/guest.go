// Package guest provisions a dedicated Linux guest (WSL2 distribution or
// macOS VM) from the host: it copies the trusted binaries into the guest and
// runs `aw-provisioner guest-install` inside it, relaying progress. Inside the
// guest the shared Linux steps run with a Debian package step.
package guest

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"agentws/internal/provisioning"
	"agentws/internal/provisioning/system"
	"agentws/pkg/provision"
)

// Shell executes commands inside the guest as root.
type Shell interface {
	Run(ctx context.Context, stdin []byte, args ...string) (system.Output, error)
}

const (
	GuestDir         = "/usr/lib/agent-workspace"
	GuestWorker      = GuestDir + "/aw-worker"
	GuestProvisioner = GuestDir + "/aw-provisioner"
)

// CopyBinaries installs the worker and provisioner (Linux builds shipped with
// the application) into a root-owned directory of the guest via stdin; no
// host directory is ever mounted.
type CopyBinaries struct {
	Shell    Shell
	Worker   string // host path of the linux worker binary for the guest arch
	Provisnr string // host path of the linux provisioner binary
}

func (CopyBinaries) ID() string    { return "guest-binaries" }
func (CopyBinaries) Title() string { return "Install worker into the guest" }

func (s CopyBinaries) Plan(ctx context.Context, env *provisioning.Env) (provision.PlannedStep, error) {
	want, err := s.versions(env)
	if err != nil {
		return provision.PlannedStep{}, err
	}
	out, err := s.Shell.Run(ctx, nil, "sha256sum", GuestWorker, GuestProvisioner)
	if err == nil && strings.Contains(out.Stdout, want[0]) && strings.Contains(out.Stdout, want[1]) {
		return provision.PlannedStep{Action: provision.ActionNone}, nil
	}
	return provision.PlannedStep{Action: provision.ActionCreate, Changes: []string{"copy aw-worker and aw-provisioner to " + GuestDir}}, nil
}

func (s CopyBinaries) versions(env *provisioning.Env) ([2]string, error) {
	var out [2]string
	for i, p := range []string{s.Worker, s.Provisnr} {
		b, err := env.Sys.ReadFile(p)
		if err != nil {
			return out, fmt.Errorf("bundled guest binary %s: %w", p, err)
		}
		out[i] = system.SHA256(b)
	}
	return out, nil
}

func (s CopyBinaries) Apply(ctx context.Context, env *provisioning.Env) error {
	if _, err := s.Shell.Run(ctx, nil, "install", "-d", "-m", "0755", "-o", "root", "-g", "root", GuestDir); err != nil {
		return err
	}
	for src, dst := range map[string]string{s.Worker: GuestWorker, s.Provisnr: GuestProvisioner} {
		b, err := env.Sys.ReadFile(src)
		if err != nil {
			return err
		}
		if _, err := s.Shell.Run(ctx, b, "sh", "-c", `umask 022; cat > "$0.tmp" && chmod 0755 "$0.tmp" && mv "$0.tmp" "$0"`, dst); err != nil {
			return err
		}
	}
	return nil
}

// Install runs the provisioner inside the guest and relays its progress.
type Install struct {
	Shell Shell
	// GuestOptions returns the options used inside the guest (desktop user =
	// the account the desktop connects as).
	GuestOptions func(env *provisioning.Env) provision.Options
}

func (Install) ID() string    { return "guest-install" }
func (Install) Title() string { return "Sandbox inside the guest" }

func (s Install) run(ctx context.Context, env *provisioning.Env, mode provision.Mode) (*provision.Result, *provision.Plan, error) {
	opts := s.GuestOptions(env)
	in, _ := json.Marshal(opts)
	out, runErr := s.Shell.Run(ctx, in, GuestProvisioner, string(mode), "--platform", "linux-guest", "--json", "--config", "-")
	var res *provision.Result
	var plan *provision.Plan
	sc := bufio.NewScanner(strings.NewReader(out.Stdout))
	sc.Buffer(make([]byte, 0, 64<<10), 4<<20)
	for sc.Scan() {
		m, err := provision.ParseMessage(sc.Bytes())
		if err != nil {
			continue
		}
		switch m.Type {
		case "plan":
			plan = m.Plan
		case "step":
			st := *m.Step
			st.ID = "guest:" + st.ID
			env.Report.Step(st)
		case "log":
			env.Report.Log("[guest] " + m.Line)
		case "result":
			res = m.Result
		case "error":
			env.Report.Log("[guest] error: " + m.Error)
		}
	}
	if res == nil && runErr != nil {
		return nil, plan, runErr
	}
	return res, plan, nil
}

func (s Install) Plan(ctx context.Context, env *provisioning.Env) (provision.PlannedStep, error) {
	if _, err := s.Shell.Run(ctx, nil, "test", "-x", GuestProvisioner); err != nil {
		return provision.PlannedStep{Action: provision.ActionCreate, Changes: []string{"provision the Linux sandbox inside the guest"}}, nil
	}
	_, plan, err := s.run(ctx, env, provision.ModePlan)
	if err != nil || plan == nil {
		return provision.PlannedStep{Action: provision.ActionCreate, Changes: []string{"provision the Linux sandbox inside the guest"}}, nil
	}
	var changes []string
	for _, st := range plan.Steps {
		if st.Action != provision.ActionNone && st.Action != provision.ActionAdopt {
			changes = append(changes, st.Title+": "+strings.Join(st.Changes, "; "))
		}
	}
	if len(changes) == 0 {
		return provision.PlannedStep{Action: provision.ActionNone}, nil
	}
	return provision.PlannedStep{Action: provision.ActionCreate, Changes: changes}, nil
}

func (s Install) Apply(ctx context.Context, env *provisioning.Env) error {
	res, _, err := s.run(ctx, env, provision.ModeInstall)
	if err != nil {
		return err
	}
	if res == nil || !res.OK {
		return errors.New("guest provisioning did not complete; see the guest steps above")
	}
	return nil
}
