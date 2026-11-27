// Package provisioning installs, adopts, validates, repairs and uninstalls the
// local sandbox. Platform packages contribute Steps; the engine plans them,
// enforces explicit approvals, applies them idempotently, re-verifies each
// step, and journals application-owned versus pre-existing resources.
package provisioning

import (
	"context"
	"errors"
	"fmt"

	"agentws/internal/provisioning/state"
	"agentws/internal/provisioning/system"
	"agentws/pkg/provision"
)

// Env is shared by all steps of a run.
type Env struct {
	Sys     system.System
	Opts    provision.Options
	Mode    provision.Mode
	Journal *state.Journal
	Report  provision.Reporter
	// Values lets steps pass discovered facts (e.g. uids, paths) forward.
	Values map[string]string
}

func (e *Env) Log(format string, a ...any) { e.Report.Log(fmt.Sprintf(format, a...)) }

// Step is one idempotent provisioning unit.
type Step interface {
	ID() string
	Title() string
	// Plan inspects the system without changing it.
	Plan(ctx context.Context, env *Env) (provision.PlannedStep, error)
	// Apply makes the planned change.
	Apply(ctx context.Context, env *Env) error
}

// Uninstaller is implemented by steps that create removable resources.
// Uninstall is only called for entries the journal marks as created by the
// application, never for pre-existing resources.
type Uninstaller interface {
	Uninstall(ctx context.Context, env *Env, e state.Entry) error
}

// Validator produces final checks.
type Validator interface {
	Validate(ctx context.Context, env *Env) []provision.Check
}

var ErrStopped = errors.New("provisioning stopped")

// Plan returns the plan for all steps.
func Plan(ctx context.Context, platform string, steps []Step, env *Env) (*provision.Plan, error) {
	p := &provision.Plan{Platform: platform, Mode: env.Mode}
	for _, s := range steps {
		ps, err := s.Plan(ctx, env)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", s.ID(), err)
		}
		ps.ID, ps.Title = s.ID(), s.Title()
		p.Steps = append(p.Steps, ps)
	}
	return p, nil
}

// Run executes a mode. Install, adopt and repair apply the plan; validate
// only runs checks; plan only reports.
func Run(ctx context.Context, platform string, steps []Step, v Validator, env *Env) (*provision.Result, error) {
	if env.Values == nil {
		env.Values = map[string]string{}
	}
	if env.Mode == provision.ModeUninstall {
		return uninstall(ctx, steps, env)
	}
	plan, err := Plan(ctx, platform, steps, env)
	if err != nil {
		return nil, err
	}
	env.Report.Plan(plan)
	res := &provision.Result{OK: true}
	switch env.Mode {
	case provision.ModePlan:
		return res, nil
	case provision.ModeValidate:
		return finish(ctx, v, env, res), nil
	case provision.ModeInstall, provision.ModeAdopt, provision.ModeRepair:
	default:
		return nil, fmt.Errorf("unsupported mode %q", env.Mode)
	}
	if !env.Sys.IsRoot() {
		return nil, errors.New("installation requires administrator authorization (run through the setup wizard or with sudo/pkexec)")
	}
	for i, s := range steps {
		ps := plan.Steps[i]
		st := provision.StepStatus{ID: s.ID()}
		switch {
		case ps.Action == provision.ActionNone || ps.Action == provision.ActionAdopt:
			st.State = provision.StateSkipped
			st.Message = "already satisfied"
			if ps.Action == provision.ActionAdopt {
				st.Message = "adopted existing resource"
			}
			env.Journal.Record(state.Entry{Step: s.ID(), Done: true, Preexisting: ps.Preexisting || ps.Action == provision.ActionAdopt})
			env.Report.Step(st)
			continue
		case ps.Action == provision.ActionUnknown:
			st.State, st.Message = provision.StateFailed, "could not inspect: "+ps.Detail
			env.Report.Step(st)
			res.OK = false
			return res, ErrStopped
		case ps.Action == provision.ActionManual:
			st.State, st.Message = provision.StateManual, ps.Detail
			env.Report.Step(st)
			res.OK = false
			return res, ErrStopped
		case ps.Approval != "" && !env.Opts.Approved(ps.Approval):
			st.State, st.Message = provision.StateNeedsApproval, "approval required: "+ps.Approval
			env.Report.Step(st)
			res.OK = false
			return res, ErrStopped
		}
		st.State = provision.StateRunning
		env.Report.Step(st)
		if err := s.Apply(ctx, env); err != nil {
			st.State, st.Message = provision.StateFailed, err.Error()
			env.Report.Step(st)
			res.OK, res.Residual = false, residual(env)
			return res, err
		}
		// Re-verify: the step must now be satisfied.
		after, err := s.Plan(ctx, env)
		if err == nil && after.Action != provision.ActionNone && after.Action != provision.ActionAdopt {
			err = fmt.Errorf("step not satisfied after applying (%s)", after.Action)
		}
		if err != nil {
			st.State, st.Message = provision.StateFailed, err.Error()
			env.Report.Step(st)
			res.OK, res.Residual = false, residual(env)
			return res, err
		}
		env.Journal.Record(state.Entry{Step: s.ID(), Done: true, Created: ps.Action == provision.ActionCreate, Preexisting: ps.Preexisting})
		st.State, st.Message = provision.StateDone, ""
		env.Report.Step(st)
	}
	return finish(ctx, v, env, res), nil
}

