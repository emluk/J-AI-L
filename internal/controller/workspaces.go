package controller

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"agentws/internal/logs"
	"agentws/internal/storage"
	"agentws/pkg/protocol"
)

type WorkspaceRequest struct {
	Name           string                 `json:"name"`
	EnvironmentID  string                 `json:"environmentId"`
	Template       string                 `json:"template"`
	Agent          string                 `json:"agent"`
	Model          string                 `json:"model"`
	PermissionMode string                 `json:"permissionMode"`
	Effort         string                 `json:"effort"`
	AuthProfileID  string                 `json:"authProfileId"`
	Resources      protocol.Resources     `json:"resources"`
	Network        protocol.NetworkPolicy `json:"network"`
	AllowDocker    bool                   `json:"allowDocker"`
	Env            map[string]string      `json:"env"`
}

func (a *App) workspace(id string) (*storage.Workspace, error) {
	if !protocol.ValidID(id) {
		return nil, errors.New("invalid workspace id")
	}
	return a.db.Workspace(id)
}

func (a *App) specFor(w *storage.Workspace) (*protocol.WorkspaceSpec, error) {
	ap, err := a.db.AuthProfile(w.AuthProfileID)
	if err != nil {
		return nil, fmt.Errorf("authentication profile: %w", err)
	}
	ag, err := a.db.AgentProfile(w.AgentProfileID)
	if err != nil {
		return nil, fmt.Errorf("agent profile: %w", err)
	}
	return &protocol.WorkspaceSpec{ID: w.ID, Name: w.Name, Template: w.Template, Agent: ag.Agent,
		Auth:      protocol.AuthProfileRef{ID: ap.ID, Scope: ap.Scope, Kind: ap.Kind},
		Resources: w.Resources, Network: w.Network, AllowDocker: w.AllowDocker, Env: w.Env}, nil
}

func (a *App) ListWorkspaces() ([]storage.Workspace, error) { return a.db.Workspaces() }

func (a *App) CreateWorkspace(r WorkspaceRequest) (*storage.Workspace, error) {
	if err := validName(r.Name); err != nil {
		return nil, err
	}
	if _, err := a.db.Environment(r.EnvironmentID); err != nil {
		return nil, errors.New("unknown environment")
	}
	if !effortLevels[r.Effort] {
		return nil, errors.New("invalid effort level")
	}
	id := newID("ws-", 5)
	if r.AuthProfileID == "" {
		r.AuthProfileID = "auth-shared"
	}
	if r.AuthProfileID == "new-workspace" {
		// Per-workspace authentication: a dedicated profile and volume.
		p := &storage.AuthProfile{ID: "auth-" + strings.TrimPrefix(id, "ws-"), Name: r.Name + " login", Scope: "workspace", Kind: "subscription"}
		if err := a.db.PutAuthProfile(p); err != nil {
			return nil, err
		}
		r.AuthProfileID = p.ID
	}
	if r.Agent == "" {
		r.Agent = "claude-code"
	}
	ag := &storage.AgentProfile{ID: "agent-" + strings.TrimPrefix(id, "ws-"), Name: r.Name, Agent: r.Agent, Model: r.Model, PermissionMode: r.PermissionMode, Effort: r.Effort}
	if ag.PermissionMode == "" {
		ag.PermissionMode = "default"
	}
	if err := a.db.PutAgentProfile(ag); err != nil {
		return nil, err
	}
	w := &storage.Workspace{ID: id, Name: r.Name, EnvironmentID: r.EnvironmentID, Template: r.Template, AgentProfileID: ag.ID,
		AuthProfileID: r.AuthProfileID, Resources: r.Resources, Network: r.Network, AllowDocker: r.AllowDocker, Env: r.Env}
	spec, err := a.specFor(w)
	if err != nil {
		return nil, err
	}
	// Register on the worker first; it performs the authoritative validation.
	var st protocol.WorkspaceStatus
	if err := a.call(w.EnvironmentID, protocol.MWorkspaceUpsert, spec, &st); err != nil {
		return nil, err
	}
	w.ProjectDir = st.ProjectDir
	if err := a.db.PutWorkspace(w); err != nil {
		return nil, err
	}
	return w, nil
}

