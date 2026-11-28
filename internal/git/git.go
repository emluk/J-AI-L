// Package git runs Git inside a workspace's agent container. The desktop
// user's Git credentials are never involved.
package git

import (
	"context"
	"regexp"
	"strconv"
	"strings"
	"time"

	"agentws/internal/docker"
	"agentws/internal/rpc"
	"agentws/pkg/pathsafe"
	"agentws/pkg/protocol"
)

// Workspaces resolves the running agent container and project directory.
type Workspaces interface {
	AgentContainer(ctx context.Context, id string) (string, error)
	ProjectDir(id string) (string, error)
}

// Files reads workspace files (for diff contents).
type Files interface {
	Read(p protocol.FsReadParams) (*protocol.FsReadResult, error)
}

type Service struct {
	dk    *docker.Client
	ws    Workspaces
	files Files
}

func New(dk *docker.Client, ws Workspaces, files Files) *Service {
	return &Service{dk: dk, ws: ws, files: files}
}

// git runs git inside the agent container. The desktop user's Git
// credentials are never involved; remote auth must be configured in the
// workspace explicitly.
func (w *Service) git(ctx context.Context, ws string, args ...string) (string, error) {
	return w.gitIn(ctx, ws, nil, args...)
}

func (w *Service) gitIn(ctx context.Context, ws string, stdin []byte, args ...string) (string, error) {
	name, err := w.ws.AgentContainer(ctx, ws)
	if err != nil {
		return "", err
	}
	dir, err := w.ws.ProjectDir(ws)
	if err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	full := append([]string{"git", "-c", "core.quotepath=off", "-c", "safe.directory=*", "-c", "color.ui=false"}, args...)
	so, se, code, err := w.dk.Run(ctx, name, full, dir,
		[]string{"GIT_TERMINAL_PROMPT=0", "GIT_OPTIONAL_LOCKS=0", "LC_ALL=C"}, stdin)
	if err != nil {
		return so, err
	}
	if code != 0 {
		msg := strings.TrimSpace(se)
		if msg == "" {
			msg = strings.TrimSpace(so)
		}
		return so, &protocol.RPCError{Code: "git_failed", Message: msg}
	}
	return so, nil
}

func (w *Service) gitStatus(ctx context.Context, ws string) (*protocol.GitStatus, error) {
	st := &protocol.GitStatus{Staged: []protocol.GitFile{}, Modified: []protocol.GitFile{}, Untracked: []protocol.GitFile{}}
	out, err := w.git(ctx, ws, "status", "--porcelain=v2", "--branch", "-z", "--untracked-files=all")
	if err != nil {
		if re, ok := err.(*protocol.RPCError); ok && strings.Contains(re.Message, "not a git repository") {
			return st, nil
		}
		return nil, err
	}
	st.IsRepo = true
	parseStatus(out, st)
	return st, nil
}

func parseStatus(out string, st *protocol.GitStatus) {
	recs := strings.Split(out, "\x00")
	for i := 0; i < len(recs); i++ {
		r := recs[i]
		switch {
		case strings.HasPrefix(r, "# branch.head "):
			st.Branch = strings.TrimPrefix(r, "# branch.head ")
		case strings.HasPrefix(r, "# branch.upstream "):
			st.Upstream = strings.TrimPrefix(r, "# branch.upstream ")
		case strings.HasPrefix(r, "# branch.ab "):
			f := strings.Fields(strings.TrimPrefix(r, "# branch.ab "))
			if len(f) == 2 {
				st.Ahead, _ = strconv.Atoi(strings.TrimPrefix(f[0], "+"))
				st.Behind, _ = strconv.Atoi(strings.TrimPrefix(f[1], "-"))
			}
		case strings.HasPrefix(r, "1 "), strings.HasPrefix(r, "2 "), strings.HasPrefix(r, "u "):
			n := 9
			if r[0] == '2' {
				n = 10
			} else if r[0] == 'u' {
				n = 11
			}
			f := strings.SplitN(r, " ", n)
			if len(f) < n {
				continue
			}
			xy, p := f[1], f[n-1]
			if r[0] == '2' {
				i++ // skip original path
			}
			gf := protocol.GitFile{Path: p, Index: string(xy[0]), Worktree: string(xy[1])}
			if xy[0] != '.' {
				st.Staged = append(st.Staged, gf)
			}
			if xy[1] != '.' {
				st.Modified = append(st.Modified, gf)
			}
		case strings.HasPrefix(r, "? "):
			st.Untracked = append(st.Untracked, protocol.GitFile{Path: r[2:], Index: "?", Worktree: "?"})
		}
	}
}

func (w *Service) gitLog(ctx context.Context, ws string) ([]protocol.GitCommitInfo, error) {
	out, err := w.git(ctx, ws, "log", "-n", "200", "--format=%H%x1f%an%x1f%aI%x1f%s%x1e")
	if err != nil {
		if re, ok := err.(*protocol.RPCError); ok && (strings.Contains(re.Message, "does not have any commits") || strings.Contains(re.Message, "not a git repository")) {
			return []protocol.GitCommitInfo{}, nil
		}
		return nil, err
	}
	res := []protocol.GitCommitInfo{}
	for _, rec := range strings.Split(out, "\x1e") {
		f := strings.Split(strings.TrimSpace(rec), "\x1f")
		if len(f) != 4 {
			continue
		}
		t, _ := time.Parse(time.RFC3339, f[2])
		res = append(res, protocol.GitCommitInfo{Hash: f[0], Author: f[1], Date: t, Subject: f[3]})
	}
	return res, nil
}