func finish(ctx context.Context, v Validator, env *Env, res *provision.Result) *provision.Result {
	if v != nil {
		res.Checks = v.Validate(ctx, env)
		for _, c := range res.Checks {
			if c.Critical && c.Status == "fail" {
				res.OK = false
			}
		}
	}
	if sp := env.Values["socket"]; sp != "" {
		res.SocketPath = sp
	}
	// Transport settings the desktop needs (never secrets).
	for _, k := range []string{"hostKeySha256", "wslUser"} {
		if v := env.Values[k]; v != "" {
			if res.Environment == nil {
				res.Environment = map[string]string{}
			}
			res.Environment[k] = v
		}
	}
	env.Report.Result(res)
	return res
}

func residual(env *Env) []string {
	out := []string{}
	for _, e := range env.Journal.Reverse() {
		if e.Created {
			out = append(out, e.Step)
		}
	}
	return out
}

// uninstall reverses application-owned steps, most recent first. Projects,
// volumes and accounts are preserved unless explicitly requested.
func uninstall(ctx context.Context, steps []Step, env *Env) (*provision.Result, error) {
	if !env.Sys.IsRoot() {
		return nil, errors.New("uninstall requires administrator authorization")
	}
	byID := map[string]Step{}
	for _, s := range steps {
		byID[s.ID()] = s
	}
	res := &provision.Result{OK: true}
	for _, e := range env.Journal.Reverse() {
		st := provision.StepStatus{ID: e.Step}
		s, ok := byID[e.Step]
		u, can := s.(Uninstaller)
		if !ok || !can || !e.Created {
			st.State, st.Message = provision.StateSkipped, "preserved"
			if e.Preexisting {
				st.Message = "pre-existing resource preserved"
			}
			env.Report.Step(st)
			res.Residual = append(res.Residual, e.Step)
			continue
		}
		st.State = provision.StateRunning
		env.Report.Step(st)
		if err := u.Uninstall(ctx, env, e); err != nil {
			if errors.Is(err, ErrPreserved) {
				st.State, st.Message = provision.StateSkipped, err.Error()
				env.Report.Step(st)
				res.Residual = append(res.Residual, e.Step)
				continue
			}
			st.State, st.Message = provision.StateFailed, err.Error()
			env.Report.Step(st)
			res.OK = false
			continue
		}
		env.Journal.Forget(e.Step)
		st.State = provision.StateDone
		env.Report.Step(st)
	}
	env.Report.Result(res)
	return res, nil
}

// ErrPreserved is returned by Uninstall when a resource is kept because the
// user did not request its deletion.
var ErrPreserved = errors.New("preserved (deletion not requested)")
