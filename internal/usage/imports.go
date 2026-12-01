package usage

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"time"

	"agentws/internal/usage/agentlog"
	"agentws/internal/usage/store"
)

// ImportRequest selects the sources of a historical import.
type ImportRequest struct {
	Host       bool `json:"host"`       // native agent installations on this computer
	Containers bool `json:"containers"` // J-AI-L agent volumes and containers on all connected workers
	// Directory is a session directory the user chose in a native dialog
	// (set by the controller, never by the frontend).
	Directory string `json:"-"`
}

// ImportProgress is reported while an import runs and when it ends.
type ImportProgress struct {
	ID         string `json:"id"`
	State      string `json:"state"` // running | done | cancelled | failed
	Phase      string `json:"phase"`
	FilesDone  int    `json:"filesDone"`
	FilesTotal int    `json:"filesTotal"`
	Imported   int    `json:"imported"`
	Updated    int    `json:"updated"`
	Duplicates int    `json:"duplicates"`
	Skipped    int    `json:"skipped"`
	Invalid    int    `json:"invalid"`
	Errors     int    `json:"errors"`
	LastError  string `json:"lastError,omitempty"`
	Started    int64  `json:"started"`
	Finished   int64  `json:"finished,omitempty"`
}

type importJob struct {
	mu     sync.Mutex
	p      ImportProgress
	cancel context.CancelFunc
}

func (j *importJob) snapshot() ImportProgress {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.p
}

// StartImport begins a historical import in the background. Imports are
// read-only for the source files and idempotent: records already stored are
// counted as duplicates, and the read positions they leave behind make the
// next import (or continuous monitoring) incremental.
func (s *Service) StartImport(req ImportRequest) (string, error) {
	if !s.enabled() {
		return "", errDisabled
	}
	if !req.Host && !req.Containers && req.Directory == "" {
		return "", errors.New("nothing selected to import")
	}
	var dirRoots []agentlog.Root
	if req.Directory != "" {
		fi, err := os.Stat(req.Directory)
		if err != nil || !fi.IsDir() || !filepath.IsAbs(req.Directory) {
			return "", errors.New("the selected path is not a directory")
		}
		dirRoots = DetectRoots(req.Directory)
	}
	s.mu.Lock()
	for _, j := range s.imports {
		if j.snapshot().State == "running" {
			s.mu.Unlock()
			return "", errors.New("an import is already running")
		}
	}
	b := make([]byte, 6)
	rand.Read(b)
	id := "imp-" + hex.EncodeToString(b)
	ctx, cancel := context.WithCancel(s.ctx)
	j := &importJob{p: ImportProgress{ID: id, State: "running", Phase: "starting", Started: time.Now().UnixMilli()}, cancel: cancel}
	s.imports[id] = j
	s.mu.Unlock()
	go s.runImport(ctx, j, req, dirRoots)
	return id, nil
}

func (s *Service) runImport(ctx context.Context, j *importJob, req ImportRequest, dirRoots []agentlog.Root) {
	defer j.cancel()
	var base ImportProgress
	update := func(phase string, st syncStats) {
		j.mu.Lock()
		j.p.Phase = phase
		j.p.FilesDone, j.p.FilesTotal = base.FilesDone+st.FilesDone, base.FilesTotal+st.Files
		j.p.Imported, j.p.Updated = base.Imported+st.Imported, base.Updated+st.Updated
		j.p.Duplicates, j.p.Skipped = base.Duplicates+st.Duplicates, base.Skipped+st.Skipped
		j.p.Invalid, j.p.Errors = base.Invalid+st.Invalid, base.Errors+st.Errors
		if st.LastError != "" {
			j.p.LastError = st.LastError
		}
		p := j.p
		j.mu.Unlock()
		s.host.Notify(EventImport, p)
	}
	finish := func(st syncStats) {
		j.mu.Lock()
		base = j.p
		j.mu.Unlock()
		_ = st
	}
	if req.Host {
		st := s.SyncHost(ctx, store.SourceImport, agentlog.Discover(s.hostEnv), func(p syncStats) { update("host agent installations", p) })
		update("host agent installations", st)
		finish(st)
	}
	if req.Directory != "" && ctx.Err() == nil {
		st := s.SyncHost(ctx, store.SourceImport, dirRoots, func(p syncStats) { update("selected directory", p) })
		update("selected directory", st)
		finish(st)
	}
	if req.Containers {
		for _, env := range s.host.Environments() {
			if ctx.Err() != nil {
				break
			}
			st := s.SyncEnvironment(ctx, env, store.SourceImport, func(p syncStats) { update("J-AI-L agent volumes ("+env+")", p) })
			update("J-AI-L agent volumes ("+env+")", st)
			finish(st)
		}
	}
	j.mu.Lock()
	j.p.Finished = time.Now().UnixMilli()
	switch {
	case ctx.Err() != nil && s.ctx.Err() == nil:
		j.p.State = "cancelled"
	case j.p.Errors > 0 && j.p.Imported+j.p.Duplicates == 0:
		j.p.State = "failed"
	default:
		j.p.State = "done"
	}
	j.p.Phase = ""
	p := j.p
	j.mu.Unlock()
	s.host.Notify(EventImport, p)
	s.emitChanges()
}

// CancelImport stops a running import after the current file.
func (s *Service) CancelImport(id string) error {
	s.mu.Lock()
	j := s.imports[id]
	s.mu.Unlock()
	if j == nil {
		return errors.New("unknown import")
	}
	j.cancel()
	return nil
}

// Imports lists recent imports.
func (s *Service) Imports() []ImportProgress {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []ImportProgress{}
	for _, j := range s.imports {
		out = append(out, j.snapshot())
	}
	return out
}
