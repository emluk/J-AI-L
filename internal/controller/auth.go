package controller

import (
	"agentws/internal/storage"
	"agentws/pkg/protocol"
	"errors"
	"strings"
	"time"
)

func (a *App) ListAuthProfiles() ([]storage.AuthProfile, error) { return a.db.AuthProfiles() }

func (a *App) CreateAuthProfile(name, scope, kind string) (*storage.AuthProfile, error) {
	if err := validName(name); err != nil {
		return nil, err
	}
	switch scope {
	case "shared", "client", "workspace":
	default:
		return nil, errors.New("invalid scope")
	}
	if kind != "subscription" && kind != "apikey" {
		return nil, errors.New("invalid kind")
	}
	p := &storage.AuthProfile{ID: newID("auth-", 5), Name: name, Scope: scope, Kind: kind}
	return p, a.db.PutAuthProfile(p)
}

func (a *App) authParams(workspaceID string) (*storage.Workspace, protocol.AuthParams, error) {
	w, err := a.workspace(workspaceID)
	if err != nil {
		return nil, protocol.AuthParams{}, err
	}
	ap, err := a.db.AuthProfile(w.AuthProfileID)
	if err != nil {
		return nil, protocol.AuthParams{}, err
	}
	return w, protocol.AuthParams{WorkspaceID: w.ID, Profile: protocol.AuthProfileRef{ID: ap.ID, Scope: ap.Scope, Kind: ap.Kind}}, nil
}

func (a *App) AuthStatus(workspaceID string) (*protocol.AuthStatus, error) {
	_, p, err := a.authParams(workspaceID)
	if err != nil {
		return nil, err
	}
	var st protocol.AuthStatus
	err = a.workspaceCall(workspaceID, time.Minute, protocol.MAuthStatus, p, &st)
	return &st, err
}

// SetAPIKey stores an API key for the workspace's authentication profile on
// the worker. Keys usable by the agent must be treated as exposed to it.
func (a *App) SetAPIKey(workspaceID, key string) error {
	_, p, err := a.authParams(workspaceID)
	if err != nil {
		return err
	}
	p.APIKey = strings.TrimSpace(key)
	if p.Profile.Kind != "apikey" {
		ap, _ := a.db.AuthProfile(p.Profile.ID)
		ap.Kind = "apikey"
		a.db.PutAuthProfile(ap)
		p.Profile.Kind = "apikey"
		a.SyncWorkspace(workspaceID)
	}
	return a.workspaceCall(workspaceID, time.Minute, protocol.MAuthAPIKey, p, nil)
}

func (a *App) Logout(workspaceID string) error {
	_, p, err := a.authParams(workspaceID)
	if err != nil {
		return err
	}
	if !a.ui.Confirm("Log out", "Remove the stored Claude credentials of this authentication profile?\n\nAll workspaces sharing the profile will need to log in again.") {
		return errCancelled
	}
	return a.workspaceCall(workspaceID, time.Minute, protocol.MAuthLogout, p, nil)
}

// Login opens an interactive terminal in the agent container running the
// agent's own login flow.
func (a *App) Login(workspaceID string) (*protocol.TermOpenResult, error) {
	w, p, err := a.authParams(workspaceID)
	if err != nil {
		return nil, err
	}
	var r protocol.TermOpenResult
	if err := a.workspaceCall(workspaceID, 35*time.Minute, protocol.MAuthLogin, p, &r); err != nil {
		return nil, err
	}
	a.mu.Lock()
	a.terms[r.TermID] = w.EnvironmentID
	a.mu.Unlock()
	return &r, nil
}
