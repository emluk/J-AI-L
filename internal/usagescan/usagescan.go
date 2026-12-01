// Package usagescan lets the controller collect token usage from the agent
// session records the worker keeps: the agent authentication volumes (which
// outlive containers) and, for files that only exist inside a running agent
// container, the container itself.
//
// Only extracted usage records leave the worker; conversation content never
// does. Volumes are read from the worker side through os.Root, so nothing is
// mounted into containers and no container gains access to anything.
package usagescan

import (
	"context"
	"errors"
	"io"
	"path"
	"strconv"
	"strings"
	"time"

	"agentws/internal/docker"
	"agentws/internal/rpc"
	"agentws/internal/usage/agentlog"
	"agentws/internal/workspace"
	"agentws/pkg/protocol"
)

const (
	agentHome     = "/home/agent"
	maxFiles      = 50000
	maxChunk      = 8 << 20
	containerPref = "container:"
)

// Workspaces is the part of the workspace manager the scanner needs.
type Workspaces interface {
	IDs() []string
	Spec(id string) (*protocol.WorkspaceSpec, error)
	AuthVolume(p protocol.AuthProfileRef) string
	Config() workspace.Config
}

type Service struct {
	dk *docker.Client
	ws Workspaces
}

func New(dk *docker.Client, ws Workspaces) *Service { return &Service{dk: dk, ws: ws} }

func (s *Service) Register(r *rpc.Router) {
	rpc.Handle(r, protocol.MUsageSources, func(ctx context.Context, _ rpc.Empty) (any, error) { return s.Sources(ctx) })
	rpc.Handle(r, protocol.MUsageRead, func(ctx context.Context, p protocol.UsageReadParams) (any, error) { return s.Read(ctx, p) })
}

// root is a usage directory inside a volume (relative to its mountpoint) or
// inside the agent container (relative to the agent's home).
type root struct {
	agent string
	dir   string
}

func (s *Service) volumeRoots() []root {
	if s.ws.Config().AuthVolumeLayout == "home" {
		return []root{{agentlog.AgentClaude, ".claude/projects"}, {agentlog.AgentCodex, ".codex/sessions"}, {agentlog.AgentCodex, ".codex/archived_sessions"}}
	}
	return []root{{agentlog.AgentClaude, "projects"}}
}

// containerRoots are read through the running container when they are not in
// a volume (Codex keeps its sessions in $HOME/.codex).
func (s *Service) containerRoots() []root {
	if s.ws.Config().AuthVolumeLayout == "home" {
		return nil
	}
	return []root{{agentlog.AgentCodex, ".codex/sessions"}, {agentlog.AgentCodex, ".codex/archived_sessions"}}
}

// volumes returns the agent authentication volumes known to this worker.
func (s *Service) volumes(ctx context.Context) []string {
	seen := map[string]bool{}
	var out []string
	add := func(v string) {
		if v != "" && !seen[v] {
			seen[v] = true
			out = append(out, v)
		}
	}
	add(s.ws.Config().SharedAuthVolume)
	for _, id := range s.ws.IDs() {
		if sp, err := s.ws.Spec(id); err == nil {
			add(s.ws.AuthVolume(sp.Auth))
		}
	}
	// Volumes of deleted workspaces or profiles still hold history.
	if names, err := s.dk.VolumeNames(ctx, "aw-auth-"); err == nil {
		for _, n := range names {
			add(n)
		}
	}
	return out
}