func (a *App) UpdateWorkspace(id string, r WorkspaceRequest) (*storage.Workspace, error) {
	w, err := a.workspace(id)
	if err != nil {
		return nil, err
	}
	if err := validName(r.Name); err != nil {
		return nil, err
	}
	if !effortLevels[r.Effort] {
		return nil, errors.New("invalid effort level")
	}
	w.Name, w.Template, w.Resources, w.Network, w.AllowDocker, w.Env = r.Name, r.Template, r.Resources, r.Network, r.AllowDocker, r.Env
	if r.AuthProfileID != "" {
		if _, err := a.db.AuthProfile(r.AuthProfileID); err != nil {
			return nil, errors.New("unknown authentication profile")
		}
		w.AuthProfileID = r.AuthProfileID
	}
	if ag, err := a.db.AgentProfile(w.AgentProfileID); err == nil {
		ag.Model, ag.PermissionMode, ag.Effort = r.Model, r.PermissionMode, r.Effort
		if ag.PermissionMode == "" {
			ag.PermissionMode = "default"
		}
		a.db.PutAgentProfile(ag)
	}
	spec, err := a.specFor(w)
	if err != nil {
		return nil, err
	}
	if err := a.call(w.EnvironmentID, protocol.MWorkspaceUpsert, spec, nil); err != nil {
		return nil, err
	}
	return w, a.db.PutWorkspace(w)
}

type WorkspaceDetails struct {
	Workspace    storage.Workspace         `json:"workspace"`
	AgentProfile *storage.AgentProfile     `json:"agentProfile"`
	Status       *protocol.WorkspaceStatus `json:"status,omitempty"`
	StatusError  string                    `json:"statusError,omitempty"`
}

func (a *App) GetWorkspace(id string) (*WorkspaceDetails, error) {
	w, err := a.workspace(id)
	if err != nil {
		return nil, err
	}
	d := &WorkspaceDetails{Workspace: *w}
	d.AgentProfile, _ = a.db.AgentProfile(w.AgentProfileID)
	var st protocol.WorkspaceStatus
	if err := a.call(w.EnvironmentID, protocol.MWorkspaceStatus, protocol.WorkspaceRef{WorkspaceID: id}, &st); err != nil {
		d.StatusError = err.Error()
	} else {
		d.Status = &st
		if st.NetworkID != w.NetworkID || st.ProjectDir != w.ProjectDir {
			w.NetworkID, w.ProjectDir = st.NetworkID, st.ProjectDir
			a.db.PutWorkspace(w)
		}
	}
	return d, nil
}

// SyncWorkspace re-registers the workspace with its worker (e.g. after the
// worker's state was reset).
func (a *App) SyncWorkspace(id string) error {
	w, err := a.workspace(id)
	if err != nil {
		return err
	}
	spec, err := a.specFor(w)
	if err != nil {
		return err
	}
	return a.call(w.EnvironmentID, protocol.MWorkspaceUpsert, spec, nil)
}

func (a *App) workspaceCall(id string, timeout time.Duration, method string, params, out any) error {
	w, err := a.workspace(id)
	if err != nil {
		return err
	}
	err = a.callT(w.EnvironmentID, timeout, method, params, out)
	if err != nil && strings.Contains(err.Error(), "is not registered on this worker") {
		if a.SyncWorkspace(id) == nil {
			err = a.callT(w.EnvironmentID, timeout, method, params, out)
		}
	}
	return err
}

func (a *App) StartWorkspace(id string) (*protocol.WorkspaceStatus, error) {
	if err := a.gateWorkspace(id); err != nil {
		return nil, err
	}
	var st protocol.WorkspaceStatus
	err := a.workspaceCall(id, 35*time.Minute, protocol.MWorkspaceStart, protocol.WorkspaceRef{WorkspaceID: id}, &st)
	return &st, err
}

func (a *App) StopWorkspace(id string) error {
	return a.workspaceCall(id, 2*time.Minute, protocol.MWorkspaceStop, protocol.WorkspaceRef{WorkspaceID: id}, nil)
}

func (a *App) RebuildWorkspace(id string) (*protocol.WorkspaceStatus, error) {
	w, err := a.workspace(id)
	if err != nil {
		return nil, err
	}
	if !a.ui.Confirm("Rebuild environment", fmt.Sprintf("Rebuild the agent container of %q?\n\nRunning agent sessions are stopped. Project files, authentication and development services are kept.", w.Name)) {
		return nil, errCancelled
	}
	a.syncUsageBefore(w.EnvironmentID, "rebuilding workspace "+id)
	var st protocol.WorkspaceStatus
	err = a.workspaceCall(id, 65*time.Minute, protocol.MWorkspaceRebuild, protocol.WorkspaceRef{WorkspaceID: id}, &st)
	return &st, err
}

