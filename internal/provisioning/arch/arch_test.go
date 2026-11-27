package arch

import (
	"context"
	"io/fs"
	"strings"
	"testing"

	"agentws/internal/provisioning"
	"agentws/internal/provisioning/linux"
	"agentws/internal/provisioning/state"
	"agentws/internal/provisioning/system"
	"agentws/pkg/provision"
)

type rec struct {
	plan  *provision.Plan
	steps []provision.StepStatus
	res   *provision.Result
}

func (r *rec) Plan(p *provision.Plan)      { r.plan = p }
func (r *rec) Step(s provision.StepStatus) { r.steps = append(r.steps, s) }
func (r *rec) Log(string)                  {}
func (r *rec) Result(x *provision.Result)  { r.res = x }
func (r *rec) Error(error)                 {}

func (r *rec) state(id string) provision.StepState {
	var st provision.StepState
	for _, s := range r.steps {
		if s.ID == id {
			st = s.State
		}
	}
	return st
}

func (r *rec) action(id string) provision.Action {
	for _, s := range r.plan.Steps {
		if s.ID == id {
			return s.Action
		}
	}
	return ""
}

// host builds a fake Arch host with a desktop user.
func host() *system.Fake {
	f := system.NewFake()
	f.Users["emluk"] = &system.User{Name: "emluk", UID: 1000, GID: 1000, Home: "/home/emluk"}
	f.Infos["/home/emluk"] = &system.FileInfo{Mode: fs.ModeDir | 0o700, IsDir: true, UID: 1000}
	f.Infos[linux.DefaultWorkerBin] = &system.FileInfo{Mode: 0o755}
	f.Programs["dockerd-rootless-setuptool.sh"] = true
	f.Handlers["systemctl --no-ask-password --user -M claude@ is-active aw-worker.service"] = func(system.Command) (system.Output, error) {
		return system.Output{Stdout: "active\n"}, nil
	}
	return f
}

// adoptable turns the host into an existing manually configured sandbox.
func adoptable(f *system.Fake) {
	f.Users["claude"] = &system.User{Name: "claude", UID: 1001, GID: 1001, Home: "/home/claude"}
	f.Files["/etc/subuid"] = []byte("emluk:100000:65536\nclaude:165536:65536\n")
	f.Files["/etc/subgid"] = []byte("emluk:100000:65536\nclaude:165536:65536\n")
	f.Infos["/var/lib/systemd/linger/claude"] = &system.FileInfo{}
	f.Infos["/srv/ai-workspace"] = &system.FileInfo{Mode: fs.ModeDir | 0o770, IsDir: true, UID: 1001}
	f.Infos["/home/claude/.local/bin/ai"] = &system.FileInfo{Mode: 0o755}
	f.Handlers["getfacl"] = func(system.Command) (system.Output, error) {
		return system.Output{Stdout: "user::rwx\nuser:emluk:rwx\nuser:claude:rwx\ndefault:user:emluk:rwx\ndefault:user:claude:rwx\n"}, nil
	}
	f.Handlers["systemctl --no-ask-password --user -M claude@ is-active docker.service"] = func(system.Command) (system.Output, error) {
		return system.Output{Stdout: "active\n"}, nil
	}
	f.Handlers["[claude] docker info"] = func(system.Command) (system.Output, error) {
		return system.Output{Stdout: `["name=seccomp","name=rootless","name=cgroupns"]`}, nil
	}
}

func env(f *system.Fake, mode provision.Mode, approvals ...string) (*provisioning.Env, *rec) {
	r := &rec{}
	j, _ := state.Load(f, "/var/lib/agent-workspace/provisioning.json")
	o := provision.Options{DesktopUser: "emluk", Approvals: approvals}
	if err := o.Normalize(); err != nil {
		panic(err)
	}
	return &provisioning.Env{Sys: f, Opts: o, Mode: mode, Journal: j, Report: r, Values: map[string]string{}}, r
}

func notInstalled(pkgs ...string) func(system.Command) (system.Output, error) {
	return func(c system.Command) (system.Output, error) {
		for _, p := range pkgs {
			if c.Args[len(c.Args)-1] == p {
				return system.Output{Code: 1}, errNotInstalled
			}
		}
		return system.Output{}, nil
	}
}

var errNotInstalled = &notInstalledErr{}

type notInstalledErr struct{}

func (*notInstalledErr) Error() string { return "not installed" }

