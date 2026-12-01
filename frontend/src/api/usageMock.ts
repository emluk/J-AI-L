// Synthetic usage data for the development mock (no real usage, no agents).
import type * as T from "./types";

type R = T.UsageRecord;

const NANO = 1e9;
// USD per MTok: input, output, cache read, cache write (5m).
const prices: Record<string, [number, number, number, number]> = {
  "claude-opus-5-5": [4, 20, 0.2, 5],
  "claude-sonnet-5-5": [2, 10, 0.1, 2.5],
  "claude-haiku-5-5": [0.1, 0.5, 0.01, 0.125],
  "gpt-5.3-codex": [1.75, 14, 0.175, 0],
};

function seeded(seed: number) {
  return () => ((seed = (seed * 16807) % 2147483647) / 2147483647);
}

function makeRecords(): R[] {
  const rnd = seeded(42);
  const out: R[] = [];
  const day = 86400000;
  const now = Date.now();
  const ws = [
    { id: "ws-demo1", name: "billing-service", sessions: ["s-demo1", "s-demo2"] },
    { id: "ws-demo2", name: "mobile-app", sessions: ["s-demo3"] },
  ];
  let id = 1;
  for (let d = 45; d >= 0; d--) {
    const n = Math.floor(rnd() * 14) + (d % 7 < 2 ? 1 : 6);
    for (let i = 0; i < n; i++) {
      const host = rnd() < 0.25;
      const codex = rnd() < 0.15;
      const w = ws[Math.floor(rnd() * ws.length)];
      const model = codex ? "gpt-5.3-codex" : rnd() < 0.6 ? "claude-opus-5-5" : rnd() < 0.7 ? "claude-sonnet-5-5" : rnd() < 0.5 ? "claude-haiku-5-5" : "claude-mystery-1";
      const input = Math.floor(rnd() * 3000) + 10;
      const output = Math.floor(rnd() * 4000) + 50;
      const cacheRead = Math.floor(rnd() * 180000);
      const cacheWrite = codex ? 0 : Math.floor(rnd() * 20000);
      const p = prices[model];
      const cost = p ? Math.round(((input * p[0] + output * p[1] + cacheRead * p[2] + cacheWrite * p[3]) / 1e6) * NANO) : null;
      const sid = host ? "native-" + (d % 5) : w.sessions[Math.floor(rnd() * w.sessions.length)];
      out.push({
        id: id++, ts: now - d * day - Math.floor(rnd() * day * 0.6), provider: codex ? "openai" : "anthropic", agent: codex ? "codex" : "claude-code",
        agentVersion: codex ? "0.60.1" : "2.1.331", model, workspaceId: host ? "" : w.id, workspaceName: host ? "" : w.name,
        appSessionId: host ? "" : sid, sessionId: "p-" + sid, parentSessionId: "", executionId: "", subagent: rnd() < 0.1,
        authType: host ? "unknown" : rnd() < 0.85 ? "subscription" : "api", inputTokens: input, outputTokens: output,
        cacheReadTokens: cacheRead, cacheWriteTokens: cacheWrite, cacheWrite5m: null, cacheWrite1h: null,
        reasoningTokens: codex ? Math.floor(output * 0.6) : null, totalTokens: input + output + cacheRead + cacheWrite,
        costNanos: cost, currency: cost === null ? "" : "USD", pricingVersion: "default-2026-11-30",
        collectionSource: host ? "session_log" : "live", executionEnvironment: host ? "host" : "container", environmentId: host ? "" : "env-local",
        sourceInstallationId: host ? "host:claude-code:abc" : "env:env-local:claude-home",
        sourceProjectId: host ? "/home/me/side-project" : "/srv/ai-workspace/" + w.name, sourceProjectName: host ? "side-project" : w.name,
      });
    }
  }
  return out;
}

const titles: Record<string, string> = { "s-demo1": "Add invoice PDF export", "s-demo2": "Fix rounding in tax calculation", "s-demo3": "Offline sync" };

