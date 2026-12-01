// Package store persists normalized usage records, collection checkpoints,
// deduplication state, subscriptions and budgets in the usage database.
package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"

	_ "modernc.org/sqlite"

	"agentws/internal/storage"
	"agentws/migrations"
)

// Collection sources and execution environments.
const (
	SourceLive    = "live"
	SourceLog     = "session_log"
	SourceImport  = "import"
	EnvContainer  = "container"
	EnvHost       = "host"
	EnvUnknown    = "unknown"
	AuthSub       = "subscription"
	AuthAPI       = "api"
	AuthUnknown   = "unknown"
	maxBatchItems = 5000
)

// Record is one stored usage event. Nil token pointers are unknown values.
type Record struct {
	ID                   int64             `json:"id"`
	Key                  string            `json:"-"`
	SourceEventID        string            `json:"sourceEventId"`
	TS                   int64             `json:"ts"` // unix ms, UTC
	Provider             string            `json:"provider"`
	Agent                string            `json:"agent"`
	AgentVersion         string            `json:"agentVersion"`
	Model                string            `json:"model"`
	WorkspaceID          string            `json:"workspaceId"`
	WorkspaceName        string            `json:"workspaceName"`
	AppSessionID         string            `json:"appSessionId"`
	SessionID            string            `json:"sessionId"`
	ParentSessionID      string            `json:"parentSessionId"`
	ExecutionID          string            `json:"executionId"`
	Subagent             bool              `json:"subagent"`
	AuthType             string            `json:"authType"`
	InputTokens          *int64            `json:"inputTokens"`
	OutputTokens         *int64            `json:"outputTokens"`
	CacheReadTokens      *int64            `json:"cacheReadTokens"`
	CacheWriteTokens     *int64            `json:"cacheWriteTokens"`
	CacheWrite5m         *int64            `json:"cacheWrite5m"`
	CacheWrite1h         *int64            `json:"cacheWrite1h"`
	ReasoningTokens      *int64            `json:"reasoningTokens"`
	TotalTokens          int64             `json:"totalTokens"`
	CostNanos            *int64            `json:"costNanos"` // nil = unpriced
	Currency             string            `json:"currency"`
	PricingVersion       string            `json:"pricingVersion"`
	CollectionSource     string            `json:"collectionSource"`
	ExecutionEnvironment string            `json:"executionEnvironment"`
	EnvironmentID        string            `json:"environmentId"`
	SourceInstallationID string            `json:"sourceInstallationId"`
	SourceProjectID      string            `json:"sourceProjectId"`
	SourceProjectName    string            `json:"sourceProjectName"`
	Dimensions           map[string]string `json:"dimensions,omitempty"`
}

type Store struct {
	path string
	mu   sync.RWMutex // write lock while the database is replaced (restore)
	db   *sql.DB
}

func openDB(path string) (*sql.DB, error) {
	db, err := sql.Open("sqlite", "file:"+path+"?_pragma=foreign_keys(1)&_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)&_pragma=synchronous(NORMAL)")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	files, err := migrations.Usage()
	if err == nil {
		err = storage.ApplyMigrations(db, files)
	}
	if err != nil {
		db.Close()
		return nil, err
	}
	return db, nil
}

func Open(path string) (*Store, error) {
	db, err := openDB(path)
	if err != nil {
		return nil, err
	}
	if err := os.Chmod(path, 0o600); err != nil && !errors.Is(err, os.ErrNotExist) {
		db.Close()
		return nil, err
	}
	return &Store{path: path, db: db}, nil
}

func (s *Store) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.db.Close()
}

func (s *Store) Path() string { return s.path }

func now() int64 { return time.Now().UnixMilli() }

// ---- records ------------------------------------------------------------------

// Pricer recalculates the cost fields of a record after its tokens changed.
type Pricer func(r *Record)

// InsertStats summarizes one batch.
type InsertStats struct {
	Inserted   int `json:"inserted"`
	Updated    int `json:"updated"`
	Duplicates int `json:"duplicates"`
	Deleted    int `json:"deleted"` // matched a tombstone
}

func (a *InsertStats) Add(b InsertStats) {
	a.Inserted += b.Inserted
	a.Updated += b.Updated
	a.Duplicates += b.Duplicates
	a.Deleted += b.Deleted
}

