package guest

import (
	"context"
	"strings"

	"agentws/internal/provisioning"
	"agentws/internal/provisioning/linux"
	"agentws/internal/provisioning/system"
	"agentws/pkg/provision"
)

// Docker's apt repository signing key fingerprint (verified before use).
const dockerKeyFingerprint = "9DC858229FC7DD38854AE2D88D81803C0EBFCD88"

var debianPackages = []string{"docker-ce", "docker-ce-cli", "docker-ce-rootless-extras", "docker-compose-plugin", "uidmap", "dbus-user-session", "acl", "slirp4netns", "fuse-overlayfs"}

// DebianPackages installs Docker (including rootless extras) from Docker's
// signed apt repository inside a dedicated guest. The guest is created by
// this application, so no separate approval is needed for its packages.
type DebianPackages struct{}

func (DebianPackages) ID() string    { return "guest-packages" }
func (DebianPackages) Title() string { return "Guest packages" }

func missing(ctx context.Context, env *provisioning.Env) []string {
	var m []string
	for _, p := range debianPackages {
		if out, err := env.Sys.Run(ctx, system.Command{Path: "dpkg-query", Args: []string{"-W", "-f=${Status}", p}}); err != nil || !strings.Contains(out.Stdout, "install ok installed") {
			m = append(m, p)
		}
	}
	return m
}

func (DebianPackages) Plan(ctx context.Context, env *provisioning.Env) (provision.PlannedStep, error) {
	if m := missing(ctx, env); len(m) > 0 {
		return provision.PlannedStep{Action: provision.ActionCreate, Privileged: true, Changes: []string{"apt-get install " + strings.Join(m, " ")}}, nil
	}
	return provision.PlannedStep{Action: provision.ActionNone}, nil
}

func (DebianPackages) Apply(ctx context.Context, env *provisioning.Env) error {
	run := func(prog string, args ...string) error {
		_, err := env.Sys.Run(ctx, system.Command{Path: prog, Args: args, Env: []string{"DEBIAN_FRONTEND=noninteractive"}})
		return err
	}
	if err := run("apt-get", "update"); err != nil {
		return err
	}
	if err := run("apt-get", "install", "-y", "ca-certificates", "curl", "gnupg"); err != nil {
		return err
	}
	if err := env.Sys.MkdirAll("/etc/apt/keyrings", 0o755); err != nil {
		return err
	}
	if err := run("sh", "-c", `curl -fsSL https://download.docker.com/linux/debian/gpg | gpg --dearmor -o /etc/apt/keyrings/docker.gpg.new`); err != nil {
		return err
	}
	out, err := env.Sys.Run(ctx, system.Command{Path: "gpg", Args: []string{"--show-keys", "--with-colons", "/etc/apt/keyrings/docker.gpg.new"}})
	if err != nil || !strings.Contains(out.Stdout, dockerKeyFingerprint) {
		env.Sys.Remove("/etc/apt/keyrings/docker.gpg.new")
		return &keyError{}
	}
	if err := run("mv", "/etc/apt/keyrings/docker.gpg.new", "/etc/apt/keyrings/docker.gpg"); err != nil {
		return err
	}
	codename, _ := env.Sys.Run(ctx, system.Command{Path: "sh", Args: []string{"-c", `. /etc/os-release && echo "$VERSION_CODENAME"`}})
	arch, _ := env.Sys.Run(ctx, system.Command{Path: "dpkg", Args: []string{"--print-architecture"}})
	src := "deb [arch=" + strings.TrimSpace(arch.Stdout) + " signed-by=/etc/apt/keyrings/docker.gpg] https://download.docker.com/linux/debian " + strings.TrimSpace(codename.Stdout) + " stable\n"
	if err := env.Sys.WriteFile("/etc/apt/sources.list.d/docker.list", []byte(src), 0o644); err != nil {
		return err
	}
	if err := run("apt-get", "update"); err != nil {
		return err
	}
	return run("apt-get", append([]string{"install", "-y", "--no-install-recommends"}, debianPackages...)...)
}

type keyError struct{}

func (*keyError) Error() string {
	return "Docker repository key fingerprint mismatch; refusing to add the repository"
}

// Steps returns the steps run inside a guest.
func Steps(baseTemplate, baseImage string) []provisioning.Step {
	return append([]provisioning.Step{DebianPackages{}}, linux.Steps(baseTemplate, baseImage)...)
}
