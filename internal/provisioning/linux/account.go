package linux

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"agentws/internal/provisioning"
	"agentws/internal/provisioning/state"
	"agentws/internal/provisioning/system"
	"agentws/pkg/provision"
)

var privilegedGroups = []string{"wheel", "sudo", "docker", "root", "adm"}

// Account creates or adopts the dedicated unprivileged worker account.
type Account struct{}

func (Account) ID() string    { return "account" }
func (Account) Title() string { return "Dedicated unprivileged worker account" }

func (Account) Plan(_ context.Context, env *provisioning.Env) (provision.PlannedStep, error) {
	name := env.Opts.WorkerUser
	u, err := env.Sys.LookupUser(name)
	if errors.Is(err, system.ErrNotFound) {
		if env.Mode == provision.ModeAdopt {
			return provision.PlannedStep{Action: provision.ActionManual, Detail: "account " + name + " does not exist; choose automatic setup instead of adoption"}, nil
		}
		return provision.PlannedStep{Action: provision.ActionCreate, Privileged: true,
			Changes: []string{"create user " + name + " with a private home directory (no sudo, no docker group)"}}, nil
	}
	if err != nil {
		return provision.PlannedStep{}, err
	}
	if u.UID == 0 {
		return provision.PlannedStep{Action: provision.ActionManual, Detail: name + " is a root account and cannot be used"}, nil
	}
	groups, _ := env.Sys.UserGroups(name)
	var bad []string
	for _, g := range groups {
		if contains(privilegedGroups, g) {
			bad = append(bad, g)
		}
	}
	if len(bad) > 0 {
		return provision.PlannedStep{Action: provision.ActionModify, Privileged: true, Approval: "worker-groups", Preexisting: true,
			Changes: []string{"remove " + name + " from privileged groups: " + strings.Join(bad, ", ")}}, nil
	}
	return provision.PlannedStep{Action: provision.ActionAdopt, Preexisting: true, Detail: fmt.Sprintf("uid %d, home %s", u.UID, u.Home)}, nil
}

func (Account) Apply(ctx context.Context, env *provisioning.Env) error {
	name := env.Opts.WorkerUser
	if _, err := env.Sys.LookupUser(name); errors.Is(err, system.ErrNotFound) {
		if _, err := run(ctx, env, "useradd", "--create-home", "--user-group", "--shell", "/bin/bash", name); err != nil {
			return err
		}
		u, err := worker(env)
		if err != nil {
			return err
		}
		return env.Sys.Chmod(u.Home, 0o700)
	}
	groups, _ := env.Sys.UserGroups(name)
	for _, g := range groups {
		if contains(privilegedGroups, g) {
			if _, err := run(ctx, env, "gpasswd", "--delete", name, g); err != nil {
				return err
			}
		}
	}
	return nil
}

func (Account) Uninstall(ctx context.Context, env *provisioning.Env, _ state.Entry) error {
	if !env.Opts.DeleteAccount {
		return provisioning.ErrPreserved
	}
	_, err := run(ctx, env, "userdel", env.Opts.WorkerUser) // home kept unless data deletion
	return err
}

// ---- subordinate ids ------------------------------------------------------------

type idRange struct {
	owner      string
	start, end int // inclusive
}

func parseSubIDs(b []byte) []idRange {
	var out []idRange
	for _, l := range strings.Split(string(b), "\n") {
		f := strings.Split(strings.TrimSpace(l), ":")
		if len(f) != 3 {
			continue
		}
		start, e1 := strconv.Atoi(f[1])
		n, e2 := strconv.Atoi(f[2])
		if e1 == nil && e2 == nil && n > 0 {
			out = append(out, idRange{f[0], start, start + n - 1})
		}
	}
	return out
}

// AllocateSubIDs returns a 65536-id range starting above all existing ranges,
// aligned to 65536 and at least 100000.
func AllocateSubIDs(existing []idRange) (int, int) {
	start := 100000
	for _, r := range existing {
		if r.end >= start {
			start = r.end + 1
		}
	}
	if rem := start % 65536; rem != 0 {
		start += 65536 - rem
	}
	return start, start + 65535
}

