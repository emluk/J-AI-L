package usage

import (
	"encoding/csv"
	"encoding/json"
	"errors"
	"io"
	"sort"
	"strconv"
	"strings"
	"time"

	"agentws/internal/usage/pricing"
	"agentws/internal/usage/store"
)

// ---- exports ------------------------------------------------------------------------

var recordHeader = []string{"timestamp_utc", "provider", "agent", "agent_version", "model", "workspace_id", "workspace_name",
	"session_id", "parent_session_id", "execution_id", "subagent", "authentication_type", "input_tokens", "output_tokens",
	"cache_read_tokens", "cache_write_tokens", "cache_write_5m_tokens", "cache_write_1h_tokens", "reasoning_tokens",
	"total_tokens", "api_equivalent_cost", "currency", "pricing_version", "collection_source", "execution_environment",
	"source_installation_id", "source_project_id", "source_project_name", "source_event_id"}

func opt(p *int64) string {
	if p == nil {
		return "" // unknown, not zero
	}
	return strconv.FormatInt(*p, 10)
}

func money(p *int64) string {
	if p == nil {
		return ""
	}
	return pricing.FormatNanos(*p, 9)
}

func recordRow(r *store.Record) []string {
	return []string{time.UnixMilli(r.TS).UTC().Format(time.RFC3339Nano), r.Provider, r.Agent, r.AgentVersion, r.Model, r.WorkspaceID,
		r.WorkspaceName, r.SessionID, r.ParentSessionID, r.ExecutionID, strconv.FormatBool(r.Subagent), r.AuthType,
		opt(r.InputTokens), opt(r.OutputTokens), opt(r.CacheReadTokens), opt(r.CacheWriteTokens), opt(r.CacheWrite5m),
		opt(r.CacheWrite1h), opt(r.ReasoningTokens), strconv.FormatInt(r.TotalTokens, 10), money(r.CostNanos), r.Currency,
		r.PricingVersion, r.CollectionSource, r.ExecutionEnvironment, r.SourceInstallationID, r.SourceProjectID,
		r.SourceProjectName, r.SourceEventID}
}

// csvSafe neutralizes values a spreadsheet would evaluate as formulas
// (agent-written fields such as model names reach the export).
func csvSafe(row []string) []string {
	for i, v := range row {
		if v != "" && (v[0] == '=' || v[0] == '+' || v[0] == '-' || v[0] == '@' || v[0] == '\t' || v[0] == '\r') {
			if _, err := strconv.ParseFloat(v, 64); err != nil {
				row[i] = "'" + v
			}
		}
	}
	return row
}

// ExportRecords writes individual records as CSV or JSON.
func (s *Service) ExportRecords(w io.Writer, f store.Filter, format string) (int, error) {
	n := 0
	switch format {
	case "csv":
		cw := csv.NewWriter(w)
		cw.Write(recordHeader)
		err := s.st.EachRecord(f, func(r *store.Record) error {
			n++
			return cw.Write(csvSafe(recordRow(r)))
		})
		cw.Flush()
		if err == nil {
			err = cw.Error()
		}
		return n, err
	case "json":
		io.WriteString(w, "[\n")
		enc := json.NewEncoder(w)
		err := s.st.EachRecord(f, func(r *store.Record) error {
			if n > 0 {
				io.WriteString(w, ",")
			}
			n++
			m := map[string]any{}
			for i, h := range recordHeader {
				m[h] = recordRow(r)[i]
			}
			m["dimensions"] = r.Dimensions
			return enc.Encode(m)
		})
		io.WriteString(w, "]\n")
		return n, err
	}
	return 0, errors.New("format must be csv or json")
}

// ExportGroups writes an aggregated report.
func (s *Service) ExportGroups(w io.Writer, f store.Filter, by, format string) (int, error) {
	var all []store.Group
	for off := 0; ; off += 1000 {
		g, _, err := s.st.Groups(f, by, store.Page{Offset: off, Limit: 1000})
		if err != nil {
			return 0, err
		}
		all = append(all, g...)
		if len(g) < 1000 || len(all) > 1_000_000 {
			break
		}
	}
	cur := s.Registry().Currency()
	switch format {
	case "csv":
		cw := csv.NewWriter(w)
		cw.Write([]string{by, "label", "records", "sessions", "input_tokens", "output_tokens", "cache_read_tokens", "cache_write_tokens",
			"reasoning_tokens", "total_tokens", "api_equivalent_cost", "estimated_api_cost", "unpriced_records", "currency"})
		for _, g := range all {
			cw.Write(csvSafe([]string{g.Key, g.Label, itoa(g.Records), itoa(g.Sessions), itoa(g.InputTokens), itoa(g.OutputTokens),
				itoa(g.CacheReadTokens), itoa(g.CacheWrite), itoa(g.ReasoningTokens), itoa(g.TotalTokens),
				pricing.FormatNanos(g.CostNanos, 9), pricing.FormatNanos(g.APICostNanos, 9), itoa(g.Unpriced), cur}))
		}
		cw.Flush()
		return len(all), cw.Error()
	case "json":
		return len(all), json.NewEncoder(w).Encode(map[string]any{"groupBy": by, "currency": cur, "groups": all,
			"note": "Costs are API-equivalent estimates at configured rates, not provider invoices."})
	}
	return 0, errors.New("format must be csv or json")
}

