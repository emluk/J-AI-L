package controller

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"agentws/internal/logs"
	"agentws/internal/signing"
	"agentws/pkg/protocol"
)

// Signing and pushing are separate, explicit user actions. Both run Git as
// the desktop user in a private temporary repository that only receives the
// workspace branch as a bundle (see internal/signing); the repository is
// removed when the action ends.

// SigningPlan is shown before signing.
type SigningPlan struct {
	Branch string `json:"branch"`
	signing.Plan
}

type exported struct {
	info *protocol.GitBundleInfo
	repo *signing.Repo
	dir  string
}

func (a *App) transferPath(name string) string { return protocol.GitTransferDir + "/" + name }

func (a *App) deleteTransfer(ws, name string) {
	_ = a.workspaceCall(ws, time.Minute, protocol.MFsDelete, protocol.FsPath{WorkspaceID: ws, Path: a.transferPath(name)}, nil)
}

// exportBranch copies the workspace's current branch into a new private
// repository. The caller must remove e.dir.
func (a *App) exportBranch(ctx context.Context, ws string) (*exported, error) {
	if _, err := a.workspace(ws); err != nil {
		return nil, err
	}
	parent := filepath.Join(a.dataDir, "signing")
	if err := os.MkdirAll(parent, 0o700); err != nil {
		return nil, err
	}
	dir, err := os.MkdirTemp(parent, "op-")
	if err != nil {
		return nil, err
	}
	ok := false
	defer func() {
		if !ok {
			os.RemoveAll(dir)
		}
	}()
	name := newID("jail-", 12) + ".bundle"
	var info protocol.GitBundleInfo
	defer a.deleteTransfer(ws, name)
	if err := a.workspaceCall(ws, 5*time.Minute, protocol.MGitBundleCreate, protocol.GitBundleParams{WorkspaceID: ws, File: name}, &info); err != nil {
		return nil, err
	}
	local := filepath.Join(dir, "in.bundle")
	if err := a.downloadTo(ws, a.transferPath(name), local); err != nil {
		return nil, err
	}
	repo := &signing.Repo{Dir: filepath.Join(dir, "repo")}
	if err := repo.Init(ctx); err != nil {
		return nil, err
	}
	tip, err := repo.Import(ctx, local, info.Branch)
	if err != nil {
		return nil, err
	}
	if tip != info.Tip {
		return nil, errors.New("the workspace branch changed during the transfer; try again")
	}
	ok = true
	return &exported{info: &info, repo: repo, dir: dir}, nil
}

// PrepareSigning lists the newest commits of the workspace branch and which
// of them can be signed.
func (a *App) PrepareSigning(workspaceID string) (*SigningPlan, error) {
	ctx, cancel := context.WithTimeout(a.ctx, 5*time.Minute)
	defer cancel()
	e, err := a.exportBranch(ctx, workspaceID)
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(e.dir)
	p, err := e.repo.SigningPlan(ctx, 100)
	if err != nil {
		return nil, err
	}
	return &SigningPlan{Branch: e.info.Branch, Plan: *p}, nil
}

