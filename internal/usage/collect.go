package usage

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"agentws/internal/usage/agentlog"
	"agentws/internal/usage/store"
	"agentws/pkg/protocol"
)

// Collector states shown in diagnostics.
const (
	StatusActive      = "active"
	StatusHistorical  = "historical_only"
	StatusPartial     = "partial"
	StatusUnsupported = "unsupported"
	StatusError       = "error"
	StatusDisabled    = "disabled"
	StatusNotFound    = "not_detected"
)

// CollectorStatus describes one collection source.
type CollectorStatus struct {
	ID           string `json:"id"`
	Kind         string `json:"kind"` // live | container | host
	Agent        string `json:"agent,omitempty"`
	Label        string `json:"label"`
	Dir          string `json:"dir,omitempty"`
	Installation string `json:"installation,omitempty"`
	Status       string `json:"status"`
	LastSuccess  int64  `json:"lastSuccess"`
	LastError    string `json:"lastError,omitempty"`
	Files        int    `json:"files"`
	PartialFiles int    `json:"partialFiles"`
	Processed    int    `json:"processed"`
	Imported     int    `json:"imported"`
	Duplicates   int    `json:"duplicates"`
	Skipped      int    `json:"skipped"`
	Invalid      int    `json:"invalid"`
	// Earliest and Records describe the stored usage of this source.
	Earliest int64 `json:"earliest"`
	Records  int64 `json:"records"`
}

func (c *CollectorStatus) add(st store.InsertStats, processed, skipped, invalid int) {
	c.Processed += processed
	c.Imported += st.Inserted
	c.Duplicates += st.Duplicates + st.Deleted
	c.Skipped += skipped
	c.Invalid += invalid
}

// collector updates (and persists) a collector status.
func (s *Service) collector(id string, fn func(c *CollectorStatus)) {
	s.mu.Lock()
	c := s.collectors[id]
	if c == nil {
		c = &CollectorStatus{ID: id}
		s.collectors[id] = c
	}
	fn(c)
	cp := *c
	s.mu.Unlock()
	if err := s.st.PutDoc("usage_collectors", id, cp); err != nil {
		s.log.Warn("saving collector status failed", "err", err)
	}
}

func (s *Service) srcLock(source string) *sync.Mutex {
	s.mu.Lock()
	defer s.mu.Unlock()
	m := s.srcLocks[source]
	if m == nil {
		m = &sync.Mutex{}
		s.srcLocks[source] = m
	}
	return m
}

// fileSrc is one usage file of any origin.
type fileSrc struct {
	key     string // checkpoint path
	agent   string
	size    int64
	mtime   int64
	read    func(ctx context.Context, cp agentlog.Checkpoint) (*protocol.UsageReadResult, error)
	convert func(r *protocol.UsageRecord) *store.Record
}

// syncStats summarizes a synchronization pass.
type syncStats struct {
	Files        int    `json:"files"`
	FilesDone    int    `json:"filesDone"`
	FilesRead    int    `json:"filesRead"`
	PartialFiles int    `json:"partialFiles"`
	Records      int    `json:"records"`
	Imported     int    `json:"imported"`
	Updated      int    `json:"updated"`
	Duplicates   int    `json:"duplicates"`
	Skipped      int    `json:"skipped"`
	Invalid      int    `json:"invalid"`
	Errors       int    `json:"errors"`
	LastError    string `json:"lastError,omitempty"`
}

