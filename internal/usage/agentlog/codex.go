package agentlog

import (
	"encoding/json"
	"errors"
	"regexp"
	"strconv"
	"strings"

	"agentws/pkg/protocol"
)

// Codex CLI writes rollout files to <CODEX_HOME>/sessions/YYYY/MM/DD/
// rollout-<time>-<session uuid>.jsonl (and moves them to archived_sessions).
// Usage arrives as "token_count" events carrying cumulative session totals;
// increments are derived from the difference to the previous total. Codex
// reports input including cached input and output including reasoning, so
// uncached input = input - cached, and reasoning is kept as a subset of
// output instead of being added.

type codexAdapter struct{}

var rolloutName = regexp.MustCompile(`^rollout-.*\.jsonl$`)
var trailingUUID = regexp.MustCompile(`([0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12})\.jsonl$`)

func (codexAdapter) Agent() string           { return AgentCodex }
func (codexAdapter) Provider() string        { return "openai" }
func (codexAdapter) Matches(rel string) bool { return rolloutName.MatchString(base(rel)) }

var codexPre = [][]byte{[]byte(`"token_count"`), []byte(`"session_meta"`), []byte(`"turn_context"`)}

func (codexAdapter) Prefilter() [][]byte { return codexPre }

type codexTotals struct {
	Input     int64 `json:"input_tokens"`
	Cached    int64 `json:"cached_input_tokens"`
	Output    int64 `json:"output_tokens"`
	Reasoning int64 `json:"reasoning_output_tokens"`
	Total     int64 `json:"total_tokens"`
}

type codexState struct {
	SessionID string       `json:"s,omitempty"`
	Model     string       `json:"m,omitempty"`
	Version   string       `json:"v,omitempty"`
	Cwd       string       `json:"c,omitempty"`
	Provider  string       `json:"p,omitempty"`
	Prev      *codexTotals `json:"t,omitempty"`
}

type codexParser struct{ st codexState }

func (codexAdapter) NewParser(rel, state string) Parser {
	p := &codexParser{}
	if state != "" && len(state) < 8192 {
		json.Unmarshal([]byte(state), &p.st)
	}
	if p.st.SessionID == "" {
		if m := trailingUUID.FindStringSubmatch(base(rel)); m != nil {
			p.st.SessionID = strings.ToLower(m[1])
		}
	}
	return p
}

func (p *codexParser) State() string {
	b, _ := json.Marshal(p.st)
	return string(b)
}

type codexLine struct {
	Timestamp string          `json:"timestamp"`
	Type      string          `json:"type"`
	Payload   json.RawMessage `json:"payload"`
}

func (p *codexParser) Line(b []byte) ([]protocol.UsageRecord, bool, error) {
	var l codexLine
	if err := json.Unmarshal(b, &l); err != nil {
		return nil, false, err
	}
	switch l.Type {
	case "session_meta":
		var m struct {
			ID            string `json:"id"`
			Cwd           string `json:"cwd"`
			CLIVersion    string `json:"cli_version"`
			ModelProvider string `json:"model_provider"`
			Model         string `json:"model"`
		}
		if json.Unmarshal(l.Payload, &m) == nil {
			if m.ID != "" {
				p.st.SessionID = clip(m.ID, 200)
			}
			p.st.Cwd, p.st.Version = clip(m.Cwd, 1024), clip(m.CLIVersion, 40)
			p.st.Provider = clip(m.ModelProvider, 40)
			if m.Model != "" {
				p.st.Model = clip(m.Model, 120)
			}
		}
		return nil, false, nil
	case "turn_context":
		var m struct {
			Model string `json:"model"`
			Cwd   string `json:"cwd"`
		}
		if json.Unmarshal(l.Payload, &m) == nil {
			if m.Model != "" {
				p.st.Model = clip(m.Model, 120)
			}
			if m.Cwd != "" {
				p.st.Cwd = clip(m.Cwd, 1024)
			}
		}
		return nil, false, nil
	case "event_msg":
	default:
		return nil, false, nil
	}
	var ev struct {
		Type string `json:"type"`
		Info *struct {
			Total *codexTotals `json:"total_token_usage"`
			Last  *codexTotals `json:"last_token_usage"`
		} `json:"info"`
	}
	if err := json.Unmarshal(l.Payload, &ev); err != nil {
		return nil, false, err
	}
	if ev.Type != "token_count" || ev.Info == nil || ev.Info.Total == nil {
		return nil, false, nil // rate-limit-only updates carry no usage
	}
	ts := parseTime(l.Timestamp)
	if ts.IsZero() {
		return nil, false, errors.New("missing timestamp")
	}
	cur := *ev.Info.Total
	if cur.Input < 0 || cur.Cached < 0 || cur.Output < 0 || cur.Reasoning < 0 {
		return nil, false, errors.New("negative counter")
	}
	var d codexTotals
	prev := p.st.Prev
	switch {
	case prev == nil:
		d = cur
	case cur == *prev:
		return nil, false, nil // repeated event for the same totals
	case cur.Input < prev.Input || cur.Cached < prev.Cached || cur.Output < prev.Output || cur.Reasoning < prev.Reasoning:
		d = cur // counters restarted (new process on a resumed session)
	default:
		d = codexTotals{Input: cur.Input - prev.Input, Cached: cur.Cached - prev.Cached, Output: cur.Output - prev.Output,
			Reasoning: cur.Reasoning - prev.Reasoning}
	}
	c := cur
	p.st.Prev = &c
	if d.Input == 0 && d.Output == 0 && d.Cached == 0 {
		return nil, false, nil
	}
	if p.st.SessionID == "" {
		return nil, false, errors.New("unknown session")
	}
	uncached := max(d.Input-d.Cached, 0)
	cached := min(d.Cached, d.Input)
	r := protocol.UsageRecord{
		// The cumulative totals identify the event within the session, so the
		// same rollout read twice (or found again in archived_sessions) yields
		// the same keys.
		Key: "openai:codex:" + p.st.SessionID + ":" + strconv.FormatInt(cur.Input, 10) + ":" + strconv.FormatInt(cur.Cached, 10) +
			":" + strconv.FormatInt(cur.Output, 10) + ":" + strconv.FormatInt(cur.Reasoning, 10),
		Timestamp: ts, Provider: "openai", Agent: AgentCodex, AgentVersion: p.st.Version, Model: p.st.Model,
		SessionID: p.st.SessionID, Cwd: p.st.Cwd,
		InputTokens: i64(uncached), CacheReadTokens: i64(cached), OutputTokens: i64(d.Output),
		CacheWriteTokens: i64(0), // OpenAI has no separately billed cache writes
		ReasoningTokens:  i64(min(d.Reasoning, d.Output)),
	}
	if p.st.Provider != "" && p.st.Provider != "openai" {
		// Codex also talks to other providers (Azure, local models); price
		// and group those under their own name.
		r.Provider = strings.ToLower(p.st.Provider)
	}
	return []protocol.UsageRecord{r}, true, nil
}
