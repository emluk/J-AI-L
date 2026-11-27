package protocol

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sync"
)

// Frame kinds.
const (
	FrameRequest  = "req"
	FrameResponse = "res"
	FrameEvent    = "evt"
	FrameTerminal = "term" // high-volume terminal bytes, never persisted
)

// MaxFrameBytes bounds a single frame on the wire.
const MaxFrameBytes = 8 << 20

type Frame struct {
	T      string          `json:"t"`
	V      int             `json:"v,omitempty"`
	ID     uint64          `json:"id,omitempty"`
	Method string          `json:"method,omitempty"`
	Params json.RawMessage `json:"params,omitempty"`
	Result json.RawMessage `json:"result,omitempty"`
	Error  *RPCError       `json:"error,omitempty"`
	Event  *Event          `json:"event,omitempty"`
	Term   *TermChunk      `json:"term,omitempty"`
}

// TermChunk carries terminal output (worker→controller) or a terminal exit.
type TermChunk struct {
	TermID string `json:"termId"`
	Offset int64  `json:"offset,omitempty"` // stream offset of Data (terminals)
	Data   []byte `json:"data,omitempty"`   // base64 in JSON
	Exited bool   `json:"exited,omitempty"`
	Code   int    `json:"code,omitempty"`
	// OpenURL is a page a program in the terminal asked to open (e.g. a
	// login page). It comes from the sandbox: untrusted, never opened
	// without the user.
	OpenURL string `json:"openUrl,omitempty"`
}

// RPCError is a structured, user-actionable error.
type RPCError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	Hint    string `json:"hint,omitempty"`
}

func (e *RPCError) Error() string {
	if e.Hint != "" {
		return fmt.Sprintf("%s: %s (%s)", e.Code, e.Message, e.Hint)
	}
	return e.Code + ": " + e.Message
}

// Common error codes.
const (
	ErrBadRequest     = "bad_request"
	ErrNotFound       = "not_found"
	ErrForbidden      = "forbidden"
	ErrPathEscape     = "path_escape"
	ErrDockerDown     = "docker_unavailable"
	ErrRootfulDocker  = "rootful_docker_rejected"
	ErrAuthRequired   = "auth_required"
	ErrUnsupported    = "unsupported"
	ErrInternal       = "internal"
	ErrConflict       = "conflict"
	ErrContainerStart = "container_start_failed"
	ErrTimeout        = "timeout"
)

func NewError(code, msg string) *RPCError { return &RPCError{Code: code, Message: msg} }

func Errorf(code, format string, a ...any) *RPCError {
	return &RPCError{Code: code, Message: fmt.Sprintf(format, a...)}
}

// AsRPCError converts any error into an RPCError.
func AsRPCError(err error) *RPCError {
	var re *RPCError
	if errors.As(err, &re) {
		return re
	}
	return &RPCError{Code: ErrInternal, Message: err.Error()}
}

// Conn is a bidirectional, concurrency-safe frame stream.
type Conn struct {
	r   *bufio.Reader
	w   io.Writer
	c   io.Closer
	wmu sync.Mutex
}

func NewConn(rw io.ReadWriteCloser) *Conn {
	return &Conn{r: bufio.NewReaderSize(rw, 64<<10), w: rw, c: rw}
}

// NewConnSplit builds a Conn from separate reader and writer (e.g. SSH stdio).
func NewConnSplit(r io.Reader, w io.Writer, c io.Closer) *Conn {
	return &Conn{r: bufio.NewReaderSize(r, 64<<10), w: w, c: c}
}

var ErrFrameTooLarge = errors.New("frame exceeds maximum size")

// Read returns the next frame.
func (c *Conn) Read() (*Frame, error) {
	var buf []byte
	for {
		chunk, err := c.r.ReadSlice('\n')
		buf = append(buf, chunk...)
		if len(buf) > MaxFrameBytes {
			return nil, ErrFrameTooLarge
		}
		if err == nil {
			break
		}
		if errors.Is(err, bufio.ErrBufferFull) {
			continue
		}
		if err == io.EOF && len(buf) > 0 {
			break
		}
		return nil, err
	}
	var f Frame
	if err := json.Unmarshal(buf, &f); err != nil {
		return nil, fmt.Errorf("malformed frame: %w", err)
	}
	switch f.T {
	case FrameRequest, FrameResponse, FrameEvent, FrameTerminal:
	default:
		return nil, fmt.Errorf("unknown frame kind %q", f.T)
	}
	return &f, nil
}

// Write sends a frame.
func (c *Conn) Write(f *Frame) error {
	b, err := json.Marshal(f)
	if err != nil {
		return err
	}
	if len(b) > MaxFrameBytes {
		return ErrFrameTooLarge
	}
	b = append(b, '\n')
	c.wmu.Lock()
	defer c.wmu.Unlock()
	_, err = c.w.Write(b)
	return err
}

func (c *Conn) Close() error { return c.c.Close() }
