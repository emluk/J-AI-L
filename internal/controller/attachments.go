package controller

import (
	"agentws/pkg/protocol"
	"errors"
	"fmt"
	"mime"
	"os"
	"path/filepath"
	"strings"
	"time"
)

type pendingAttachment struct {
	name, mediaType string
	data            []byte
	created         time.Time
}

type AttachmentRef struct {
	Token     string `json:"token"`
	Name      string `json:"name"`
	Size      int    `json:"size"`
	MediaType string `json:"mediaType"`
	Preview   []byte `json:"preview,omitempty"` // small images only
}

const maxAttach = 20 << 20

// PickAttachments lets the user choose files in a native dialog. Only files
// the user explicitly selected are read; the frontend gets opaque tokens.
func (a *App) PickAttachments() ([]AttachmentRef, error) {
	paths, err := a.ui.OpenFiles("Attach files")
	if err != nil {
		return nil, err
	}
	return a.registerAttachments(paths)
}

func (a *App) registerAttachments(paths []string) ([]AttachmentRef, error) {
	out := []AttachmentRef{}
	a.mu.Lock()
	for k, v := range a.attachments {
		if time.Since(v.created) > time.Hour {
			delete(a.attachments, k)
		}
	}
	a.mu.Unlock()
	for _, p := range paths {
		fi, err := os.Lstat(p)
		if err != nil || !fi.Mode().IsRegular() {
			continue
		}
		if fi.Size() > maxAttach {
			return out, fmt.Errorf("%s is larger than 20 MiB", filepath.Base(p))
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return out, err
		}
		mt := mime.TypeByExtension(strings.ToLower(filepath.Ext(p)))
		if mt == "" {
			mt = "application/octet-stream"
		}
		if i := strings.Index(mt, ";"); i > 0 {
			mt = mt[:i]
		}
		tok := newID("att-", 12)
		a.mu.Lock()
		a.attachments[tok] = &pendingAttachment{name: filepath.Base(p), mediaType: mt, data: data, created: time.Now()}
		a.mu.Unlock()
		ref := AttachmentRef{Token: tok, Name: filepath.Base(p), Size: len(data), MediaType: mt}
		if strings.HasPrefix(mt, "image/") && len(data) < 2<<20 {
			ref.Preview = data
		}
		out = append(out, ref)
	}
	return out, nil
}

// SendPrompt submits a prompt; attachments are referenced by token. If the
// agent process is not running (e.g. after a container restart) the session
// is resumed transparently.
func (a *App) SendPrompt(sessionID, text string, attachmentTokens []string) error {
	s, w, err := a.session(sessionID)
	if err != nil {
		return err
	}
	if len(text) > 512<<10 {
		return errors.New("prompt too large")
	}
	var atts []protocol.Attachment
	a.mu.Lock()
	for _, t := range attachmentTokens {
		pa, ok := a.attachments[t]
		if !ok {
			a.mu.Unlock()
			return errors.New("attachment expired; attach the file again")
		}
		atts = append(atts, protocol.Attachment{Name: pa.name, MediaType: pa.mediaType, Data: pa.data})
	}
	a.mu.Unlock()
	if s.Title == "New conversation" && text != "" {
		title := strings.Join(strings.Fields(text), " ")
		if len(title) > 60 {
			title = title[:60] + "…"
		}
		a.db.RenameSession(s.ID, title)
	}
	p := protocol.PromptParams{SessionID: sessionID, Text: text, Attachments: atts}
	err = a.callT(w.EnvironmentID, 2*time.Minute, protocol.MSessionPrompt, p, nil)
	if err != nil && strings.Contains(err.Error(), protocol.ErrNotFound) {
		if err = a.ensureSession(s); err != nil {
			return err
		}
		err = a.callT(w.EnvironmentID, 2*time.Minute, protocol.MSessionPrompt, p, nil)
	}
	if err == nil {
		a.mu.Lock()
		for _, t := range attachmentTokens {
			delete(a.attachments, t)
		}
		a.mu.Unlock()
	}
	return err
}

func (a *App) CancelSession(id string) error {
	_, w, err := a.session(id)
	if err != nil {
		return err
	}
	return a.call(w.EnvironmentID, protocol.MSessionCancel, protocol.SessionRef{SessionID: id}, nil)
}

func (a *App) StopSession(id string) error {
	_, w, err := a.session(id)
	if err != nil {
		return err
	}
	return a.call(w.EnvironmentID, protocol.MSessionStop, protocol.SessionRef{SessionID: id}, nil)
}

func (a *App) RespondPermission(sessionID, requestID string, allow bool, message string) error {
	_, w, err := a.session(sessionID)
	if err != nil {
		return err
	}
	if !protocol.ValidID(requestID) || len(message) > 4096 {
		return errors.New("invalid permission response")
	}
	return a.call(w.EnvironmentID, protocol.MPermissionResp, protocol.PermissionResponse{SessionID: sessionID, RequestID: requestID, Allow: allow, Message: message}, nil)
}

func (a *App) SetPermissionMode(sessionID, mode string) error {
	s, w, err := a.session(sessionID)
	if err != nil {
		return err
	}
	if mode == "bypassPermissions" && !a.ui.Confirm("Bypass permissions",
		"Allow the agent to run every tool without asking?\n\nIt stays confined to its container, but can modify project files, use the network and control the workspace's Docker daemon freely.\n\n"+
			"Claude restarts and resumes the conversation to enter this mode. Remote Control is not available in it.") {
		return errCancelled
	}
	// Stored only once the agent accepted it (or is not running and takes it
	// at the next start), so the app never shows a mode that is not in effect.
	err = a.call(w.EnvironmentID, protocol.MSessionMode, protocol.PermissionModeParams{SessionID: sessionID, Mode: mode}, nil)
	if err != nil && !strings.Contains(err.Error(), protocol.ErrNotFound) {
		return err
	}
	s.PermissionMode = mode
	return a.db.SetSessionMode(sessionID, mode)
}

// SetSessionModel changes the model. A running agent switches immediately;
// otherwise the model applies when the conversation next starts.
func (a *App) SetSessionModel(sessionID, model string) error {
	s, w, err := a.session(sessionID)
	if err != nil {
		return err
	}
	if model == "" || len(model) > 100 || strings.ContainsAny(model, " \n\t") || strings.HasPrefix(model, "-") {
		return errors.New("invalid model name")
	}
	err = a.call(w.EnvironmentID, protocol.MSessionModel, protocol.SessionModelParams{SessionID: sessionID, Model: model}, nil)
	if err != nil && !strings.Contains(err.Error(), protocol.ErrNotFound) {
		return err
	}
	s.Model = model
	return a.db.PutSession(s)
}

// effortLevels are the levels Claude Code accepts; "" means its default.
var effortLevels = map[string]bool{"": true, "low": true, "medium": true, "high": true, "xhigh": true, "max": true}

// SetSessionEffort changes the effort level. A running agent is restarted
// and resumes the conversation (Claude Code takes the level at launch).
func (a *App) SetSessionEffort(sessionID, effort string) error {
	_, w, err := a.session(sessionID)
	if err != nil {
		return err
	}
	if !effortLevels[effort] {
		return errors.New("invalid effort level")
	}
	if err := a.call(w.EnvironmentID, protocol.MSessionEffort, protocol.SessionEffortParams{SessionID: sessionID, Effort: effort}, nil); err != nil {
		return err
	}
	return a.db.SetSessionEffort(sessionID, effort)
}
