package agentlog

import (
	"encoding/json"
	"errors"
	"strings"

	"agentws/pkg/protocol"
)

// Claude Code writes one JSON object per line to
// <config>/projects/<encoded cwd>/<session>.jsonl, and subagent transcripts to
// <session>/subagents/agent-<id>.jsonl. Assistant lines carry the API usage of
// the request that produced them. One API message can span several lines
// (one per content block) that repeat the same message id and usage, so the
// message id is the deduplication key and repeated lines never add up.

type claudeAdapter struct{}

func (claudeAdapter) Agent() string    { return AgentClaude }
func (claudeAdapter) Provider() string { return "anthropic" }
func (claudeAdapter) Matches(rel string) bool {
	b := base(rel)
	return strings.HasSuffix(b, ".jsonl") && !strings.HasPrefix(b, ".") && !strings.HasPrefix(b, "rollout-")
}

var claudePre = [][]byte{[]byte(`"usage"`)}

func (claudeAdapter) Prefilter() [][]byte { return claudePre }
func (claudeAdapter) NewParser(rel, _ string) Parser {
	return &claudeParser{subagentFile: strings.Contains(rel, "/subagents/") || strings.HasPrefix(base(rel), "agent-")}
}

type claudeParser struct{ subagentFile bool }

func (*claudeParser) State() string { return "" }

// ClaudeUsage is the usage object of the Anthropic Messages API as written by
// Claude Code (also used for its stream-json output).
type ClaudeUsage struct {
	InputTokens         *int64 `json:"input_tokens"`
	OutputTokens        *int64 `json:"output_tokens"`
	CacheCreationTokens *int64 `json:"cache_creation_input_tokens"`
	CacheReadTokens     *int64 `json:"cache_read_input_tokens"`
	CacheCreation       *struct {
		Ephemeral5m *int64 `json:"ephemeral_5m_input_tokens"`
		Ephemeral1h *int64 `json:"ephemeral_1h_input_tokens"`
	} `json:"cache_creation"`
	ServiceTier  string `json:"service_tier"`
	Speed        string `json:"speed"`
	InferenceGeo string `json:"inference_geo"`
}

type claudeLine struct {
	Type        string `json:"type"`
	SessionID   string `json:"sessionId"`
	Version     string `json:"version"`
	Cwd         string `json:"cwd"`
	Timestamp   string `json:"timestamp"`
	RequestID   string `json:"requestId"`
	UUID        string `json:"uuid"`
	IsSidechain bool   `json:"isSidechain"`
	AgentID     string `json:"agentId"`
	Message     struct {
		ID    string       `json:"id"`
		Model string       `json:"model"`
		Usage *ClaudeUsage `json:"usage"`
	} `json:"message"`
}

func (p *claudeParser) Line(b []byte) ([]protocol.UsageRecord, bool, error) {
	var l claudeLine
	if err := json.Unmarshal(b, &l); err != nil {
		return nil, false, err
	}
	if l.Type != "assistant" || l.Message.Usage == nil {
		return nil, false, nil
	}
	if l.Message.Model == "<synthetic>" { // locally generated, never billed
		return nil, false, nil
	}
	ts := parseTime(l.Timestamp)
	if ts.IsZero() {
		return nil, false, errors.New("missing timestamp")
	}
	r := ClaudeRecord(l.Message.ID, l.RequestID, l.Message.Model, l.Message.Usage)
	if r.Key == "" {
		if l.UUID == "" {
			return nil, false, errors.New("no identity")
		}
		// No API identifiers (very old versions): the line itself is the event.
		r.Key = "anthropic:fp:" + fingerprint(l.SessionID, l.UUID, l.Timestamp)
	}
	r.Timestamp = ts
	r.AgentVersion = clip(l.Version, 40)
	r.SessionID = clip(l.SessionID, 200)
	r.Cwd = clip(l.Cwd, 1024)
	if p.subagentFile || l.IsSidechain {
		r.Subagent = true
		r.ParentSessionID = r.SessionID
		r.ExecutionID = "sidechain"
		if l.AgentID != "" {
			r.ExecutionID = "agent-" + clip(l.AgentID, 180)
		}
	}
	if r.Total() == 0 {
		return nil, false, nil
	}
	return []protocol.UsageRecord{r}, true, nil
}

// ClaudeRecord builds the identity and token fields of a Claude Code usage
// record. It is shared with the live stream-json path so both produce the same
// deduplication key for the same API message.
func ClaudeRecord(messageID, requestID, model string, u *ClaudeUsage) protocol.UsageRecord {
	r := protocol.UsageRecord{Provider: "anthropic", Agent: AgentClaude, Model: clip(model, 120)}
	switch {
	case messageID != "":
		r.Key = "anthropic:msg:" + clip(messageID, 200)
		r.SourceEventID = clip(messageID, 200)
	case requestID != "":
		r.Key = "anthropic:req:" + clip(requestID, 200)
		r.SourceEventID = clip(requestID, 200)
	}
	r.InputTokens, r.OutputTokens = u.InputTokens, u.OutputTokens
	r.CacheReadTokens, r.CacheWriteTokens = u.CacheReadTokens, u.CacheCreationTokens
	if u.CacheCreation != nil {
		r.CacheWrite5m, r.CacheWrite1h = u.CacheCreation.Ephemeral5m, u.CacheCreation.Ephemeral1h
	}
	dims := map[string]string{}
	for k, v := range map[string]string{"service_tier": u.ServiceTier, "speed": u.Speed, "inference_geo": u.InferenceGeo} {
		if v != "" {
			dims[k] = clip(v, 64)
		}
	}
	if len(dims) > 0 {
		r.Dimensions = dims
	}
	return r
}