// syncFiles reads every changed file from its checkpoint and stores what it
// finds. Files are processed one at a time; cancellation is checked between
// reads, so disabling a source stops file access promptly.
func (s *Service) syncFiles(ctx context.Context, source string, files []fileSrc, progress func(syncStats)) syncStats {
	lock := s.srcLock(source)
	lock.Lock()
	defer lock.Unlock()
	st := syncStats{Files: len(files)}
	cps, err := s.st.Checkpoints(source)
	if err != nil {
		st.Errors, st.LastError = 1, err.Error()
		return st
	}
	last := time.Now()
	for _, f := range files {
		if ctx.Err() != nil {
			break
		}
		st.FilesDone++
		cp, seen := cps[f.key]
		if seen && cp.Size == f.size && cp.MTime == f.mtime {
			if cp.Partial {
				st.PartialFiles++
			}
			continue
		}
		st.FilesRead++
		c := agentlog.Checkpoint{Offset: cp.Offset, Head: cp.Head, State: cp.State}
		sessions := map[string]bool{}
		for i := 0; i < 10000 && ctx.Err() == nil; i++ {
			res, err := f.read(ctx, c)
			if err != nil {
				st.Errors++
				st.LastError = err.Error()
				break
			}
			if res.Offset < 0 || res.Offset > res.Size || len(res.Head) > 64 || len(res.State) > 8192 {
				st.Errors++
				st.LastError = "invalid read result"
				break
			}
			var recs []*store.Record
			for j := range res.Records {
				r := &res.Records[j]
				if r.Agent != f.agent || r.Validate() != nil {
					res.Invalid++
					continue
				}
				recs = append(recs, f.convert(r))
				if r.SessionID != "" {
					sessions[r.SessionID] = true
				}
			}
			ins, err := s.st.Commit(recs, &store.Checkpoint{Source: source, Path: f.key, Agent: f.agent, Offset: res.Offset,
				Size: f.size, MTime: f.mtime, Head: res.Head, State: res.State, Partial: res.Partial}, s.Price)
			if err != nil {
				st.Errors++
				st.LastError = err.Error()
				break
			}
			st.Records += len(recs)
			st.Imported += ins.Inserted
			st.Updated += ins.Updated
			st.Duplicates += ins.Duplicates + ins.Deleted
			st.Skipped += res.Skipped
			st.Invalid += res.Invalid
			if ins.Inserted+ins.Updated > 0 {
				for _, r := range recs {
					s.markDirty(r.AppSessionID, r.WorkspaceID)
				}
			}
			if res.Invalid > 0 {
				for sid := range sessions {
					s.MarkIncomplete(f.agent, sid, "unreadable records in the session file")
				}
				if len(sessions) == 0 {
					s.MarkIncomplete(f.agent, sessionFromPath(f.key), "unreadable records in the session file")
				}
			}
			if res.Partial && !res.More {
				st.PartialFiles++
			}
			c = agentlog.Checkpoint{Offset: res.Offset, Head: res.Head, State: res.State}
			if !res.More {
				break
			}
		}
		if progress != nil && time.Since(last) > 250*time.Millisecond {
			last = time.Now()
			progress(st)
		}
	}
	if progress != nil {
		progress(st)
	}
	return st
}

