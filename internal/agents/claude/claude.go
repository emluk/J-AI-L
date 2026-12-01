// Package claude adapts Claude Code to the common event protocol.
//
// Integration uses Claude Code's supported headless interface:
//
//	claude -p --input-format stream-json --output-format stream-json --verbose
//	       --include-partial-messages --permission-prompt-tool stdio
//
// User turns are written to stdin as stream-json messages, and permission
// prompts, interrupts and mode changes use the same stdio control protocol
// that the Claude Agent SDK uses. The human-readable TUI is never parsed.
package claude

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"agentws/internal/agents"
	"agentws/internal/usage/agentlog"
	"agentws/pkg/pathsafe"
	"agentws/pkg/protocol"
)

const Name = "claude-code"

// Binary is the executable inside the agent container.
var Binary = "claude"

// PermissionModes offered in the application. "auto" lets Claude decide which
// actions are safe to run without asking.
var PermissionModes = []string{"default", "acceptEdits", "auto", "plan", "bypassPermissions"}

// EffortLevels accepted by `claude --effort`.
var EffortLevels = map[string]bool{"low": true, "medium": true, "high": true, "xhigh": true, "max": true}

var modelName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._\[\]-]{0,99}$`)

func validModel(m string) bool { return m == "default" || modelName.MatchString(m) }

type Adapter struct{}

func (Adapter) Name() string { return Name }

func (Adapter) Capabilities() protocol.Capabilities {
	return protocol.Capabilities{
		Resume: true, Cancel: true, Permissions: true, Images: true,
		ModelSelection: true, Usage: true, PartialMessages: true,
		FileChanges:     "heuristic",
		PermissionModes: PermissionModes,
		// The full list (with versions and effort levels) is reported by the
		// running Claude Code as a session.options event.
		Models: []string{"default", "opus", "sonnet", "haiku"},
	}
}

func validMode(m string) bool {
	for _, x := range PermissionModes {
		if x == m {
			return true
		}
	}
	return false
}

// BuildArgs returns the command line for a session (exported for tests).
func BuildArgs(o agents.StartOptions) ([]string, error) {
	args := []string{Binary, "-p",
		"--input-format", "stream-json",
		"--output-format", "stream-json",
		"--verbose", "--include-partial-messages",
		"--permission-prompt-tool", "stdio",
		// Echo user input (with the uuid we send) so messages typed in a
		// Remote Control client can be shown in the application too.
		"--replay-user-messages",
	}
	if o.PermissionMode != "" {
		if !validMode(o.PermissionMode) {
			return nil, fmt.Errorf("unsupported permission mode %q", o.PermissionMode)
		}
		args = append(args, "--permission-mode", o.PermissionMode)
	}
	if o.Model != "" && o.Model != "default" {
		if !validModel(o.Model) {
			return nil, errors.New("invalid model name")
		}
		args = append(args, "--model", o.Model)
	}
	if o.Effort != "" {
		if !EffortLevels[o.Effort] {
			return nil, fmt.Errorf("unsupported effort level %q", o.Effort)
		}
		args = append(args, "--effort", o.Effort)
	}
	if o.ResumeID != "" {
		if !protocol.ValidID(o.ResumeID) {
			return nil, errors.New("invalid resume id")
		}
		args = append(args, "--resume", o.ResumeID)
	}
	if o.SystemPrompt != "" {
		args = append(args, "--append-system-prompt", o.SystemPrompt)
	}
	return args, nil
}

func (a Adapter) Start(ctx context.Context, r agents.Runner, o agents.StartOptions, emit agents.Emitter) (agents.Session, error) {
	args, err := BuildArgs(o)
	if err != nil {
		return nil, err
	}
	p, err := r.Start(ctx, args, o.Env, o.Cwd)
	if err != nil {
		return nil, err
	}
	s := NewSession(p, o, emit)
	go s.run()
	if err := s.send(map[string]any{"type": "control_request", "request_id": s.initID,
		"request": map[string]any{"subtype": "initialize", "hooks": nil}}); err != nil {
		p.Kill()
		return nil, err
	}
	return s, nil
}

type toolState struct {
	name    string
	input   json.RawMessage
	started time.Time
	done    bool
}

type permState struct {
	toolName string
	input    json.RawMessage
}

// Session is a live Claude Code process.
type Session struct {
	proc agents.Process
	opts agents.StartOptions
	emit agents.Emitter

	wmu sync.Mutex

	mu         sync.Mutex
	providerID string
	tools      map[string]*toolState
	perms      map[string]permState
	msgText    map[string]string
	curMsg     string
	curHasText bool
	busy       bool
	closing    bool
	announced  bool
	version    string // Claude Code version from the init message

	initID          string
	pending         map[string]chan controlResult // control requests awaiting a response
	sent            map[string]bool               // uuids of prompts sent by the application
	remoteAvailable bool
	initialized     chan struct{} // closed once Claude answered initialize
	initOnce        sync.Once

	reqN   atomic.Int64
	stderr tail
	done   chan struct{}
}

// NewSession wires a session to an already started process (used by tests).
func NewSession(p agents.Process, o agents.StartOptions, emit agents.Emitter) *Session {
	s := &Session{proc: p, opts: o, emit: emit, providerID: o.ResumeID,
		tools: map[string]*toolState{}, perms: map[string]permState{}, msgText: map[string]string{},
		pending: map[string]chan controlResult{}, sent: map[string]bool{},
		done: make(chan struct{}), initialized: make(chan struct{})}
	s.initID = s.nextReq("init")
	return s
}

func newUUID() string {
	var b [16]byte
	rand.Read(b[:])
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:])
}

func (s *Session) nextReq(prefix string) string {
	return fmt.Sprintf("aw-%s-%d", prefix, s.reqN.Add(1))
}

func (s *Session) send(v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	s.wmu.Lock()
	defer s.wmu.Unlock()
	_, err = s.proc.Stdin().Write(append(b, '\n'))
	return err
}

func (s *Session) ProviderSessionID() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.providerID
}

func (s *Session) Busy() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.busy
}

func (s *Session) Done() <-chan struct{} { return s.done }

func (s *Session) Prompt(text string, images []protocol.Attachment) error {
	select {
	case <-s.done:
		return errors.New("agent process has exited")
	default:
	}
	content := []any{}
	for _, img := range images {
		content = append(content, map[string]any{"type": "image", "source": map[string]any{
			"type": "base64", "media_type": img.MediaType, "data": img.Data}})
	}
	content = append(content, map[string]any{"type": "text", "text": text})
	id := newUUID()
	s.mu.Lock()
	s.busy = true
	s.sent[id] = true
	sid := s.providerID
	s.mu.Unlock()
	if sid == "" {
		sid = "default"
	}
	return s.send(map[string]any{"type": "user", "session_id": sid, "parent_tool_use_id": nil, "uuid": id,
		"message": map[string]any{"role": "user", "content": content}})
}

func (s *Session) Cancel() error {
	s.mu.Lock()
	pending := s.perms
	s.perms = map[string]permState{}
	s.mu.Unlock()
	for id := range pending {
		s.writePermission(id, false, "Cancelled by user", nil)
		s.emit(protocol.PermissionResolved, protocol.Permission{RequestID: id, Decision: "cancelled"})
	}
	err := s.send(map[string]any{"type": "control_request", "request_id": s.nextReq("int"),
		"request": map[string]any{"subtype": "interrupt"}})
	// If the agent does not acknowledge the interrupt by ending the turn, kill it.
	go func() {
		t := time.NewTimer(10 * time.Second)
		defer t.Stop()
		for {
			select {
			case <-s.done:
				return
			case <-t.C:
				if s.Busy() {
					s.emit(protocol.Error, protocol.ErrorPayload{Code: "interrupt_timeout", Kind: protocol.FailureAgent,
						Message: "Agent did not stop after interrupt; terminating the process. The session can be resumed."})
					s.proc.Kill()
				}
				return
			}
		}
	}()
	return err
}

func (s *Session) RespondPermission(id string, allow bool, msg string, updated json.RawMessage) error {
	s.mu.Lock()
	ps, ok := s.perms[id]
	delete(s.perms, id)
	s.mu.Unlock()
	if !ok {
		return protocol.NewError(protocol.ErrNotFound, "no pending permission request "+id)
	}
	if updated == nil {
		updated = ps.input
	}
	d := "deny"
	if allow {
		d = "allow"
	}
	// Emit before replying so the resolution is ordered before any tool
	// result the agent produces in response.
	s.emit(protocol.PermissionResolved, protocol.Permission{RequestID: id, ToolName: ps.toolName, Decision: d, Message: msg})
	if err := s.writePermission(id, allow, msg, updated); err != nil {
		s.emit(protocol.Error, protocol.ErrorPayload{Code: "permission_reply_failed", Kind: protocol.FailureAgent,
			Message: "Could not deliver the permission decision to the agent", Detail: err.Error()})
		return err
	}
	return nil
}

func (s *Session) writePermission(id string, allow bool, msg string, input json.RawMessage) error {
	var resp map[string]any
	if allow {
		if len(input) == 0 {
			input = json.RawMessage(`{}`)
		}
		resp = map[string]any{"behavior": "allow", "updatedInput": input}
	} else {
		if msg == "" {
			msg = "The user denied this action."
		}
		resp = map[string]any{"behavior": "deny", "message": msg}
	}
	return s.send(map[string]any{"type": "control_response", "response": map[string]any{
		"subtype": "success", "request_id": id, "response": resp}})
}

func (s *Session) Close() error {
	s.mu.Lock()
	s.closing = true
	s.mu.Unlock()
	s.proc.Stdin().Close()
	select {
	case <-s.done:
		return nil
	case <-time.After(3 * time.Second):
	}
	return s.proc.Kill()
}

// ---- output processing ----------------------------------------------------

func (s *Session) run() {
	go io.Copy(&s.stderr, s.proc.Stderr())
	sc := bufio.NewScanner(s.proc.Stdout())
	sc.Buffer(make([]byte, 0, 256<<10), 32<<20)
	for sc.Scan() {
		line := sc.Bytes()
		if len(line) == 0 || line[0] != '{' {
			continue
		}
		s.HandleLine(line)
	}
	code, werr := s.proc.Wait()
	s.mu.Lock()
	closing := s.closing
	s.busy = false
	s.mu.Unlock()
	s.failPendingTools("agent process exited")
	if !closing && (code != 0 || werr != nil) {
		detail := s.stderr.String()
		kind := protocol.FailureAgent
		if looksLikeAuth(detail) {
			kind = protocol.FailureAuth
		}
		msg := fmt.Sprintf("Claude Code exited with status %d", code)
		if werr != nil {
			msg += ": " + werr.Error()
		}
		s.emit(protocol.SessionFailed, protocol.SessionFailure{Kind: kind, Message: msg, Detail: detail})
	}
	s.emit(protocol.SessionCompleted, protocol.SessionEnd{Reason: "exited"})
	close(s.done)
}

type message struct {
	ID      string                `json:"id"`
	Model   string                `json:"model"`
	Content []json.RawMessage     `json:"content"`
	Usage   *agentlog.ClaudeUsage `json:"usage"`
}

type apiUsage struct {
	InputTokens         int64 `json:"input_tokens"`
	OutputTokens        int64 `json:"output_tokens"`
	CacheReadTokens     int64 `json:"cache_read_input_tokens"`
	CacheCreationTokens int64 `json:"cache_creation_input_tokens"`
}

type line struct {
	Type            string          `json:"type"`
	Subtype         string          `json:"subtype"`
	SessionID       string          `json:"session_id"`
	Model           string          `json:"model"`
	Tools           []string        `json:"tools"`
	PermissionMode  string          `json:"permissionMode"`
	Cwd             string          `json:"cwd"`
	ParentToolUseID string          `json:"parent_tool_use_id"`
	UUID            string          `json:"uuid"`
	IsReplay        bool            `json:"isReplay"`
	Message         json.RawMessage `json:"message"`
	Event           json.RawMessage `json:"event"`
	Version         string          `json:"claude_code_version"`
	RequestID       string          `json:"request_id"`
	Request         json.RawMessage `json:"request"`
	Response        json.RawMessage `json:"response"`

	// result
	IsError    bool      `json:"is_error"`
	DurationMs int64     `json:"duration_ms"`
	NumTurns   int       `json:"num_turns"`
	Result     string    `json:"result"`
	TotalCost  float64   `json:"total_cost_usd"`
	Usage      *apiUsage `json:"usage"`
	ModelUsage map[string]struct {
		ContextWindow int64 `json:"contextWindow"`
	} `json:"modelUsage"`
}

type block struct {
	Type      string          `json:"type"`
	Text      string          `json:"text"`
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Input     json.RawMessage `json:"input"`
	ToolUseID string          `json:"tool_use_id"`
	Content   json.RawMessage `json:"content"`
	IsError   bool            `json:"is_error"`
}

// HandleLine processes one stream-json line from Claude Code.
func (s *Session) HandleLine(raw []byte) {
	var l line
	if err := json.Unmarshal(raw, &l); err != nil {
		return
	}
	switch l.Type {
	case "system":
		if l.Subtype != "init" {
			s.handleSystem(l.Subtype, raw)
		}
		if l.Subtype == "init" {
			s.mu.Lock()
			resumed := s.opts.ResumeID != "" && !s.announced
			first := !s.announced
			s.announced = true
			if protocol.ValidID(l.SessionID) {
				s.providerID = l.SessionID
			}
			if len(l.Version) <= 40 {
				s.version = l.Version
			}
			s.mu.Unlock()
			if first {
				info := protocol.SessionInfo{Agent: Name, Model: l.Model, ProviderSessionID: l.SessionID,
					PermissionMode: l.PermissionMode, Cwd: l.Cwd, Tools: l.Tools}
				caps := Adapter{}.Capabilities()
				info.Capabilities = &caps
				if resumed {
					s.emit(protocol.SessionResumed, info)
				} else {
					s.emit(protocol.SessionStarted, info)
				}
			}
		}
	case "stream_event":
		s.handleStreamEvent(l.Event)
	case "assistant":
		s.handleAssistant(l)
	case "user":
		s.handleUser(l)
	case "result":
		s.handleResult(l)
	case "control_request":
		s.handleControlRequest(l)
	case "control_response":
		s.handleControlResponse(l.Response)
	case "control_cancel_request":
		s.handleControlCancel(l.RequestID)
	}
}

func (s *Session) handleStreamEvent(raw json.RawMessage) {
	var ev struct {
		Type    string `json:"type"`
		Index   int    `json:"index"`
		Message struct {
			ID string `json:"id"`
		} `json:"message"`
		ContentBlock struct {
			Type string `json:"type"`
		} `json:"content_block"`
		Delta struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"delta"`
	}
	if json.Unmarshal(raw, &ev) != nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	switch ev.Type {
	case "message_start":
		s.curMsg = ev.Message.ID
		s.curHasText = false
	case "content_block_start":
		if ev.ContentBlock.Type == "text" && s.curHasText {
			s.emitDeltaLocked("\n\n")
		}
	case "content_block_delta":
		if ev.Delta.Type == "text_delta" && ev.Delta.Text != "" {
			s.curHasText = true
			s.emitDeltaLocked(ev.Delta.Text)
		}
	}
}

