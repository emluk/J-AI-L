// Package signing signs and pushes workspace commits on the desktop, as the
// desktop user, with the user's own Git configuration, signing key and
// credentials.
//
// Git is never run as the desktop user inside a workspace project: the agent
// controls its .git/config, hooks and attributes, so doing so would run
// agent-chosen programs outside the sandbox. Instead commits arrive as a git
// bundle (pure object data) in a private, temporary bare repository. Signed
// commits are re-created with `git commit-tree -S`, which needs no checkout,
// so no agent-controlled filters or hooks ever run.
package signing

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Repo is a private bare repository used for one signing or push operation.
type Repo struct {
	Dir string
	Env []string // extra environment, appended to the desktop user's
}

const work = "refs/heads/work"

// ErrDiverged means the remote branch has commits the workspace does not.
var ErrDiverged = errors.New("the remote branch has commits that are not in the workspace; bring them into the workspace first (for example git pull in a workspace terminal)")

func (r *Repo) git(ctx context.Context, stdin []byte, args ...string) (string, error) {
	// Hooks are off: the repository is a throwaway and must behave the same
	// for every user. Received objects are checked for corruption.
	full := append([]string{"-c", "core.hooksPath=/dev/null", "-c", "transfer.fsckObjects=true", "-c", "advice.detachedHead=false"}, args...)
	cmd := exec.CommandContext(ctx, "git", full...)
	cmd.Dir = r.Dir
	cmd.Env = append(append(os.Environ(), "GIT_TERMINAL_PROMPT=0"), r.Env...)
	if stdin != nil {
		cmd.Stdin = bytes.NewReader(stdin)
	}
	var so, se bytes.Buffer
	cmd.Stdout, cmd.Stderr = &so, &se
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(se.String())
		if len(msg) > 2000 {
			msg = msg[len(msg)-2000:]
		}
		if msg == "" {
			msg = err.Error()
		}
		return so.String(), fmt.Errorf("git %s: %s", args[0], msg)
	}
	return so.String(), nil
}

func (r *Repo) line(ctx context.Context, args ...string) (string, error) {
	out, err := r.git(ctx, nil, args...)
	return strings.TrimSpace(out), err
}

// Init creates the bare repository in r.Dir.
func (r *Repo) Init(ctx context.Context) error {
	if err := os.MkdirAll(r.Dir, 0o700); err != nil {
		return err
	}
	_, err := r.git(ctx, nil, "init", "-q", "--bare")
	return err
}

// Import fetches the workspace branch (as refs/heads/work) and its
// remote-tracking refs from a bundle and returns the branch tip.
func (r *Repo) Import(ctx context.Context, bundle, branch string) (string, error) {
	heads, err := r.git(ctx, nil, "bundle", "list-heads", bundle)
	if err != nil {
		return "", err
	}
	specs := []string{"+refs/heads/" + branch + ":" + work}
	if strings.Contains(heads, " refs/remotes/") {
		specs = append(specs, "+refs/remotes/*:refs/remotes/*")
	}
	if _, err := r.git(ctx, nil, append([]string{"fetch", "-q", "--no-tags", "--no-write-fetch-head", bundle}, specs...)...); err != nil {
		return "", err
	}
	return r.line(ctx, "rev-parse", "--verify", "-q", work)
}

// Commit describes a commit for review.
type Commit struct {
	Hash     string    `json:"hash"`
	Subject  string    `json:"subject"`
	Author   string    `json:"author"`
	Date     time.Time `json:"date"`
	Signed   bool      `json:"signed"`   // carries a signature
	Verified bool      `json:"verified"` // signature verified by the desktop user's Git
	Pushed   bool      `json:"pushed"`   // reachable from a remote-tracking ref
	Merge    bool      `json:"merge"`
}

const logFormat = "%H%x1f%P%x1f%an <%ae>%x1f%aI%x1f%G?%x1f%s%x1e"

func (r *Repo) commits(ctx context.Context, args ...string) ([]Commit, error) {
	out, err := r.git(ctx, nil, append([]string{"log", "--format=" + logFormat}, args...)...)
	if err != nil {
		return nil, err
	}
	var res []Commit
	for _, rec := range strings.Split(out, "\x1e") {
		f := strings.Split(strings.TrimSpace(rec), "\x1f")
		if len(f) != 6 {
			continue
		}
		t, _ := time.Parse(time.RFC3339, f[3])
		res = append(res, Commit{Hash: f[0], Merge: strings.Count(f[1], " ") > 0, Author: f[2], Date: t, Verified: f[4] == "G", Subject: f[5]})
	}
	// %G? cannot tell "unsigned" from "unverifiable" for every signature
	// format, so presence is read from the commit headers.
	hashes := make([]string, len(res))
	for i := range res {
		hashes[i] = res[i].Hash
	}
	signed, err := r.signedSet(ctx, hashes)
	if err != nil {
		return nil, err
	}
	for i := range res {
		res[i].Signed = signed[res[i].Hash]
	}
	return res, nil
}

