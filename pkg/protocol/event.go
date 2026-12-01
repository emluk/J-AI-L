// Package protocol defines the versioned wire protocol spoken between the
// trusted desktop controller and a (potentially untrusted) workspace worker.
//
// The transport is a stream of newline-delimited JSON frames. The same frames
// are used over a local Unix socket, over SSH (via `aw-worker dial-stdio`) and
// over WSL, so local and remote workers share one logical interface.
package protocol

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"time"
)

// Version is the protocol version. Peers must reject frames with a different
// major version.
const Version = 1

// EventType enumerates normalized agent/environment events.
type EventType string

const (
	SessionStarted   EventType = "session.started"
	SessionResumed   EventType = "session.resumed"
	SessionCompleted EventType = "session.completed"
	SessionFailed    EventType = "session.failed"
	// SessionOptions reports what the running agent offers (models, effort
	// levels, permission modes, Remote Control), as reported by the agent.
	SessionOptions EventType = "session.options"

	UserMessage               EventType = "user.message"
	AssistantMessageDelta     EventType = "assistant.message.delta"
	AssistantMessageCompleted EventType = "assistant.message.completed"

	ToolStarted   EventType = "tool.started"
	ToolOutput    EventType = "tool.output"
	ToolCompleted EventType = "tool.completed"
	ToolFailed    EventType = "tool.failed"

	PermissionRequested EventType = "permission.requested"
	PermissionResolved  EventType = "permission.resolved"

	FileCreated  EventType = "file.created"
	FileModified EventType = "file.modified"
	FileDeleted  EventType = "file.deleted"

	ContainerStarted EventType = "container.started"
	ContainerStopped EventType = "container.stopped"
	ContainerFailed  EventType = "container.failed"

	PreviewCreated EventType = "preview.created"
	PreviewUpdated EventType = "preview.updated"
	PreviewStopped EventType = "preview.stopped"
	PreviewFailed  EventType = "preview.failed"

	RemoteControlStatus EventType = "remote_control.status"
	RemoteControlFailed EventType = "remote_control.failed"

	UsageUpdated      EventType = "usage.updated"
	EnvironmentStatus EventType = "environment.status"
	Error             EventType = "error"
)

var knownTypes = map[EventType]bool{
	SessionStarted: true, SessionResumed: true, SessionCompleted: true, SessionFailed: true, SessionOptions: true,
	UserMessage: true, AssistantMessageDelta: true, AssistantMessageCompleted: true,
	ToolStarted: true, ToolOutput: true, ToolCompleted: true, ToolFailed: true,
	PermissionRequested: true, PermissionResolved: true,
	FileCreated: true, FileModified: true, FileDeleted: true,
	ContainerStarted: true, ContainerStopped: true, ContainerFailed: true,
	PreviewCreated: true, PreviewUpdated: true, PreviewStopped: true, PreviewFailed: true,
	RemoteControlStatus: true, RemoteControlFailed: true,
	UsageUpdated: true, EnvironmentStatus: true, Error: true,
}

// KnownEventType reports whether t is part of this protocol version.
func KnownEventType(t EventType) bool { return knownTypes[t] }

// Event is the common, provider-independent event envelope.
type Event struct {
	V           int             `json:"v"`
	ID          string          `json:"id"`
	WorkspaceID string          `json:"workspaceId"`
	SessionID   string          `json:"sessionId,omitempty"`
	Seq         uint64          `json:"seq"`
	TS          time.Time       `json:"ts"`
	Type        EventType       `json:"type"`
	Payload     json.RawMessage `json:"payload"`
}

// Limits applied during validation. Events exceeding them are rejected by the
// controller rather than truncated, so a malicious worker cannot exhaust
// memory or the database.
const (
	MaxPayloadBytes = 1 << 20 // 1 MiB per event
	MaxIDLen        = 128
)

var idPattern = regexp.MustCompile(`^[A-Za-z0-9._:\-]{1,128}$`)

// ValidID reports whether s is acceptable as a workspace/session/event id.
// IDs are used in file names, Docker labels and SQL parameters.
func ValidID(s string) bool { return idPattern.MatchString(s) }