const recordCols = `id, event_key, source_event_id, ts, provider, agent, agent_version, model, workspace_id, workspace_name,
	app_session_id, session_id, parent_session_id, execution_id, subagent, auth_type, input_tokens, output_tokens,
	cache_read_tokens, cache_write_tokens, cache_write_5m, cache_write_1h, reasoning_tokens, total_tokens, cost_nanos,
	currency, pricing_version, collection_source, execution_environment, environment_id, source_installation_id,
	source_project_id, source_project_name, metadata`

type scanner interface{ Scan(...any) error }

func scanRecord(sc scanner) (*Record, error) {
	var r Record
	var sub int
	var meta string
	var in, out, cr, cw, w5, w1, rs, cost sql.NullInt64
	err := sc.Scan(&r.ID, &r.Key, &r.SourceEventID, &r.TS, &r.Provider, &r.Agent, &r.AgentVersion, &r.Model, &r.WorkspaceID,
		&r.WorkspaceName, &r.AppSessionID, &r.SessionID, &r.ParentSessionID, &r.ExecutionID, &sub, &r.AuthType, &in, &out, &cr, &cw,
		&w5, &w1, &rs, &r.TotalTokens, &cost, &r.Currency, &r.PricingVersion, &r.CollectionSource, &r.ExecutionEnvironment,
		&r.EnvironmentID, &r.SourceInstallationID, &r.SourceProjectID, &r.SourceProjectName, &meta)
	if err != nil {
		return nil, err
	}
	r.Subagent = sub != 0
	r.InputTokens, r.OutputTokens, r.CacheReadTokens, r.CacheWriteTokens = np(in), np(out), np(cr), np(cw)
	r.CacheWrite5m, r.CacheWrite1h, r.ReasoningTokens, r.CostNanos = np(w5), np(w1), np(rs), np(cost)
	if meta != "" && meta != "{}" {
		json.Unmarshal([]byte(meta), &r.Dimensions)
	}
	return &r, nil
}

func np(v sql.NullInt64) *int64 {
	if !v.Valid {
		return nil
	}
	x := v.Int64
	return &x
}

func nv(p *int64) any {
	if p == nil {
		return nil
	}
	return *p
}

func total(r *Record) int64 {
	var t int64
	for _, p := range []*int64{r.InputTokens, r.OutputTokens, r.CacheReadTokens, r.CacheWriteTokens} {
		if p != nil {
			t += *p
		}
	}
	return t
}

// maxPtr keeps the larger of two counters; unknown never overrides known.
func maxPtr(a, b *int64) (*int64, bool) {
	switch {
	case b == nil:
		return a, false
	case a == nil || *b > *a:
		x := *b
		return &x, true
	}
	return a, false
}