func itoa(n int64) string { return strconv.FormatInt(n, 10) }

// ---- diagnostics -------------------------------------------------------------------------

type Diagnostics struct {
	Enabled        bool               `json:"enabled"`
	HostMonitoring bool               `json:"hostMonitoring"`
	Collectors     []CollectorStatus  `json:"collectors"`
	Stats          store.Stats        `json:"stats"`
	Incomplete     []store.Incomplete `json:"incomplete"`
	IncompleteN    int                `json:"incompleteCount"`
	UnpricedModels []store.Group      `json:"unpricedModels"`
	Imports        []ImportProgress   `json:"imports"`
	PricingVersion string             `json:"pricingVersion"`
	DatabasePath   string             `json:"databasePath"`
	HostRoots      []HostRootStatus   `json:"hostRoots"`
	Limitations    []string           `json:"limitations"`
}

type HostRootStatus struct {
	CollectorStatus
	Exists bool `json:"exists"`
	Manual bool `json:"manual"`
}

var limitations = []string{
	"Only usage found in local agent records is included: usage on other computers, in web or mobile apps, by unmonitored agents or in deleted session files is missing.",
	"Claude Code session files do not record whether a subscription or an API key was used; for host usage this comes from your setting.",
	"Codex reports cumulative session totals; increments are derived from them. A resumed Codex session that restarts its counters is treated as a new baseline.",
	"Costs are API-equivalent estimates at the configured rates. They are not provider invoices and do not include taxes, discounts, batch pricing, web search fees or other per-request charges.",
	"Agent log formats are not stable interfaces; unrecognised records are counted as invalid and shown here instead of being guessed.",
}

func (s *Service) Diagnostics() Diagnostics {
	set := s.Settings()
	d := Diagnostics{Enabled: set.Enabled, HostMonitoring: set.HostMonitoring, Stats: s.st.Stats(), PricingVersion: s.Registry().Version(),
		DatabasePath: s.st.Path(), Limitations: limitations, Imports: s.Imports()}
	d.Incomplete, d.IncompleteN, _ = s.st.Incomplete(50)
	if d.Incomplete == nil {
		d.Incomplete = []store.Incomplete{}
	}
	groups, _, _ := s.st.Groups(store.Filter{}, "model", store.Page{Limit: 1000, Sort: "tokens", Desc: true})
	d.UnpricedModels = []store.Group{}
	for _, g := range groups {
		if g.Unpriced > 0 {
			d.UnpricedModels = append(d.UnpricedModels, g)
		}
	}
	earliest := s.st.EarliestBySource()
	s.mu.Lock()
	for _, c := range s.collectors {
		cp := *c
		if !set.Enabled {
			cp.Status = StatusDisabled
		}
		if cp.Kind == "host" && !set.HostMonitoring && cp.Status == StatusActive {
			cp.Status = StatusHistorical
		}
		if cp.Kind == "container" {
			cp.Earliest, cp.Records = 0, 0
			for inst, e := range earliest {
				if strings.HasPrefix(inst, cp.ID+":") {
					if cp.Earliest == 0 || e[0] < cp.Earliest {
						cp.Earliest = e[0]
					}
					cp.Records += e[1]
				}
			}
		}
		d.Collectors = append(d.Collectors, cp)
	}
	s.mu.Unlock()
	sort.Slice(d.Collectors, func(i, j int) bool { return d.Collectors[i].ID < d.Collectors[j].ID })
	for _, r := range s.HostRoots() {
		hs := HostRootStatus{Exists: r.Exists, Manual: r.Manual}
		hs.ID, hs.Kind, hs.Agent, hs.Dir, hs.Installation = "host:"+r.Dir, "host", r.Agent, r.Dir, r.Installation
		for _, c := range d.Collectors {
			if c.ID == hs.ID {
				hs.CollectorStatus = c
			}
		}
		if e, ok := earliest[r.Installation]; ok {
			hs.Earliest, hs.Records = e[0], e[1]
		}
		switch {
		case !r.Exists:
			hs.Status = StatusNotFound
		case !set.HostMonitoring && hs.Records > 0:
			hs.Status = StatusHistorical
		case !set.HostMonitoring || !set.Enabled:
			hs.Status = StatusDisabled
		case hs.Status == "":
			hs.Status = StatusActive
		}
		d.HostRoots = append(d.HostRoots, hs)
	}
	return d
}
