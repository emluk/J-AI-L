package controller

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"time"

	"agentws/internal/logs"
	"agentws/internal/storage"
	"agentws/internal/transport"
	"agentws/internal/usage"
	"agentws/internal/usage/agentlog"
	"agentws/internal/usage/pricing"
	"agentws/internal/usage/store"
	"agentws/pkg/protocol"
)

// ---- service wiring -------------------------------------------------------------------

func (a *App) startUsage() {
	svc, err := usage.Open(filepath.Join(a.dataDir, "usage.db"), &usageHost{app: a}, a.logs.Get(logs.Controller).With("component", "usage"))
	if err != nil {
		a.log.Error("opening the usage database failed; usage monitoring is unavailable", "err", err)
		return
	}
	a.usage = svc
	svc.Start(a.ctx)
}

var errUsageUnavailable = errors.New("usage monitoring is unavailable (the usage database could not be opened; see the logs)")

func (a *App) usageSvc() (*usage.Service, error) {
	if a.usage == nil {
		return nil, errUsageUnavailable
	}
	return a.usage, nil
}

// usageHost gives the usage service access to workers and attribution data.
type usageHost struct {
	app *App

	mu       sync.Mutex
	loaded   time.Time
	byPSID   map[string]storage.Session
	ws       map[string]storage.Workspace
	authKind map[string]string
}

func (h *usageHost) Environments() []string {
	a := h.app
	a.mu.Lock()
	defer a.mu.Unlock()
	var out []string
	for id, ec := range a.envs {
		if ec.client != nil && ec.state == transport.StateConnected {
			out = append(out, id)
		}
	}
	slices.Sort(out)
	return out
}

func (h *usageHost) UsageSources(ctx context.Context, env string) (*protocol.UsageSourcesResult, error) {
	c, err := h.app.client(env)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	var res protocol.UsageSourcesResult
	if err := c.Call(ctx, protocol.MUsageSources, nil, &res); err != nil {
		return nil, describeErr(err)
	}
	if len(res.Sources) > 200000 {
		res.Sources = res.Sources[:200000]
	}
	return &res, nil
}

func (h *usageHost) UsageRead(ctx context.Context, env string, p protocol.UsageReadParams) (*protocol.UsageReadResult, error) {
	c, err := h.app.client(env)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	var res protocol.UsageReadResult
	if err := c.Call(ctx, protocol.MUsageRead, p, &res); err != nil {
		return nil, describeErr(err)
	}
	if len(res.Records) > 500000 {
		return nil, errors.New("worker returned too many records")
	}
	return &res, nil
}

func (h *usageHost) refresh() {
	if time.Since(h.loaded) < 15*time.Second && h.byPSID != nil {
		return
	}
	db := h.app.db
	h.byPSID, _ = db.ProviderSessions()
	h.ws = map[string]storage.Workspace{}
	if list, err := db.Workspaces(); err == nil {
		for _, w := range list {
			h.ws[w.ID] = w
		}
	}
	h.authKind = map[string]string{}
	if ps, err := db.AuthProfiles(); err == nil {
		for _, p := range ps {
			h.authKind[p.ID] = p.Kind
		}
	}
	h.loaded = time.Now()
}

func authType(kind string) string {
	switch kind {
	case "subscription":
		return store.AuthSub
	case "apikey":
		return store.AuthAPI
	}
	return store.AuthUnknown
}