func (s *Service) Sources(ctx context.Context) (*protocol.UsageSourcesResult, error) {
	res := &protocol.UsageSourcesResult{Sources: []protocol.UsageSource{}}
	for _, vol := range s.volumes(ctx) {
		mp, err := s.dk.VolumeMountpoint(ctx, vol)
		if err != nil {
			if !docker.IsNotFound(err) {
				res.Errors = append(res.Errors, vol+": "+err.Error())
			}
			continue
		}
		for _, r := range s.volumeRoots() {
			a := agentlog.ByAgent(r.agent)
			files, err := agentlog.Walk(path.Join(mp, r.dir), a, maxFiles)
			if err != nil {
				continue // the agent never ran with this volume
			}
			for _, f := range files {
				res.Sources = append(res.Sources, protocol.UsageSource{Volume: vol, Path: r.dir + "/" + f.Rel, Agent: r.agent,
					Size: f.Size, MTime: f.MTime.UnixMilli()})
			}
		}
	}
	if roots := s.containerRoots(); len(roots) > 0 {
		for _, id := range s.ws.IDs() {
			name := workspace.AgentContainerName(id)
			if c, err := s.dk.ContainerInspect(ctx, name); err != nil || !c.State.Running {
				continue
			}
			list, err := s.listInContainer(ctx, name, roots)
			if err != nil {
				res.Errors = append(res.Errors, id+": "+err.Error())
				continue
			}
			for i := range list {
				list[i].Volume = containerPref + id
			}
			res.Sources = append(res.Sources, list...)
		}
	}
	return res, nil
}

// listInContainer lists rollout files below the agent's home. The output is
// produced by the (untrusted) container and parsed defensively.
func (s *Service) listInContainer(ctx context.Context, name string, roots []root) ([]protocol.UsageSource, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	var out []protocol.UsageSource
	for _, r := range roots {
		dir := agentHome + "/" + r.dir
		so, _, code, err := s.dk.Run(ctx, name, []string{"find", dir, "-maxdepth", "5", "-type", "f", "-name", "rollout-*.jsonl",
			"-printf", "%s %T@ %P\\n"}, "/", nil, nil)
		if err != nil {
			return nil, err
		}
		if code != 0 && so == "" {
			continue // directory does not exist
		}
		for _, line := range strings.Split(so, "\n") {
			parts := strings.SplitN(line, " ", 3)
			if len(parts) != 3 {
				continue
			}
			size, err1 := strconv.ParseInt(parts[0], 10, 64)
			mt, err2 := strconv.ParseFloat(parts[1], 64)
			rel := parts[2]
			if err1 != nil || err2 != nil || size < 0 || !validRel(rel) || !agentlog.ByAgent(r.agent).Matches(rel) {
				continue
			}
			out = append(out, protocol.UsageSource{Path: r.dir + "/" + rel, Agent: r.agent, Size: size, MTime: int64(mt * 1000)})
			if len(out) >= maxFiles {
				return out, nil
			}
		}
	}
	return out, nil
}

func validRel(p string) bool {
	if p == "" || len(p) > 1024 || strings.HasPrefix(p, "/") || strings.ContainsAny(p, "\x00\n\\") {
		return false
	}
	for _, seg := range strings.Split(p, "/") {
		if seg == "" || seg == "." || seg == ".." {
			return false
		}
	}
	return true
}

// rootOf checks that p lies below one of the allowed roots for the agent.
func rootOf(roots []root, agent, p string) (root, string, bool) {
	for _, r := range roots {
		if r.agent == agent && strings.HasPrefix(p, r.dir+"/") {
			rel := strings.TrimPrefix(p, r.dir+"/")
			if validRel(rel) {
				return r, rel, true
			}
		}
	}
	return root{}, "", false
}

