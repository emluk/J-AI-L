// Package agent defines the adapter interface that normalizes coding agents
// (Claude Code first) into the common protocol event stream.
package agents

import (
	"context"
	"encoding/json"
	"errors"
	"io"

	"agentws/pkg/protocol"
)

var (
	// ErrRestartRequired means a setting can only take effect when the agent
	// process is started again (the session is resumed with the new setting).
	ErrRestartRequired = errors.New("the agent must be restarted for this change")
	// ErrUnsupported means the running agent version does not offer a feature.
	ErrUnsupported = errors.New("not supported by the running agent")
)

// Process is a running command inside the agent container.
type Process interface {
	Stdin() io.WriteCloser
	Stdout() io.Reader
	Stderr() io.Reader
	// Wait blocks until the process exits and returns its exit code.
	Wait() (int, error)
	// Kill terminates the process (SIGTERM, then SIGKILL).
	Kill() error
}

// Runner starts processes inside the agent's execution environment. Adapters
// never get a handle on the host; they can only run inside the container.
type Runner interface {
	Start(ctx context.Context, cmd []string, env []string, workdir string) (Process, error)
}

// Emitter publishes a normalized event for the session.
type Emitter func(t protocol.EventType, payload any)

type StartOptions struct {
	SessionID      string
	Model          string
	PermissionMode string
	Effort         string
	ResumeID       string // provider-native session id
	Cwd            string
	Env            []string
	SystemPrompt   string
	// OnRemoteState receives in-session Remote Control connection states
	// (connecting, connected, disconnected, failed). Optional.
	OnRemoteState func(state, detail string)
}

// RemoteLink is what a Remote Control client needs to join a session. It
// grants control of the session: keep it in memory, never log it.
type RemoteLink struct {
	SessionURL string
	ConnectURL string
}

type Adapter interface {
	Name() string
	Capabilities() protocol.Capabilities
	Start(ctx context.Context, r Runner, opts StartOptions, emit Emitter) (Session, error)
}

type Session interface {
	Prompt(text string, images []protocol.Attachment) error
	Cancel() error
	RespondPermission(requestID string, allow bool, message string, updatedInput json.RawMessage) error
	// SetPermissionMode may return ErrRestartRequired.
	SetPermissionMode(ctx context.Context, mode string) error
	SetModel(ctx context.Context, model string) error
	// RemoteControl enables or disables Remote Control inside this process.
	// It returns ErrUnsupported when the agent cannot do that.
	RemoteControl(ctx context.Context, enable bool) (*RemoteLink, error)
	ProviderSessionID() string
	// Busy reports whether a turn is in progress.
	Busy() bool
	Done() <-chan struct{}
	Close() error
}

// Registry maps agent names to adapters.
type Registry map[string]Adapter

func (r Registry) Capabilities() map[string]protocol.Capabilities {
	out := map[string]protocol.Capabilities{}
	for k, a := range r {
		out[k] = a.Capabilities()
	}
	return out
}