func (s *Session) emitDeltaLocked(text string) {
	if s.curMsg == "" {
		return
	}
	id := s.curMsg
	s.mu.Unlock()
	s.emit(protocol.AssistantMessageDelta, protocol.AssistantMessage{MessageID: id, Text: text})
	s.mu.Lock()
}

func (s *Session) handleAssistant(l line) {
	var m message
	if json.Unmarshal(l.Message, &m) != nil || m.ID == "" {
		return
	}
	for _, rb := range m.Content {
		var b block
		if json.Unmarshal(rb, &b) != nil {
			continue
		}
		switch b.Type {
		case "text":
			if b.Text == "" {
				continue
			}
			s.mu.Lock()
			prev := s.msgText[m.ID]
			if prev != "" {
				prev += "\n\n"
			}
			full := prev + b.Text
			s.msgText[m.ID] = full
			s.mu.Unlock()
			s.emit(protocol.AssistantMessageCompleted, protocol.AssistantMessage{MessageID: m.ID, Text: full, Model: m.Model})
		case "tool_use":
			s.mu.Lock()
			_, seen := s.tools[b.ID]
			if !seen {
				s.tools[b.ID] = &toolState{name: b.Name, input: b.Input, started: time.Now()}
			}
			s.mu.Unlock()
			if !seen && b.ID != "" {
				s.emit(protocol.ToolStarted, protocol.Tool{ToolID: b.ID, Name: b.Name, Input: b.Input, ParentID: l.ParentToolUseID})
			}
		}
	}
	if m.Usage != nil && m.Model != "<synthetic>" {
		s.emitUsage(m, l.ParentToolUseID)
	}
}