func (s *Service) Read(ctx context.Context, p protocol.UsageReadParams) (*protocol.UsageReadResult, error) {
	a := agentlog.ByAgent(p.Agent)
	if a == nil {
		return nil, protocol.NewError(protocol.ErrBadRequest, "unknown agent")
	}
	if len(p.State) > 8192 || len(p.Head) > 64 || p.Offset < 0 {
		return nil, protocol.NewError(protocol.ErrBadRequest, "invalid checkpoint")
	}
	cp := agentlog.Checkpoint{Offset: p.Offset, Head: p.Head, State: p.State}
	if id, ok := strings.CutPrefix(p.Volume, containerPref); ok {
		r, rel, ok := rootOf(s.containerRoots(), p.Agent, p.Path)
		if !ok || !workspace.ValidID(id) {
			return nil, protocol.NewError(protocol.ErrBadRequest, "path outside the agent's usage directories")
		}
		if _, err := s.ws.Spec(id); err != nil {
			return nil, err
		}
		return s.readInContainer(ctx, workspace.AgentContainerName(id), agentHome+"/"+r.dir+"/"+rel, a, rel, cp)
	}
	allowed := false
	for _, v := range s.volumes(ctx) {
		allowed = allowed || v == p.Volume
	}
	if !allowed {
		return nil, protocol.NewError(protocol.ErrBadRequest, "not an agent volume")
	}
	r, rel, ok := rootOf(s.volumeRoots(), p.Agent, p.Path)
	if !ok {
		return nil, protocol.NewError(protocol.ErrBadRequest, "path outside the agent's usage directories")
	}
	mp, err := s.dk.VolumeMountpoint(ctx, p.Volume)
	if err != nil {
		return nil, err
	}
	res, err := agentlog.ReadFile(path.Join(mp, r.dir), rel, a, cp, agentlog.DefaultLimits)
	if err != nil {
		return nil, protocol.Errorf(protocol.ErrNotFound, "reading usage file: %v", err)
	}
	return &res, nil
}

// readInContainer reads a chunk of a file inside the running agent container.
// The output is: "<size>\n", the first min(size, 1024) bytes, then the bytes
// from the offset (at most maxChunk).
func (s *Service) readInContainer(ctx context.Context, name, file string, a agentlog.Adapter, rel string, cp agentlog.Checkpoint) (*protocol.UsageReadResult, error) {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	script := `f="$1"; [ -f "$f" ] && [ ! -L "$f" ] || exit 3; wc -c < "$f"; head -c 1024 "$f"; tail -c +$(( $2 + 1 )) "$f" | head -c $3`
	so, _, code, err := s.dk.Run(ctx, name, []string{"sh", "-c", script, "sh", file, strconv.FormatInt(cp.Offset, 10), strconv.Itoa(maxChunk)}, "/", nil, nil)
	if err != nil {
		return nil, err
	}
	if code != 0 {
		return nil, protocol.Errorf(protocol.ErrNotFound, "usage file not readable in the container")
	}
	nl := strings.IndexByte(so, '\n')
	if nl <= 0 {
		return nil, errors.New("unexpected output")
	}
	size, err := strconv.ParseInt(strings.TrimSpace(so[:nl]), 10, 64)
	if err != nil || size < 0 {
		return nil, errors.New("unexpected output")
	}
	body := []byte(so[nl+1:])
	hn := int(min(size, 1024))
	if len(body) < hn {
		return nil, errors.New("short read")
	}
	head, chunk := body[:hn], body[hn:]
	off := min(cp.Offset, size)
	if int64(len(chunk)) > size-off {
		chunk = chunk[:size-off]
	}
	view := &chunkView{head: head, off: off, data: chunk}
	end := off + int64(len(chunk))
	res := agentlog.Read(view, end, a, rel, cp, agentlog.DefaultLimits)
	if res.Reset && off > 0 {
		// The file was replaced or truncated: read it again from the start.
		return s.readInContainer(ctx, name, file, a, rel, agentlog.Checkpoint{})
	}
	res.Size = size
	res.More = res.More || end < size
	return &res, nil
}

// chunkView exposes the bytes fetched from the container as a file that ends
// after the chunk.
type chunkView struct {
	head []byte
	off  int64
	data []byte
}

func (c *chunkView) ReadAt(p []byte, at int64) (int, error) {
	var src []byte
	switch {
	case at >= c.off && at <= c.off+int64(len(c.data)):
		src = c.data[at-c.off:]
	case at+int64(len(p)) <= int64(len(c.head)):
		src = c.head[at:]
	default:
		return 0, io.ErrUnexpectedEOF
	}
	n := copy(p, src)
	if n < len(p) {
		return n, io.EOF
	}
	return n, nil
}

var _ io.ReaderAt = (*chunkView)(nil)