// overlaps reports ranges of owner that overlap another owner's ranges.
func overlaps(rs []idRange, owner string) bool {
	sort.Slice(rs, func(i, j int) bool { return rs[i].start < rs[j].start })
	for i := range rs {
		for j := range rs {
			if i != j && rs[i].owner == owner && rs[j].owner != owner && rs[i].start <= rs[j].end && rs[j].start <= rs[i].end {
				return true
			}
		}
	}
	return false
}

// SubIDs ensures non-overlapping subordinate UID/GID ranges for rootless Docker.
type SubIDs struct{}

func (SubIDs) ID() string    { return "subids" }
func (SubIDs) Title() string { return "Subordinate UID/GID ranges" }

func (SubIDs) Plan(_ context.Context, env *provisioning.Env) (provision.PlannedStep, error) {
	name := env.Opts.WorkerUser
	var missing []string
	for _, f := range []string{"/etc/subuid", "/etc/subgid"} {
		b, _ := env.Sys.ReadFile(f)
		rs := parseSubIDs(b)
		has := false
		for _, r := range rs {
			has = has || r.owner == name
		}
		if has && overlaps(rs, name) {
			return provision.PlannedStep{Action: provision.ActionManual, Detail: f + ": the range of " + name + " overlaps another account; fix it manually"}, nil
		}
		if !has {
			missing = append(missing, f)
		}
	}
	if len(missing) == 0 {
		return provision.PlannedStep{Action: provision.ActionNone}, nil
	}
	b, _ := env.Sys.ReadFile("/etc/subuid")
	a, z := AllocateSubIDs(parseSubIDs(b))
	return provision.PlannedStep{Action: provision.ActionCreate, Privileged: true,
		Changes: []string{fmt.Sprintf("add %s:%d-%d to %s", name, a, z, strings.Join(missing, " and "))}}, nil
}

func (SubIDs) Apply(ctx context.Context, env *provisioning.Env) error {
	bu, _ := env.Sys.ReadFile("/etc/subuid")
	bg, _ := env.Sys.ReadFile("/etc/subgid")
	a, z := AllocateSubIDs(append(parseSubIDs(bu), parseSubIDs(bg)...))
	r := fmt.Sprintf("%d-%d", a, z)
	_, err := run(ctx, env, "usermod", "--add-subuids", r, "--add-subgids", r, env.Opts.WorkerUser)
	return err
}

// HomeIsolation ensures the worker cannot read the desktop user's home. It
// never changes permissions without explicit approval.
type HomeIsolation struct{}

func (HomeIsolation) ID() string    { return "home-isolation" }
func (HomeIsolation) Title() string { return "Personal home directory is private" }

func (HomeIsolation) Plan(_ context.Context, env *provisioning.Env) (provision.PlannedStep, error) {
	u, err := env.Sys.LookupUser(env.Opts.DesktopUser)
	if err != nil {
		return provision.PlannedStep{}, fmt.Errorf("desktop user: %w", err)
	}
	fi, err := env.Sys.Stat(u.Home)
	if err != nil {
		return provision.PlannedStep{}, err
	}
	if fi.Mode.Perm()&0o077 == 0 {
		return provision.PlannedStep{Action: provision.ActionNone, Detail: u.Home + " is private"}, nil
	}
	return provision.PlannedStep{Action: provision.ActionModify, Privileged: true, Approval: "home-permissions", Preexisting: true,
		Changes: []string{fmt.Sprintf("chmod 700 %s (currently %v; other accounts can read it)", u.Home, fi.Mode.Perm())}}, nil
}

func (HomeIsolation) Apply(_ context.Context, env *provisioning.Env) error {
	u, err := env.Sys.LookupUser(env.Opts.DesktopUser)
	if err != nil {
		return err
	}
	return env.Sys.Chmod(u.Home, 0o700)
}
