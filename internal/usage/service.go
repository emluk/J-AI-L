// Package usage is the usage monitoring and cost analytics service of the
// desktop controller. It collects normalized usage records from live agent
// events, from agent session files on workers and (optionally) on the host,
// prices them with the local pricing registry and answers report queries.
//
// Nothing here talks to external services: all data stays in the local usage
// database.
package usage

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"agentws/internal/usage/agentlog"
	"agentws/internal/usage/pricing"
	"agentws/internal/usage/store"
	"agentws/pkg/protocol"
)

// Attribution links worker-collected usage to J-AI-L objects.
type Attribution struct {
	WorkspaceID   string
	WorkspaceName string
	AppSessionID  string
	AuthType      string
}

// Host is implemented by the controller: worker access and attribution.
type Host interface {
	// Environments lists the ids of connected workers.
	Environments() []string
	UsageSources(ctx context.Context, env string) (*protocol.UsageSourcesResult, error)
	UsageRead(ctx context.Context, env string, p protocol.UsageReadParams) (*protocol.UsageReadResult, error)
	Attribute(env string, r *protocol.UsageRecord) Attribution
	// Notify sends a local notification event to the UI.
	Notify(name string, data any)
}

// Event names sent through Host.Notify.
const (
	EventChanged = "usage:changed"
	EventImport  = "usage:import"
	EventBudget  = "usage:budget"
	EventStatus  = "usage:status"
)

type Service struct {
	st   *store.Store
	host Host
	log  *slog.Logger
	reg  atomic.Pointer[pricing.Registry]
	// hostEnv is the discovery environment (replaced in tests).
	hostEnv agentlog.Env

	ctx    context.Context
	cancel context.CancelFunc

	mu         sync.Mutex
	settings   Settings
	hostCancel context.CancelFunc
	hostDone   chan struct{}
	collectors map[string]*CollectorStatus
	imports    map[string]*importJob
	srcLocks   map[string]*sync.Mutex
	dirty      changeSet
	lastBudget time.Time

	live chan *store.Record
	wg   sync.WaitGroup
}

type changeSet struct {
	any        bool
	sessions   map[string]bool
	workspaces map[string]bool
}

// Open opens the usage database. Start begins background collection.
func Open(path string, host Host, log *slog.Logger) (*Service, error) {
	st, err := store.Open(path)
	if err != nil {
		return nil, err
	}
	s := &Service{st: st, host: host, log: log, hostEnv: agentlog.HostEnv(), collectors: map[string]*CollectorStatus{},
		imports: map[string]*importJob{}, srcLocks: map[string]*sync.Mutex{}, live: make(chan *store.Record, 4096)}
	s.settings = DefaultSettings()
	st.Setting("settings", &s.settings)
	s.settings.normalize()
	s.loadPricing()
	for _, raw := range mustDocs(st, "usage_collectors") {
		var c CollectorStatus
		if json.Unmarshal(raw, &c) == nil && c.ID != "" {
			s.collectors[c.ID] = &c
		}
	}
	return s, nil
}

func mustDocs(st *store.Store, table string) []json.RawMessage {
	d, _ := st.Docs(table)
	return d
}

// Store exposes the database (reports, tests).
func (s *Service) Store() *store.Store { return s.st }

// Start runs collection until ctx ends.
func (s *Service) Start(ctx context.Context) {
	s.ctx, s.cancel = context.WithCancel(ctx)
	s.wg.Add(3)
	go s.writer()
	go s.containerLoop()
	go s.maintenance()
	s.mu.Lock()
	if s.settings.Enabled && s.settings.HostMonitoring {
		s.startHostLocked()
	}
	s.mu.Unlock()
}

// Close flushes pending live records and closes the database.
func (s *Service) Close() {
	if s.cancel != nil {
		s.cancel()
	}
	s.wg.Wait()
	s.mu.Lock()
	done := s.hostDone
	s.mu.Unlock()
	if done != nil {
		<-done
	}
	s.st.Close()
}

func (s *Service) Settings() Settings {
	s.mu.Lock()
	defer s.mu.Unlock()
	c := s.settings
	c.ExtraDirs = append([]string{}, s.settings.ExtraDirs...)
	c.HostAuth = map[string]string{}
	for k, v := range s.settings.HostAuth {
		c.HostAuth[k] = v
	}
	return c
}

// SetSettings applies new settings immediately (no restart needed).
func (s *Service) SetSettings(n Settings) error {
	n.normalize()
	if err := n.validate(); err != nil {
		return err
	}
	if err := s.st.SetSetting("settings", n); err != nil {
		return err
	}
	s.mu.Lock()
	old := s.settings
	s.settings = n
	hostOn := n.Enabled && n.HostMonitoring
	switch {
	case !hostOn && s.hostCancel != nil:
		s.stopHostLocked()
	case hostOn && (s.hostCancel == nil || old.HostMonitoring != n.HostMonitoring || fmtDirs(old.ExtraDirs) != fmtDirs(n.ExtraDirs)):
		s.stopHostLocked()
		s.startHostLocked()
	}
	s.mu.Unlock()
	if n.RetentionDays != old.RetentionDays {
		s.applyRetention()
	}
	s.host.Notify(EventStatus, nil)
	return nil
}