// emitUsage reports the usage of one API message. Claude Code repeats the
// message (and its usage) once per content block; the message id lets the
// controller count it once. Subagent messages are reported too, marked with
// the tool call that started the subagent, so they never change the
// conversation's context meter.
func (s *Session) emitUsage(m message, parentToolUseID string) {
	r := agentlog.ClaudeRecord(m.ID, "", m.Model, m.Usage)
	s.mu.Lock()
	psid, ver := s.providerID, s.version
	s.mu.Unlock()
	u := protocol.Usage{MessageID: m.ID, Model: r.Model, ProviderSessionID: psid, ParentToolUseID: parentToolUseID,
		CacheWrite5m: r.CacheWrite5m, CacheWrite1h: r.CacheWrite1h, Dimensions: r.Dimensions, AgentVersion: ver}
	val := func(p *int64) int64 {
		if p == nil {
			return 0
		}
		return *p
	}
	u.InputTokens, u.OutputTokens = val(r.InputTokens), val(r.OutputTokens)
	u.CacheReadTokens, u.CacheCreationTokens = val(r.CacheReadTokens), val(r.CacheWriteTokens)
	if parentToolUseID == "" {
		u.ContextTokens = u.InputTokens + u.CacheReadTokens + u.CacheCreationTokens
	}
	s.emit(protocol.UsageUpdated, u)
}

