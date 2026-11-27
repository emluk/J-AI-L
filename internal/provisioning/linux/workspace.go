package linux

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"agentws/internal/provisioning"
	"agentws/internal/provisioning/system"
	"agentws/pkg/provision"
)

// WorkspaceRoot creates or adopts the shared project root with default ACLs
// granting both the worker and the desktop user access. Adopted projects are
// never changed recursively.
type WorkspaceRoot struct{}

func (WorkspaceRoot) ID() string    { return "workspace-root" }
func (WorkspaceRoot) Title() string { return "Shared workspace directory" }

func aclSpec(env *provisioning.Env) string {
	return fmt.Sprintf("u:%s:rwx,u:%s:rwx,m::rwx", env.Opts.WorkerUser, env.Opts.DesktopUser)
}

// MissingACLs lists required ACL entries absent from getfacl output.
func MissingACLs(getfacl string, users []string) []string {
	have := map[string]bool{}
	for _, l := range strings.Split(getfacl, "\n") {
		have[strings.TrimSpace(l)] = true
	}
	var missing []string
	for _, u := range users {
		for _, prefix := range []string{"user:", "default:user:"} {
			if e := prefix + u + ":rwx"; !have[e] {
				missing = append(missing, e)
			}
		}
	}
	return missing
}

func (WorkspaceRoot) Plan(ctx context.Context, env *provisioning.Env) (provision.PlannedStep, error) {
	root := env.Opts.WorkspaceRoot
	fi, err := env.Sys.Stat(root)
	if errors.Is(err, system.ErrNotFound) {
		return provision.PlannedStep{Action: provision.ActionCreate, Privileged: true,
			Changes: []string{"create " + root + " (mode 2770, owner " + env.Opts.WorkerUser + ")", "setfacl " + aclSpec(env) + " and matching default ACLs"}}, nil
	}
	if err != nil {
		return provision.PlannedStep{}, err
	}
	if !fi.IsDir {
		return provision.PlannedStep{Action: provision.ActionManual, Detail: root + " exists and is not a directory"}, nil
	}
	out, err := run(ctx, env, "getfacl", "--absolute-names", "--omit-header", root)
	if err != nil {
		return provision.PlannedStep{}, err
	}
	var changes []string
	if m := MissingACLs(out.Stdout, []string{env.Opts.WorkerUser, env.Opts.DesktopUser}); len(m) > 0 {
		changes = append(changes, "add ACL entries on "+root+" (not recursive): "+strings.Join(m, ", "))
	}
	if fi.Mode.Perm()&0o007 != 0 {
		changes = append(changes, "remove access for other users (chmod o-rwx "+root+")")
	}
	if len(changes) == 0 {
		return provision.PlannedStep{Action: provision.ActionAdopt, Preexisting: true, Detail: root}, nil
	}
	return provision.PlannedStep{Action: provision.ActionModify, Privileged: true, Approval: "workspace-acl", Preexisting: true, Changes: changes}, nil
}

func (WorkspaceRoot) Apply(ctx context.Context, env *provisioning.Env) error {
	root := env.Opts.WorkspaceRoot
	u, err := worker(env)
	if err != nil {
		return err
	}
	if _, err := env.Sys.Stat(root); errors.Is(err, system.ErrNotFound) {
		if err := env.Sys.MkdirAll(root, 0o2770); err != nil {
			return err
		}
		if err := env.Sys.Chown(root, u.UID, u.GID); err != nil {
			return err
		}
		if err := env.Sys.Chmod(root, 0o2770); err != nil {
			return err
		}
	} else if fi, err := env.Sys.Stat(root); err == nil && fi.Mode.Perm()&0o007 != 0 {
		if err := env.Sys.Chmod(root, fi.Mode.Perm()&^0o007); err != nil {
			return err
		}
	}
	spec := aclSpec(env)
	if _, err := run(ctx, env, "setfacl", "-m", spec, root); err != nil {
		return err
	}
	_, err = run(ctx, env, "setfacl", "-d", "-m", spec, root)
	return err
}
