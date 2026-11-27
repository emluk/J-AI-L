// Package transport connects the trusted desktop controller to a
// workspace worker over a pluggable transport (Unix socket, SSH, WSL).
package transport

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"agentws/pkg/protocol"
)

// Dialer establishes a frame connection to a worker.
type Dialer interface {
	Dial(ctx context.Context) (*protocol.Conn, error)
	Describe() string
}

// TransportError marks failures of the desktop↔worker link, as opposed to
// errors reported by the worker or the agent.
type TransportError struct{ Err error }

func (e *TransportError) Error() string { return "worker connection: " + e.Err.Error() }
func (e *TransportError) Unwrap() error { return e.Err }

var ErrNotConnected = &TransportError{Err: errors.New("not connected")}

type State string

const (
	StateConnecting   State = "connecting"
	StateConnected    State = "connected"
	StateDisconnected State = "disconnected"
	StateFailed       State = "failed" // permanent, needs user action (e.g. host key)
)

type Handlers struct {
	// OnEvent receives validated events in sequence order.
	OnEvent func(e *protocol.Event)
	OnTerm  func(t *protocol.TermChunk)
	OnState func(s State, hello *protocol.Hello, err error)
	// LastSeq returns the highest sequence already processed.
	LastSeq func() uint64
	// OnSeqReset is called when the worker's sequence is lower than ours.
	OnSeqReset func(workerSeq uint64)
}

type Client struct {
	dialer Dialer
	h      Handlers
	log    *slog.Logger

	mu      sync.Mutex
	conn    *protocol.Conn
	pending map[uint64]chan *protocol.Frame
	hello   *protocol.Hello
	state   State
	nextID  atomic.Uint64

	// events are delivered in order on a single goroutine.
	evq      chan *protocol.Event
	procSeq  atomic.Uint64
	replayMu sync.Mutex
}

func New(d Dialer, h Handlers, log *slog.Logger) *Client {
	c := &Client{dialer: d, h: h, log: log, pending: map[uint64]chan *protocol.Frame{}, state: StateDisconnected,
		evq: make(chan *protocol.Event, 4096)}
	return c
}

func (c *Client) State() (State, *protocol.Hello) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.state, c.hello
}

func (c *Client) setState(s State, err error) {
	c.mu.Lock()
	c.state = s
	hello := c.hello
	c.mu.Unlock()
	if c.h.OnState != nil {
		c.h.OnState(s, hello, err)
	}
}

// PermanentError stops reconnect attempts until the user intervenes.
type PermanentError struct{ Err error }

func (e *PermanentError) Error() string { return e.Err.Error() }
func (e *PermanentError) Unwrap() error { return e.Err }

// Run maintains the connection until ctx is cancelled, reconnecting with
// exponential backoff after network failures.
func (c *Client) Run(ctx context.Context) {
	go c.deliver(ctx)
	backoff := 500 * time.Millisecond
	for ctx.Err() == nil {
		c.setState(StateConnecting, nil)
		err := c.session(ctx)
		if ctx.Err() != nil {
			break
		}
		var pe *PermanentError
		if errors.As(err, &pe) {
			c.log.Warn("worker connection failed permanently", "target", c.dialer.Describe(), "err", err)
			c.setState(StateFailed, err)
			return
		}
		c.log.Warn("worker connection lost", "target", c.dialer.Describe(), "err", err, "retryIn", backoff)
		c.setState(StateDisconnected, err)
		select {
		case <-ctx.Done():
		case <-time.After(backoff):
		}
		if backoff < 30*time.Second {
			backoff *= 2
		}
		if err == nil {
			backoff = 500 * time.Millisecond
		}
	}
	c.setState(StateDisconnected, nil)
}

func (c *Client) session(ctx context.Context) error {
	dctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	conn, err := c.dialer.Dial(dctx)
	cancel()
	if err != nil {
		return err
	}
	c.mu.Lock()
	c.conn = conn
	c.mu.Unlock()
	readErr := make(chan error, 1)
	go func() { readErr <- c.readLoop(conn) }()
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()

	var hello protocol.Hello
	if err := c.Call(ctx, protocol.MWorkerHello, nil, &hello); err != nil {
		conn.Close()
		<-readErr
		return err
	}
	if hello.ProtocolVersion != protocol.Version {
		conn.Close()
		<-readErr
		return Permanent(fmt.Errorf("worker speaks protocol v%d, this application requires v%d", hello.ProtocolVersion, protocol.Version))
	}
	c.mu.Lock()
	c.hello = &hello
	c.mu.Unlock()
	if last := c.lastSeq(); hello.LastSeq < last && c.h.OnSeqReset != nil {
		c.h.OnSeqReset(hello.LastSeq)
		c.procSeq.Store(0)
	}
	if err := c.replay(ctx); err != nil {
		c.log.Warn("event replay failed", "err", err)
	}
	c.setState(StateConnected, nil)
	err = <-readErr
	c.mu.Lock()
	c.conn = nil
	for id, ch := range c.pending {
		close(ch)
		delete(c.pending, id)
	}
	c.mu.Unlock()
	return err
}

