package signing_test

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"agentws/internal/git"
	"agentws/internal/signing"
	"agentws/pkg/protocol"
)

// fixture: a "workspace" repository (agent side, driven through the same
// functions the worker uses) and the desktop user's Git configuration with an
// SSH signing key.
type fixture struct {
	t   *testing.T
	ws  string   // workspace project directory
	env []string // desktop user's Git environment
	run git.Runner
}

func need(t *testing.T, bins ...string) {
	for _, b := range bins {
		if _, err := exec.LookPath(b); err != nil {
			t.Skipf("%s not installed", b)
		}
	}
}

func newFixture(t *testing.T) *fixture {
	need(t, "git", "ssh-keygen")
	base := t.TempDir()
	key := filepath.Join(base, "key")
	if out, err := exec.Command("ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-C", "test", "-f", key).CombinedOutput(); err != nil {
		t.Fatalf("ssh-keygen: %v %s", err, out)
	}
	pub, _ := os.ReadFile(key + ".pub")
	signers := filepath.Join(base, "allowed_signers")
	os.WriteFile(signers, []byte("desk@example.com "+string(pub)), 0o600)
	cfg := filepath.Join(base, "gitconfig")
	os.WriteFile(cfg, []byte("[user]\n\tname = Desk\n\temail = desk@example.com\n\tsigningkey = "+key+".pub\n"+
		"[gpg]\n\tformat = ssh\n[gpg \"ssh\"]\n\tallowedSignersFile = "+signers+"\n[init]\n\tdefaultBranch = main\n"), 0o600)
	f := &fixture{t: t, ws: filepath.Join(base, "project"),
		env: []string{"GIT_CONFIG_GLOBAL=" + cfg, "GIT_CONFIG_NOSYSTEM=1", "HOME=" + base}}
	os.MkdirAll(f.ws, 0o755)
	// The agent side has its own identity and no signing.
	agentEnv := []string{"GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1", "HOME=" + base,
		"GIT_AUTHOR_NAME=Agent", "GIT_AUTHOR_EMAIL=agent@example.com", "GIT_COMMITTER_NAME=Agent", "GIT_COMMITTER_EMAIL=agent@example.com"}
	f.run = func(stdin []byte, args ...string) (string, error) {
		cmd := exec.Command("git", args...)
		cmd.Dir = f.ws
		cmd.Env = append(os.Environ(), agentEnv...)
		if stdin != nil {
			cmd.Stdin = bytes.NewReader(stdin)
		}
		var so, se bytes.Buffer
		cmd.Stdout, cmd.Stderr = &so, &se
		if err := cmd.Run(); err != nil {
			return so.String(), errors.New(se.String())
		}
		return so.String(), nil
	}
	f.must("init", "-q", "-b", "main")
	return f
}

func (f *fixture) must(args ...string) string {
	f.t.Helper()
	out, err := f.run(nil, args...)
	if err != nil {
		f.t.Fatalf("git %v: %v", args, err)
	}
	return strings.TrimSpace(out)
}

func (f *fixture) commit(name string) string {
	f.t.Helper()
	os.WriteFile(filepath.Join(f.ws, name), []byte(name), 0o644)
	f.must("add", name)
	f.must("commit", "-q", "-m", "add "+name)
	return f.must("rev-parse", "HEAD")
}

// export does what the controller does: bundle in the workspace, import into
// a fresh private repository.
func (f *fixture) export(ctx context.Context) (*signing.Repo, *protocol.GitBundleInfo) {
	f.t.Helper()
	info, err := git.CreateBundle(f.run, "jail-export0001.bundle")
	if err != nil {
		f.t.Fatal(err)
	}
	r := &signing.Repo{Dir: filepath.Join(f.t.TempDir(), "repo"), Env: f.env}
	if err := r.Init(ctx); err != nil {
		f.t.Fatal(err)
	}
	tip, err := r.Import(ctx, filepath.Join(f.ws, ".git", "jail-export0001.bundle"), info.Branch)
	if err != nil || tip != info.Tip {
		f.t.Fatalf("import: %v %s %s", err, tip, info.Tip)
	}
	return r, info
}

