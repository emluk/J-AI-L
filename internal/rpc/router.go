// Package rpc maps worker protocol methods to typed handlers.
package rpc

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"

	"agentws/pkg/protocol"
)

// Handler handles the raw parameters of one method.
type Handler func(ctx context.Context, params json.RawMessage) (any, error)

// Router holds the fixed set of methods a worker exposes.
type Router struct{ handlers map[string]Handler }

func NewRouter() *Router { return &Router{handlers: map[string]Handler{}} }

// Handle registers a typed handler. Parameters are decoded strictly: unknown
// fields are rejected so that internal-only fields can never be set remotely.
func Handle[P any](r *Router, method string, fn func(ctx context.Context, p P) (any, error)) {
	if _, dup := r.handlers[method]; dup {
		panic("rpc: duplicate method " + method)
	}
	r.handlers[method] = func(ctx context.Context, raw json.RawMessage) (any, error) {
		p, err := Decode[P](raw)
		if err != nil {
			return nil, err
		}
		return fn(ctx, p)
	}
}

// Empty is the parameter type of methods without parameters.
type Empty struct{}

// Decode strictly decodes parameters.
func Decode[P any](raw json.RawMessage) (P, error) {
	var p P
	if len(raw) == 0 || string(raw) == "null" {
		return p, nil
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&p); err != nil {
		return p, protocol.Errorf(protocol.ErrBadRequest, "invalid parameters: %v", err)
	}
	return p, nil
}

// Call dispatches a method, converting panics into internal errors.
func (r *Router) Call(ctx context.Context, method string, params json.RawMessage) (out any, err error) {
	h, ok := r.handlers[method]
	if !ok {
		return nil, protocol.Errorf(protocol.ErrUnsupported, "unknown method %q", method)
	}
	defer func() {
		if rec := recover(); rec != nil {
			err = protocol.Errorf(protocol.ErrInternal, "handler panic: %v", rec)
		}
	}()
	return h(ctx, params)
}

// Methods lists the registered method names (for tests and diagnostics).
func (r *Router) Methods() []string {
	out := make([]string, 0, len(r.handlers))
	for m := range r.handlers {
		out = append(out, m)
	}
	return out
}

func (r *Router) String() string { return fmt.Sprintf("rpc.Router(%d methods)", len(r.handlers)) }