// Validate checks an event received from a worker before it is processed.
func Validate(e *Event) error {
	if e == nil {
		return errors.New("nil event")
	}
	if e.V != Version {
		return fmt.Errorf("unsupported protocol version %d", e.V)
	}
	if !ValidID(e.ID) {
		return errors.New("invalid event id")
	}
	if e.WorkspaceID != "" && !ValidID(e.WorkspaceID) {
		return errors.New("invalid workspace id")
	}
	if e.SessionID != "" && !ValidID(e.SessionID) {
		return errors.New("invalid session id")
	}
	if !KnownEventType(e.Type) {
		return fmt.Errorf("unknown event type %q", e.Type)
	}
	if e.Seq == 0 {
		return errors.New("missing sequence number")
	}
	if e.TS.IsZero() {
		return errors.New("missing timestamp")
	}
	if len(e.Payload) > MaxPayloadBytes {
		return errors.New("payload too large")
	}
	if len(e.Payload) > 0 && !json.Valid(e.Payload) {
		return errors.New("payload is not valid JSON")
	}
	if len(e.Payload) > 0 && e.Payload[0] != '{' {
		return errors.New("payload must be a JSON object")
	}
	return validatePayload(e)
}

func validatePayload(e *Event) error {
	var err error
	switch e.Type {
	case AssistantMessageDelta, AssistantMessageCompleted:
		var p AssistantMessage
		if err = strictDecode(e.Payload, &p); err == nil && p.MessageID == "" {
			err = errors.New("messageId required")
		}
	case ToolStarted, ToolOutput, ToolCompleted, ToolFailed:
		var p Tool
		if err = strictDecode(e.Payload, &p); err == nil && p.ToolID == "" {
			err = errors.New("toolId required")
		}
	case PermissionRequested, PermissionResolved:
		var p Permission
		if err = strictDecode(e.Payload, &p); err == nil && !ValidID(p.RequestID) {
			err = errors.New("valid requestId required")
		}
	case FileCreated, FileModified, FileDeleted:
		var p FileChange
		if err = strictDecode(e.Payload, &p); err == nil && p.Path == "" {
			err = errors.New("path required")
		}
	}
	if err != nil {
		return fmt.Errorf("%s payload: %w", e.Type, err)
	}
	return nil
}

func strictDecode(raw json.RawMessage, v any) error {
	if len(raw) == 0 {
		return errors.New("empty payload")
	}
	return json.Unmarshal(raw, v)
}

// ---- Payloads -------------------------------------------------------------

// Capabilities is advertised by an agent adapter. Unsupported features are
// reported as false instead of being simulated.
type Capabilities struct {
	Resume          bool     `json:"resume"`
	Cancel          bool     `json:"cancel"`
	Permissions     bool     `json:"permissions"`
	Images          bool     `json:"images"`
	ModelSelection  bool     `json:"modelSelection"`
	Usage           bool     `json:"usage"`
	PartialMessages bool     `json:"partialMessages"`
	FileChanges     string   `json:"fileChanges"` // "none" | "heuristic" | "exact"
	PermissionModes []string `json:"permissionModes"`
	Models          []string `json:"models"`
	// RemoteControl is "probe" when support depends on the installed agent
	// version and is checked per container, or "none".
	RemoteControl string `json:"remoteControl"`
}

type SessionInfo struct {
	Agent             string        `json:"agent"`
	Model             string        `json:"model,omitempty"`
	ProviderSessionID string        `json:"providerSessionId,omitempty"`
	PermissionMode    string        `json:"permissionMode,omitempty"`
	Cwd               string        `json:"cwd,omitempty"`
	Tools             []string      `json:"tools,omitempty"`
	Capabilities      *Capabilities `json:"capabilities,omitempty"`
}

type SessionEnd struct {
	// Reason is "turn" when a turn finished and the session is idle, or
	// "exited" when the agent process ended.
	Reason     string  `json:"reason"`
	Subtype    string  `json:"subtype,omitempty"`
	IsError    bool    `json:"isError,omitempty"`
	DurationMs int64   `json:"durationMs,omitempty"`
	NumTurns   int     `json:"numTurns,omitempty"`
	CostUSD    float64 `json:"costUsd,omitempty"`
	Result     string  `json:"result,omitempty"`
}

// FailureKind distinguishes an agent failure from a transport failure.
type FailureKind string

const (
	FailureAgent     FailureKind = "agent"
	FailureTransport FailureKind = "transport"
	FailureContainer FailureKind = "container"
	FailureAuth      FailureKind = "auth"
)