// merge folds a newly seen copy of an event into the stored one. Token counts
// are reconciled (the larger value wins: streaming copies report partial
// output), never added. Attribution is filled in where missing, and usage
// collected inside a J-AI-L container takes precedence over the same usage
// seen through another source.
func merge(old, nw *Record) bool {
	changed := false
	for _, f := range []struct {
		dst **int64
		src *int64
	}{{&old.InputTokens, nw.InputTokens}, {&old.OutputTokens, nw.OutputTokens},
		{&old.CacheReadTokens, nw.CacheReadTokens}, {&old.CacheWriteTokens, nw.CacheWriteTokens}, {&old.CacheWrite5m, nw.CacheWrite5m},
		{&old.CacheWrite1h, nw.CacheWrite1h}, {&old.ReasoningTokens, nw.ReasoningTokens}} {
		v, c := maxPtr(*f.dst, f.src)
		*f.dst = v
		changed = changed || c
	}
	fill := func(dst *string, src string) {
		if *dst == "" && src != "" {
			*dst, changed = src, true
		}
	}
	if nw.ExecutionEnvironment == EnvContainer && old.ExecutionEnvironment != EnvContainer {
		old.ExecutionEnvironment, old.EnvironmentID = EnvContainer, nw.EnvironmentID
		if nw.WorkspaceID != "" {
			old.WorkspaceID, old.WorkspaceName = nw.WorkspaceID, nw.WorkspaceName
		}
		changed = true
	}
	if old.ExecutionEnvironment == EnvUnknown && nw.ExecutionEnvironment != EnvUnknown {
		old.ExecutionEnvironment, changed = nw.ExecutionEnvironment, true
	}
	for _, f := range []struct {
		dst *string
		src string
	}{{&old.WorkspaceID, nw.WorkspaceID}, {&old.WorkspaceName, nw.WorkspaceName},
		{&old.AppSessionID, nw.AppSessionID}, {&old.Model, nw.Model}, {&old.AgentVersion, nw.AgentVersion}, {&old.SessionID, nw.SessionID},
		{&old.ParentSessionID, nw.ParentSessionID}, {&old.ExecutionID, nw.ExecutionID}, {&old.SourceEventID, nw.SourceEventID},
		{&old.EnvironmentID, nw.EnvironmentID}, {&old.SourceInstallationID, nw.SourceInstallationID},
		{&old.SourceProjectID, nw.SourceProjectID}, {&old.SourceProjectName, nw.SourceProjectName}} {
		fill(f.dst, f.src)
	}
	if old.AuthType == AuthUnknown && nw.AuthType != AuthUnknown && nw.AuthType != "" {
		old.AuthType, changed = nw.AuthType, true
	}
	if nw.Subagent && !old.Subagent {
		old.Subagent, changed = true, true
	}
	for k, v := range nw.Dimensions {
		if old.Dimensions == nil {
			old.Dimensions = map[string]string{}
		}
		if _, ok := old.Dimensions[k]; !ok {
			old.Dimensions[k], changed = v, true
		}
	}
	return changed
}

func normalize(r *Record) {
	if r.AuthType == "" {
		r.AuthType = AuthUnknown
	}
	if r.ExecutionEnvironment == "" {
		r.ExecutionEnvironment = EnvUnknown
	}
	if r.CollectionSource == "" {
		r.CollectionSource = SourceLog
	}
	r.TotalTokens = total(r)
}

// Insert stores a batch of records in one transaction, deduplicating by event
// key. price is called for new records and for records whose tokens changed.
func (s *Store) Insert(recs []*Record, price Pricer) (InsertStats, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var st InsertStats
	for len(recs) > 0 {
		n := min(len(recs), maxBatchItems)
		b, err := s.insert(recs[:n], price)
		st.Add(b)
		if err != nil {
			return st, err
		}
		recs = recs[n:]
	}
	return st, nil
}

func (s *Store) insert(recs []*Record, price Pricer) (InsertStats, error) {
	var st InsertStats
	tx, err := s.db.Begin()
	if err != nil {
		return st, err
	}
	defer tx.Rollback()
	t := now()
	for _, r := range recs {
		normalize(r)
		var dead int
		if err := tx.QueryRow(`SELECT COUNT(*) FROM usage_tombstones WHERE event_key=?`, r.Key).Scan(&dead); err != nil {
			return st, err
		}
		if dead > 0 {
			st.Deleted++
			continue
		}
		old, err := scanRecord(tx.QueryRow(`SELECT `+recordCols+` FROM usage_records WHERE event_key=?`, r.Key))
		if errors.Is(err, sql.ErrNoRows) {
			if price != nil {
				price(r)
			}
			if err := insertRow(tx, r, t); err != nil {
				return st, err
			}
			st.Inserted++
			continue
		}
		if err != nil {
			return st, err
		}
		tokensBefore := [7]*int64{old.InputTokens, old.OutputTokens, old.CacheReadTokens, old.CacheWriteTokens, old.CacheWrite5m, old.CacheWrite1h, old.ReasoningTokens}
		modelBefore := old.Model
		if !merge(old, r) {
			st.Duplicates++
			continue
		}
		old.TotalTokens = total(old)
		tokensAfter := [7]*int64{old.InputTokens, old.OutputTokens, old.CacheReadTokens, old.CacheWriteTokens, old.CacheWrite5m, old.CacheWrite1h, old.ReasoningTokens}
		if (tokensBefore != tokensAfter || old.Model != modelBefore) && price != nil {
			price(old)
		}
		if err := updateRow(tx, old, t); err != nil {
			return st, err
		}
		st.Updated++
	}
	return st, tx.Commit()
}

