package claude

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"agentws/internal/agents"
	"agentws/pkg/protocol"
)

// Control requests sent to Claude Code over the stdio control protocol are
// matched with their responses by request id, so callers get real results
// (a refused mode change is an error, not a silent no-op).

type controlResult struct {
	response json.RawMessage
	err      error
}

// controlError is an error answer from Claude Code.
type controlError struct {
	Message string
	Code    string
}

func (e *controlError) Error() string { return e.Message }

const controlTimeout = 60 * time.Second

func (s *Session) request(ctx context.Context, prefix string, req map[string]any) (json.RawMessage, error) {
	id := s.nextReq(prefix)
	ch := make(chan controlResult, 1)
	s.mu.Lock()
	s.pending[id] = ch
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.pending, id)
		s.mu.Unlock()
	}()
	if err := s.send(map[string]any{"type": "control_request", "request_id": id, "request": req}); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, controlTimeout)
	defer cancel()
	select {
	case r := <-ch:
		return r.response, r.err
	case <-s.done:
		return nil, errors.New("agent process has exited")
	case <-ctx.Done():
		return nil, fmt.Errorf("%s: no answer from the agent: %w", req["subtype"], ctx.Err())
	}
}

// handleControlResponse delivers a response to its waiting request. Responses
// nobody waits for (fire-and-forget requests) only surface errors.
func (s *Session) handleControlResponse(raw json.RawMessage) {
	var r struct {
		Subtype   string          `json:"subtype"`
		RequestID string          `json:"request_id"`
		Response  json.RawMessage `json:"response"`
		Error     string          `json:"error"`
		ErrorCode string          `json:"error_code"`
	}
	if json.Unmarshal(raw, &r) != nil {
		return
	}
	var res controlResult
	if r.Subtype == "error" {
		res.err = &controlError{Message: r.Error, Code: r.ErrorCode}
	} else {
		res.response = r.Response
	}
	s.mu.Lock()
	ch := s.pending[r.RequestID]
	s.mu.Unlock()
	switch {
	case ch != nil:
		ch <- res
	case r.RequestID == s.initID:
		if res.err == nil {
			s.handleInitialize(res.response)
		}
		s.initOnce.Do(func() { close(s.initialized) })
	case res.err != nil:
		s.emit(protocol.Error, protocol.ErrorPayload{Code: "control_error", Kind: protocol.FailureAgent, Message: r.Error})
	}
}

// handleInitialize reports what this Claude Code offers. The model list comes
// from Claude Code itself, so new models appear without an application update.
func (s *Session) handleInitialize(raw json.RawMessage) {
	var r struct {
		Models []struct {
			Value                 string   `json:"value"`
			DisplayName           string   `json:"displayName"`
			Description           string   `json:"description"`
			ResolvedModel         string   `json:"resolvedModel"`
			SupportsEffort        bool     `json:"supportsEffort"`
			SupportedEffortLevels []string `json:"supportedEffortLevels"`
		} `json:"models"`
		RemoteControlAvailable *bool  `json:"remote_control_available"`
		Version                string `json:"claude_code_version"`
	}
	if json.Unmarshal(raw, &r) != nil {
		return
	}
	opts := protocol.SessionOptionsPayload{PermissionModes: PermissionModes, Models: []protocol.ModelOption{}, AgentVersion: r.Version}
	for _, m := range r.Models {
		if m.Value == "" || !modelName.MatchString(m.Value) {
			continue
		}
		mo := protocol.ModelOption{Value: m.Value, Label: m.DisplayName, Description: m.Description, Resolved: m.ResolvedModel}
		if mo.Label == "" {
			mo.Label = m.Value
		}
		if m.SupportsEffort {
			for _, e := range m.SupportedEffortLevels {
				if EffortLevels[e] {
					mo.EffortLevels = append(mo.EffortLevels, e)
				}
			}
		}
		opts.Models = append(opts.Models, mo)
	}
	opts.RemoteControl = r.RemoteControlAvailable != nil && *r.RemoteControlAvailable
	s.mu.Lock()
	s.remoteAvailable = opts.RemoteControl
	s.mu.Unlock()
	s.emit(protocol.SessionOptions, opts)
}