func (c *Client) lastSeq() uint64 {
	s := c.procSeq.Load()
	if c.h.LastSeq != nil {
		if l := c.h.LastSeq(); l > s {
			s = l
		}
	}
	return s
}

// replay fetches events missed while disconnected.
func (c *Client) replay(ctx context.Context) error {
	c.replayMu.Lock()
	defer c.replayMu.Unlock()
	for {
		after := c.lastSeq()
		var res protocol.ReplayResult
		if err := c.Call(ctx, protocol.MEventsReplay, protocol.ReplayParams{AfterSeq: after, Limit: 2000}, &res); err != nil {
			return err
		}
		if res.Truncated {
			c.log.Warn("worker event log no longer contains all missed events", "after", after)
		}
		for i := range res.Events {
			c.enqueue(&res.Events[i])
		}
		if len(res.Events) < 2000 {
			return nil
		}
	}
}

func (c *Client) enqueue(e *protocol.Event) {
	if err := protocol.Validate(e); err != nil {
		c.log.Warn("dropping invalid event from worker", "err", err, "type", e.Type)
		return
	}
	c.evq <- e
}

func (c *Client) deliver(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case e := <-c.evq:
			if e.Seq <= c.procSeq.Load() {
				continue // already processed (live + replay overlap)
			}
			c.procSeq.Store(e.Seq)
			if c.h.OnEvent != nil {
				c.h.OnEvent(e)
			}
		}
	}
}

func (c *Client) readLoop(conn *protocol.Conn) error {
	for {
		f, err := conn.Read()
		if err != nil {
			return err
		}
		switch f.T {
		case protocol.FrameResponse:
			c.mu.Lock()
			ch, ok := c.pending[f.ID]
			delete(c.pending, f.ID)
			c.mu.Unlock()
			if ok {
				ch <- f
			}
		case protocol.FrameEvent:
			if f.Event != nil {
				c.enqueue(f.Event)
			}
		case protocol.FrameTerminal:
			if f.Term != nil && c.h.OnTerm != nil && len(f.Term.TermID) <= protocol.MaxIDLen*2 {
				c.h.OnTerm(f.Term)
			}
		}
	}
}

// Call performs an RPC. Transport failures are returned as *TransportError,
// worker-side failures as *protocol.RPCError.
func (c *Client) Call(ctx context.Context, method string, params any, out any) error {
	c.mu.Lock()
	conn := c.conn
	if conn == nil {
		c.mu.Unlock()
		return ErrNotConnected
	}
	id := c.nextID.Add(1)
	ch := make(chan *protocol.Frame, 1)
	c.pending[id] = ch
	c.mu.Unlock()

	var raw json.RawMessage
	if params != nil {
		b, err := json.Marshal(params)
		if err != nil {
			return err
		}
		raw = b
	}
	if err := conn.Write(&protocol.Frame{T: protocol.FrameRequest, V: protocol.Version, ID: id, Method: method, Params: raw}); err != nil {
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
		return &TransportError{err}
	}
	if _, ok := ctx.Deadline(); !ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 2*time.Minute)
		defer cancel()
	}
	select {
	case f, ok := <-ch:
		if !ok {
			return &TransportError{errors.New("connection closed while waiting for " + method)}
		}
		if f.Error != nil {
			return f.Error
		}
		if out != nil && len(f.Result) > 0 {
			return json.Unmarshal(f.Result, out)
		}
		return nil
	case <-ctx.Done():
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
		return &TransportError{fmt.Errorf("%s: %w", method, ctx.Err())}
	}
}

// Close closes the current connection (Run will reconnect unless cancelled).
func (c *Client) Close() {
	c.mu.Lock()
	conn := c.conn
	c.mu.Unlock()
	if conn != nil {
		conn.Close()
	}
}

// Permanent marks err as requiring user action before reconnecting.
func Permanent(err error) error { return &PermanentError{Err: err} }