const maxToolOutput = 64 << 10

func toolResultText(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var parts []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if json.Unmarshal(raw, &parts) == nil {
		var sb strings.Builder
		for _, p := range parts {
			switch p.Type {
			case "text":
				sb.WriteString(p.Text)
			case "image":
				sb.WriteString("[image]")
			}
		}
		return sb.String()
	}
	return string(raw)
}

func (s *Session) handleUser(l line) {
	if l.IsReplay {
		s.handleReplayedInput(l.UUID, l.Message)
		return
	}
	var m message
	if json.Unmarshal(l.Message, &m) != nil {
		return
	}
	for _, rb := range m.Content {
		var b block
		if json.Unmarshal(rb, &b) != nil || b.Type != "tool_result" {
			continue
		}
		s.mu.Lock()
		ts := s.tools[b.ToolUseID]
		var dur int64
		var name string
		var input json.RawMessage
		if ts != nil {
			if ts.done {
				s.mu.Unlock()
				continue
			}
			ts.done = true
			dur = time.Since(ts.started).Milliseconds()
			name, input = ts.name, ts.input
		}
		s.mu.Unlock()
		out := toolResultText(b.Content)
		trunc := false
		if len(out) > maxToolOutput {
			out, trunc = out[:maxToolOutput], true
		}
		t := protocol.Tool{ToolID: b.ToolUseID, Name: name, DurationMs: dur, Truncated: trunc, ParentID: l.ParentToolUseID}
		if b.IsError {
			t.Error = out
			s.emit(protocol.ToolFailed, t)
			continue
		}
		t.Output = out
		s.emit(protocol.ToolCompleted, t)
		s.fileChange(name, input, out, b.ToolUseID)
	}
}

