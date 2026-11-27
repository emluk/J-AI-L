package controller

import (
	"fmt"
	"time"

	"agentws/pkg/protocol"
)

// StartRemoteControl switches a conversation to Claude Remote Control mode.
func (a *App) StartRemoteControl(sessionID string) (*protocol.RemoteControlState, error) {
	s, w, err := a.session(sessionID)
	if err != nil {
		return nil, err
	}
	if err := a.gate(w.EnvironmentID); err != nil {
		return nil, err
	}
	if !a.ui.Confirm("Remote Control", fmt.Sprintf("Open %q for Claude Remote Control?\n\n"+
		"Your Claude account can then continue this conversation from the Claude mobile app or web while it stays in this app; "+
		"messages and permission prompts show up in both places. Claude keeps running in the same sandbox. "+
		"The session link gives control of the conversation: treat it like a password.\n\n"+
		"Older Claude Code versions cannot share a conversation; then the chat here pauses while Remote Control runs.", s.Title)) {
		return nil, errCancelled
	}
	var st protocol.RemoteControlState
	err = a.callT(w.EnvironmentID, 5*time.Minute, protocol.MRemoteStart, protocol.RemoteStartParams{WorkspaceID: w.ID, SessionID: s.ID,
		ResumeProviderID: s.ProviderSessionID, Model: s.Model, PermissionMode: s.PermissionMode, Effort: s.Effort}, &st)
	if err == nil && st.TermID != "" {
		a.mu.Lock()
		a.terms[st.TermID] = w.EnvironmentID
		a.mu.Unlock()
	}
	return &st, err
}

func (a *App) StopRemoteControl(sessionID string) error {
	_, w, err := a.session(sessionID)
	if err != nil {
		return err
	}
	return a.call(w.EnvironmentID, protocol.MRemoteStop, protocol.SessionRef{SessionID: sessionID}, nil)
}

func (a *App) RemoteControlStatus(sessionID string) (*protocol.RemoteControlState, error) {
	_, w, err := a.session(sessionID)
	if err != nil {
		return nil, err
	}
	var st protocol.RemoteControlState
	err = a.call(w.EnvironmentID, protocol.MRemoteStatus, protocol.SessionRef{SessionID: sessionID}, &st)
	return &st, err
}

// RemoteControlLink returns the sensitive session link for display. It is
// never logged or stored.
func (a *App) RemoteControlLink(sessionID string) (string, error) {
	_, w, err := a.session(sessionID)
	if err != nil {
		return "", err
	}
	var r map[string]string
	err = a.call(w.EnvironmentID, protocol.MRemoteLink, protocol.SessionRef{SessionID: sessionID}, &r)
	return r["link"], err
}