func sessionFromPath(p string) string {
	b := filepath.Base(strings.ReplaceAll(p, `\`, "/"))
	return strings.TrimSuffix(b, ".jsonl")
}

// convert builds a stored record from a parsed one.
func convert(r *protocol.UsageRecord, collSource, env, envID, install string, a Attribution) *store.Record {
	out := &store.Record{Key: r.Key, SourceEventID: r.SourceEventID, TS: r.Timestamp.UnixMilli(), Provider: r.Provider, Agent: r.Agent,
		AgentVersion: r.AgentVersion, Model: r.Model, WorkspaceID: a.WorkspaceID, WorkspaceName: a.WorkspaceName,
		AppSessionID: a.AppSessionID, SessionID: r.SessionID, ParentSessionID: r.ParentSessionID, ExecutionID: r.ExecutionID,
		Subagent: r.Subagent, AuthType: a.AuthType, InputTokens: r.InputTokens, OutputTokens: r.OutputTokens,
		CacheReadTokens: r.CacheReadTokens, CacheWriteTokens: r.CacheWriteTokens, CacheWrite5m: r.CacheWrite5m,
		CacheWrite1h: r.CacheWrite1h, ReasoningTokens: r.ReasoningTokens, CollectionSource: collSource,
		ExecutionEnvironment: env, EnvironmentID: envID, SourceInstallationID: install, Dimensions: r.Dimensions}
	if r.Cwd != "" {
		out.SourceProjectID = r.Cwd
		out.SourceProjectName = agentlog.ProjectName(r.Cwd)
	}
	return out
}

// ---- containers (workers) ------------------------------------------------------------

func (s *Service) containerLoop() {
	defer s.wg.Done()
	select {
	case <-s.ctx.Done():
		return
	case <-time.After(10 * time.Second): // let workers connect first
	}
	for {
		if s.enabled() {
			for _, env := range s.host.Environments() {
				s.SyncEnvironment(s.ctx, env, store.SourceLog, nil)
			}
			s.emitChanges()
		}
		select {
		case <-s.ctx.Done():
			return
		case <-time.After(time.Duration(s.Settings().ScanIntervalSec) * time.Second):
		}
	}
}

// SyncEnvironment collects outstanding usage from a worker's agent volumes
// and running agent containers. It is also called before a workspace's
// container or volumes are deleted.
func (s *Service) SyncEnvironment(ctx context.Context, env, collSource string, progress func(syncStats)) syncStats {
	id := "env:" + env
	if !s.enabled() {
		return syncStats{}
	}
	res, err := s.host.UsageSources(ctx, env)
	if err != nil {
		s.collector(id, func(c *CollectorStatus) {
			c.Kind, c.Label, c.Status, c.LastError = "container", "Worker "+env+" (agent volumes)", StatusError, err.Error()
		})
		return syncStats{Errors: 1, LastError: err.Error()}
	}
	var files []fileSrc
	for _, src := range res.Sources {
		src := src
		if agentlog.ByAgent(src.Agent) == nil || len(src.Volume) > 200 || len(src.Path) > 1024 {
			continue
		}
		install := "env:" + env + ":" + src.Volume
		files = append(files, fileSrc{key: src.Volume + "/" + src.Path, agent: src.Agent, size: src.Size, mtime: src.MTime,
			read: func(ctx context.Context, cp agentlog.Checkpoint) (*protocol.UsageReadResult, error) {
				return s.host.UsageRead(ctx, env, protocol.UsageReadParams{Volume: src.Volume, Path: src.Path, Agent: src.Agent,
					Offset: cp.Offset, Head: cp.Head, State: cp.State})
			},
			convert: func(r *protocol.UsageRecord) *store.Record {
				return convert(r, collSource, store.EnvContainer, env, install, s.host.Attribute(env, r))
			}})
	}
	st := s.syncFiles(ctx, id, files, progress)
	s.collector(id, func(c *CollectorStatus) {
		c.Kind, c.Label = "container", "Worker "+env+" (agent volumes)"
		c.Files, c.PartialFiles = st.Files, st.PartialFiles
		c.Processed += st.Records
		c.Imported += st.Imported
		c.Duplicates += st.Duplicates
		c.Skipped += st.Skipped
		c.Invalid += st.Invalid
		c.Status = StatusActive
		switch {
		case st.Errors > 0:
			c.Status, c.LastError = StatusError, st.LastError
		case len(res.Errors) > 0:
			c.Status, c.LastError = StatusPartial, strings.Join(res.Errors, "; ")
		case st.Invalid > 0 && st.Records == 0:
			c.Status, c.LastError = StatusPartial, "records could not be read; the agent's log format may have changed"
		default:
			c.LastError = ""
		}
		if st.Errors == 0 {
			c.LastSuccess = time.Now().UnixMilli()
		}
	})
	return st
}

// ---- host monitoring -------------------------------------------------------------------

// HostRoots returns the host usage directories: discovered agent
// installations and the user's additional directories.
func (s *Service) HostRoots() []agentlog.Root {
	roots := agentlog.Discover(s.hostEnv)
	for _, d := range s.Settings().ExtraDirs {
		roots = append(roots, DetectRoots(d)...)
	}
	return roots
}

// DetectRoots finds the agent usage directories in a directory the user
// chose: an agent configuration directory or a session directory itself.
func DetectRoots(dir string) []agentlog.Root {
	dir = filepath.Clean(dir)
	isDir := func(p string) bool { fi, err := os.Stat(p); return err == nil && fi.IsDir() }
	var out []agentlog.Root
	if isDir(filepath.Join(dir, "projects")) {
		out = append(out, agentlog.ManualRoot(agentlog.AgentClaude, filepath.Join(dir, "projects")))
	}
	for _, sub := range []string{"sessions", "archived_sessions"} {
		if isDir(filepath.Join(dir, sub)) {
			out = append(out, agentlog.ManualRoot(agentlog.AgentCodex, filepath.Join(dir, sub)))
		}
	}
	if len(out) == 0 {
		out = append(out, agentlog.ManualRoot(agentlog.AgentClaude, dir), agentlog.ManualRoot(agentlog.AgentCodex, dir))
	}
	return out
}

func (s *Service) startHostLocked() {
	if s.ctx == nil || s.hostCancel != nil {
		return
	}
	ctx, cancel := context.WithCancel(s.ctx)
	done := make(chan struct{})
	s.hostCancel, s.hostDone = cancel, done
	go func() {
		defer close(done)
		for {
			s.SyncHost(ctx, store.SourceLog, s.HostRoots(), nil)
			s.emitChanges()
			select {
			case <-ctx.Done():
				return
			case <-time.After(time.Duration(s.Settings().ScanIntervalSec) * time.Second):
			}
		}
	}()
}

// stopHostLocked stops host monitoring and waits until no host file is open.
func (s *Service) stopHostLocked() {
	if s.hostCancel == nil {
		return
	}
	s.hostCancel()
	done := s.hostDone
	s.hostCancel, s.hostDone = nil, nil
	s.mu.Unlock()
	<-done
	s.mu.Lock()
}

// HostActive reports whether host monitoring is running (tests).
func (s *Service) HostActive() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.hostCancel != nil
}

// SyncHost reads host usage directories (read-only).
func (s *Service) SyncHost(ctx context.Context, collSource string, roots []agentlog.Root, progress func(syncStats)) syncStats {
	var total syncStats
	auth := s.Settings().HostAuth
	type job struct {
		root  agentlog.Root
		files []fileSrc
		err   error
	}
	var jobs []job
	for _, root := range roots {
		root := root
		a := agentlog.ByAgent(root.Agent)
		j := job{root: root}
		if a == nil || !root.Exists {
			jobs = append(jobs, j)
			continue
		}
		list, err := agentlog.Walk(root.Dir, a, 200000)
		j.err = err
		for _, f := range list {
			f := f
			at := auth[root.Agent]
			if at == "" {
				at = store.AuthUnknown
			}
			j.files = append(j.files, fileSrc{key: filepath.Join(root.Dir, filepath.FromSlash(f.Rel)), agent: root.Agent, size: f.Size,
				mtime: f.MTime.UnixMilli(),
				read: func(ctx context.Context, cp agentlog.Checkpoint) (*protocol.UsageReadResult, error) {
					r, err := agentlog.ReadFile(root.Dir, f.Rel, a, cp, agentlog.DefaultLimits)
					return &r, err
				},
				convert: func(r *protocol.UsageRecord) *store.Record {
					return convert(r, collSource, store.EnvHost, "", root.Installation, Attribution{AuthType: at})
				}})
		}
		jobs = append(jobs, j)
	}
	for _, j := range jobs {
		total.Files += len(j.files)
	}
	for _, j := range jobs {
		if ctx.Err() != nil {
			break
		}
		id := "host:" + j.root.Dir
		label := map[string]string{agentlog.AgentClaude: "Claude Code", agentlog.AgentCodex: "Codex CLI"}[j.root.Agent] + " on this computer"
		if !j.root.Exists {
			s.collector(id, func(c *CollectorStatus) {
				c.Kind, c.Agent, c.Label, c.Dir, c.Installation, c.Status = "host", j.root.Agent, label, j.root.Dir, j.root.Installation, StatusNotFound
			})
			continue
		}
		base := total
		st := s.syncFiles(ctx, "host", j.files, func(p syncStats) {
			if progress != nil {
				agg := base
				agg.FilesDone += p.FilesDone
				agg.Records += p.Records
				agg.Imported += p.Imported
				agg.Duplicates += p.Duplicates
				agg.Skipped += p.Skipped
				agg.Invalid += p.Invalid
				agg.Errors += p.Errors
				progress(agg)
			}
		})
		total.FilesDone += st.FilesDone
		total.FilesRead += st.FilesRead
		total.PartialFiles += st.PartialFiles
		total.Records += st.Records
		total.Imported += st.Imported
		total.Updated += st.Updated
		total.Duplicates += st.Duplicates
		total.Skipped += st.Skipped
		total.Invalid += st.Invalid
		total.Errors += st.Errors
		if st.LastError != "" {
			total.LastError = st.LastError
		}
		walkErr := j.err
		monitoring := s.Settings().HostMonitoring
		s.collector(id, func(c *CollectorStatus) {
			c.Kind, c.Agent, c.Label, c.Dir, c.Installation = "host", j.root.Agent, label, j.root.Dir, j.root.Installation
			c.Files, c.PartialFiles = st.Files, st.PartialFiles
			c.Processed += st.Records
			c.Imported += st.Imported
			c.Duplicates += st.Duplicates
			c.Skipped += st.Skipped
			c.Invalid += st.Invalid
			c.Status, c.LastError = StatusActive, ""
			if collSource == store.SourceImport && !monitoring {
				c.Status = StatusHistorical
			}
			switch {
			case walkErr != nil:
				c.Status, c.LastError = StatusError, walkErr.Error()
			case st.Errors > 0:
				c.Status, c.LastError = StatusError, fmt.Sprintf("%d file(s) failed: %s", st.Errors, st.LastError)
			case st.Invalid > 0 && st.Records == 0:
				c.Status, c.LastError = StatusPartial, "records could not be read; the agent's log format may have changed"
			}
			if walkErr == nil && st.Errors == 0 {
				c.LastSuccess = time.Now().UnixMilli()
			}
		})
	}
	return total
}