// Attribute links usage found on a worker to a workspace: through the
// conversation (provider session id) when J-AI-L started it, otherwise
// through the working directory below a workspace of that worker. Names are
// never used for matching.
func (h *usageHost) Attribute(env string, r *protocol.UsageRecord) usage.Attribution {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.refresh()
	var at usage.Attribution
	wsFor := func(w storage.Workspace) {
		at.WorkspaceID, at.WorkspaceName, at.AuthType = w.ID, w.Name, authType(h.authKind[w.AuthProfileID])
	}
	if s, ok := h.byPSID[r.SessionID]; ok && r.SessionID != "" {
		if w, ok := h.ws[s.WorkspaceID]; ok && w.EnvironmentID == env {
			wsFor(w)
			at.AppSessionID = s.ID
			return at
		}
	}
	if r.Cwd != "" {
		best := ""
		for _, w := range h.ws {
			pd := strings.TrimRight(w.ProjectDir, "/")
			if w.EnvironmentID == env && pd != "" && (r.Cwd == pd || strings.HasPrefix(r.Cwd, pd+"/")) && len(pd) > len(best) {
				best = pd
				wsFor(w)
			}
		}
	}
	if at.AuthType == "" {
		at.AuthType = store.AuthUnknown
	}
	return at
}

func (h *usageHost) Notify(name string, data any) { h.app.ui.Emit(name, data) }

// usageEvent feeds live agent events to the usage service.
func (a *App) usageEvent(envID string, ev *protocol.Event) {
	if a.usage == nil || ev.SessionID == "" {
		return
	}
	switch ev.Type {
	case protocol.UsageUpdated:
		var u protocol.Usage
		if json.Unmarshal(ev.Payload, &u) != nil || u.Cumulative || u.MessageID == "" {
			return
		}
		s, err := a.db.Session(ev.SessionID)
		if err != nil {
			return
		}
		w, err := a.db.Workspace(s.WorkspaceID)
		if err != nil {
			return
		}
		kind := ""
		if p, err := a.db.AuthProfile(w.AuthProfileID); err == nil {
			kind = p.Kind
		}
		if u.ProviderSessionID == "" {
			u.ProviderSessionID = s.ProviderSessionID
		}
		a.usage.Live(usage.LiveRecord{EnvironmentID: envID, WorkspaceID: w.ID, WorkspaceName: w.Name, AppSessionID: s.ID,
			Agent: s.Agent, AuthType: authType(kind), At: ev.TS, Usage: u})
	case protocol.SessionFailed:
		if s, err := a.db.Session(ev.SessionID); err == nil && s.ProviderSessionID != "" {
			a.usage.MarkIncomplete(s.Agent, s.ProviderSessionID, "the agent session failed; its last request may be missing")
		}
	}
}

// syncUsageBefore collects outstanding usage of a worker before a container
// or volume is removed. Failures are logged; they never block the operation.
func (a *App) syncUsageBefore(envID, what string) {
	if a.usage == nil {
		return
	}
	ctx, cancel := context.WithTimeout(a.ctx, 90*time.Second)
	defer cancel()
	st := a.usage.SyncEnvironment(ctx, envID, store.SourceLog, nil)
	if st.Errors > 0 {
		a.log.Warn("final usage synchronization incomplete", "before", what, "err", st.LastError)
	}
}

// ---- settings ----------------------------------------------------------------------

func (a *App) GetUsageSettings() (usage.Settings, error) {
	svc, err := a.usageSvc()
	if err != nil {
		return usage.Settings{}, err
	}
	return nonNil(svc.Settings(), nil)
}

// UpdateUsageSettings applies settings. Additional directories can only be
// added through AddUsageDirectory (a native dialog); enabling host monitoring
// is confirmed natively.
func (a *App) UpdateUsageSettings(s usage.Settings) error {
	svc, err := a.usageSvc()
	if err != nil {
		return err
	}
	cur := svc.Settings()
	for _, d := range s.ExtraDirs {
		if !slices.Contains(cur.ExtraDirs, d) {
			return errors.New("additional directories can only be added with the directory picker")
		}
	}
	if s.HostMonitoring && !cur.HostMonitoring {
		var dirs []string
		for _, r := range svc.HostRoots() {
			if r.Exists {
				dirs = append(dirs, "• "+r.Dir)
			}
		}
		if len(dirs) == 0 {
			dirs = []string{"(no supported agent found yet)"}
		}
		if !a.ui.Confirm("Include usage from agents on this computer", "J-AI-L will read token counts and model names (never prompts, responses or code) from the session records of agents installed on this computer, and keep checking them for new usage:\n\n"+strings.Join(dirs, "\n")+"\n\nThe data stays in J-AI-L's local usage database. Development containers never get access to these directories.") {
			return errCancelled
		}
	}
	return svc.SetSettings(s)
}

