package protocol

import (
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"
)

// Usage collection from agent session records kept on the worker. The worker
// only reads its own agent volumes and returns extracted token counts and
// identifiers, never conversation content.
const (
	MUsageSources = "usage.sources"
	MUsageRead    = "usage.read"
)

// UsageRecord is one normalized usage event (typically one model request).
// Pointer fields are nil when the agent does not report them: unknown is
// never reported as zero.
type UsageRecord struct {
	// Key is the deduplication identity, e.g. "anthropic:msg:<id>". It never
	// contains the execution environment when a provider-native id exists.
	Key           string    `json:"key"`
	SourceEventID string    `json:"sourceEventId,omitempty"`
	Timestamp     time.Time `json:"ts"`
	Provider      string    `json:"provider"`
	Agent         string    `json:"agent"`
	AgentVersion  string    `json:"agentVersion,omitempty"`
	Model         string    `json:"model,omitempty"`
	// SessionID is the agent's top-level conversation id. Subagent usage keeps
	// the parent conversation here and sets ParentSessionID and ExecutionID.
	SessionID       string `json:"sessionId,omitempty"`
	ParentSessionID string `json:"parentSessionId,omitempty"`
	ExecutionID     string `json:"executionId,omitempty"`
	Subagent        bool   `json:"subagent,omitempty"`
	// Cwd is the agent's working directory (used for attribution only).
	Cwd string `json:"cwd,omitempty"`

	InputTokens      *int64 `json:"inputTokens,omitempty"` // uncached input
	OutputTokens     *int64 `json:"outputTokens,omitempty"`
	CacheReadTokens  *int64 `json:"cacheReadTokens,omitempty"`
	CacheWriteTokens *int64 `json:"cacheWriteTokens,omitempty"`
	CacheWrite5m     *int64 `json:"cacheWrite5m,omitempty"`
	CacheWrite1h     *int64 `json:"cacheWrite1h,omitempty"`
	ReasoningTokens  *int64 `json:"reasoningTokens,omitempty"` // subset of output

	// Dimensions are pricing-relevant attributes (service_tier, speed,
	// inference_geo). Keys and values are short identifiers.
	Dimensions map[string]string `json:"dimensions,omitempty"`
}

// MaxUsageTokens bounds any single token counter of one record.
const MaxUsageTokens = int64(1) << 40

// Total returns the sum of all known token categories.
func (r *UsageRecord) Total() int64 {
	var t int64
	for _, p := range []*int64{r.InputTokens, r.OutputTokens, r.CacheReadTokens, r.CacheWriteTokens} {
		if p != nil {
			t += *p
		}
	}
	return t
}

func shortField(name, s string, max int) error {
	if len(s) > max {
		return fmt.Errorf("%s too long", name)
	}
	if !utf8.ValidString(s) || strings.ContainsAny(s, "\x00\n\r") {
		return fmt.Errorf("%s contains invalid characters", name)
	}
	return nil
}

// Validate checks a record received from an untrusted source (a worker, or a
// parser fed with agent-written files).
func (r *UsageRecord) Validate() error {
	if r == nil {
		return errors.New("nil record")
	}
	if r.Key == "" {
		return errors.New("missing key")
	}
	for _, f := range []struct {
		n, v string
		max  int
	}{{"key", r.Key, 300}, {"sourceEventId", r.SourceEventID, 200}, {"provider", r.Provider, 40}, {"agent", r.Agent, 40},
		{"agentVersion", r.AgentVersion, 40}, {"model", r.Model, 120}, {"sessionId", r.SessionID, 200},
		{"parentSessionId", r.ParentSessionID, 200}, {"executionId", r.ExecutionID, 200}, {"cwd", r.Cwd, 1024}} {
		if err := shortField(f.n, f.v, f.max); err != nil {
			return err
		}
	}
	if r.Provider == "" || r.Agent == "" {
		return errors.New("missing provider or agent")
	}
	if r.Timestamp.IsZero() || r.Timestamp.Year() < 2000 || r.Timestamp.After(time.Now().Add(48*time.Hour)) {
		return errors.New("implausible timestamp")
	}
	for _, p := range []*int64{r.InputTokens, r.OutputTokens, r.CacheReadTokens, r.CacheWriteTokens, r.CacheWrite5m, r.CacheWrite1h, r.ReasoningTokens} {
		if p != nil && (*p < 0 || *p > MaxUsageTokens) {
			return errors.New("token count out of range")
		}
	}
	if len(r.Dimensions) > 8 {
		return errors.New("too many dimensions")
	}
	for k, v := range r.Dimensions {
		if err := shortField("dimension", k, 32); err != nil {
			return err
		}
		if err := shortField("dimension", v, 64); err != nil {
			return err
		}
	}
	return nil
}

// UsageSource is a usage file on the worker, identified by the volume it lives
// in and its path relative to that volume.
type UsageSource struct {
	Volume string `json:"volume"`
	Path   string `json:"path"`
	Agent  string `json:"agent"`
	Size   int64  `json:"size"`
	MTime  int64  `json:"mtime"` // unix ms
}

type UsageSourcesResult struct {
	Sources []UsageSource `json:"sources"`
	// Errors lists volumes that could not be read (diagnostics only).
	Errors []string `json:"errors,omitempty"`
}

type UsageReadParams struct {
	Volume string `json:"volume"`
	Path   string `json:"path"`
	Agent  string `json:"agent"`
	Offset int64  `json:"offset"`
	// Head is the fingerprint of the file start seen at the last read; a
	// different fingerprint means the file was replaced or truncated.
	Head  string `json:"head,omitempty"`
	State string `json:"state,omitempty"` // opaque parser state
}

type UsageReadResult struct {
	Records []UsageRecord `json:"records"`
	Offset  int64         `json:"offset"`
	Head    string        `json:"head"`
	State   string        `json:"state,omitempty"`
	// Reset is true when the file no longer matched the checkpoint and was
	// read from the beginning.
	Reset   bool  `json:"reset,omitempty"`
	More    bool  `json:"more,omitempty"` // more complete lines remain
	Skipped int   `json:"skipped"`        // lines without usage
	Invalid int   `json:"invalid"`        // malformed or oversized lines
	Partial bool  `json:"partial,omitempty"`
	Size    int64 `json:"size"`
}