func fmtDirs(d []string) string { b, _ := json.Marshal(d); return string(b) }

func (s *Service) enabled() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.settings.Enabled
}

// ---- pricing -------------------------------------------------------------------

func (s *Service) loadPricing() {
	var ov []pricing.Entry
	s.st.Setting("pricing_overrides", &ov)
	s.reg.Store(pricing.NewRegistry(pricing.Default(), ov))
}

func (s *Service) Registry() *pricing.Registry { return s.reg.Load() }

// Price sets the cost fields of a record with the current pricing.
func (s *Service) Price(r *store.Record) {
	reg := s.reg.Load()
	c, err := reg.Calculate(pricing.Usage{Provider: r.Provider, Model: r.Model, At: time.UnixMilli(r.TS),
		Input: r.InputTokens, Output: r.OutputTokens, CacheRead: r.CacheReadTokens, CacheWrite: r.CacheWriteTokens,
		CacheWrite5m: r.CacheWrite5m, CacheWrite1h: r.CacheWrite1h, Dimensions: r.Dimensions})
	if err != nil {
		r.CostNanos, r.Currency = nil, ""
		r.PricingVersion = reg.Version()
		return
	}
	n := c.Nanos
	r.CostNanos, r.Currency, r.PricingVersion = &n, c.Currency, c.Version
}

// Overrides returns the user's pricing changes.
func (s *Service) Overrides() []pricing.Entry {
	var ov []pricing.Entry
	s.st.Setting("pricing_overrides", &ov)
	return ov
}

// SetOverrides replaces the user's pricing changes. Stored costs are not
// changed; Recalculate does that on request.
func (s *Service) SetOverrides(ov []pricing.Entry) error {
	c := pricing.Config{Entries: ov}
	if err := c.Validate(); err != nil {
		return err
	}
	if ov == nil {
		ov = []pricing.Entry{}
	}
	for i := range ov {
		ov[i].Custom = false
	}
	if err := s.st.SetSetting("pricing_overrides", ov); err != nil {
		return err
	}
	s.loadPricing()
	return nil
}

// Recalculate reprices all stored usage with the current pricing.
func (s *Service) Recalculate() (int, error) {
	n, err := s.st.Recalculate(s.Price, nil)
	s.markDirty("", "")
	return n, err
}

// ---- live collection ------------------------------------------------------------

// LiveRecord is a usage update observed in an agent's structured output.
type LiveRecord struct {
	EnvironmentID string
	WorkspaceID   string
	WorkspaceName string
	AppSessionID  string
	Agent         string
	AuthType      string
	At            time.Time
	Usage         protocol.Usage
}

// Live queues a live usage update. It never blocks the caller (the agent
// event path); if the queue is full the update is dropped and later
// reconciled from the session files.
func (s *Service) Live(l LiveRecord) {
	u := l.Usage
	if u.Cumulative || u.MessageID == "" || !s.enabled() {
		return
	}
	if len(u.MessageID) > 200 || l.Agent == "" {
		return
	}
	select {
	case s.live <- liveToRecord(l):
	default:
		s.log.Warn("usage queue full; update will be reconciled from session files")
	}
}

func liveToRecord(l LiveRecord) *store.Record {
	u := l.Usage
	p := func(v int64) *int64 { return &v }
	r := &store.Record{Key: "anthropic:msg:" + u.MessageID, SourceEventID: u.MessageID, TS: l.At.UnixMilli(),
		Provider: "anthropic", Agent: l.Agent, AgentVersion: clip(u.AgentVersion, 40), Model: clip(u.Model, 120),
		WorkspaceID: l.WorkspaceID, WorkspaceName: l.WorkspaceName, AppSessionID: l.AppSessionID,
		SessionID: clip(u.ProviderSessionID, 200), AuthType: l.AuthType,
		InputTokens: p(u.InputTokens), OutputTokens: p(u.OutputTokens), CacheReadTokens: p(u.CacheReadTokens),
		CacheWriteTokens: p(u.CacheCreationTokens), CacheWrite5m: u.CacheWrite5m, CacheWrite1h: u.CacheWrite1h,
		CollectionSource: store.SourceLive, ExecutionEnvironment: store.EnvContainer, EnvironmentID: l.EnvironmentID}
	if len(u.Dimensions) <= 8 {
		r.Dimensions = u.Dimensions
	}
	if u.ParentToolUseID != "" {
		r.Subagent, r.ParentSessionID, r.ExecutionID = true, r.SessionID, "tool-"+clip(u.ParentToolUseID, 180)
	}
	return r
}

func clip(s string, n int) string {
	if len(s) > n {
		return s[:n]
	}
	return s
}

