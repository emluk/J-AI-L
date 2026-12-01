package store

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"
)

// Filter selects records for reports. Empty lists mean "all".
type Filter struct {
	From         int64    `json:"from"` // unix ms inclusive, 0 = open
	To           int64    `json:"to"`   // unix ms exclusive, 0 = open
	Agents       []string `json:"agents"`
	Providers    []string `json:"providers"`
	Models       []string `json:"models"`
	Workspaces   []string `json:"workspaces"` // "" selects unassigned usage
	AuthTypes    []string `json:"authTypes"`
	Environments []string `json:"environments"`
	Projects     []string `json:"projects"`
	SessionID    string   `json:"sessionId"`
	AppSessionID string   `json:"appSessionId"`
}

const maxFilterValues = 200

func (f *Filter) where() (string, []any, error) {
	conds := []string{"1=1"}
	var args []any
	if f.From > 0 {
		conds, args = append(conds, "ts>=?"), append(args, f.From)
	}
	if f.To > 0 {
		conds, args = append(conds, "ts<?"), append(args, f.To)
	}
	for _, in := range []struct {
		col  string
		vals []string
	}{{"agent", f.Agents}, {"provider", f.Providers}, {"model", f.Models}, {"workspace_id", f.Workspaces},
		{"auth_type", f.AuthTypes}, {"execution_environment", f.Environments}, {"source_project_id", f.Projects}} {
		if len(in.vals) == 0 {
			continue
		}
		if len(in.vals) > maxFilterValues {
			return "", nil, errors.New("too many filter values")
		}
		conds = append(conds, in.col+" IN (?"+strings.Repeat(",?", len(in.vals)-1)+")")
		for _, v := range in.vals {
			args = append(args, v)
		}
	}
	if f.SessionID != "" {
		conds, args = append(conds, "session_id=?"), append(args, f.SessionID)
	}
	if f.AppSessionID != "" {
		conds, args = append(conds, "app_session_id=?"), append(args, f.AppSessionID)
	}
	return strings.Join(conds, " AND "), args, nil
}

// Totals are summed token categories and costs. Unknown counters are not
// included in sums; Unpriced counts the records without a cost.
type Totals struct {
	Records         int64            `json:"records"`
	InputTokens     int64            `json:"inputTokens"`
	OutputTokens    int64            `json:"outputTokens"`
	CacheReadTokens int64            `json:"cacheReadTokens"`
	CacheWrite      int64            `json:"cacheWriteTokens"`
	ReasoningTokens int64            `json:"reasoningTokens"`
	TotalTokens     int64            `json:"totalTokens"`
	CostNanos       int64            `json:"costNanos"`    // API-equivalent, all priced records
	APICostNanos    int64            `json:"apiCostNanos"` // records with API-key authentication
	Unpriced        int64            `json:"unpriced"`
	UnknownTokens   int64            `json:"unknownTokens"` // records with unknown input or output
	Currencies      []string         `json:"currencies"`
	Sessions        int64            `json:"sessions"`
	Workspaces      int64            `json:"workspaces"`
	First           int64            `json:"first"`
	Last            int64            `json:"last"`
	ByEnvironment   map[string]int64 `json:"byEnvironment"` // tokens
	CostByEnv       map[string]int64 `json:"costByEnvironment"`
}

const sums = `COUNT(*), COALESCE(SUM(input_tokens),0), COALESCE(SUM(output_tokens),0), COALESCE(SUM(cache_read_tokens),0),
	COALESCE(SUM(cache_write_tokens),0), COALESCE(SUM(reasoning_tokens),0), COALESCE(SUM(total_tokens),0),
	COALESCE(SUM(cost_nanos),0), COALESCE(SUM(CASE WHEN auth_type='api' THEN cost_nanos END),0),
	COALESCE(SUM(CASE WHEN cost_nanos IS NULL THEN 1 ELSE 0 END),0),
	COALESCE(SUM(CASE WHEN input_tokens IS NULL OR output_tokens IS NULL THEN 1 ELSE 0 END),0)`

func scanSums(sc []any, t *Totals) []any {
	return append(sc, &t.Records, &t.InputTokens, &t.OutputTokens, &t.CacheReadTokens, &t.CacheWrite, &t.ReasoningTokens,
		&t.TotalTokens, &t.CostNanos, &t.APICostNanos, &t.Unpriced, &t.UnknownTokens)
}

