package git

import (
	"context"
	"regexp"
	"strings"

	"agentws/pkg/protocol"
)

// Commits are signed and pushed on the desktop, never in the workspace. The
// worker only exports the current branch as a bundle and applies the signed
// result, both inside the agent container.

var (
	bundleFile = regexp.MustCompile(`^jail-[A-Za-z0-9-]{8,64}\.bundle$`)
	objectID   = regexp.MustCompile(`^([0-9a-f]{40}|[0-9a-f]{64})$`)
)

// Runner runs git with the given arguments in a project directory.
type Runner func(stdin []byte, args ...string) (string, error)

func (w *Service) runner(ctx context.Context, ws string) Runner {
	return func(stdin []byte, args ...string) (string, error) { return w.gitIn(ctx, ws, stdin, args...) }
}

func validBranch(b string) bool {
	return branchName.MatchString(b) && !strings.Contains(b, "..") && !strings.HasSuffix(b, ".lock")
}

// CreateBundle writes the checked-out branch (and remote-tracking refs, which
// mark already published commits) to GitTransferDir/file.
func CreateBundle(run Runner, file string) (*protocol.GitBundleInfo, error) {
	if !bundleFile.MatchString(file) {
		return nil, protocol.NewError(protocol.ErrBadRequest, "invalid bundle name")
	}
	if gd, err := run(nil, "rev-parse", "--git-dir"); err != nil {
		return nil, err
	} else if strings.TrimSpace(gd) != ".git" {
		return nil, protocol.NewError(protocol.ErrUnsupported, "signing needs the project directory to be the repository root with a .git directory")
	}
	ref, err := run(nil, "symbolic-ref", "-q", "HEAD")
	ref = strings.TrimSpace(ref)
	if err != nil || !strings.HasPrefix(ref, "refs/heads/") {
		return nil, protocol.NewError(protocol.ErrConflict, "HEAD is not on a branch; switch to a branch first")
	}
	tip, err := run(nil, "rev-parse", "--verify", "-q", ref)
	if err != nil {
		return nil, protocol.NewError(protocol.ErrConflict, "the branch has no commits yet")
	}
	if _, err := run(nil, "bundle", "create", "-q", protocol.GitTransferDir+"/"+file, ref, "--remotes"); err != nil {
		return nil, err
	}
	return &protocol.GitBundleInfo{Branch: strings.TrimPrefix(ref, "refs/heads/"), Tip: strings.TrimSpace(tip)}, nil
}

// ApplySigned moves the branch to the signed commits in the bundle, but only
// if it has not moved meanwhile and the signed tip has exactly the same
// content as the old one.
func ApplySigned(run Runner, p protocol.GitApplyParams) error {
	if !bundleFile.MatchString(p.File) || !validBranch(p.Branch) || !objectID.MatchString(p.Old) || !objectID.MatchString(p.New) {
		return protocol.NewError(protocol.ErrBadRequest, "invalid parameters")
	}
	ref := "refs/heads/" + p.Branch
	cur, err := run(nil, "rev-parse", "--verify", "-q", ref)
	if err != nil || strings.TrimSpace(cur) != p.Old {
		return protocol.NewError(protocol.ErrConflict, "the branch changed while signing; nothing was replaced")
	}
	const tmp = "refs/jail/signed"
	defer run(nil, "update-ref", "-d", tmp)
	if _, err := run(nil, "fetch", "-q", "--no-tags", "--no-write-fetch-head", protocol.GitTransferDir+"/"+p.File, "+refs/heads/signed:"+tmp); err != nil {
		return err
	}
	got, err := run(nil, "rev-parse", "--verify", "-q", tmp)
	if err != nil || strings.TrimSpace(got) != p.New {
		return protocol.NewError(protocol.ErrConflict, "the signed bundle does not contain the expected commit")
	}
	oldTree, err1 := run(nil, "rev-parse", p.Old+"^{tree}")
	newTree, err2 := run(nil, "rev-parse", p.New+"^{tree}")
	if err1 != nil || err2 != nil || strings.TrimSpace(oldTree) != strings.TrimSpace(newTree) {
		return protocol.NewError(protocol.ErrConflict, "the signed commits differ in content; nothing was replaced")
	}
	_, err = run(nil, "update-ref", "-m", "J-AI-L: signed commits", ref, p.New, p.Old)
	return err
}

// MarkPushed records a pushed commit as refs/remotes/jail/<branch> so that
// later signing never rewrites published history.
func MarkPushed(run Runner, p protocol.GitMarkPushedParams) error {
	if !validBranch(p.Branch) || !objectID.MatchString(p.Commit) {
		return protocol.NewError(protocol.ErrBadRequest, "invalid parameters")
	}
	_, err := run(nil, "update-ref", "-m", "J-AI-L: pushed", "refs/remotes/jail/"+p.Branch, p.Commit)
	return err
}

var identityEmail = regexp.MustCompile(`^[^\s<>@]+@[^\s<>@]+$`)

// SetIdentity sets the author identity for commits made in the workspace.
func SetIdentity(run Runner, p protocol.GitIdentityParams) error {
	name, email := strings.TrimSpace(p.Name), strings.TrimSpace(p.Email)
	if name == "" || len(name) > 200 || strings.ContainsAny(name, "<>\n\r\x00") || len(email) > 200 || !identityEmail.MatchString(email) {
		return protocol.NewError(protocol.ErrBadRequest, "enter a name and an e-mail address")
	}
	if _, err := run(nil, "config", "user.name", name); err != nil {
		return err
	}
	_, err := run(nil, "config", "user.email", email)
	return err
}
