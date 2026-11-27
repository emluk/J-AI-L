package arch

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"agentws/internal/provisioning/system"
)

var aurName = regexp.MustCompile(`^[a-z0-9][a-z0-9@._+-]{0,99}$`)

// BuildResult describes an unprivileged AUR build for user review.
type BuildResult struct {
	Package        string `json:"package"`
	File           string `json:"file"`
	SHA256         string `json:"sha256"`
	PKGBUILDSHA256 string `json:"pkgbuildSha256"`
	PKGBUILD       string `json:"pkgbuild"`
}

// BuildAUR clones and builds an AUR package as the calling (non-root) user in
// ~/.cache/agent-workspace/aur. It never runs as root.
func BuildAUR(ctx context.Context, sys system.System, name string) (*BuildResult, error) {
	if sys.IsRoot() {
		return nil, errors.New("AUR packages must never be built as root; run this as your own user")
	}
	if !aurName.MatchString(name) || !contains(AUR, name) {
		return nil, fmt.Errorf("%s is not an AUR package used by Agent Workspace", name)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	base := filepath.Join(home, ".cache", "agent-workspace", "aur")
	dir := filepath.Join(base, name)
	if err := os.MkdirAll(base, 0o700); err != nil {
		return nil, err
	}
	os.RemoveAll(dir) // always build from a fresh clone
	if _, err := sys.Run(ctx, system.Command{Path: "git", Args: []string{"clone", "--depth", "1", "https://aur.archlinux.org/" + name + ".git", dir}}); err != nil {
		return nil, err
	}
	pkgbuild, err := os.ReadFile(filepath.Join(dir, "PKGBUILD"))
	if err != nil {
		return nil, err
	}
	if _, err := sys.Run(ctx, system.Command{Path: "makepkg", Args: []string{"--noconfirm", "--cleanbuild"}, Dir: dir}); err != nil {
		return nil, err
	}
	out, err := sys.Run(ctx, system.Command{Path: "makepkg", Args: []string{"--packagelist"}, Dir: dir})
	if err != nil {
		return nil, err
	}
	file := strings.TrimSpace(strings.Split(strings.TrimSpace(out.Stdout), "\n")[0])
	data, err := os.ReadFile(file)
	if err != nil {
		return nil, err
	}
	ps, fs := sha256.Sum256(pkgbuild), sha256.Sum256(data)
	return &BuildResult{Package: name, File: file, SHA256: hex.EncodeToString(fs[:]), PKGBUILDSHA256: hex.EncodeToString(ps[:]), PKGBUILD: string(pkgbuild)}, nil
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}