// writer batches live records: one transaction per second at most.
func (s *Service) writer() {
	defer s.wg.Done()
	t := time.NewTicker(time.Second)
	defer t.Stop()
	var batch []*store.Record
	flush := func() {
		if len(batch) == 0 {
			return
		}
		st, err := s.st.Insert(batch, s.Price)
		if err != nil {
			s.log.Error("storing live usage failed", "err", err)
		}
		s.collector("live:"+agentlog.AgentClaude, func(c *CollectorStatus) {
			c.Kind, c.Agent, c.Label = "live", agentlog.AgentClaude, "Claude Code (live, J-AI-L conversations)"
			c.Status = StatusActive
			c.add(st, len(batch), 0, 0)
			if err != nil {
				c.Status, c.LastError = StatusError, err.Error()
			} else {
				c.LastSuccess, c.LastError = time.Now().UnixMilli(), ""
			}
		})
		if st.Inserted+st.Updated > 0 {
			for _, r := range batch {
				s.markDirty(r.AppSessionID, r.WorkspaceID)
			}
		}
		batch = batch[:0]
	}
	for {
		select {
		case r := <-s.live:
			batch = append(batch, r)
			if len(batch) >= 500 {
				flush()
			}
		case <-t.C:
			flush()
			s.emitChanges()
		case <-s.ctx.Done():
			for {
				select {
				case r := <-s.live:
					batch = append(batch, r)
				default:
					flush()
					return
				}
			}
		}
	}
}

// Flush waits until queued live records are stored (tests, shutdown paths).
func (s *Service) Flush() {
	for i := 0; i < 50 && len(s.live) > 0; i++ {
		time.Sleep(20 * time.Millisecond)
	}
	time.Sleep(1100 * time.Millisecond)
}

func (s *Service) markDirty(session, ws string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.dirty.sessions == nil {
		s.dirty.sessions, s.dirty.workspaces = map[string]bool{}, map[string]bool{}
	}
	s.dirty.any = true
	if session != "" && len(s.dirty.sessions) < 200 {
		s.dirty.sessions[session] = true
	}
	if ws != "" && len(s.dirty.workspaces) < 200 {
		s.dirty.workspaces[ws] = true
	}
}

// emitChanges notifies the UI at most once per second (throttled rendering)
// and checks budgets at most every 30 seconds.
func (s *Service) emitChanges() {
	s.mu.Lock()
	d := s.dirty
	s.dirty = changeSet{}
	checkBudgets := d.any && time.Since(s.lastBudget) > 30*time.Second
	if checkBudgets {
		s.lastBudget = time.Now()
	}
	s.mu.Unlock()
	if !d.any {
		return
	}
	keys := func(m map[string]bool) []string {
		out := []string{}
		for k := range m {
			out = append(out, k)
		}
		return out
	}
	s.host.Notify(EventChanged, map[string]any{"sessions": keys(d.sessions), "workspaces": keys(d.workspaces)})
	if checkBudgets {
		s.CheckBudgets()
	}
}

// MarkIncomplete flags a session whose usage may be missing records.
func (s *Service) MarkIncomplete(agent, sessionID, reason string) {
	if err := s.st.MarkIncomplete(agent, clip(sessionID, 200), clip(reason, 200)); err != nil {
		s.log.Warn("marking incomplete session failed", "err", err)
	}
}

// ---- maintenance -------------------------------------------------------------------

func (s *Service) maintenance() {
	defer s.wg.Done()
	s.applyRetention()
	t := time.NewTicker(6 * time.Hour)
	defer t.Stop()
	for {
		select {
		case <-s.ctx.Done():
			return
		case <-t.C:
			s.applyRetention()
		}
	}
}

func (s *Service) applyRetention() {
	days := s.Settings().RetentionDays
	if days <= 0 {
		return
	}
	n, err := s.st.Purge(time.Now().AddDate(0, 0, -days).UnixMilli())
	if n > 0 || err != nil {
		s.log.Info("usage retention", "removed", n, "err", err)
		s.markDirty("", "")
	}
}

// Delete removes usage history (see store.DeleteScope).
func (s *Service) Delete(d store.DeleteScope) (int64, error) {
	n, err := s.st.Delete(d)
	s.markDirty("", "")
	if d.All && d.AllowReimport {
		s.mu.Lock()
		for _, c := range s.collectors {
			c.Processed, c.Duplicates, c.Skipped, c.Invalid = 0, 0, 0, 0
		}
		s.mu.Unlock()
	}
	return n, err
}

func (s *Service) Backup(path string) error { return s.st.Backup(path) }

func (s *Service) Restore(path string) error {
	if err := s.st.Restore(path); err != nil {
		return err
	}
	s.mu.Lock()
	s.settings = DefaultSettings()
	s.st.Setting("settings", &s.settings)
	s.settings.normalize()
	s.stopHostLocked()
	if s.settings.Enabled && s.settings.HostMonitoring && s.ctx != nil {
		s.startHostLocked()
	}
	s.mu.Unlock()
	s.loadPricing()
	s.markDirty("", "")
	return nil
}

var errDisabled = errors.New("usage monitoring is disabled")
