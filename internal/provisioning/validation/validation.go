// Package validation performs post-provisioning checks by actually probing
// the system as the worker and desktop accounts. Critical failures make the
// result not OK, which blocks agent launch in the desktop application.
package validation

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"agentws/internal/ids"
	"agentws/internal/provisioning"
	"agentws/internal/provisioning/system"
	"agentws/pkg/protocol"
	"agentws/pkg/provision"
)

// Linux validates a Linux host or guest.
type Linux struct {
	WorkerBinary string
	SocketPath   string
}

func (v Linux) Validate(ctx context.Context, env *provisioning.Env) []provision.Check {
	var out []provision.Check
	add := func(id, title string, ok bool, critical bool, detail string) {
		st := "pass"
		if !ok {
			st = "fail"
			if !critical {
				st = "warn"
			}
		}
		out = append(out, provision.Check{ID: id, Title: title, Status: st, Detail: detail, Critical: critical})
	}
	w, d := env.Opts.WorkerUser, env.Opts.DesktopUser
	wu, err := env.Sys.LookupUser(w)
	if err != nil {
		add("account", "Worker account exists", false, true, err.Error())
		return out
	}
	du, err := env.Sys.LookupUser(d)
	if err != nil {
		add("desktop-account", "Desktop account exists", false, true, err.Error())
		return out
	}
	as := func(user, prog string, args ...string) error {
		_, err := env.Sys.Run(ctx, system.Command{Path: prog, Args: args, User: user,
			Env: []string{fmt.Sprintf("DOCKER_HOST=unix:///run/user/%d/docker.sock", wu.UID)}})
		return err
	}

	add("account.unprivileged", "Worker account is unprivileged", wu.UID != 0, true, fmt.Sprintf("uid %d", wu.UID))
	groups, _ := env.Sys.UserGroups(w)
	var bad []string
	for _, g := range groups {
		if g == "wheel" || g == "sudo" || g == "docker" || g == "root" {
			bad = append(bad, g)
		}
	}
	add("account.groups", "Worker has no privileged groups", len(bad) == 0, true, strings.Join(bad, ", "))

	// Personal files: the worker must not be able to list the desktop home.
	err = as(w, "ls", du.Home)
	add("isolation.home", "Worker cannot read "+du.Home, err != nil, true, "checked by listing it as "+w)
	for _, secret := range []string{".ssh", ".gnupg", ".aws", ".config/gcloud"} {
		if as(w, "test", "-r", du.Home+"/"+secret) == nil {
			add("isolation."+secret, "Worker cannot read ~/"+secret, false, true, du.Home+"/"+secret)
		}
	}

	// Docker daemons: rootless identity, rootful socket unreachable.
	out2, err := env.Sys.Run(ctx, system.Command{Path: "docker", Args: []string{"info", "--format", "{{json .SecurityOptions}}"}, User: w,
		Env: []string{fmt.Sprintf("DOCKER_HOST=unix:///run/user/%d/docker.sock", wu.UID)}})
	add("docker.rootless", "Worker daemon is rootless", err == nil && strings.Contains(out2.Stdout, "rootless"), true, strings.TrimSpace(out2.Stdout))
	err = as(w, "docker", "-H", "unix:///var/run/docker.sock", "version")
	add("docker.rootful", "Rootful Docker socket unreachable for the worker", err != nil, true, "/var/run/docker.sock")

	// Shared workspace: both accounts can create and modify each other's files.
	root := env.Opts.WorkspaceRoot
	probe := root + "/.aw-acl-test-" + ids.New()
	okACL := as(w, "sh", "-c", `echo w > "$0"`, probe) == nil &&
		as(d, "sh", "-c", `echo d >> "$0"`, probe) == nil &&
		as(w, "sh", "-c", `grep -q d "$0"`, probe) == nil
	as(w, "rm", "-f", probe)
	add("workspace.acl", "Both accounts can write the shared workspace", okACL, true, root)

	// Persistence.
	err = as(w, "docker", "volume", "inspect", env.Opts.AuthVolume)
	add("auth.volume", "Authentication volume exists", err == nil, false, env.Opts.AuthVolume)

	// Worker transport and the worker's own validation (as the desktop user).
	res, err := env.Sys.Run(ctx, system.Command{Path: v.WorkerBinary, Args: []string{"call", "--socket", v.SocketPath, protocol.MEnvValidate}, User: d})
	if err != nil {
		add("worker.socket", "Desktop user can reach the worker", false, true, err.Error())
		return out
	}
	add("worker.socket", "Desktop user can reach the worker", true, true, v.SocketPath)
	var vr protocol.ValidateResult
	if json.Unmarshal([]byte(res.Stdout), &vr) == nil {
		for _, c := range vr.Checks {
			critical := c.Status == "fail" && !c.Advisory
			out = append(out, provision.Check{ID: "worker." + c.ID, Title: c.Title, Status: c.Status, Detail: c.Detail, Critical: critical})
		}
	}
	return out
}