// AddUsageDirectory adds a host directory with agent session records, chosen
// in a native dialog.
func (a *App) AddUsageDirectory() (usage.Settings, error) {
	svc, err := a.usageSvc()
	if err != nil {
		return usage.Settings{}, err
	}
	dir, err := a.ui.OpenDirectory("Choose an agent configuration or session directory")
	if err != nil || dir == "" {
		return nonNil(svc.Settings(), err)
	}
	s := svc.Settings()
	if !slices.Contains(s.ExtraDirs, dir) {
		s.ExtraDirs = append(s.ExtraDirs, filepath.Clean(dir))
	}
	err = svc.SetSettings(s)
	return nonNil(svc.Settings(), err)
}

// ---- reports -----------------------------------------------------------------------

func (a *App) UsageOverview(f store.Filter) (*store.Totals, error) {
	svc, err := a.usageSvc()
	if err != nil {
		return nil, err
	}
	return nonNil(svc.Store().Overview(f))
}

type UsageGroupPage struct {
	Groups []store.Group `json:"groups"`
	Total  int           `json:"total"`
}

func (a *App) UsageGroups(f store.Filter, by string, p store.Page) (*UsageGroupPage, error) {
	svc, err := a.usageSvc()
	if err != nil {
		return nil, err
	}
	g, n, err := svc.Store().Groups(f, by, p)
	if g == nil {
		g = []store.Group{}
	}
	if by == "conversation" {
		for i := range g {
			ws := g[i].Label
			switch s, serr := a.db.Session(g[i].Key); {
			case g[i].Key == "":
				g[i].Label = "Outside J-AI-L conversations"
			case serr == nil:
				g[i].Label = s.Title
			default:
				g[i].Label = "Deleted conversation"
			}
			if ws != "" {
				g[i].Label += " · " + ws
			}
		}
	}
	return nonNil(&UsageGroupPage{Groups: g, Total: n}, err)
}

type UsageRecordPage struct {
	Records []*store.Record `json:"records"`
	Total   int             `json:"total"`
}

func (a *App) UsageRecords(f store.Filter, p store.Page) (*UsageRecordPage, error) {
	svc, err := a.usageSvc()
	if err != nil {
		return nil, err
	}
	r, n, err := svc.Store().Records(f, p)
	if r == nil {
		r = []*store.Record{}
	}
	return nonNil(&UsageRecordPage{Records: r, Total: n}, err)
}

func (a *App) UsageFacets() (map[string][]store.Facet, error) {
	svc, err := a.usageSvc()
	if err != nil {
		return nil, err
	}
	return nonNil(svc.Store().Facets())
}

func (a *App) UsageDiagnostics() (*usage.Diagnostics, error) {
	svc, err := a.usageSvc()
	if err != nil {
		return nil, err
	}
	d := svc.Diagnostics()
	return nonNil(&d, nil)
}

// ConversationUsage is the usage of one J-AI-L conversation (live indicator).
type ConversationUsage struct {
	store.Totals
	Model    string `json:"model"`
	AuthType string `json:"authType"`
	Currency string `json:"currency"`
}

