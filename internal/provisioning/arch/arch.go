// Package arch provisions an Arch Linux host: official packages through
// pacman (with approval), the AUR rootless helper built unprivileged and
// installed only with a user-approved digest, then the shared Linux steps.
package arch

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"

	"agentws/internal/provisioning"
	"agentws/internal/provisioning/linux"
	"agentws/internal/provisioning/validation"
	"agentws/pkg/provision"
)

// Official packages required on the host (Wails/WebKitGTK are dependencies of
// the desktop package itself).
var Official = []string{"docker", "docker-compose", "acl", "rootlesskit", "slirp4netns", "fuse-overlayfs"}

// AUR packages; never built as root.
var AUR = []string{"docker-rootless-extras"}

func installed(ctx context.Context, env *provisioning.Env, pkgs []string) (missing []string) {
	for _, p := range pkgs {
		if _, err := env.Sys.Run(ctx, cmd("pacman", "-Q", p)); err != nil {
			missing = append(missing, p)
		}
	}
	return missing
}

// Packages installs missing official packages.
type Packages struct{}

func (Packages) ID() string    { return "packages" }
func (Packages) Title() string { return "Required system packages" }

func (Packages) Plan(ctx context.Context, env *provisioning.Env) (provision.PlannedStep, error) {
	m := installed(ctx, env, Official)
	if len(m) == 0 {
		return provision.PlannedStep{Action: provision.ActionNone}, nil
	}
	return provision.PlannedStep{Action: provision.ActionModify, Privileged: true, Approval: "packages",
		Changes: []string{"pacman -S --needed " + strings.Join(m, " ") + " (official repositories)"}}, nil
}

func (Packages) Apply(ctx context.Context, env *provisioning.Env) error {
	m := installed(ctx, env, Official)
	_, err := env.Sys.Run(ctx, cmd("pacman", append([]string{"-S", "--needed", "--noconfirm"}, m...)...))
	return err
}

// AURPackage installs a package the desktop user built from the AUR
// (`aw-provisioner aur-build`) after the user approved its digest.
type AURPackage struct{ Name string }

func (s AURPackage) ID() string    { return "aur:" + s.Name }
func (s AURPackage) Title() string { return s.Name + " (AUR)" }

func (s AURPackage) Plan(ctx context.Context, env *provisioning.Env) (provision.PlannedStep, error) {
	if len(installed(ctx, env, []string{s.Name})) == 0 {
		return provision.PlannedStep{Action: provision.ActionNone}, nil
	}
	file, digest := env.Opts.AURPackageFile[s.Name], env.Opts.AURPackageSHA256[s.Name]
	if file == "" || digest == "" {
		return provision.PlannedStep{Action: provision.ActionManual,
			Detail: s.Name + " comes from the AUR (community-maintained). Build it as your own user first: aw-provisioner aur-build " + s.Name}, nil
	}
	return provision.PlannedStep{Action: provision.ActionModify, Privileged: true, Approval: "aur:" + s.Name,
		Changes: []string{fmt.Sprintf("pacman -U %s (sha256 %s, built by %s)", file, digest, env.Opts.DesktopUser)}}, nil
}

func (s AURPackage) Apply(ctx context.Context, env *provisioning.Env) error {
	file, want := env.Opts.AURPackageFile[s.Name], env.Opts.AURPackageSHA256[s.Name]
	du, err := env.Sys.LookupUser(env.Opts.DesktopUser)
	if err != nil {
		return err
	}
	// The package must be a regular file inside the desktop user's build cache,
	// owned by that user, and match the approved digest.
	if !strings.HasPrefix(file, du.Home+"/.cache/agent-workspace/aur/") || strings.Contains(file, "..") || !strings.HasSuffix(file, ".pkg.tar.zst") {
		return fmt.Errorf("package file must come from the agent-workspace AUR build cache")
	}
	fi, err := env.Sys.Stat(file)
	if err != nil || fi.IsDir || fi.UID != du.UID {
		return fmt.Errorf("package file %s is not a file owned by %s", file, du.Name)
	}
	data, err := env.Sys.ReadFile(file)
	if err != nil {
		return err
	}
	sum := sha256.Sum256(data)
	if got := hex.EncodeToString(sum[:]); got != strings.ToLower(want) {
		return fmt.Errorf("package digest %s does not match the approved %s", got, want)
	}
	_, err = env.Sys.Run(ctx, cmd("pacman", "-U", "--noconfirm", file))
	return err
}

// Steps returns the full Arch plan.
func Steps(baseTemplate, baseImage string) []provisioning.Step {
	steps := []provisioning.Step{Packages{}}
	for _, p := range AUR {
		steps = append(steps, AURPackage{Name: p})
	}
	return append(steps, linux.Steps(baseTemplate, baseImage)...)
}

func Validator(workerBinary string) provisioning.Validator {
	return validation.Linux{WorkerBinary: workerBinary, SocketPath: linux.SocketPath}
}
