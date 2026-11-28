package controller

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"agentws/internal/storage"
	"agentws/pkg/protocol"
)

func (a *App) ListSessions(workspaceID string) ([]storage.Session, error) {
	if _, err := a.workspace(workspaceID); err != nil {
		return nil, err
	}
	return a.db.Sessions(workspaceID)
}

type SessionRequest struct {
	Title          string `json:"title"`
	Model          string `json:"model"`
	PermissionMode string `json:"permissionMode"`
}

func (a *App) CreateSession(workspaceID string, r SessionRequest) (*storage.Session, error) {
	w, err := a.workspace(workspaceID)
	if err != nil {
		return nil, err
	}
	ag, err := a.db.AgentProfile(w.AgentProfileID)
	if err != nil {
		return nil, err
	}
	if r.Title == "" {
		r.Title = "New conversation"
	}
	if len(r.Title) > 200 {
		r.Title = r.Title[:200]
	}
	if r.Model == "" {
		r.Model = ag.Model
	}
	if r.PermissionMode == "" {
		r.PermissionMode = ag.PermissionMode
	}
	s := &storage.Session{ID: newID("s-", 10), WorkspaceID: w.ID, Title: r.Title, Agent: ag.Agent, Model: r.Model, Effort: ag.Effort,
		PermissionMode: r.PermissionMode, Status: "starting"}
	if err := a.db.PutSession(s); err != nil {
		return nil, err
	}
	if err := a.ensureSession(s); err != nil {
		a.db.UpdateSessionStatus(s.ID, "failed")
		return s, err
	}
	return a.db.Session(s.ID)
}

func (a *App) session(id string) (*storage.Session, *storage.Workspace, error) {
	if !protocol.ValidID(id) {
		return nil, nil, errors.New("invalid session id")
	}
	s, err := a.db.Session(id)
	if err != nil {
		return nil, nil, err
	}
	w, err := a.db.Workspace(s.WorkspaceID)
	return s, w, err
}

// ensureSession starts (or resumes) the agent process for a session.
func (a *App) ensureSession(s *storage.Session) error {
	if err := a.gateWorkspace(s.WorkspaceID); err != nil {
		return err
	}
	p := protocol.SessionStartParams{WorkspaceID: s.WorkspaceID, SessionID: s.ID, Agent: s.Agent, Model: s.Model,
		PermissionMode: s.PermissionMode, Effort: s.Effort, ResumeProviderID: s.ProviderSessionID}
	return a.workspaceCall(s.WorkspaceID, 35*time.Minute, protocol.MSessionStart, p, nil)
}

func (a *App) ResumeSession(id string) error {
	s, _, err := a.session(id)
	if err != nil {
		return err
	}
	return a.ensureSession(s)
}

func (a *App) RenameSession(id, title string) error {
	if _, _, err := a.session(id); err != nil {
		return err
	}
	title = strings.TrimSpace(title)
	if err := validName(title); err != nil {
		return err
	}
	return a.db.RenameSession(id, title)
}

func (a *App) DeleteSession(id string) error {
	s, w, err := a.session(id)
	if err != nil {
		return err
	}
	if !a.ui.Confirm("Delete conversation", fmt.Sprintf("Delete conversation %q from this application?\n\nProvider-side session data in the agent environment is kept.", s.Title)) {
		return errCancelled
	}
	a.call(w.EnvironmentID, protocol.MSessionStop, protocol.SessionRef{SessionID: id}, nil)
	return a.db.DeleteSession(id)
}

func (a *App) GetSessionEvents(id string) ([]protocol.Event, error) {
	if _, _, err := a.session(id); err != nil {
		return nil, err
	}
	return a.db.SessionEvents(id, 0)
}

func (a *App) GetSession(id string) (*storage.Session, error) {
	s, _, err := a.session(id)
	return s, err
}