func (a *App) SessionUsage(sessionID string) (*ConversationUsage, error) {
	svc, err := a.usageSvc()
	if err != nil {
		return nil, err
	}
	if !protocol.ValidID(sessionID) {
		return nil, errors.New("invalid session id")
	}
	f := store.Filter{AppSessionID: sessionID}
	t, err := svc.Store().Overview(f)
	if err != nil {
		return nil, err
	}
	out := &ConversationUsage{Totals: *t, Currency: svc.Registry().Currency(), AuthType: store.AuthUnknown}
	if recs, _, err := svc.Store().Records(f, store.Page{Limit: 1, Desc: true}); err == nil && len(recs) > 0 {
		out.Model, out.AuthType = recs[0].Model, recs[0].AuthType
	}
	return nonNil(out, nil)
}

type WorkspaceUsageReport struct {
	Lifetime *store.Totals `json:"lifetime"`
	ByAgent  []store.Group `json:"byAgent"`
	ByModel  []store.Group `json:"byModel"`
	Sessions []store.Group `json:"sessions"`
	Currency string        `json:"currency"`
}

func (a *App) WorkspaceUsage(wsID string) (*WorkspaceUsageReport, error) {
	svc, err := a.usageSvc()
	if err != nil {
		return nil, err
	}
	if !protocol.ValidID(wsID) {
		return nil, errors.New("invalid workspace id")
	}
	f := store.Filter{Workspaces: []string{wsID}}
	st := svc.Store()
	out := &WorkspaceUsageReport{Currency: svc.Registry().Currency()}
	if out.Lifetime, err = st.Overview(f); err != nil {
		return nil, err
	}
	out.ByAgent, _, _ = st.Groups(f, "agent", store.Page{Sort: "tokens", Desc: true})
	out.ByModel, _, _ = st.Groups(f, "model", store.Page{Sort: "tokens", Desc: true})
	out.Sessions, _, _ = st.Groups(f, "session", store.Page{Sort: "ts", Desc: true, Limit: 50})
	return nonNil(out, nil)
}

// ---- pricing -----------------------------------------------------------------------

type PricingInfo struct {
	Version        string          `json:"version"`
	DefaultVersion string          `json:"defaultVersion"`
	Currency       string          `json:"currency"`
	Entries        []pricing.Entry `json:"entries"`
}

func (a *App) ListModelPricing() (*PricingInfo, error) {
	svc, err := a.usageSvc()
	if err != nil {
		return nil, err
	}
	r := svc.Registry()
	return nonNil(&PricingInfo{Version: r.Version(), DefaultVersion: pricing.Default().Version, Currency: r.Currency(), Entries: r.Entries()}, nil)
}

func sameEntry(a, b pricing.Entry) bool {
	return a.Provider == b.Provider && pricing.NormalizeModel(a.Model) == pricing.NormalizeModel(b.Model) && a.EffectiveFrom == b.EffectiveFrom
}

// SaveModelPricing adds or changes the price of a model. Stored costs keep
// their previous pricing until RecalculateUsageCosts is used.
func (a *App) SaveModelPricing(e pricing.Entry) (*PricingInfo, error) {
	svc, err := a.usageSvc()
	if err != nil {
		return nil, err
	}
	if err := e.Validate(); err != nil {
		return nil, err
	}
	ov := slices.DeleteFunc(svc.Overrides(), func(x pricing.Entry) bool { return sameEntry(x, e) })
	if err := svc.SetOverrides(append(ov, e)); err != nil {
		return nil, err
	}
	return a.ListModelPricing()
}

// DeleteModelPricing removes a custom price (the default applies again).
func (a *App) DeleteModelPricing(provider, model, effectiveFrom string) (*PricingInfo, error) {
	svc, err := a.usageSvc()
	if err != nil {
		return nil, err
	}
	key := pricing.Entry{Provider: provider, Model: model, EffectiveFrom: effectiveFrom}
	ov := slices.DeleteFunc(svc.Overrides(), func(x pricing.Entry) bool { return sameEntry(x, key) })
	if err := svc.SetOverrides(ov); err != nil {
		return nil, err
	}
	return a.ListModelPricing()
}

