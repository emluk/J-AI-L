package controller

import (
	"agentws/pkg/protocol"
	"errors"
	"time"
)

func (a *App) OpenTerminal(workspaceID, target, containerID string, cols, rows int) (*protocol.TermOpenResult, error) {
	w, err := a.workspace(workspaceID)
	if err != nil {
		return nil, err
	}
	var r protocol.TermOpenResult
	if err := a.workspaceCall(workspaceID, time.Minute, protocol.MTermOpen,
		protocol.TermOpenParams{WorkspaceID: workspaceID, Target: target, ContainerID: containerID, Cols: cols, Rows: rows}, &r); err != nil {
		return nil, err
	}
	a.mu.Lock()
	a.terms[r.TermID] = w.EnvironmentID
	a.mu.Unlock()
	return &r, nil
}

func (a *App) termEnv(id string) (string, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	env, ok := a.terms[id]
	if !ok {
		return "", errors.New("unknown terminal")
	}
	return env, nil
}

func (a *App) TerminalInput(termID, data string) error {
	env, err := a.termEnv(termID)
	if err != nil {
		return err
	}
	return a.call(env, protocol.MTermInput, protocol.TermInputParams{TermID: termID, Data: []byte(data)}, nil)
}

func (a *App) TerminalResize(termID string, cols, rows int) error {
	env, err := a.termEnv(termID)
	if err != nil {
		return err
	}
	return a.call(env, protocol.MTermResize, protocol.TermResizeParams{TermID: termID, Cols: cols, Rows: rows}, nil)
}

func (a *App) CloseTerminal(termID string) error {
	env, err := a.termEnv(termID)
	if err != nil {
		return nil
	}
	a.mu.Lock()
	delete(a.terms, termID)
	a.mu.Unlock()
	return a.call(env, protocol.MTermClose, protocol.TermRef{TermID: termID}, nil)
}

// ListTerminals returns the worker-owned terminals of a workspace so the GUI
// can reattach after a restart.
func (a *App) ListTerminals(workspaceID string) ([]protocol.TermInfo, error) {
	w, err := a.workspace(workspaceID)
	if err != nil {
		return nil, err
	}
	var r []protocol.TermInfo
	if err := a.call(w.EnvironmentID, protocol.MTermList, protocol.WorkspaceRef{WorkspaceID: workspaceID}, &r); err != nil {
		return nil, err
	}
	a.mu.Lock()
	for _, t := range r {
		a.terms[t.TermID] = w.EnvironmentID
	}
	a.mu.Unlock()
	return r, nil
}

// AttachTerminal returns a terminal's scrollback and stream offset.
func (a *App) AttachTerminal(termID string) (*protocol.TermAttachResult, error) {
	env, err := a.termEnv(termID)
	if err != nil {
		return nil, err
	}
	var r protocol.TermAttachResult
	err = a.call(env, protocol.MTermAttach, protocol.TermRef{TermID: termID}, &r)
	return &r, err
}