type SessionFailure struct {
	Kind    FailureKind `json:"kind"`
	Message string      `json:"message"`
	Detail  string      `json:"detail,omitempty"`
}

type UserMsg struct {
	Text        string   `json:"text"`
	Attachments []string `json:"attachments,omitempty"`
	// Origin is "remote" for messages sent from a Remote Control client
	// (phone or web) rather than from this application.
	Origin string `json:"origin,omitempty"`
}

// SessionOptionsPayload describes what the running agent offers.
type SessionOptionsPayload struct {
	Models          []ModelOption `json:"models"`
	PermissionModes []string      `json:"permissionModes"`
	RemoteControl   bool          `json:"remoteControl"` // in-session Remote Control is available
	AgentVersion    string        `json:"agentVersion,omitempty"`
}

// ModelOption is one model the agent offers.
type ModelOption struct {
	Value        string   `json:"value"` // passed back to select it
	Label        string   `json:"label"` // e.g. "Opus 5.5"
	Description  string   `json:"description,omitempty"`
	Resolved     string   `json:"resolved,omitempty"` // full model id
	EffortLevels []string `json:"effortLevels,omitempty"`
}

type AssistantMessage struct {
	MessageID string `json:"messageId"`
	Text      string `json:"text"`
	Model     string `json:"model,omitempty"`
}

type Tool struct {
	ToolID     string          `json:"toolId"`
	Name       string          `json:"name,omitempty"`
	Input      json.RawMessage `json:"input,omitempty"`
	Output     string          `json:"output,omitempty"`
	Error      string          `json:"error,omitempty"`
	DurationMs int64           `json:"durationMs,omitempty"`
	Truncated  bool            `json:"truncated,omitempty"`
	ParentID   string          `json:"parentId,omitempty"`
}

type Permission struct {
	RequestID string          `json:"requestId"`
	ToolName  string          `json:"toolName,omitempty"`
	ToolID    string          `json:"toolId,omitempty"`
	Input     json.RawMessage `json:"input,omitempty"`
	Reason    string          `json:"reason,omitempty"`
	Decision  string          `json:"decision,omitempty"` // allow | deny | cancelled
	Message   string          `json:"message,omitempty"`
}

type FileChange struct {
	Path   string `json:"path"` // workspace-relative when inside the project
	ToolID string `json:"toolId,omitempty"`
}

type ContainerEvent struct {
	ContainerID string `json:"containerId"`
	Name        string `json:"name,omitempty"`
	Role        string `json:"role,omitempty"`
	Image       string `json:"image,omitempty"`
	Error       string `json:"error,omitempty"`
}

type Usage struct {
	InputTokens         int64   `json:"inputTokens"`
	OutputTokens        int64   `json:"outputTokens"`
	CacheReadTokens     int64   `json:"cacheReadTokens,omitempty"`
	CacheCreationTokens int64   `json:"cacheCreationTokens,omitempty"`
	CostUSD             float64 `json:"costUsd,omitempty"`
	ContextWindow       int64   `json:"contextWindow,omitempty"`
	// ContextTokens is the prompt size of the latest model call, i.e. how much
	// of the context window is currently in use.
	ContextTokens int64 `json:"contextTokens,omitempty"`
	// Cumulative is true for end-of-turn totals, false for per-call updates.
	Cumulative bool `json:"cumulative,omitempty"`

	// Per-request details for usage monitoring (non-cumulative updates only).
	// MessageID is the provider's id of the API message, shared with the
	// agent's own session records so both are counted once.
	MessageID         string `json:"messageId,omitempty"`
	Model             string `json:"model,omitempty"`
	ProviderSessionID string `json:"providerSessionId,omitempty"`
	// ParentToolUseID is set for usage of a subagent started by that tool call;
	// such updates do not describe the conversation's own context.
	ParentToolUseID string            `json:"parentToolUseId,omitempty"`
	CacheWrite5m    *int64            `json:"cacheWrite5m,omitempty"`
	CacheWrite1h    *int64            `json:"cacheWrite1h,omitempty"`
	Dimensions      map[string]string `json:"dimensions,omitempty"`
	AgentVersion    string            `json:"agentVersion,omitempty"`
}