func (a *App) ResetModelPricing() (*PricingInfo, error) {
	svc, err := a.usageSvc()
	if err != nil {
		return nil, err
	}
	if !a.ui.Confirm("Restore default pricing", "Remove all custom model prices and use the prices shipped with J-AI-L?\n\nStored costs are not changed until you recalculate them.") {
		return nil, errCancelled
	}
	if err := svc.SetOverrides(nil); err != nil {
		return nil, err
	}
	return a.ListModelPricing()
}

// ImportModelPricing reads a pricing configuration chosen in a native dialog.
func (a *App) ImportModelPricing() (*PricingInfo, error) {
	svc, err := a.usageSvc()
	if err != nil {
		return nil, err
	}
	files, err := a.ui.OpenFiles("Import pricing configuration")
	if err != nil || len(files) == 0 {
		return nil, err
	}
	fi, err := os.Stat(files[0])
	if err != nil || !fi.Mode().IsRegular() || fi.Size() > 4<<20 {
		return nil, errors.New("choose a pricing JSON file (at most 4 MiB)")
	}
	b, err := os.ReadFile(files[0])
	if err != nil {
		return nil, err
	}
	var c pricing.Config
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&c); err != nil {
		return nil, fmt.Errorf("not a pricing configuration: %w", err)
	}
	if err := c.Validate(); err != nil {
		return nil, err
	}
	if c.Currency != "" && c.Currency != svc.Registry().Currency() {
		return nil, fmt.Errorf("the file uses %s; this version only supports %s pricing", c.Currency, svc.Registry().Currency())
	}
	// Only entries that differ from the defaults become custom prices.
	def := pricing.Default()
	var ov []pricing.Entry
	for _, e := range c.Entries {
		e.Custom = false
		same := false
		for _, d := range def.Entries {
			if sameEntry(d, e) {
				x, _ := json.Marshal(d)
				y, _ := json.Marshal(e)
				same = bytes.Equal(x, y)
			}
		}
		if !same {
			ov = append(ov, e)
		}
	}
	if !a.ui.Confirm("Import pricing", fmt.Sprintf("Replace your custom prices with the %d custom entries from\n%s?\n\nStored costs are not changed until you recalculate them.", len(ov), files[0])) {
		return nil, errCancelled
	}
	if err := svc.SetOverrides(ov); err != nil {
		return nil, err
	}
	return a.ListModelPricing()
}

// ExportModelPricing writes the effective pricing to a file chosen natively.
func (a *App) ExportModelPricing() (string, error) {
	svc, err := a.usageSvc()
	if err != nil {
		return "", err
	}
	path, err := a.ui.SaveFile("Export pricing configuration", "jail-pricing.json")
	if err != nil || path == "" {
		return "", err
	}
	r := svc.Registry()
	entries := r.Entries()
	for i := range entries {
		entries[i].Custom = false
	}
	b, _ := json.MarshalIndent(pricing.Config{Version: r.Version(), Currency: r.Currency(), Entries: entries}, "", " ")
	return path, os.WriteFile(path, b, 0o600)
}

// RecalculateUsageCosts reprices all stored usage with the current pricing
// (an explicit action: pricing changes never alter history silently).
func (a *App) RecalculateUsageCosts() (int, error) {
	svc, err := a.usageSvc()
	if err != nil {
		return 0, err
	}
	if !a.ui.Confirm("Recalculate costs", "Recalculate the API-equivalent cost of all stored usage with the current pricing ("+svc.Registry().Version()+")?\n\nPreviously calculated costs are replaced.") {
		return 0, errCancelled
	}
	return svc.Recalculate()
}

// ---- subscriptions and budgets ------------------------------------------------------------

func (a *App) ListSubscriptions() ([]usage.Subscription, error) {
	svc, err := a.usageSvc()
	if err != nil {
		return nil, err
	}
	return nonNil(svc.Subscriptions(), nil)
}