// SetPermissionMode changes the mode of the running process. Bypass mode can
// only be entered by a process launched in it; that returns
// agents.ErrRestartRequired so the session is resumed in a new process.
func (s *Session) SetPermissionMode(ctx context.Context, mode string) error {
	if !validMode(mode) {
		return protocol.Errorf(protocol.ErrBadRequest, "unsupported permission mode %q", mode)
	}
	s.mu.Lock()
	launchedBypass := s.opts.PermissionMode == "bypassPermissions"
	s.mu.Unlock()
	if mode == "bypassPermissions" && !launchedBypass {
		return agents.ErrRestartRequired
	}
	_, err := s.request(ctx, "mode", map[string]any{"subtype": "set_permission_mode", "mode": mode})
	var ce *controlError
	if errors.As(err, &ce) && ce.Code == "bypass_not_launched" {
		return agents.ErrRestartRequired
	}
	return err
}

// SetModel switches the model of the running process.
func (s *Session) SetModel(ctx context.Context, model string) error {
	if !validModel(model) {
		return protocol.NewError(protocol.ErrBadRequest, "invalid model name")
	}
	_, err := s.request(ctx, "model", map[string]any{"subtype": "set_model", "model": model})
	return err
}

// RemoteControl enables Claude's Remote Control inside this process: the
// phone or web client then joins the same conversation as the application.
func (s *Session) RemoteControl(ctx context.Context, enable bool) (*agents.RemoteLink, error) {
	// A process started for Remote Control is asked right away: wait for the
	// initialize answer, which says whether Remote Control is available.
	wait, cancel := context.WithTimeout(ctx, controlTimeout)
	defer cancel()
	select {
	case <-s.initialized:
	case <-s.done:
		return nil, errors.New("agent process has exited")
	case <-wait.Done():
		return nil, fmt.Errorf("no answer from the agent: %w", wait.Err())
	}
	s.mu.Lock()
	available := s.remoteAvailable
	s.mu.Unlock()
	if enable && !available {
		return nil, agents.ErrUnsupported
	}
	raw, err := s.request(ctx, "rc", map[string]any{"subtype": "remote_control", "enabled": enable})
	if err != nil {
		var ce *controlError
		if errors.As(err, &ce) && ce.Code == "unsupported_request" {
			return nil, agents.ErrUnsupported
		}
		return nil, err
	}
	if !enable {
		return nil, nil
	}
	var r struct {
		SessionURL string `json:"session_url"`
		ConnectURL string `json:"connect_url"`
	}
	json.Unmarshal(raw, &r)
	if r.SessionURL == "" && r.ConnectURL == "" {
		return nil, errors.New("remote control started but returned no session link")
	}
	return &agents.RemoteLink{SessionURL: r.SessionURL, ConnectURL: r.ConnectURL}, nil
}

// handleSystem processes system messages other than init.
func (s *Session) handleSystem(subtype string, raw []byte) {
	if subtype != "bridge_state" || s.opts.OnRemoteState == nil {
		return
	}
	var b struct {
		State  string `json:"state"`
		Detail string `json:"detail"`
		Error  string `json:"error"`
	}
	json.Unmarshal(raw, &b)
	detail := b.Detail
	if detail == "" {
		detail = b.Error
	}
	switch b.State {
	case "connected":
		s.opts.OnRemoteState("connected", "")
	case "ready", "connecting", "reconnecting":
		s.opts.OnRemoteState("connecting", "")
	case "disconnected", "closed", "stopped":
		s.opts.OnRemoteState("disconnected", detail)
	case "failed", "error":
		s.opts.OnRemoteState("failed", detail)
	}
}

// handleControlCancel: Claude withdrew a request it sent, e.g. a permission
// prompt answered in a Remote Control client.
func (s *Session) handleControlCancel(id string) {
	s.mu.Lock()
	ps, ok := s.perms[id]
	delete(s.perms, id)
	s.mu.Unlock()
	if ok && protocol.ValidID(id) {
		s.emit(protocol.PermissionResolved, protocol.Permission{RequestID: id, ToolName: ps.toolName, Decision: "elsewhere"})
	}
}