func (a *App) ArchiveWorkspace(id string, archived bool) error {
	w, err := a.workspace(id)
	if err != nil {
		return err
	}
	w.Archived = archived
	return a.db.PutWorkspace(w)
}

// DeleteWorkspace removes the workspace registration. Source files and
// persistent volumes are only deleted when explicitly requested, and the
// user confirms in a native dialog.
func (a *App) DeleteWorkspace(id string, deleteFiles, deleteVolumes bool) error {
	w, err := a.workspace(id)
	if err != nil {
		return err
	}
	msg := fmt.Sprintf("Delete workspace %q?\n\nThe agent container is removed and conversation history is deleted from this application.", w.Name)
	if deleteFiles {
		msg += "\n\n⚠ The project directory " + w.ProjectDir + " will be PERMANENTLY DELETED."
	} else {
		msg += "\n\nProject files are kept on the worker."
	}
	if deleteVolumes {
		msg += "\n⚠ Persistent volumes (caches and workspace-scoped logins) will be deleted."
	}
	msg += "\nDevelopment service containers are not removed."
	if !a.ui.Confirm("Delete workspace", msg) {
		return errCancelled
	}
	// Usage history is kept (it lives in the usage database); collect what
	// the container and volumes still hold before they are removed.
	a.syncUsageBefore(w.EnvironmentID, "deleting workspace "+id)
	err = a.call(w.EnvironmentID, protocol.MWorkspaceDelete, protocol.WorkspaceDeleteParams{WorkspaceID: id, DeleteFiles: deleteFiles, DeleteVolumes: deleteVolumes}, nil)
	if err != nil && !strings.Contains(err.Error(), "not registered") {
		return err
	}
	return a.db.DeleteWorkspace(id)
}

func (a *App) CloneRepository(id, url string) error {
	return a.workspaceCall(id, 31*time.Minute, protocol.MWorkspaceClone, protocol.CloneParams{WorkspaceID: id, URL: url}, nil)
}

// ImportProject copies a directory the user picks in a native dialog into the
// workspace. Symbolic links are skipped so nothing outside the chosen
// directory is read.
func (a *App) ImportProject(id string) (int, error) {
	if _, err := a.workspace(id); err != nil {
		return 0, err
	}
	dir, err := a.ui.OpenDirectory("Import project directory")
	if err != nil || dir == "" {
		return 0, err
	}
	return a.uploadTree(id, dir, "")
}

const (
	maxImportFiles = 200000
	maxImportBytes = 8 << 30
)

var skipDirs = regexp.MustCompile(`^(node_modules|\.venv|venv|__pycache__|target|dist|build|\.next|\.cache)$`)

func (a *App) uploadTree(ws, src, dest string) (int, error) {
	tlog := a.logs.Get(logs.Transfers)
	var files int
	var total int64
	base := filepath.Base(src)
	_ = base
	err := filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.Type()&fs.ModeSymlink != 0 {
			return nil
		}
		rel, _ := filepath.Rel(src, p)
		if d.IsDir() {
			if rel != "." && skipDirs.MatchString(d.Name()) {
				return filepath.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return nil
		}
		files++
		total += info.Size()
		if files > maxImportFiles || total > maxImportBytes {
			return errors.New("import exceeds the size limit (200k files / 8 GiB); copy large trees with the terminal instead")
		}
		target := filepath.ToSlash(filepath.Join(dest, rel))
		if err := a.uploadFile(ws, p, target); err != nil {
			return fmt.Errorf("%s: %w", rel, err)
		}
		if files%50 == 0 {
			a.ui.Emit("transfer", map[string]any{"workspaceId": ws, "files": files, "bytes": total})
		}
		return nil
	})
	tlog.Info("import finished", "workspace", ws, "files", files, "bytes", total, "err", err)
	a.ui.Emit("transfer", map[string]any{"workspaceId": ws, "files": files, "bytes": total, "done": true})
	return files, err
}

const chunk = 2 << 20

func (a *App) uploadFile(ws, local, remote string) error {
	f, err := os.Open(local)
	if err != nil {
		return err
	}
	defer f.Close()
	buf := make([]byte, chunk)
	var off int64
	for {
		n, rerr := f.Read(buf)
		if n > 0 || off == 0 {
			p := protocol.FsWriteParams{WorkspaceID: ws, Path: remote, Offset: off, Data: buf[:n], Truncate: off == 0}
			if err := a.workspaceCall(ws, 2*time.Minute, protocol.MFsWrite, p, nil); err != nil {
				return err
			}
			off += int64(n)
		}
		if rerr != nil {
			break
		}
	}
	return nil
}