// handleReplayedInput sees every user message Claude Code accepted as input.
// Ours were already shown when sent; any other came from a Remote Control
// client and is shown as such.
func (s *Session) handleReplayedInput(uuid string, raw json.RawMessage) {
	s.mu.Lock()
	ours := s.sent[uuid]
	delete(s.sent, uuid)
	s.mu.Unlock()
	if ours {
		return
	}
	var m struct {
		Content json.RawMessage `json:"content"`
	}
	json.Unmarshal(raw, &m)
	var parts []string
	var text string
	var blocks []block
	switch {
	case json.Unmarshal(m.Content, &text) == nil:
		parts = append(parts, text)
	case json.Unmarshal(m.Content, &blocks) == nil:
		for _, b := range blocks {
			if b.Type == "text" && b.Text != "" {
				parts = append(parts, b.Text)
			}
		}
	}
	if len(parts) == 0 || strings.TrimSpace(strings.Join(parts, "")) == "" {
		return
	}
	s.mu.Lock()
	s.busy = true
	s.mu.Unlock()
	s.emit(protocol.UserMessage, protocol.UserMsg{Text: strings.Join(parts, "\n\n"), Origin: "remote"})
}

// fileChange derives file events from successful file-editing tools.
func (s *Session) fileChange(name string, input json.RawMessage, out, toolID string) {
	var in struct {
		FilePath     string `json:"file_path"`
		NotebookPath string `json:"notebook_path"`
	}
	json.Unmarshal(input, &in)
	p := in.FilePath
	if p == "" {
		p = in.NotebookPath
	}
	if p == "" {
		return
	}
	if !strings.HasPrefix(p, "/") {
		p = s.opts.Cwd + "/" + p
	}
	rel, ok := pathsafe.Rel(s.opts.Cwd, p)
	if !ok || rel == "." {
		return
	}
	switch name {
	case "Write":
		t := protocol.FileModified
		if strings.Contains(strings.ToLower(out), "created") {
			t = protocol.FileCreated
		}
		s.emit(t, protocol.FileChange{Path: rel, ToolID: toolID})
	case "Edit", "MultiEdit", "NotebookEdit":
		s.emit(protocol.FileModified, protocol.FileChange{Path: rel, ToolID: toolID})
	}
}