// signedSet reports which of the commits carry a signature.
func (r *Repo) signedSet(ctx context.Context, hashes []string) (map[string]bool, error) {
	set := map[string]bool{}
	if len(hashes) == 0 {
		return set, nil
	}
	out, err := r.git(ctx, []byte(strings.Join(hashes, "\n")+"\n"), "cat-file", "--batch")
	if err != nil {
		return nil, err
	}
	rest := out
	for rest != "" {
		hdr, after, ok := strings.Cut(rest, "\n")
		f := strings.Fields(hdr)
		if !ok || len(f) != 3 {
			return nil, errors.New("unexpected cat-file output")
		}
		size, err := strconv.Atoi(f[2])
		if err != nil || size > len(after) {
			return nil, errors.New("unexpected cat-file output")
		}
		set[f[0]] = parseCommit(after[:size]).signed
		rest = strings.TrimPrefix(after[size:], "\n")
	}
	return set, nil
}

func (r *Repo) unpublished(ctx context.Context, tip string) (map[string]bool, error) {
	out, err := r.git(ctx, nil, "rev-list", tip, "--not", "--remotes")
	if err != nil {
		return nil, err
	}
	set := map[string]bool{}
	for _, h := range strings.Fields(out) {
		set[h] = true
	}
	return set, nil
}

// Plan lists the newest commits of the branch (first-parent) for signing.
type Plan struct {
	Tip     string   `json:"tip"`
	Commits []Commit `json:"commits"`
	Default int      `json:"default"` // newest unsigned, unpublished commits
	Max     int      `json:"max"`     // newest unpublished commits (signable)
}

func (r *Repo) SigningPlan(ctx context.Context, limit int) (*Plan, error) {
	tip, err := r.line(ctx, "rev-parse", "--verify", "-q", work)
	if err != nil {
		return nil, err
	}
	cs, err := r.commits(ctx, "--first-parent", "-n", strconv.Itoa(limit), work)
	if err != nil {
		return nil, err
	}
	open, err := r.unpublished(ctx, tip)
	if err != nil {
		return nil, err
	}
	p := &Plan{Tip: tip, Commits: cs}
	stopDefault := false
	for i := range cs {
		cs[i].Pushed = !open[cs[i].Hash]
		if cs[i].Pushed {
			break
		}
		p.Max = i + 1
		if cs[i].Signed {
			stopDefault = true
		}
		if !stopDefault {
			p.Default = i + 1
		}
	}
	for i := p.Max; i < len(cs); i++ {
		cs[i].Pushed = !open[cs[i].Hash]
	}
	return p, nil
}

type rawCommit struct {
	tree, author, encoding string
	parents                []string
	signed                 bool
	message                []byte
}

func parseCommit(raw string) rawCommit {
	var c rawCommit
	head, msg, _ := strings.Cut(raw, "\n\n")
	c.message = []byte(msg)
	for _, l := range strings.Split(head, "\n") {
		k, v, _ := strings.Cut(l, " ")
		switch k {
		case "tree":
			c.tree = v
		case "parent":
			c.parents = append(c.parents, v)
		case "author":
			c.author = v
		case "encoding":
			c.encoding = v
		case "gpgsig", "gpgsig-sha256":
			c.signed = true
		}
	}
	return c
}

var identLine = regexp.MustCompile(`^(.*) <([^<>]*)> (\d+ [+-]\d{4})$`)

// Sign re-creates the newest n first-parent commits, signed by the desktop
// user, as refs/heads/signed. The content (trees, authors, messages) is
// unchanged; the committer is the desktop user. It returns the unchanged
// parent below the rewritten range ("" when the root commit was rewritten)
// and the new tip.
func (r *Repo) Sign(ctx context.Context, tip string, n int) (base, newTip string, err error) {
	p, err := r.SigningPlan(ctx, n)
	if err != nil {
		return "", "", err
	}
	if p.Tip != tip {
		return "", "", errors.New("the branch changed; review the commits again")
	}
	if n < 1 || n > p.Max {
		return "", "", fmt.Errorf("can sign between 1 and %d commits", p.Max)
	}
	chain := p.Commits[:n]
	mapped := map[string]string{}
	for i := n - 1; i >= 0; i-- {
		raw, err := r.git(ctx, nil, "cat-file", "commit", chain[i].Hash)
		if err != nil {
			return "", "", err
		}
		c := parseCommit(raw)
		m := identLine.FindStringSubmatch(c.author)
		if m == nil || c.tree == "" {
			return "", "", fmt.Errorf("commit %s has an unexpected format", chain[i].Hash[:12])
		}
		if i == n-1 && len(c.parents) > 0 {
			base = c.parents[0]
		}
		var args []string
		if c.encoding != "" {
			args = append(args, "-c", "i18n.commitEncoding="+c.encoding)
		}
		args = append(args, "commit-tree", c.tree)
		for _, par := range c.parents {
			if np, ok := mapped[par]; ok {
				par = np
			}
			args = append(args, "-p", par)
		}
		args = append(args, "-S", "-F", "-")
		rr := *r
		rr.Env = append(append([]string{}, r.Env...), "GIT_AUTHOR_NAME="+m[1], "GIT_AUTHOR_EMAIL="+m[2], "GIT_AUTHOR_DATE="+m[3])
		out, err := rr.git(ctx, c.message, args...)
		if err != nil {
			return "", "", signHint(err)
		}
		mapped[chain[i].Hash] = strings.TrimSpace(out)
	}
	newTip = mapped[chain[0].Hash]
	if _, err := r.git(ctx, nil, "update-ref", "refs/heads/signed", newTip); err != nil {
		return "", "", err
	}
	return base, newTip, nil
}