func (a *App) SaveSubscription(s usage.Subscription) (usage.Subscription, error) {
	svc, err := a.usageSvc()
	if err != nil {
		return s, err
	}
	return nonNil(svc.SaveSubscription(s))
}

func (a *App) DeleteSubscription(id string) error {
	svc, err := a.usageSvc()
	if err != nil {
		return err
	}
	return svc.DeleteSubscription(id)
}

func (a *App) CompareSubscription(id string, previous bool, environments []string) (*usage.Comparison, error) {
	svc, err := a.usageSvc()
	if err != nil {
		return nil, err
	}
	return nonNil(svc.Compare(id, time.Now(), previous, environments))
}

func (a *App) ListBudgets() ([]usage.BudgetStatus, error) {
	svc, err := a.usageSvc()
	if err != nil {
		return nil, err
	}
	return nonNil(svc.BudgetStatuses(), nil)
}

func (a *App) SaveBudget(b usage.Budget) (usage.Budget, error) {
	svc, err := a.usageSvc()
	if err != nil {
		return b, err
	}
	return nonNil(svc.SaveBudget(b))
}

func (a *App) DeleteBudget(id string) error {
	svc, err := a.usageSvc()
	if err != nil {
		return err
	}
	return svc.DeleteBudget(id)
}

// ---- import, export and data management ---------------------------------------------------------

type UsageImportRequest struct {
	Host       bool `json:"host"`
	Containers bool `json:"containers"`
	// Directory asks for a session directory in a native dialog.
	Directory bool `json:"directory"`
}

func (a *App) StartUsageImport(r UsageImportRequest) (string, error) {
	svc, err := a.usageSvc()
	if err != nil {
		return "", err
	}
	req := usage.ImportRequest{Host: r.Host, Containers: r.Containers}
	if r.Directory {
		dir, err := a.ui.OpenDirectory("Choose an agent configuration or session directory to import")
		if err != nil {
			return "", err
		}
		if dir == "" {
			return "", errCancelled
		}
		req.Directory = filepath.Clean(dir)
	}
	return svc.StartImport(req)
}

func (a *App) CancelUsageImport(id string) error {
	svc, err := a.usageSvc()
	if err != nil {
		return err
	}
	return svc.CancelImport(id)
}

func (a *App) ListUsageImports() ([]usage.ImportProgress, error) {
	svc, err := a.usageSvc()
	if err != nil {
		return nil, err
	}
	return nonNil(svc.Imports(), nil)
}

// ExportUsage writes records (groupBy "") or an aggregated report as CSV or
// JSON to a file chosen in a native dialog.
func (a *App) ExportUsage(f store.Filter, format, groupBy string) (int, error) {
	svc, err := a.usageSvc()
	if err != nil {
		return 0, err
	}
	if format != "csv" && format != "json" {
		return 0, errors.New("format must be csv or json")
	}
	name := "jail-usage"
	if groupBy != "" {
		name += "-by-" + groupBy
	}
	path, err := a.ui.SaveFile("Export usage", name+"."+format)
	if err != nil || path == "" {
		return 0, err
	}
	tmp := path + ".part"
	out, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return 0, err
	}
	var n int
	if groupBy == "" {
		n, err = svc.ExportRecords(out, f, format)
	} else {
		n, err = svc.ExportGroups(out, f, groupBy, format)
	}
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		os.Remove(tmp)
		return 0, err
	}
	return n, os.Rename(tmp, path)
}