func (s *Session) failPendingTools(reason string) {
	s.mu.Lock()
	var ids []string
	var names []string
	var durs []int64
	for id, t := range s.tools {
		if !t.done {
			t.done = true
			ids = append(ids, id)
			names = append(names, t.name)
			durs = append(durs, time.Since(t.started).Milliseconds())
		}
	}
	s.mu.Unlock()
	for i, id := range ids {
		s.emit(protocol.ToolFailed, protocol.Tool{ToolID: id, Name: names[i], Error: reason, DurationMs: durs[i]})
	}
}

func looksLikeAuth(s string) bool {
	l := strings.ToLower(s)
	for _, k := range []string{"invalid api key", "/login", "oauth token", "not logged in", "authentication_error", "please run /login", "credit balance"} {
		if strings.Contains(l, k) {
			return true
		}
	}
	return false
}

func (s *Session) handleResult(l line) {
	s.mu.Lock()
	s.busy = false
	if protocol.ValidID(l.SessionID) {
		s.providerID = l.SessionID
	}
	s.msgText = map[string]string{}
	s.mu.Unlock()
	if l.Subtype != "success" || l.IsError {
		s.failPendingTools("turn ended: " + l.Subtype)
	}
	u := protocol.Usage{Cumulative: true, CostUSD: l.TotalCost}
	if l.Usage != nil {
		u.InputTokens, u.OutputTokens = l.Usage.InputTokens, l.Usage.OutputTokens
		u.CacheReadTokens, u.CacheCreationTokens = l.Usage.CacheReadTokens, l.Usage.CacheCreationTokens
	}
	for _, mu := range l.ModelUsage {
		if mu.ContextWindow > u.ContextWindow {
			u.ContextWindow = mu.ContextWindow
		}
	}
	s.emit(protocol.UsageUpdated, u)
	if l.IsError && looksLikeAuth(l.Result) {
		s.emit(protocol.Error, protocol.ErrorPayload{Code: protocol.ErrAuthRequired, Kind: protocol.FailureAuth,
			Message: "Claude Code is not authenticated or the credentials expired.", Detail: l.Result})
	}
	s.emit(protocol.SessionCompleted, protocol.SessionEnd{Reason: "turn", Subtype: l.Subtype, IsError: l.IsError,
		DurationMs: l.DurationMs, NumTurns: l.NumTurns, CostUSD: l.TotalCost, Result: truncate(l.Result, 8192)})
}

func (s *Session) handleControlRequest(l line) {
	var r struct {
		Subtype     string          `json:"subtype"`
		ToolName    string          `json:"tool_name"`
		Input       json.RawMessage `json:"input"`
		ToolUseID   string          `json:"tool_use_id"`
		BlockedPath string          `json:"blocked_path"`
		Reason      string          `json:"decision_reason"`
	}
	if json.Unmarshal(l.Request, &r) != nil {
		return
	}
	switch r.Subtype {
	case "can_use_tool":
		if !protocol.ValidID(l.RequestID) {
			s.writePermission(l.RequestID, false, "invalid request id", nil)
			return
		}
		s.mu.Lock()
		s.perms[l.RequestID] = permState{toolName: r.ToolName, input: r.Input}
		s.mu.Unlock()
		reason := r.Reason
		if r.BlockedPath != "" {
			reason = strings.TrimSpace(reason + " (path: " + r.BlockedPath + ")")
		}
		s.emit(protocol.PermissionRequested, protocol.Permission{RequestID: l.RequestID, ToolName: r.ToolName,
			ToolID: r.ToolUseID, Input: r.Input, Reason: reason})
	default:
		// Unsupported control requests (e.g. hook callbacks, MCP messages)
		// are answered with an explicit error instead of being simulated.
		s.send(map[string]any{"type": "control_response", "response": map[string]any{
			"subtype": "error", "request_id": l.RequestID, "error": "unsupported by J-AI-L: " + r.Subtype}})
	}
}

func truncate(s string, n int) string {
	if len(s) > n {
		return s[:n]
	}
	return s
}

// tail keeps the last few KiB written to it.
type tail struct {
	mu  sync.Mutex
	buf []byte
}

func (t *tail) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.buf = append(t.buf, p...)
	if len(t.buf) > 8192 {
		t.buf = t.buf[len(t.buf)-8192:]
	}
	return len(p), nil
}

func (t *tail) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return string(t.buf)
}