func signHint(err error) error {
	s := err.Error()
	if strings.Contains(s, "gpg") || strings.Contains(s, "sign") {
		return fmt.Errorf("%w\n\nCheck that Git signing works in a terminal on this computer (git commit -S), and that gpg-agent uses a graphical pinentry: J-AI-L has no terminal to ask for the passphrase", err)
	}
	return err
}

// ExportSigned writes refs/heads/signed to a bundle that only needs base.
func (r *Repo) ExportSigned(ctx context.Context, out, base string) error {
	args := []string{"bundle", "create", "-q", out, "refs/heads/signed"}
	if base != "" {
		args = append(args, "^"+base)
	}
	_, err := r.git(ctx, nil, args...)
	return err
}

// PushPlan compares the branch with the remote.
type PushPlan struct {
	Branch    string   `json:"branch"`
	Tip       string   `json:"tip"`
	RemoteTip string   `json:"remoteTip"`
	Commits   []Commit `json:"commits"` // newest first, at most 50
	Total     int      `json:"total"`
	Unsigned  int      `json:"unsigned"`
}

// PlanPush asks the remote (with the desktop user's credentials) which
// commits it already has.
func (r *Repo) PlanPush(ctx context.Context, remote, branch string) (*PushPlan, error) {
	tip, err := r.line(ctx, "rev-parse", "--verify", "-q", work)
	if err != nil {
		return nil, err
	}
	out, err := r.git(ctx, nil, "ls-remote", "--heads", remote)
	if err != nil {
		return nil, err
	}
	p := &PushPlan{Branch: branch, Tip: tip}
	var known []string
	sc := bufio.NewScanner(strings.NewReader(out))
	for sc.Scan() {
		sha, ref, ok := strings.Cut(sc.Text(), "\t")
		if !ok {
			continue
		}
		have := r.has(ctx, sha)
		if ref == "refs/heads/"+branch {
			p.RemoteTip = sha
			if !have {
				return nil, ErrDiverged
			}
		}
		if have {
			known = append(known, sha)
		}
	}
	if p.RemoteTip != "" {
		if _, err := r.git(ctx, nil, "merge-base", "--is-ancestor", p.RemoteTip, tip); err != nil {
			return nil, ErrDiverged
		}
	}
	list, err := r.git(ctx, nil, append([]string{"rev-list", tip, "--not"}, known...)...)
	if err != nil {
		return nil, err
	}
	hashes := strings.Fields(list)
	p.Total = len(hashes)
	if p.Total == 0 {
		return p, nil
	}
	signed, err := r.signedSet(ctx, hashes)
	if err != nil {
		return nil, err
	}
	for _, h := range hashes {
		if !signed[h] {
			p.Unsigned++
		}
	}
	if len(hashes) > 50 {
		hashes = hashes[:50]
	}
	p.Commits, err = r.commits(ctx, append([]string{"--no-walk=unsorted"}, hashes...)...)
	return p, err
}

func (r *Repo) has(ctx context.Context, sha string) bool {
	_, err := r.git(ctx, nil, "cat-file", "-e", sha+"^{commit}")
	return err == nil
}

// Push pushes tip to the branch on the remote. It never forces.
func (r *Repo) Push(ctx context.Context, remote, branch, tip string) error {
	_, err := r.git(ctx, nil, "push", "--porcelain", remote, tip+":refs/heads/"+branch)
	return err
}

var scpLike = regexp.MustCompile(`^[A-Za-z0-9._-]+@[A-Za-z0-9.-]+:[A-Za-z0-9._~/-][A-Za-z0-9._~/+-]*$`)

// ValidRemote accepts https://, ssh:// and user@host:path remotes. Anything
// else (local paths, ext::, file://, embedded passwords) is rejected:
// credentials belong in the user's credential helper or SSH agent.
func ValidRemote(s string) error {
	bad := errors.New("use an https://, ssh:// or user@host:path address")
	if s == "" || len(s) > 500 || strings.HasPrefix(s, "-") || strings.ContainsFunc(s, func(r rune) bool { return r <= ' ' || r == 0x7f }) || strings.Contains(s, "::") {
		return bad
	}
	if scpLike.MatchString(s) {
		return nil
	}
	u, err := url.Parse(s)
	if err != nil || u.Host == "" || u.Path == "" || u.RawQuery != "" || u.Fragment != "" {
		return bad
	}
	switch u.Scheme {
	case "https":
		if u.User != nil {
			return errors.New("do not put credentials in the address; Git uses your credential helper")
		}
	case "ssh":
		if _, has := u.User.Password(); has {
			return errors.New("do not put credentials in the address; Git uses your SSH agent")
		}
	default:
		return bad
	}
	return nil
}