func (s *Store) Overview(f Filter) (*Totals, error) {
	w, args, err := f.where()
	if err != nil {
		return nil, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	t := &Totals{ByEnvironment: map[string]int64{}, CostByEnv: map[string]int64{}}
	dst := scanSums(nil, t)
	var first, last sql.NullInt64
	dst = append(dst, &t.Sessions, &t.Workspaces, &first, &last)
	err = s.db.QueryRow(`SELECT `+sums+`, COUNT(DISTINCT CASE WHEN session_id<>'' THEN agent||':'||session_id END),
		COUNT(DISTINCT NULLIF(workspace_id,'')), MIN(ts), MAX(ts) FROM usage_records WHERE `+w, args...).Scan(dst...)
	if err != nil {
		return nil, err
	}
	t.First, t.Last = first.Int64, last.Int64
	rows, err := s.db.Query(`SELECT execution_environment, COALESCE(SUM(total_tokens),0), COALESCE(SUM(cost_nanos),0) FROM usage_records WHERE `+w+` GROUP BY 1`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var e string
		var tok, cost int64
		rows.Scan(&e, &tok, &cost)
		t.ByEnvironment[e], t.CostByEnv[e] = tok, cost
	}
	t.Currencies = s.currencies(w, args)
	return t, rows.Err()
}

func (s *Store) currencies(w string, args []any) []string {
	rows, err := s.db.Query(`SELECT DISTINCT currency FROM usage_records WHERE currency<>'' AND `+w, args...)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var c string
		rows.Scan(&c)
		out = append(out, c)
	}
	return out
}

// Group is one row of an aggregated report.
type Group struct {
	Key   string `json:"key"`
	Label string `json:"label"`
	Totals
}

// Dimensions available for grouping. Time buckets use the local time zone.
var groupExpr = map[string][2]string{
	"day":         {`strftime('%Y-%m-%d', ts/1000, 'unixepoch', 'localtime')`, ""},
	"week":        {`date(ts/1000, 'unixepoch', 'localtime', '-6 days', 'weekday 1')`, ""},
	"month":       {`strftime('%Y-%m', ts/1000, 'unixepoch', 'localtime')`, ""},
	"agent":       {`agent`, ""},
	"provider":    {`provider`, ""},
	"model":       {`model`, ""},
	"workspace":   {`workspace_id`, `MAX(workspace_name)`},
	"session":     {`agent||':'||session_id`, `MAX(CASE WHEN workspace_name<>'' THEN workspace_name ELSE source_project_name END)`},
	"environment": {`execution_environment`, ""},
	"auth":        {`auth_type`, ""},
	"project":     {`source_project_id`, `MAX(source_project_name)`},
	// conversation: J-AI-L chats (labels are resolved by the controller; the
	// usage database stores no titles). Usage outside chats groups under "".
	"conversation": {`app_session_id`, `MAX(workspace_name)`},
	"execution":    {`CASE WHEN subagent=1 THEN 'subagent' ELSE 'main' END`, ""},
}

// Sort columns of reports.
var sortCols = map[string]string{
	"key": "1", "ts": "ts", "tokens": "total_tokens", "cost": "cost_nanos", "input": "input_tokens", "output": "output_tokens",
	"cacheRead": "cache_read_tokens", "cacheWrite": "cache_write_tokens", "model": "model", "agent": "agent",
	"workspace": "workspace_name", "session": "session_id", "auth": "auth_type",
}

type Page struct {
	Offset int    `json:"offset"`
	Limit  int    `json:"limit"`
	Sort   string `json:"sort"`
	Desc   bool   `json:"desc"`
}

func (p *Page) norm() {
	if p.Limit <= 0 || p.Limit > 1000 {
		p.Limit = 100
	}
	if p.Offset < 0 {
		p.Offset = 0
	}
}