type EnvStatus struct {
	Healthy bool   `json:"healthy"`
	Docker  string `json:"docker"` // ok | unavailable | rootful-rejected
	Message string `json:"message,omitempty"`
}

type ErrorPayload struct {
	Code    string      `json:"code"`
	Message string      `json:"message"`
	Kind    FailureKind `json:"kind,omitempty"`
	Detail  string      `json:"detail,omitempty"`
}

// ---- previews ---------------------------------------------------------------

// Preview is a published port of a workspace container, discovered from
// Docker's actual state.
type Preview struct {
	ID            string    `json:"id"`
	WorkspaceID   string    `json:"workspaceId"`
	Service       string    `json:"service"`
	ContainerID   string    `json:"containerId"`
	ContainerName string    `json:"containerName"`
	Image         string    `json:"image"`
	Role          string    `json:"role"`
	Protocol      string    `json:"protocol"` // http | tcp | udp
	InternalPort  int       `json:"internalPort"`
	HostIP        string    `json:"hostIp"`
	HostPort      int       `json:"hostPort"`
	URL           string    `json:"url"` // on the worker host
	Running       bool      `json:"running"`
	Ready         bool      `json:"ready"`
	ReadyDetail   string    `json:"readyDetail,omitempty"`
	AllInterfaces bool      `json:"allInterfaces"` // bound to 0.0.0.0 by the container config
	Sensitive     bool      `json:"sensitive"`     // database or admin service
	Exposure      *Exposure `json:"exposure,omitempty"`
}

// Exposure makes a preview reachable beyond loopback through a worker-side
// forwarder. Mode is a network scope, not a particular interface:
//
//	private  every LAN and VPN address of the host
//	lan      LAN addresses only
//	vpn      VPN/overlay addresses only
//
// The forwarder follows the scope as connections come and go, so no interface
// or VPN product is ever named.
type Exposure struct {
	Mode      string     `json:"mode"`
	Port      int        `json:"port"`
	Endpoints []Endpoint `json:"endpoints"`
	URL       string     `json:"url,omitempty"` // preferred endpoint (VPN first: it also works away from home)
	Status    string     `json:"status"`        // listening | waiting | failed
	Error     string     `json:"error,omitempty"`
	Since     time.Time  `json:"since"`
}

// Endpoint is one address the exposed preview currently answers on.
type Endpoint struct {
	Address string `json:"address"`
	Class   string `json:"class"` // lan | vpn
	Label   string `json:"label"` // e.g. "Wi-Fi (wlan0)", for display only
	URL     string `json:"url"`
}

// ExposureScopes are the valid non-local exposure modes.
var ExposureScopes = map[string]bool{"private": true, "lan": true, "vpn": true}

type NetInterface struct {
	Name      string   `json:"name"`
	Class     string   `json:"class"` // loopback | lan | vpn | container | public
	Kind      string   `json:"kind"`  // ethernet | wifi | wireguard | tun | bridge | virtual
	Up        bool     `json:"up"`
	Addresses []string `json:"addresses"`
	Label     string   `json:"label"`
}

type ExposeParams struct {
	WorkspaceID    string `json:"workspaceId"`
	PreviewID      string `json:"previewId"`
	Mode           string `json:"mode"` // local | private | lan | vpn
	Port           int    `json:"port,omitempty"`
	AllowSensitive bool   `json:"allowSensitive,omitempty"`
}

type PreviewRef struct {
	WorkspaceID string `json:"workspaceId"`
	PreviewID   string `json:"previewId"`
}

// PortCheckParams asks whether a port is free on every address of a scope.
type PortCheckParams struct {
	Mode string `json:"mode"`
	Port int    `json:"port"`
}

type PortCheck struct {
	Available  bool `json:"available"`
	Suggestion int  `json:"suggestion"`
}

// ---- remote control -----------------------------------------------------------

type RemoteControlState struct {
	SessionID string `json:"sessionId"`
	State     string `json:"state"` // unsupported | disconnected | connecting | connected | failed
	// Mode is "session" when Remote Control runs inside the conversation's
	// own agent process (chat and phone work at the same time), or
	// "terminal" for the fallback interactive process that pauses the chat.
	Mode    string `json:"mode,omitempty"`
	TermID  string `json:"termId,omitempty"`
	HasLink bool   `json:"hasLink"`
	Detail  string `json:"detail,omitempty"`
}