func (w *Service) gitDiff(ctx context.Context, p protocol.GitDiffParams) (*protocol.GitDiffResult, error) {
	rel, err := pathsafe.MustBeChild(p.Path)
	if err != nil {
		return nil, protocol.NewError(protocol.ErrPathEscape, "invalid path")
	}
	res := &protocol.GitDiffResult{}
	args := []string{"diff", "--no-ext-diff"}
	if p.Staged {
		args = append(args, "--cached")
	}
	res.Diff, err = w.git(ctx, p.WorkspaceID, append(args, "--", rel)...)
	if err != nil {
		return nil, err
	}
	// Original: HEAD for staged diffs, the index for unstaged diffs.
	origRef := ":" + rel
	if p.Staged {
		origRef = "HEAD:" + rel
	}
	res.Original, _ = w.git(ctx, p.WorkspaceID, "show", origRef)
	if p.Staged {
		res.Modified, _ = w.git(ctx, p.WorkspaceID, "show", ":"+rel)
	} else {
		r, err := w.files.Read(protocol.FsReadParams{WorkspaceID: p.WorkspaceID, Path: rel, Length: 2 << 20})
		if err == nil {
			res.Modified = string(r.Data)
		}
	}
	return res, nil
}

func (w *Service) gitStage(ctx context.Context, p protocol.GitStageParams) error {
	if len(p.Paths) == 0 {
		return protocol.NewError(protocol.ErrBadRequest, "no paths")
	}
	paths := make([]string, 0, len(p.Paths))
	for _, x := range p.Paths {
		c, err := pathsafe.Clean(x)
		if err != nil {
			return protocol.NewError(protocol.ErrPathEscape, "invalid path "+x)
		}
		paths = append(paths, c)
	}
	var err error
	if p.Unstage {
		_, err = w.git(ctx, p.WorkspaceID, append([]string{"reset", "-q", "--"}, paths...)...)
	} else {
		_, err = w.git(ctx, p.WorkspaceID, append([]string{"add", "--"}, paths...)...)
	}
	return err
}

func (w *Service) gitCommit(ctx context.Context, p protocol.GitCommitParams) (any, error) {
	if strings.TrimSpace(p.Message) == "" || len(p.Message) > 64<<10 {
		return nil, protocol.NewError(protocol.ErrBadRequest, "commit message required")
	}
	out, err := w.gitIn(ctx, p.WorkspaceID, []byte(p.Message), "commit", "-F", "-")
	if err != nil {
		if strings.Contains(err.Error(), "user.email") || strings.Contains(err.Error(), "Author identity unknown") {
			err = &protocol.RPCError{Code: "git_identity", Message: "Git author identity is not configured in this workspace",
				Hint: "Run `git config user.name` and `git config user.email` in the workspace terminal"}
		}
		return nil, err
	}
	return map[string]string{"output": out}, nil
}

var branchName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/-]{0,199}$`)

func (w *Service) gitBranch(ctx context.Context, p protocol.GitBranchParams) error {
	if !branchName.MatchString(p.Name) || strings.Contains(p.Name, "..") || strings.HasSuffix(p.Name, ".lock") {
		return protocol.NewError(protocol.ErrBadRequest, "invalid branch name")
	}
	if _, err := w.git(ctx, p.WorkspaceID, "check-ref-format", "--branch", p.Name); err != nil {
		return protocol.NewError(protocol.ErrBadRequest, "invalid branch name")
	}
	var err error
	if p.Checkout {
		_, err = w.git(ctx, p.WorkspaceID, "switch", "-c", p.Name)
	} else {
		_, err = w.git(ctx, p.WorkspaceID, "branch", p.Name)
	}
	return err
}

// Register exposes Git operations.
func (w *Service) Register(r *rpc.Router) {
	rpc.Handle(r, protocol.MGitStatus, func(ctx context.Context, p protocol.WorkspaceRef) (any, error) {
		return w.gitStatus(ctx, p.WorkspaceID)
	})
	rpc.Handle(r, protocol.MGitLog, func(ctx context.Context, p protocol.WorkspaceRef) (any, error) { return w.gitLog(ctx, p.WorkspaceID) })
	rpc.Handle(r, protocol.MGitDiff, func(ctx context.Context, p protocol.GitDiffParams) (any, error) { return w.gitDiff(ctx, p) })
	rpc.Handle(r, protocol.MGitStage, func(ctx context.Context, p protocol.GitStageParams) (any, error) { return nil, w.gitStage(ctx, p) })
	rpc.Handle(r, protocol.MGitCommit, func(ctx context.Context, p protocol.GitCommitParams) (any, error) { return w.gitCommit(ctx, p) })
	rpc.Handle(r, protocol.MGitBranch, func(ctx context.Context, p protocol.GitBranchParams) (any, error) { return nil, w.gitBranch(ctx, p) })
	rpc.Handle(r, protocol.MGitBundleCreate, func(ctx context.Context, p protocol.GitBundleParams) (any, error) {
		return CreateBundle(w.runner(ctx, p.WorkspaceID), p.File)
	})
	rpc.Handle(r, protocol.MGitBundleApply, func(ctx context.Context, p protocol.GitApplyParams) (any, error) {
		return nil, ApplySigned(w.runner(ctx, p.WorkspaceID), p)
	})
	rpc.Handle(r, protocol.MGitMarkPushed, func(ctx context.Context, p protocol.GitMarkPushedParams) (any, error) {
		return nil, MarkPushed(w.runner(ctx, p.WorkspaceID), p)
	})
	rpc.Handle(r, protocol.MGitIdentity, func(ctx context.Context, p protocol.GitIdentityParams) (any, error) {
		return nil, SetIdentity(w.runner(ctx, p.WorkspaceID), p)
	})
}