// Groups aggregates by one dimension.
func (s *Store) Groups(f Filter, by string, p Page) ([]Group, int, error) {
	g, ok := groupExpr[by]
	if !ok {
		return nil, 0, fmt.Errorf("unknown grouping %q", by)
	}
	w, args, err := f.where()
	if err != nil {
		return nil, 0, err
	}
	p.norm()
	label := g[1]
	if label == "" {
		label = "''"
	}
	order := "1"
	switch p.Sort {
	case "tokens":
		order = "8"
	case "cost":
		order = "9"
	case "input":
		order = "3"
	case "output":
		order = "4"
	case "ts":
		order = "MAX(ts)"
	}
	if p.Desc {
		order += " DESC"
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	var count int
	if err := s.db.QueryRow(`SELECT COUNT(DISTINCT `+g[0]+`) FROM usage_records WHERE `+w, args...).Scan(&count); err != nil {
		return nil, 0, err
	}
	rows, err := s.db.Query(`SELECT `+g[0]+` AS k, `+sums+`, `+label+`,
		COUNT(DISTINCT CASE WHEN session_id<>'' THEN agent||':'||session_id END), MIN(ts), MAX(ts)
		FROM usage_records WHERE `+w+` GROUP BY k ORDER BY `+order+` LIMIT ? OFFSET ?`, append(args, p.Limit, p.Offset)...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	var out []Group
	for rows.Next() {
		var gr Group
		dst := []any{&gr.Key}
		dst = scanSums(dst, &gr.Totals)
		dst = append(dst, &gr.Label, &gr.Sessions, &gr.First, &gr.Last)
		if err := rows.Scan(dst...); err != nil {
			return nil, 0, err
		}
		out = append(out, gr)
	}
	return out, count, rows.Err()
}

// Records lists individual records.
func (s *Store) Records(f Filter, p Page) ([]*Record, int, error) {
	w, args, err := f.where()
	if err != nil {
		return nil, 0, err
	}
	p.norm()
	col, ok := sortCols[p.Sort]
	if !ok || col == "1" {
		col = "ts"
	}
	dir := " ASC"
	if p.Desc {
		dir = " DESC"
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	var count int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM usage_records WHERE `+w, args...).Scan(&count); err != nil {
		return nil, 0, err
	}
	rows, err := s.db.Query(`SELECT `+recordCols+` FROM usage_records WHERE `+w+` ORDER BY `+col+dir+`, id`+dir+` LIMIT ? OFFSET ?`,
		append(args, p.Limit, p.Offset)...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	var out []*Record
	for rows.Next() {
		r, err := scanRecord(rows)
		if err != nil {
			return nil, 0, err
		}
		out = append(out, r)
	}
	return out, count, rows.Err()
}

// EachRecord streams matching records in time order (exports).
func (s *Store) EachRecord(f Filter, fn func(*Record) error) error {
	w, args, err := f.where()
	if err != nil {
		return err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	rows, err := s.db.Query(`SELECT `+recordCols+` FROM usage_records WHERE `+w+` ORDER BY ts, id`, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		r, err := scanRecord(rows)
		if err != nil {
			return err
		}
		if err := fn(r); err != nil {
			return err
		}
	}
	return rows.Err()
}

// Facet is a distinct value available as a filter.
type Facet struct {
	Value string `json:"value"`
	Label string `json:"label"`
	Count int64  `json:"count"`
}

// Facets lists the filter values present in the data.
func (s *Store) Facets() (map[string][]Facet, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := map[string][]Facet{}
	for name, q := range map[string]string{
		"agents":       `SELECT agent, agent, COUNT(*) FROM usage_records GROUP BY 1 ORDER BY 3 DESC`,
		"providers":    `SELECT provider, provider, COUNT(*) FROM usage_records GROUP BY 1 ORDER BY 3 DESC`,
		"models":       `SELECT model, model, COUNT(*) FROM usage_records GROUP BY 1 ORDER BY 3 DESC LIMIT 200`,
		"workspaces":   `SELECT workspace_id, MAX(workspace_name), COUNT(*) FROM usage_records GROUP BY 1 ORDER BY 3 DESC LIMIT 200`,
		"projects":     `SELECT source_project_id, MAX(source_project_name), COUNT(*) FROM usage_records WHERE source_project_id<>'' GROUP BY 1 ORDER BY 3 DESC LIMIT 200`,
		"environments": `SELECT execution_environment, execution_environment, COUNT(*) FROM usage_records GROUP BY 1`,
		"authTypes":    `SELECT auth_type, auth_type, COUNT(*) FROM usage_records GROUP BY 1`,
	} {
		rows, err := s.db.Query(q)
		if err != nil {
			return nil, err
		}
		list := []Facet{}
		for rows.Next() {
			var f Facet
			rows.Scan(&f.Value, &f.Label, &f.Count)
			list = append(list, f)
		}
		rows.Close()
		out[name] = list
	}
	return out, nil
}

// Stats are database-wide numbers for diagnostics.
type Stats struct {
	Records    int64 `json:"records"`
	Unpriced   int64 `json:"unpriced"`
	Tombstones int64 `json:"tombstones"`
	Files      int64 `json:"files"`
	Earliest   int64 `json:"earliest"`
	Latest     int64 `json:"latest"`
	SizeBytes  int64 `json:"sizeBytes"`
}

func (s *Store) Stats() Stats {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var st Stats
	var e, l sql.NullInt64
	s.db.QueryRow(`SELECT COUNT(*), COALESCE(SUM(CASE WHEN cost_nanos IS NULL THEN 1 ELSE 0 END),0), MIN(ts), MAX(ts) FROM usage_records`).Scan(&st.Records, &st.Unpriced, &e, &l)
	st.Earliest, st.Latest = e.Int64, l.Int64
	s.db.QueryRow(`SELECT COUNT(*) FROM usage_tombstones`).Scan(&st.Tombstones)
	s.db.QueryRow(`SELECT COUNT(*) FROM usage_checkpoints`).Scan(&st.Files)
	s.db.QueryRow(`SELECT page_count*page_size FROM pragma_page_count(), pragma_page_size()`).Scan(&st.SizeBytes)
	return st
}

// EarliestBySource returns the earliest record per installation id.
func (s *Store) EarliestBySource() map[string][2]int64 {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := map[string][2]int64{}
	rows, err := s.db.Query(`SELECT source_installation_id, MIN(ts), COUNT(*) FROM usage_records WHERE source_installation_id<>'' GROUP BY 1`)
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var ts, n int64
		rows.Scan(&id, &ts, &n)
		out[id] = [2]int64{ts, n}
	}
	return out
}