func meta(r *Record) string {
	if len(r.Dimensions) == 0 {
		return "{}"
	}
	b, _ := json.Marshal(r.Dimensions)
	return string(b)
}

func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}

func insertRow(tx *sql.Tx, r *Record, t int64) error {
	res, err := tx.Exec(`INSERT INTO usage_records (event_key, source_event_id, ts, provider, agent, agent_version, model,
		workspace_id, workspace_name, app_session_id, session_id, parent_session_id, execution_id, subagent, auth_type,
		input_tokens, output_tokens, cache_read_tokens, cache_write_tokens, cache_write_5m, cache_write_1h, reasoning_tokens,
		total_tokens, cost_nanos, currency, pricing_version, collection_source, execution_environment, environment_id,
		source_installation_id, source_project_id, source_project_name, metadata, created_at, updated_at)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		r.Key, r.SourceEventID, r.TS, r.Provider, r.Agent, r.AgentVersion, r.Model, r.WorkspaceID, r.WorkspaceName, r.AppSessionID,
		r.SessionID, r.ParentSessionID, r.ExecutionID, b2i(r.Subagent), r.AuthType, nv(r.InputTokens), nv(r.OutputTokens),
		nv(r.CacheReadTokens), nv(r.CacheWriteTokens), nv(r.CacheWrite5m), nv(r.CacheWrite1h), nv(r.ReasoningTokens), r.TotalTokens,
		nv(r.CostNanos), r.Currency, r.PricingVersion, r.CollectionSource, r.ExecutionEnvironment, r.EnvironmentID,
		r.SourceInstallationID, r.SourceProjectID, r.SourceProjectName, meta(r), t, t)
	if err == nil {
		r.ID, _ = res.LastInsertId()
	}
	return err
}

func updateRow(tx *sql.Tx, r *Record, t int64) error {
	_, err := tx.Exec(`UPDATE usage_records SET source_event_id=?, agent_version=?, model=?, workspace_id=?, workspace_name=?,
		app_session_id=?, session_id=?, parent_session_id=?, execution_id=?, subagent=?, auth_type=?, input_tokens=?, output_tokens=?,
		cache_read_tokens=?, cache_write_tokens=?, cache_write_5m=?, cache_write_1h=?, reasoning_tokens=?, total_tokens=?, cost_nanos=?,
		currency=?, pricing_version=?, execution_environment=?, environment_id=?, source_installation_id=?, source_project_id=?,
		source_project_name=?, metadata=?, updated_at=? WHERE id=?`,
		r.SourceEventID, r.AgentVersion, r.Model, r.WorkspaceID, r.WorkspaceName, r.AppSessionID, r.SessionID, r.ParentSessionID,
		r.ExecutionID, b2i(r.Subagent), r.AuthType, nv(r.InputTokens), nv(r.OutputTokens), nv(r.CacheReadTokens), nv(r.CacheWriteTokens),
		nv(r.CacheWrite5m), nv(r.CacheWrite1h), nv(r.ReasoningTokens), r.TotalTokens, nv(r.CostNanos), r.Currency, r.PricingVersion,
		r.ExecutionEnvironment, r.EnvironmentID, r.SourceInstallationID, r.SourceProjectID, r.SourceProjectName, meta(r), t, r.ID)
	return err
}

// Recalculate reprices every record (explicit user action) in batches.
func (s *Store) Recalculate(price Pricer, progress func(done, total int)) (int, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var count int
	s.db.QueryRow(`SELECT COUNT(*) FROM usage_records`).Scan(&count)
	var last int64
	done := 0
	for {
		rows, err := s.db.Query(`SELECT `+recordCols+` FROM usage_records WHERE id>? ORDER BY id LIMIT 2000`, last)
		if err != nil {
			return done, err
		}
		var batch []*Record
		for rows.Next() {
			r, err := scanRecord(rows)
			if err != nil {
				rows.Close()
				return done, err
			}
			batch = append(batch, r)
		}
		rows.Close()
		if len(batch) == 0 {
			return done, nil
		}
		tx, err := s.db.Begin()
		if err != nil {
			return done, err
		}
		for _, r := range batch {
			price(r)
			if _, err := tx.Exec(`UPDATE usage_records SET cost_nanos=?, currency=?, pricing_version=? WHERE id=?`, nv(r.CostNanos), r.Currency, r.PricingVersion, r.ID); err != nil {
				tx.Rollback()
				return done, err
			}
			last = r.ID
		}
		if err := tx.Commit(); err != nil {
			return done, err
		}
		done += len(batch)
		if progress != nil {
			progress(done, count)
		}
	}
}

// ---- deletion -------------------------------------------------------------------

type DeleteScope struct {
	All         bool   `json:"all"`
	From        int64  `json:"from"` // unix ms, inclusive (0 = open)
	To          int64  `json:"to"`   // unix ms, exclusive (0 = open)
	WorkspaceID string `json:"workspaceId"`
	Agent       string `json:"agent"`
	Environment string `json:"environment"`
	// AllowReimport forgets the deduplication state of the deleted records
	// (and, for a complete wipe, all read positions), so the source files can
	// be imported again.
	AllowReimport bool `json:"allowReimport"`
}

func (d DeleteScope) where() (string, []any, error) {
	var conds []string
	var args []any
	if d.From > 0 {
		conds, args = append(conds, "ts>=?"), append(args, d.From)
	}
	if d.To > 0 {
		conds, args = append(conds, "ts<?"), append(args, d.To)
	}
	if d.WorkspaceID != "" {
		conds, args = append(conds, "workspace_id=?"), append(args, d.WorkspaceID)
	}
	if d.Agent != "" {
		conds, args = append(conds, "agent=?"), append(args, d.Agent)
	}
	if d.Environment != "" {
		conds, args = append(conds, "execution_environment=?"), append(args, d.Environment)
	}
	if len(conds) == 0 {
		if !d.All {
			return "", nil, errors.New("empty deletion scope")
		}
		return "1=1", nil, nil
	}
	return strings.Join(conds, " AND "), args, nil
}

// Delete removes records. Unless AllowReimport is set, their identities are
// kept as tombstones so collection does not bring them back.
func (s *Store) Delete(d DeleteScope) (int64, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	w, args, err := d.where()
	if err != nil {
		return 0, err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	if !d.AllowReimport {
		if _, err := tx.Exec(`INSERT OR IGNORE INTO usage_tombstones(event_key, deleted_at) SELECT event_key, ? FROM usage_records WHERE `+w,
			append([]any{now()}, args...)...); err != nil {
			return 0, err
		}
	}
	res, err := tx.Exec(`DELETE FROM usage_records WHERE `+w, args...)
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	if d.All && d.AllowReimport && w == "1=1" {
		for _, q := range []string{`DELETE FROM usage_tombstones`, `DELETE FROM usage_checkpoints`, `DELETE FROM usage_incomplete`, `DELETE FROM usage_budget_alerts`} {
			if _, err := tx.Exec(q); err != nil {
				return 0, err
			}
		}
	}
	return n, tx.Commit()
}

// Purge applies the retention period: records older than before are deleted
// (with tombstones, so they are not re-imported from old session files).
func (s *Store) Purge(before int64) (int64, error) {
	if before <= 0 {
		return 0, nil
	}
	return s.Delete(DeleteScope{To: before})
}

// ---- checkpoints ------------------------------------------------------------------

type Checkpoint struct {
	Source  string `json:"source"`
	Path    string `json:"path"`
	Agent   string `json:"agent"`
	Offset  int64  `json:"offset"`
	Size    int64  `json:"size"`
	MTime   int64  `json:"mtime"`
	Head    string `json:"head"`
	State   string `json:"state"`
	Partial bool   `json:"partial"`
}

// Checkpoints returns all read positions of a source keyed by path.
func (s *Store) Checkpoints(source string) (map[string]Checkpoint, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	rows, err := s.db.Query(`SELECT source, path, agent, offset, size, mtime, head, state, partial FROM usage_checkpoints WHERE source=?`, source)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]Checkpoint{}
	for rows.Next() {
		var c Checkpoint
		var partial int
		if err := rows.Scan(&c.Source, &c.Path, &c.Agent, &c.Offset, &c.Size, &c.MTime, &c.Head, &c.State, &partial); err != nil {
			return nil, err
		}
		c.Partial = partial != 0
		out[c.Path] = c
	}
	return out, rows.Err()
}

// Commit stores records, then the checkpoint that covers them. A crash between
// the two re-reads the same lines, which deduplication makes harmless; the
// checkpoint never gets ahead of the stored records.
func (s *Store) Commit(recs []*Record, cp *Checkpoint, price Pricer) (InsertStats, error) {
	st, err := s.Insert(recs, price)
	if err != nil || cp == nil {
		return st, err
	}
	// Records are idempotent (deduplicated by key); writing the checkpoint
	// after them is therefore safe even if the process dies in between.
	return st, s.PutCheckpoint(*cp)
}

func (s *Store) PutCheckpoint(c Checkpoint) error {
	s.mu.RLock()
	defer s.mu.RUnlock()
	_, err := s.db.Exec(`INSERT INTO usage_checkpoints(source, path, agent, offset, size, mtime, head, state, partial, updated_at)
		VALUES (?,?,?,?,?,?,?,?,?,?) ON CONFLICT(source, path) DO UPDATE SET agent=excluded.agent, offset=excluded.offset,
		size=excluded.size, mtime=excluded.mtime, head=excluded.head, state=excluded.state, partial=excluded.partial,
		updated_at=excluded.updated_at`, c.Source, c.Path, c.Agent, c.Offset, c.Size, c.MTime, c.Head, c.State, b2i(c.Partial), now())
	return err
}

// DeleteCheckpoints forgets read positions of a source (with a path prefix).
func (s *Store) DeleteCheckpoints(source, prefix string) error {
	s.mu.RLock()
	defer s.mu.RUnlock()
	_, err := s.db.Exec(`DELETE FROM usage_checkpoints WHERE source=? AND substr(path, 1, ?)=?`, source, len(prefix), prefix)
	return err
}

// ---- incomplete sessions, collector status, settings ---------------------------------

func (s *Store) MarkIncomplete(agent, sessionID, reason string) error {
	if sessionID == "" {
		return nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	_, err := s.db.Exec(`INSERT INTO usage_incomplete(agent, session_id, reason, at) VALUES (?,?,?,?)
		ON CONFLICT(agent, session_id) DO UPDATE SET reason=excluded.reason, at=excluded.at`, agent, sessionID, reason, now())
	return err
}

type Incomplete struct {
	Agent     string `json:"agent"`
	SessionID string `json:"sessionId"`
	Reason    string `json:"reason"`
	At        int64  `json:"at"`
}

func (s *Store) Incomplete(limit int) ([]Incomplete, int, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var n int
	s.db.QueryRow(`SELECT COUNT(*) FROM usage_incomplete`).Scan(&n)
	rows, err := s.db.Query(`SELECT agent, session_id, reason, at FROM usage_incomplete ORDER BY at DESC LIMIT ?`, limit)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	var out []Incomplete
	for rows.Next() {
		var i Incomplete
		if err := rows.Scan(&i.Agent, &i.SessionID, &i.Reason, &i.At); err != nil {
			return nil, 0, err
		}
		out = append(out, i)
	}
	return out, n, rows.Err()
}

// IncompleteSessions reports which of the given sessions are marked.
func (s *Store) IncompleteSessions(agent string, ids []string) map[string]bool {
	out := map[string]bool{}
	if len(ids) == 0 {
		return out
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	q := `SELECT session_id FROM usage_incomplete WHERE agent=? AND session_id IN (?` + strings.Repeat(",?", len(ids)-1) + `)`
	args := []any{agent}
	for _, id := range ids {
		args = append(args, id)
	}
	rows, err := s.db.Query(q, args...)
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		rows.Scan(&id)
		out[id] = true
	}
	return out
}

func (s *Store) getJSON(table, key string, v any) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	col := "data"
	keyCol := "id"
	if table == "usage_settings" {
		col, keyCol = "value", "key"
	}
	var raw string
	if err := s.db.QueryRow(`SELECT `+col+` FROM `+table+` WHERE `+keyCol+`=?`, key).Scan(&raw); err != nil {
		return false
	}
	return json.Unmarshal([]byte(raw), v) == nil
}

// Setting / SetSetting store JSON values.
func (s *Store) Setting(key string, v any) bool { return s.getJSON("usage_settings", key, v) }

func (s *Store) SetSetting(key string, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	_, err = s.db.Exec(`INSERT INTO usage_settings(key, value) VALUES (?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value`, key, string(b))
	return err
}

// PutDoc / Docs / DeleteDoc manage JSON documents in usage_collectors,
// usage_subscriptions and usage_budgets.
func (s *Store) PutDoc(table, id string, v any) error {
	if !docTable(table) {
		return fmt.Errorf("unknown table %s", table)
	}
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	q := `INSERT INTO ` + table + `(id, data, created_at) VALUES (?,?,?) ON CONFLICT(id) DO UPDATE SET data=excluded.data`
	if table == "usage_collectors" {
		_, err = s.db.Exec(`INSERT INTO usage_collectors(id, data) VALUES (?,?) ON CONFLICT(id) DO UPDATE SET data=excluded.data`, id, string(b))
		return err
	}
	_, err = s.db.Exec(q, id, string(b), now())
	return err
}

func docTable(t string) bool {
	return t == "usage_collectors" || t == "usage_subscriptions" || t == "usage_budgets"
}

// Docs returns the raw JSON documents of a table in creation order.
func (s *Store) Docs(table string) ([]json.RawMessage, error) {
	if !docTable(table) {
		return nil, fmt.Errorf("unknown table %s", table)
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	order := "created_at, id"
	if table == "usage_collectors" {
		order = "id"
	}
	rows, err := s.db.Query(`SELECT data FROM ` + table + ` ORDER BY ` + order)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []json.RawMessage
	for rows.Next() {
		var d string
		if err := rows.Scan(&d); err != nil {
			return nil, err
		}
		out = append(out, json.RawMessage(d))
	}
	return out, rows.Err()
}

func (s *Store) DeleteDoc(table, id string) error {
	if !docTable(table) {
		return fmt.Errorf("unknown table %s", table)
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	_, err := s.db.Exec(`DELETE FROM `+table+` WHERE id=?`, id)
	if err == nil && table == "usage_budgets" {
		_, err = s.db.Exec(`DELETE FROM usage_budget_alerts WHERE budget_id=?`, id)
	}
	return err
}

// FireAlert records a budget threshold notification; it returns false when it
// was already sent for the period.
func (s *Store) FireAlert(budgetID, period string, threshold int) (bool, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	res, err := s.db.Exec(`INSERT OR IGNORE INTO usage_budget_alerts(budget_id, period, threshold, fired_at) VALUES (?,?,?,?)`, budgetID, period, threshold, now())
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n == 1, nil
}

// ---- backup and restore -------------------------------------------------------------

// Backup writes a consistent copy of the database to path.
func (s *Store) Backup(path string) error {
	s.mu.RLock()
	defer s.mu.RUnlock()
	os.Remove(path)
	if _, err := s.db.Exec(`VACUUM INTO ?`, path); err != nil {
		return err
	}
	return os.Chmod(path, 0o600)
}

// Restore replaces the database with a backup after checking that it is a
// usage database this application can read.
func (s *Store) Restore(src string) error {
	tmp := s.path + ".restore"
	os.Remove(tmp)
	in, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	if len(in) < 16 || string(in[:16]) != "SQLite format 3\x00" {
		return errors.New("the file is not an SQLite database")
	}
	if err := os.WriteFile(tmp, in, 0o600); err != nil {
		return err
	}
	defer os.Remove(tmp)
	check, err := openDB(tmp) // migrates a backup from an older version
	if err != nil {
		return fmt.Errorf("not a usable usage backup: %w", err)
	}
	var n int
	err = check.QueryRow(`SELECT COUNT(*) FROM usage_records`).Scan(&n)
	if err == nil {
		_, err = check.Exec(`PRAGMA wal_checkpoint(TRUNCATE)`)
	}
	check.Close()
	if err != nil {
		return fmt.Errorf("not a usable usage backup: %w", err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.db.Close()
	for _, suffix := range []string{"-wal", "-shm"} {
		os.Remove(s.path + suffix)
	}
	if err := os.Rename(tmp, s.path); err != nil {
		db, oerr := openDB(s.path)
		if oerr == nil {
			s.db = db
		}
		return err
	}
	db, err := openDB(s.path)
	if err != nil {
		return err
	}
	s.db = db
	return nil
}