// DeleteUsage deletes usage history after a native confirmation.
func (a *App) DeleteUsage(d store.DeleteScope) (int64, error) {
	svc, err := a.usageSvc()
	if err != nil {
		return 0, err
	}
	var what []string
	if d.All {
		what = append(what, "ALL usage history")
	}
	if d.From > 0 || d.To > 0 {
		from, to := "the beginning", "now"
		if d.From > 0 {
			from = time.UnixMilli(d.From).Format("2006-01-02 15:04")
		}
		if d.To > 0 {
			to = time.UnixMilli(d.To).Format("2006-01-02 15:04")
		}
		what = append(what, "usage from "+from+" to "+to)
	}
	if d.WorkspaceID != "" {
		name := d.WorkspaceID
		if w, err := a.db.Workspace(d.WorkspaceID); err == nil {
			name = w.Name
		}
		what = append(what, "usage of workspace "+name)
	}
	if d.Agent != "" {
		what = append(what, "usage of agent "+d.Agent)
	}
	if d.Environment != "" {
		what = append(what, map[string]string{store.EnvHost: "usage collected from agents on this computer",
			store.EnvContainer: "usage from J-AI-L containers", store.EnvUnknown: "usage from an unknown environment"}[d.Environment])
	}
	if len(what) == 0 {
		return 0, errors.New("nothing selected")
	}
	msg := "Permanently delete " + strings.Join(what, ", ") + "?\n\nThis cannot be undone."
	if d.AllowReimport {
		msg += "\n\nThe deleted usage may be imported again from agent session files that still exist."
	} else {
		msg += "\n\nDeleted usage is remembered so it is not imported again from existing session files."
	}
	if !a.ui.Confirm("Delete usage history", msg) {
		return 0, errCancelled
	}
	return svc.Delete(d)
}

func (a *App) BackupUsage() (string, error) {
	svc, err := a.usageSvc()
	if err != nil {
		return "", err
	}
	path, err := a.ui.SaveFile("Back up usage database", "jail-usage-"+time.Now().Format("2006-01-02")+".db")
	if err != nil || path == "" {
		return "", err
	}
	return path, svc.Backup(path)
}

func (a *App) RestoreUsage() error {
	svc, err := a.usageSvc()
	if err != nil {
		return err
	}
	files, err := a.ui.OpenFiles("Restore usage database")
	if err != nil || len(files) == 0 {
		return err
	}
	if !a.ui.Confirm("Restore usage database", "Replace all usage history, pricing, subscriptions and budgets with the backup\n"+files[0]+"?\n\nThe current usage database is overwritten.") {
		return errCancelled
	}
	return svc.Restore(files[0])
}

// UsageAgents lists the agents usage can be collected for.
func (a *App) UsageAgents() []string {
	var out []string
	for _, ad := range agentlog.Adapters {
		out = append(out, ad.Agent())
	}
	return out
}

// nonNil replaces nil slices and maps reachable from v with empty ones. Go
// encodes them as null, and the UI expects [] and {} (an empty list of extra
// directories used to crash the usage settings). Pointers stay as they are:
// nil there means "unknown".
func nonNil[T any](v T, err error) (T, error) {
	if err == nil {
		fillNil(reflect.ValueOf(&v).Elem())
	}
	return v, err
}

func fillNil(v reflect.Value) {
	switch v.Kind() {
	case reflect.Pointer, reflect.Interface:
		if !v.IsNil() {
			fillNil(v.Elem())
		}
	case reflect.Struct:
		for i := range v.NumField() {
			if f := v.Field(i); f.CanSet() {
				fillNil(f)
			}
		}
	case reflect.Array:
		for i := range v.Len() {
			fillNil(v.Index(i))
		}
	case reflect.Slice:
		if v.IsNil() {
			if v.CanSet() {
				v.Set(reflect.MakeSlice(v.Type(), 0, 0))
			}
			return
		}
		for i := range v.Len() {
			fillNil(v.Index(i))
		}
	case reflect.Map:
		if v.IsNil() {
			if v.CanSet() {
				v.Set(reflect.MakeMap(v.Type()))
			}
			return
		}
		it := v.MapRange()
		for it.Next() {
			e := reflect.New(v.Type().Elem()).Elem()
			e.Set(it.Value())
			fillNil(e)
			v.SetMapIndex(it.Key(), e)
		}
	}
}