// SignCommits signs the newest count commits of the branch with the desktop
// user's Git signing configuration and replaces them in the workspace. tip
// is the branch tip that was reviewed; if the agent committed since, nothing
// happens.
func (a *App) SignCommits(workspaceID, tip string, count int) (int, error) {
	ctx, cancel := context.WithTimeout(a.ctx, 15*time.Minute) // includes waiting for the passphrase
	defer cancel()
	e, err := a.exportBranch(ctx, workspaceID)
	if err != nil {
		return 0, err
	}
	defer os.RemoveAll(e.dir)
	if e.info.Tip != tip {
		return 0, errors.New("the branch has new commits since you reviewed it; review again")
	}
	p, err := e.repo.SigningPlan(ctx, max(count, 1))
	if err != nil {
		return 0, err
	}
	if count < 1 || count > p.Max {
		return 0, fmt.Errorf("can sign between 1 and %d commits", p.Max)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Sign %d commit(s) on branch %q with your Git signing key?\n\n", count, e.info.Branch)
	for _, c := range p.Commits[:count] {
		fmt.Fprintf(&b, "%s  %s\n", c.Hash[:9], trimRunes(c.Subject, 70))
	}
	b.WriteString("\nThe commits are re-created with you as committer; their content, authors and messages stay the same. Nothing is pushed.")
	if !a.ui.Confirm("Sign commits", b.String()) {
		return 0, errCancelled
	}
	base, newTip, err := e.repo.Sign(ctx, tip, count)
	if err != nil {
		return 0, err
	}
	out := filepath.Join(e.dir, "signed.bundle")
	if err := e.repo.ExportSigned(ctx, out, base); err != nil {
		return 0, err
	}
	name := newID("jail-", 12) + ".bundle"
	defer a.deleteTransfer(workspaceID, name)
	if err := a.uploadFile(workspaceID, out, a.transferPath(name)); err != nil {
		return 0, err
	}
	err = a.workspaceCall(workspaceID, 5*time.Minute, protocol.MGitBundleApply,
		protocol.GitApplyParams{WorkspaceID: workspaceID, File: name, Branch: e.info.Branch, Old: tip, New: newTip}, nil)
	a.logs.Get(logs.Transfers).Info("sign commits", "workspace", workspaceID, "branch", e.info.Branch, "count", count, "tip", newTip, "err", err)
	if err != nil {
		return 0, err
	}
	return count, nil
}

func pushKey(ws string) string { return "push-target:" + ws }

// GetPushTarget returns the remote address commits are pushed to.
func (a *App) GetPushTarget(workspaceID string) (string, error) {
	if _, err := a.workspace(workspaceID); err != nil {
		return "", err
	}
	v, _ := a.db.Setting(pushKey(workspaceID))
	return v, nil
}

// SetPushTarget sets the remote address after native confirmation. It is
// stored on the desktop; the workspace's own Git remotes are never used.
func (a *App) SetPushTarget(workspaceID, remote string) error {
	w, err := a.workspace(workspaceID)
	if err != nil {
		return err
	}
	remote = strings.TrimSpace(remote)
	if remote == "" {
		return a.db.SetSetting(pushKey(workspaceID), "")
	}
	if err := signing.ValidRemote(remote); err != nil {
		return err
	}
	if cur, _ := a.db.Setting(pushKey(workspaceID)); cur == remote {
		return nil
	}
	if !a.ui.Confirm("Push target", fmt.Sprintf("Push commits from workspace %q to:\n\n%s\n\nPushing always needs a separate confirmation and uses your own Git credentials.", w.Name, remote)) {
		return errCancelled
	}
	return a.db.SetSetting(pushKey(workspaceID), remote)
}

// PushBranch pushes the workspace branch to the push target with the desktop
// user's credentials after native confirmation. It never force-pushes and
// never signs.
func (a *App) PushBranch(workspaceID string) (int, error) {
	remote, err := a.GetPushTarget(workspaceID)
	if err != nil {
		return 0, err
	}
	if remote == "" {
		return 0, errors.New("set a push target first")
	}
	if err := signing.ValidRemote(remote); err != nil {
		return 0, err
	}
	ctx, cancel := context.WithTimeout(a.ctx, 15*time.Minute)
	defer cancel()
	e, err := a.exportBranch(ctx, workspaceID)
	if err != nil {
		return 0, err
	}
	defer os.RemoveAll(e.dir)
	p, err := e.repo.PlanPush(ctx, remote, e.info.Branch)
	if err != nil {
		return 0, err
	}
	if p.Total == 0 {
		return 0, a.markPushed(workspaceID, e.info.Branch, e.info.Tip)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Push %d commit(s) on branch %q to\n%s ?\n\n", p.Total, e.info.Branch, remote)
	if p.Unsigned > 0 {
		fmt.Fprintf(&b, "WARNING: %d of them are NOT signed.\n\n", p.Unsigned)
	} else {
		b.WriteString("All of them are signed.\n\n")
	}
	for _, c := range p.Commits[:min(len(p.Commits), 15)] {
		mark := "unsigned"
		if c.Verified {
			mark = "verified"
		} else if c.Signed {
			mark = "signed"
		}
		fmt.Fprintf(&b, "%s  [%s]  %s\n", c.Hash[:9], mark, trimRunes(c.Subject, 60))
	}
	if p.Total > 15 {
		fmt.Fprintf(&b, "… and %d more\n", p.Total-15)
	}
	if !a.ui.Confirm("Push", b.String()) {
		return 0, errCancelled
	}
	err = e.repo.Push(ctx, remote, e.info.Branch, e.info.Tip)
	a.logs.Get(logs.Transfers).Info("push", "workspace", workspaceID, "branch", e.info.Branch, "remote", remote, "count", p.Total, "unsigned", p.Unsigned, "err", err)
	if err != nil {
		return 0, err
	}
	return p.Total, a.markPushed(workspaceID, e.info.Branch, e.info.Tip)
}

func (a *App) markPushed(ws, branch, tip string) error {
	return a.workspaceCall(ws, time.Minute, protocol.MGitMarkPushed, protocol.GitMarkPushedParams{WorkspaceID: ws, Branch: branch, Commit: tip}, nil)
}

// SetGitIdentity sets the author of commits made in the workspace.
func (a *App) SetGitIdentity(workspaceID, name, email string) error {
	return a.workspaceCall(workspaceID, time.Minute, protocol.MGitIdentity, protocol.GitIdentityParams{WorkspaceID: workspaceID, Name: name, Email: email}, nil)
}

func trimRunes(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n-1]) + "…"
}