func TestAdoptExistingSandbox(t *testing.T) {
	f := host()
	adoptable(f)
	e, r := env(f, provision.ModeAdopt)
	_, err := provisioning.Run(context.Background(), "arch", Steps("base", "agentws/base:0.1.0"), nil, e)
	if err != nil {
		t.Fatalf("adopt: %v (steps %+v)", err, r.steps)
	}
	for _, id := range []string{"account", "rootless-docker", "workspace-root", "auth-volume", "launcher"} {
		if a := r.action(id); a != provision.ActionAdopt {
			t.Errorf("%s: action %s, want adopt", id, a)
		}
	}
	// Adoption must not modify the account, its daemon or the projects.
	for _, forbidden := range []string{"useradd", "setfacl", "chmod", "[claude] dockerd-rootless-setuptool.sh", "docker volume create", "gpasswd"} {
		if f.DidRun(forbidden) {
			t.Errorf("adoption ran %q", forbidden)
		}
	}
	if !f.DidRun("systemctl --no-ask-password --user -M claude@ enable aw-worker.service") {
		t.Error("worker service not installed")
	}
	if !strings.Contains(string(f.Files[linux.WorkerEnvFile]), "AW_ALLOW_UIDS=1000") || !strings.Contains(string(f.Files[linux.WorkerEnvFile]), "AW_SHARED_AUTH_VOLUME=claude-home") {
		t.Errorf("worker env: %s", f.Files[linux.WorkerEnvFile])
	}
	// Uninstall keeps the adopted account, daemon, projects and volume.
	ue, ur := env(f, provision.ModeUninstall)
	if _, err := provisioning.Run(context.Background(), "arch", Steps("base", "agentws/base:0.1.0"), nil, ue); err != nil {
		t.Fatal(err)
	}
	if f.DidRun("userdel") || f.DidRun("[claude] docker volume rm") || f.DidRun("systemctl --no-ask-password --user -M claude@ disable --now docker.service") {
		t.Fatal("uninstall removed pre-existing resources")
	}
	if ur.state("worker-service") != provision.StateDone {
		t.Errorf("application-owned worker service not removed: %+v", ur.steps)
	}
}

func TestFreshInstallNeedsApprovals(t *testing.T) {
	f := host()
	f.Handlers["pacman -Q"] = notInstalled("docker", "acl")
	e, r := env(f, provision.ModeInstall)
	_, err := provisioning.Run(context.Background(), "arch", Steps("base", "agentws/base:0.1.0"), nil, e)
	if err == nil || r.state("packages") != provision.StateNeedsApproval {
		t.Fatalf("expected to stop for package approval, got %v %+v", err, r.steps)
	}
	if f.DidRun("pacman -S") {
		t.Fatal("packages installed without approval")
	}
	if r.action("account") != provision.ActionCreate || r.action("workspace-root") != provision.ActionCreate {
		t.Fatalf("plan: %+v", r.plan.Steps)
	}
}

func TestAURRequiresUnprivilegedBuild(t *testing.T) {
	f := host()
	f.Handlers["pacman -Q docker-rootless-extras"] = notInstalled("docker-rootless-extras")
	e, r := env(f, provision.ModeInstall, "packages")
	provisioning.Run(context.Background(), "arch", Steps("base", "x"), nil, e)
	if r.state("aur:docker-rootless-extras") != provision.StateManual {
		t.Fatalf("AUR step must ask for an unprivileged build first: %+v", r.steps)
	}
	if _, err := BuildAUR(context.Background(), f, "docker-rootless-extras"); err == nil {
		t.Fatal("AUR build must refuse to run as root")
	}
	f.Root = false
	if _, err := BuildAUR(context.Background(), f, "some-other-package"); err == nil {
		t.Fatal("only known AUR packages may be built")
	}
}

func TestPersonalHomeNeverChangedSilently(t *testing.T) {
	f := host()
	adoptable(f)
	f.Infos["/home/emluk"].Mode = fs.ModeDir | 0o755
	e, r := env(f, provision.ModeAdopt)
	provisioning.Run(context.Background(), "arch", Steps("base", "x"), nil, e)
	if r.state("home-isolation") != provision.StateNeedsApproval || f.Infos["/home/emluk"].Mode.Perm() != 0o755 {
		t.Fatalf("home permissions changed without approval: %+v", r.steps)
	}
	e, _ = env(f, provision.ModeAdopt, "home-permissions")
	provisioning.Run(context.Background(), "arch", Steps("base", "x"), nil, e)
	if f.Infos["/home/emluk"].Mode.Perm() != 0o700 {
		t.Fatal("approved change not applied")
	}
}

func TestOptionsValidation(t *testing.T) {
	for _, o := range []provision.Options{
		{DesktopUser: "emluk", WorkerUser: "root"},
		{DesktopUser: "emluk", WorkerUser: "emluk"},
		{DesktopUser: "emluk", WorkspaceRoot: "/srv/../etc"},
		{DesktopUser: "emluk", WorkspaceRoot: "relative"},
		{DesktopUser: "emluk; rm -rf /"},
		{DesktopUser: "emluk", Approvals: []string{"x y"}},
	} {
		if err := o.Normalize(); err == nil {
			t.Errorf("expected rejection: %+v", o)
		}
	}
}

func TestSubIDAllocation(t *testing.T) {
	a, z := linux.AllocateSubIDs(nil)
	if a != 131072 || z != a+65535 {
		t.Fatalf("got %d-%d", a, z)
	}
}