func gitIn(t *testing.T, dir string, env []string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), env...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v %s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func TestSignApplyAndPush(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	c1 := f.commit("one")
	f.must("update-ref", "refs/remotes/origin/main", c1) // already published
	c2 := f.commit("two")
	c3 := f.commit("three")

	r, info := f.export(ctx)
	if info.Branch != "main" || info.Tip != c3 {
		t.Fatalf("info %+v", info)
	}
	plan, err := r.SigningPlan(ctx, 100)
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Commits) != 3 || plan.Default != 2 || plan.Max != 2 || !plan.Commits[2].Pushed || plan.Commits[0].Signed {
		t.Fatalf("plan %+v", plan)
	}
	if _, _, err := r.Sign(ctx, c3, 3); err == nil {
		t.Fatal("signing published history must be refused")
	}
	if _, _, err := r.Sign(ctx, c2, 1); err == nil {
		t.Fatal("signing a stale tip must be refused")
	}
	base, newTip, err := r.Sign(ctx, c3, 2)
	if err != nil {
		t.Fatal(err)
	}
	if base != c1 {
		t.Fatalf("base %s, want %s", base, c1)
	}
	gitIn(t, r.Dir, f.env, "verify-commit", newTip)
	gitIn(t, r.Dir, f.env, "verify-commit", newTip+"^")
	if got := gitIn(t, r.Dir, f.env, "rev-parse", newTip+"~2"); got != c1 {
		t.Fatalf("signed range not on top of %s: %s", c1, got)
	}
	if got := gitIn(t, r.Dir, f.env, "log", "-1", "--format=%an <%ae>|%cn|%s", newTip); got != "Agent <agent@example.com>|Desk|add three" {
		t.Fatalf("identity/message changed: %s", got)
	}
	if a, b := gitIn(t, r.Dir, f.env, "rev-parse", newTip+"^{tree}"), gitIn(t, r.Dir, f.env, "rev-parse", c3+"^{tree}"); a != b {
		t.Fatal("content changed")
	}

	// Back into the workspace.
	out := filepath.Join(f.ws, ".git", "jail-signed0001.bundle")
	if err := r.ExportSigned(ctx, out, base); err != nil {
		t.Fatal(err)
	}
	p := protocol.GitApplyParams{File: "jail-signed0001.bundle", Branch: "main", Old: c2, New: newTip}
	if err := git.ApplySigned(f.run, p); err == nil {
		t.Fatal("apply with a stale old tip must fail")
	}
	p.Old = c3
	if err := git.ApplySigned(f.run, p); err != nil {
		t.Fatal(err)
	}
	if got := f.must("rev-parse", "main"); got != newTip {
		t.Fatalf("branch not updated: %s", got)
	}
	if _, err := f.run(nil, "rev-parse", "--verify", "-q", "refs/jail/signed"); err == nil {
		t.Error("temporary ref left behind")
	}
	if st := f.must("status", "--porcelain"); st != "" {
		t.Fatalf("working tree disturbed: %q", st)
	}

	// Push is separate: plan, push, record.
	remote := filepath.Join(t.TempDir(), "remote.git")
	gitIn(t, filepath.Dir(remote), f.env, "init", "-q", "--bare", remote)
	r2, info2 := f.export(ctx)
	pp, err := r2.PlanPush(ctx, remote, "main")
	if err != nil {
		t.Fatal(err)
	}
	if pp.Total != 3 || pp.Unsigned != 1 || pp.RemoteTip != "" || !pp.Commits[0].Verified {
		t.Fatalf("push plan %+v", pp)
	}
	if err := r2.Push(ctx, remote, "main", info2.Tip); err != nil {
		t.Fatal(err)
	}
	if got := gitIn(t, remote, f.env, "rev-parse", "main"); got != newTip {
		t.Fatalf("remote at %s", got)
	}
	if err := git.MarkPushed(f.run, protocol.GitMarkPushedParams{Branch: "main", Commit: newTip}); err != nil {
		t.Fatal(err)
	}
	if pp, err := r2.PlanPush(ctx, remote, "main"); err != nil || pp.Total != 0 {
		t.Fatalf("second plan: %v %+v", err, pp)
	}

	// Pushed commits are never offered for signing again.
	f.commit("four")
	r3, _ := f.export(ctx)
	plan, _ = r3.SigningPlan(ctx, 100)
	if plan.Default != 1 || plan.Max != 1 {
		t.Fatalf("plan after push %+v", plan)
	}

	// A remote that moved on is reported, never overwritten.
	tree := gitIn(t, remote, f.env, "rev-parse", "main^{tree}")
	other := gitIn(t, remote, f.env, "commit-tree", tree, "-p", newTip, "-m", "from elsewhere")
	gitIn(t, remote, f.env, "update-ref", "refs/heads/main", other)
	if _, err := r3.PlanPush(ctx, remote, "main"); !errors.Is(err, signing.ErrDiverged) {
		t.Fatalf("expected divergence, got %v", err)
	}
}

func TestCreateBundleNeedsBranch(t *testing.T) {
	f := newFixture(t)
	if _, err := git.CreateBundle(f.run, "jail-export0001.bundle"); err == nil {
		t.Error("empty repository accepted")
	}
	c := f.commit("one")
	f.must("checkout", "-q", "--detach", c)
	if _, err := git.CreateBundle(f.run, "jail-export0001.bundle"); err == nil {
		t.Error("detached HEAD accepted")
	}
	if _, err := git.CreateBundle(f.run, "../escape.bundle"); err == nil {
		t.Error("bad bundle name accepted")
	}
}

func TestValidRemote(t *testing.T) {
	good := []string{"https://github.com/me/repo.git", "ssh://git@github.com/me/repo.git", "ssh://git@host:2222/x/y", "git@github.com:me/repo.git"}
	bad := []string{"", "/srv/x", "file:///srv/x", "ext::sh -c id", "-uhttps://x/y", "https://user:pw@github.com/x", "https://tok@github.com/x",
		"ssh://u:pw@h/x", "http://github.com/x", "git@github.com:me/repo.git --upload-pack=x", "https://github.com", "github.com:x/y"}
	for _, s := range good {
		if err := signing.ValidRemote(s); err != nil {
			t.Errorf("%q rejected: %v", s, err)
		}
	}
	for _, s := range bad {
		if signing.ValidRemote(s) == nil {
			t.Errorf("%q accepted", s)
		}
	}
}