export function createUsageMock() {
  let records = makeRecords();
  let settings: T.UsageSettings = { enabled: true, hostMonitoring: true, extraDirs: [], hostAuth: { "claude-code": "subscription" }, retentionDays: 0, liveIndicator: true, scanIntervalSec: 60 };
  let subs: T.Subscription[] = [{ id: "sub-000000000001", provider: "anthropic", name: "Claude Max", price: "100", currency: "USD", interval: "monthly", cycleStart: new Date(Date.now() - 20 * 86400000).toISOString().slice(0, 10), agents: [] }];
  let budgets: T.Budget[] = [{ id: "bud-000000000001", name: "API spend", metric: "api_cost", limit: "25", period: "month", thresholds: [50, 80, 100] }];
  let overrides: T.PriceEntry[] = [];

  const match = (f: T.UsageFilter, r: R) =>
    (!f.from || r.ts >= f.from) && (!f.to || r.ts < f.to) &&
    (!f.agents?.length || f.agents.includes(r.agent)) && (!f.providers?.length || f.providers.includes(r.provider)) &&
    (!f.models?.length || f.models.includes(r.model)) && (!f.workspaces?.length || f.workspaces.includes(r.workspaceId)) &&
    (!f.authTypes?.length || f.authTypes.includes(r.authType)) && (!f.environments?.length || f.environments.includes(r.executionEnvironment)) &&
    (!f.projects?.length || f.projects.includes(r.sourceProjectId)) && (!f.sessionId || r.sessionId === f.sessionId) &&
    (!f.appSessionId || r.appSessionId === f.appSessionId);

  const totals = (rs: R[]): T.UsageTotals => {
    const t: T.UsageTotals = { records: rs.length, inputTokens: 0, outputTokens: 0, cacheReadTokens: 0, cacheWriteTokens: 0, reasoningTokens: 0, totalTokens: 0,
      costNanos: 0, apiCostNanos: 0, unpriced: 0, unknownTokens: 0, currencies: ["USD"], sessions: new Set(rs.map((r) => r.sessionId)).size,
      workspaces: new Set(rs.filter((r) => r.workspaceId).map((r) => r.workspaceId)).size, first: Math.min(...rs.map((r) => r.ts)), last: Math.max(...rs.map((r) => r.ts)),
      byEnvironment: {}, costByEnvironment: {} };
    for (const r of rs) {
      t.inputTokens += r.inputTokens ?? 0; t.outputTokens += r.outputTokens ?? 0; t.cacheReadTokens += r.cacheReadTokens ?? 0;
      t.cacheWriteTokens += r.cacheWriteTokens ?? 0; t.reasoningTokens += r.reasoningTokens ?? 0; t.totalTokens += r.totalTokens;
      if (r.costNanos === null) t.unpriced++; else { t.costNanos += r.costNanos; if (r.authType === "api") t.apiCostNanos += r.costNanos; }
      t.byEnvironment![r.executionEnvironment] = (t.byEnvironment![r.executionEnvironment] ?? 0) + r.totalTokens;
      t.costByEnvironment![r.executionEnvironment] = (t.costByEnvironment![r.executionEnvironment] ?? 0) + (r.costNanos ?? 0);
    }
    if (!rs.length) { t.first = 0; t.last = 0; }
    return t;
  };

  const key = (by: string, r: R): [string, string] => {
    const d = new Date(r.ts);
    const pad = (n: number) => String(n).padStart(2, "0");
    switch (by) {
      case "day": return [`${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())}`, ""];
      case "week": { const m = new Date(d); m.setDate(d.getDate() - ((d.getDay() + 6) % 7)); return [`${m.getFullYear()}-${pad(m.getMonth() + 1)}-${pad(m.getDate())}`, ""]; }
      case "month": return [`${d.getFullYear()}-${pad(d.getMonth() + 1)}`, ""];
      case "workspace": return [r.workspaceId, r.workspaceName];
      case "session": return [r.agent + ":" + r.sessionId, r.workspaceName || r.sourceProjectName];
      case "conversation": return [r.appSessionId, r.appSessionId ? (titles[r.appSessionId] ?? "Deleted conversation") + (r.workspaceName ? " · " + r.workspaceName : "") : "Outside J-AI-L conversations"];
      case "project": return [r.sourceProjectId, r.sourceProjectName];
      case "environment": return [r.executionEnvironment, ""];
      case "auth": return [r.authType, ""];
      case "execution": return [r.subagent ? "subagent" : "main", ""];
      default: return [(r as any)[by] ?? "", ""];
    }
  };

  const groups = (f: T.UsageFilter, by: string, p: T.UsagePage) => {
    const m = new Map<string, { label: string; rs: R[] }>();
    for (const r of records.filter((r) => match(f, r))) {
      const [k, l] = key(by, r);
      const g = m.get(k) ?? { label: l, rs: [] };
      g.rs.push(r);
      m.set(k, g);
    }
    let list: T.UsageGroup[] = [...m.entries()].map(([k, g]) => ({ key: k, label: g.label, ...totals(g.rs) }));
    const sortKey = ({ tokens: "totalTokens", cost: "costNanos", input: "inputTokens", output: "outputTokens", ts: "last" } as any)[p.sort];
    list.sort((a, b) => (sortKey ? (a as any)[sortKey] - (b as any)[sortKey] : a.key.localeCompare(b.key)) * (p.desc ? -1 : 1));
    const total = list.length;
    list = list.slice(p.offset, p.offset + (p.limit || 100));
    return { groups: list, total };
  };

  const facet = (fn: (r: R) => [string, string]) => {
    const m = new Map<string, T.UsageFacet>();
    for (const r of records) { const [v, l] = fn(r); const x = m.get(v) ?? { value: v, label: l || v, count: 0 }; x.count++; m.set(v, x); }
    return [...m.values()].sort((a, b) => b.count - a.count);
  };

  const pricing = (): T.PricingInfo => ({
    version: overrides.length ? "default-2026-11-30+custom-1a2b3c4d" : "default-2026-11-30", defaultVersion: "default-2026-11-30", currency: "USD",
    entries: [
      ...Object.entries(prices).map(([model, p]) => ({ provider: model.startsWith("gpt") ? "openai" : "anthropic", model, input: String(p[0]), output: String(p[1]), cacheRead: String(p[2]), ...(p[3] ? { cacheWrite5m: String(p[3]), cacheWrite1h: String(p[0] * 2) } : {}), source: "demo" }))
        .filter((e) => !overrides.some((o) => o.provider === e.provider && o.model === e.model)),
      ...overrides.map((o) => ({ ...o, custom: true })),
    ],
  });

  const ok = async () => {};
  const backend = {
    GetUsageSettings: async () => settings,
    UpdateUsageSettings: async (s: T.UsageSettings) => { settings = s; },
    AddUsageDirectory: async () => settings,
    UsageOverview: async (f: T.UsageFilter) => totals(records.filter((r) => match(f, r))),
    UsageGroups: async (f: T.UsageFilter, by: string, p: T.UsagePage) => groups(f, by, p),
    UsageRecords: async (f: T.UsageFilter, p: T.UsagePage) => {
      const rs = records.filter((r) => match(f, r)).sort((a, b) => (p.desc ? b.ts - a.ts : a.ts - b.ts));
      return { records: rs.slice(p.offset, p.offset + (p.limit || 100)), total: rs.length };
    },
    UsageFacets: async () => ({
      agents: facet((r) => [r.agent, r.agent]), providers: facet((r) => [r.provider, r.provider]), models: facet((r) => [r.model, r.model]),
      workspaces: facet((r) => [r.workspaceId, r.workspaceName]), projects: facet((r) => [r.sourceProjectId, r.sourceProjectName]),
      environments: facet((r) => [r.executionEnvironment, r.executionEnvironment]), authTypes: facet((r) => [r.authType, r.authType]),
    }),
    UsageDiagnostics: async (): Promise<T.UsageDiagnostics> => ({
      enabled: settings.enabled, hostMonitoring: settings.hostMonitoring, pricingVersion: pricing().version, databasePath: "~/.config/agent-workspace/usage.db",
      stats: { records: records.length, unpriced: records.filter((r) => r.costNanos === null).length, tombstones: 0, files: 23, earliest: Math.min(...records.map((r) => r.ts)), latest: Date.now(), sizeBytes: 2.4e6 },
      collectors: [
        { id: "live:claude-code", kind: "live", agent: "claude-code", label: "Claude Code (live, J-AI-L conversations)", status: "active", lastSuccess: Date.now() - 4000, files: 0, partialFiles: 0, processed: 812, imported: 410, duplicates: 402, skipped: 0, invalid: 0, earliest: 0, records: 0 },
        { id: "env:env-local", kind: "container", label: "Worker env-local (agent volumes)", status: "active", lastSuccess: Date.now() - 30000, files: 14, partialFiles: 1, processed: 1200, imported: 120, duplicates: 1080, skipped: 9000, invalid: 2, earliest: Date.now() - 45 * 86400000, records: 520 },
      ],
      hostRoots: [
        { id: "host:/home/me/.claude/projects", kind: "host", agent: "claude-code", label: "Claude Code on this computer", dir: "/home/me/.claude/projects", installation: "host:claude-code:abc", status: settings.hostMonitoring ? "active" : "disabled", lastSuccess: Date.now() - 60000, files: 8, partialFiles: 0, processed: 300, imported: 150, duplicates: 150, skipped: 4000, invalid: 0, earliest: Date.now() - 40 * 86400000, records: 150, exists: true, manual: false },
        { id: "host:/home/me/.codex/sessions", kind: "host", agent: "codex", label: "Codex CLI on this computer", dir: "/home/me/.codex/sessions", status: "not_detected", lastSuccess: 0, files: 0, partialFiles: 0, processed: 0, imported: 0, duplicates: 0, skipped: 0, invalid: 0, earliest: 0, records: 0, exists: false, manual: false },
      ],
      incomplete: [{ agent: "claude-code", sessionId: "p-s-demo2", reason: "the agent session failed; its last request may be missing", at: Date.now() - 86400000 }],
      incompleteCount: 1, unpricedModels: groups({} as T.UsageFilter, "model", { offset: 0, limit: 100, sort: "tokens", desc: true }).groups.filter((g) => g.unpriced > 0),
      imports: [], limitations: ["Demo data: no real usage is shown."],
    }),
    SessionUsage: async (sid: string): Promise<T.ConversationUsage> => {
      const rs = records.filter((r) => r.appSessionId === sid);
      return { ...totals(rs), model: rs.at(-1)?.model ?? "claude-opus-5-5", authType: "subscription", currency: "USD" };
    },
    WorkspaceUsage: async (ws: string): Promise<T.WorkspaceUsageReport> => {
      const f = { workspaces: [ws] } as unknown as T.UsageFilter;
      const p = { offset: 0, limit: 50, sort: "tokens", desc: true };
      return { lifetime: totals(records.filter((r) => match(f, r))), byAgent: groups(f, "agent", p).groups, byModel: groups(f, "model", p).groups, sessions: groups(f, "conversation", p).groups, currency: "USD" };
    },
    ListModelPricing: async () => pricing(),
    SaveModelPricing: async (e: T.PriceEntry) => { overrides = [...overrides.filter((o) => !(o.provider === e.provider && o.model === e.model)), e]; return pricing(); },
    DeleteModelPricing: async (p: string, m: string) => { overrides = overrides.filter((o) => !(o.provider === p && o.model === m)); return pricing(); },
    ResetModelPricing: async () => { overrides = []; return pricing(); },
    ImportModelPricing: async () => pricing(),
    ExportModelPricing: async () => "",
    RecalculateUsageCosts: async () => records.length,
    ListSubscriptions: async () => subs,
    SaveSubscription: async (s: T.Subscription) => { const x = { ...s, id: s.id || "sub-" + Math.random().toString(16).slice(2, 14) }; subs = [...subs.filter((y) => y.id !== x.id), x]; return x; },
    DeleteSubscription: async (id: string) => { subs = subs.filter((s) => s.id !== id); },
    CompareSubscription: async (id: string, previous: boolean, envs: string[]): Promise<T.SubscriptionComparison> => {
      const s = subs.find((x) => x.id === id)!;
      const start = new Date(s.cycleStart).getTime() - (previous ? 30 * 86400000 : 0);
      const end = start + 30 * 86400000;
      const rs = records.filter((r) => r.ts >= start && r.ts < end && r.provider === s.provider && r.authType !== "api" && (!envs.length || envs.includes(r.executionEnvironment)));
      const api = totals(rs).costNanos;
      const sub = Number(s.price) * NANO;
      const elapsed = Math.min(30, (Date.now() - start) / 86400000);
      const avg = api / Math.max(elapsed, 1);
      return { subscription: s, periodStart: start, periodEnd: end, elapsedDays: elapsed, totalDays: 30, subscriptionNanos: sub, apiEquivalentNanos: api,
        savingsNanos: api - sub, ratio: api / sub, avgDailyNanos: avg, projectedNanos: avg * 30, breakEven: api >= sub ? start + 9 * 86400000 : 0, projectedBreakEven: 0,
        tokens: totals(rs).totalTokens, currency: "USD", comparable: s.currency === "USD", warnings: ["Demo data: no real usage is shown."] };
    },
    ListBudgets: async (): Promise<T.BudgetStatus[]> => budgets.map((b) => {
      const start = new Date(new Date().getFullYear(), new Date().getMonth(), 1).getTime();
      const rs = records.filter((r) => r.ts >= start && (b.metric !== "api_cost" || r.authType === "api"));
      const used = b.metric === "tokens" ? totals(rs).totalTokens : totals(rs).costNanos;
      const limit = b.metric === "tokens" ? Number(b.limit) : Number(b.limit) * NANO;
      const percent = (used / limit) * 100;
      return { budget: b, periodStart: start, periodEnd: start + 30 * 86400000, used, limit, percent, unpriced: 0, currency: "USD", reached: b.thresholds.filter((t) => percent >= t) };
    }),
    SaveBudget: async (b: T.Budget) => { const x = { ...b, id: b.id || "bud-" + Math.random().toString(16).slice(2, 14) }; budgets = [...budgets.filter((y) => y.id !== x.id), x]; return x; },
    DeleteBudget: async (id: string) => { budgets = budgets.filter((b) => b.id !== id); },
    StartUsageImport: async () => "imp-demo",
    CancelUsageImport: ok,
    ListUsageImports: async () => [],
    ExportUsage: async () => 0,
    DeleteUsage: async (d: T.UsageDeleteScope) => { const n = records.length; records = d.all ? [] : records.filter((r) => !(d.environment && r.executionEnvironment === d.environment)); return n - records.length; },
    BackupUsage: async () => "",
    RestoreUsage: ok,
    UsageAgents: async () => ["claude-code", "codex"],
  };
  return backend;
}
