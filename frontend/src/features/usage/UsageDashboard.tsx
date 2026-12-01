import { useEffect, useMemo, useRef, useState } from "react";
import { Activity, ArrowLeft, BarChart3, Coins, Database, Gauge, ListTree, Settings2, Stethoscope, Wallet } from "lucide-react";
import { api } from "../../api/backend";
import { useStore } from "../../stores/app";
import type { Subscription, UsageFacet, UsageFilter, UsageGroup, UsageSettings, UsageTotals } from "../../api/types";
import { AlertIcon, Badge, Button, Checkbox, Input, Select, Spinner, Tabs, TabsContent, TabsList, TabsTrigger } from "../../components/ui";
import { cn } from "../../lib/utils";
import { BarList, ChartCard, Distribution, LineChart, StackedBars, palette } from "./Charts";
import { agentName, authNames, cacheRatio, dayKeys, emptyFilter, envNames, fmtDate, fmtMoney, fmtPct, fmtTokens, modelName, rangeBounds, rangeLabels, type RangeId } from "./format";
import { UsageTable } from "./UsageTable";
import { SubscriptionsPanel, BudgetsPanel } from "./UsagePlans";
import { PricingPanel } from "./UsagePricing";
import { DataPanel, DiagnosticsPanel, SettingsPanel } from "./UsageAdmin";

export type Facets = Record<string, UsageFacet[]>;

const ALL = "__all";

/** Re-runs a loader when the filter or stored usage changes (throttled). */
export function useUsageLoad<T>(load: () => Promise<T>, deps: unknown[]): [T | undefined, boolean, () => void] {
  const version = useStore((s) => s.usageVersion);
  const [data, setData] = useState<T>();
  const [busy, setBusy] = useState(false);
  const [tick, setTick] = useState(0);
  const last = useRef(0);
  const throttledVersion = useThrottle(version, 2000);
  useEffect(() => {
    let live = true;
    const n = ++last.current;
    setBusy(true);
    load().then((d) => { if (live && n === last.current) setData(d); }).catch((e) => useStore.getState().fail("Loading usage failed", e)).finally(() => live && setBusy(false));
    return () => { live = false; };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [...deps, throttledVersion, tick]);
  return [data, busy, () => setTick((t) => t + 1)];
}

function useThrottle<T>(v: T, ms: number): T {
  const [out, setOut] = useState(v);
  const lastAt = useRef(0);
  useEffect(() => {
    const wait = Math.max(0, lastAt.current + ms - Date.now());
    const t = setTimeout(() => { lastAt.current = Date.now(); setOut(v); }, wait);
    return () => clearTimeout(t);
  }, [v, ms]);
  return out;
}

export function UsageDashboard() {
  const st = useStore();
  const [tab, setTab] = useState("overview");
  const [range, setRange] = useState<RangeId>("30d");
  const [custom, setCustom] = useState({ from: "", to: "" });
  const [sel, setSel] = useState<Record<string, string>>({});
  const [envScope, setEnvScope] = useState<string>(ALL);
  const [includeHost, setIncludeHost] = useState(true);
  const [facets, setFacets] = useState<Facets>({});
  const [settings, setSettings] = useState<UsageSettings>();
  const [subs, setSubs] = useState<Subscription[]>([]);
  const [billing, setBilling] = useState<{ start: number; end: number }>();
  const version = useStore((s) => s.usageVersion);

  useEffect(() => {
    api.UsageFacets().then(setFacets).catch(() => {});
  }, [version]);
  const reloadSettings = () => api.GetUsageSettings().then((s) => { setSettings(s); useStore.setState({ usageSettings: s }); }).catch((e) => st.fail("Loading usage settings failed", e));
  const reloadSubs = () => api.ListSubscriptions().then(setSubs).catch(() => {});
  useEffect(() => { void reloadSettings(); void reloadSubs(); }, []);
  useEffect(() => {
    if (range !== "billing" || !subs[0]) return;
    api.CompareSubscription(subs[0].id, false, []).then((c) => setBilling({ start: c.periodStart, end: c.periodEnd })).catch(() => {});
  }, [range, subs]);

  // The dashboard checkbox only filters reports; collection is controlled in Settings.
  const environments = useMemo(() => {
    if (envScope !== ALL) return [envScope];
    if (settings?.hostMonitoring && !includeHost) return ["container", "unknown"];
    return [];
  }, [envScope, includeHost, settings?.hostMonitoring]);

  const filter: UsageFilter = useMemo(() => {
    const b = rangeBounds(range, new Date(), custom, billing);
    const one = (k: string) => (sel[k] && sel[k] !== ALL ? [sel[k]] : []);
    return { ...emptyFilter(), from: b.from, to: b.to, agents: one("agents"), providers: one("providers"), models: one("models"),
      workspaces: one("workspaces"), authTypes: one("authTypes"), projects: one("projects"), environments };
  }, [range, custom, billing, sel, environments]);

  const facetSelect = (key: string, label: string, name: (v: string, l: string) => string) => {
    const opts = facets[key] ?? [];
    if (opts.length < 2 && !sel[key]) return null;
    return (
      <Select className="h-7 max-w-44 text-xs" value={sel[key] ?? ALL} title={label} onValueChange={(v) => setSel({ ...sel, [key]: v })}
        options={[{ value: ALL, label: `All ${label.toLowerCase()}` }, ...opts.map((o) => ({ value: o.value, label: name(o.value, o.label) }))]} />
    );
  };
  const filtered = Object.values(sel).some((v) => v && v !== ALL) || envScope !== ALL;

  return (
    <div className="flex h-full min-h-0 flex-col bg-background">
      <div className="flex h-11 shrink-0 items-center gap-2 border-b px-3">
        <Button variant="ghost" size="icon-sm" title="Back to workspaces" onClick={() => st.set({ view: "main" })}><ArrowLeft /></Button>
        <BarChart3 className="size-4 text-primary" />
        <span className="font-semibold">Usage &amp; Costs</span>
        {settings && !settings.enabled && <Badge variant="warning">Collection disabled</Badge>}
        <div className="flex-1" />
        <span className="hidden text-[11px] text-muted-foreground md:inline">Costs are API-equivalent estimates at configured rates, not invoices.</span>
      </div>
      <Tabs value={tab} onValueChange={setTab} className="flex min-h-0 flex-1 flex-col">
        <TabsList className="shrink-0">
          <TabsTrigger value="overview"><Gauge />Overview</TabsTrigger>
          <TabsTrigger value="breakdown"><ListTree />Breakdown</TabsTrigger>
          <TabsTrigger value="subscriptions"><Wallet />Subscriptions</TabsTrigger>
          <TabsTrigger value="budgets"><Activity />Budgets</TabsTrigger>
          <TabsTrigger value="pricing"><Coins />Pricing</TabsTrigger>
          <TabsTrigger value="data"><Database />Data</TabsTrigger>
          <TabsTrigger value="settings"><Settings2 />Settings</TabsTrigger>
          <TabsTrigger value="diagnostics"><Stethoscope />Diagnostics</TabsTrigger>
        </TabsList>
        {(tab === "overview" || tab === "breakdown") && (
          <div className="flex shrink-0 flex-wrap items-center gap-2 border-b px-3 py-2">
            <Select className="h-7 text-xs" value={range} title="Time range" onValueChange={(v) => setRange(v as RangeId)}
              options={(Object.keys(rangeLabels) as RangeId[]).filter((r) => r !== "billing" || subs.length).map((r) => ({ value: r, label: rangeLabels[r] }))} />
            {range === "custom" && (
              <>
                <Input type="date" className="h-7 w-36 text-xs" value={custom.from} onChange={(e) => setCustom({ ...custom, from: e.target.value })} aria-label="From" />
                <span className="text-xs text-muted-foreground">to</span>
                <Input type="date" className="h-7 w-36 text-xs" value={custom.to} onChange={(e) => setCustom({ ...custom, to: e.target.value })} aria-label="To" />
              </>
            )}
            <Select className="h-7 text-xs" value={envScope} title="Execution environment" onValueChange={setEnvScope}
              options={[{ value: ALL, label: "All environments" }, { value: "container", label: "J-AI-L containers only" }, { value: "host", label: "Host system only" }, { value: "unknown", label: "Unknown environment" }]} />
            {settings?.hostMonitoring && envScope === ALL && (
              <Checkbox label="Include host system usage" checked={includeHost} onChange={setIncludeHost} />
            )}
            {facetSelect("agents", "Agents", (v) => agentName(v))}
            {facetSelect("providers", "Providers", (v) => v)}
            {facetSelect("models", "Models", (v) => modelName(v))}
            {facetSelect("workspaces", "Workspaces", (v, l) => (v ? l || v : "Unassigned (no workspace)"))}
            {facetSelect("authTypes", "Authentication", (v) => authNames[v] ?? v)}
            {facetSelect("projects", "Projects", (v, l) => l || v)}
            {filtered && <Button variant="ghost" size="sm" onClick={() => { setSel({}); setEnvScope(ALL); }}>Clear filters</Button>}
          </div>
        )}
        <div className="min-h-0 flex-1 overflow-y-auto">
          <TabsContent value="overview" className="p-3"><Overview filter={filter} subs={subs} onDrill={(k, v) => { setSel({ ...sel, [k]: v }); setTab("breakdown"); }} /></TabsContent>
          <TabsContent value="breakdown" className="p-3"><UsageTable filter={filter} onDrill={(k, v) => setSel({ ...sel, [k]: v })} /></TabsContent>
          <TabsContent value="subscriptions" className="p-3"><SubscriptionsPanel subs={subs} onChange={reloadSubs} hostMonitoring={!!settings?.hostMonitoring} /></TabsContent>
          <TabsContent value="budgets" className="p-3"><BudgetsPanel subs={subs} facets={facets} /></TabsContent>
          <TabsContent value="pricing" className="p-3"><PricingPanel /></TabsContent>
          <TabsContent value="data" className="p-3"><DataPanel filter={filter} facets={facets} /></TabsContent>
          <TabsContent value="settings" className="p-3">{settings && <SettingsPanel settings={settings} onChange={reloadSettings} />}</TabsContent>
          <TabsContent value="diagnostics" className="p-3"><DiagnosticsPanel /></TabsContent>
        </div>
      </Tabs>
    </div>
  );
}

function Tile({ label, value, hint, tone }: { label: string; value: React.ReactNode; hint?: React.ReactNode; tone?: "warn" }) {
  return (
    <div className="min-w-0 rounded-lg border bg-card px-3 py-2.5">
      <div className="truncate text-[11px] text-muted-foreground">{label}</div>
      <div className={cn("mt-0.5 truncate text-lg font-semibold tabular-nums", tone === "warn" && "text-warning")}>{value}</div>
      {hint && <div className="truncate text-[11px] text-muted-foreground">{hint}</div>}
    </div>
  );
}

export const tokenSeries = [
  { name: "Input", color: palette[0] },
  { name: "Output", color: palette[1] },
  { name: "Cache read", color: palette[4] },
  { name: "Cache write", color: palette[2] },
];

function shortDay(key: string): string {
  const [y, m, d] = key.split("-").map(Number);
  return new Date(y, m - 1, d).toLocaleDateString(undefined, { month: "short", day: "numeric" });
}

/** Monthly-equivalent subscription price per currency. */
function subscriptionSpend(subs: Subscription[]): string {
  const by: Record<string, number> = {};
  for (const s of subs) by[s.currency] = (by[s.currency] ?? 0) + Number(s.price) / (s.interval === "yearly" ? 12 : 1);
  const parts = Object.entries(by).map(([c, v]) => fmtMoney(Math.round(v * 1e9), c));
  return parts.length ? parts.join(" + ") + " / month" : "none configured";
}

function Overview({ filter, subs, onDrill }: { filter: UsageFilter; subs: Subscription[]; onDrill: (key: string, value: string) => void }) {
  const key = JSON.stringify(filter);
  const [data, busy] = useUsageLoad(async () => {
    const page = { offset: 0, limit: 1000, sort: "key", desc: false };
    const top = { offset: 0, limit: 8, sort: "tokens", desc: true };
    const [tot, days, agents, models, workspaces, convs] = await Promise.all([
      api.UsageOverview(filter), api.UsageGroups(filter, "day", page), api.UsageGroups(filter, "agent", top),
      api.UsageGroups(filter, "model", top), api.UsageGroups(filter, "workspace", top), api.UsageGroups(filter, "conversation", top),
    ]);
    return { tot, days: days.groups, agents: agents.groups, models: models.groups, workspaces: workspaces.groups, convs: convs.groups };
  }, [key]);
  if (!data) return <div className="flex justify-center p-10"><Spinner /></div>;
  const { tot, days } = data;
  const cur = tot.currencies?.[0] ?? "USD";
  const byDay = new Map(days.map((d) => [d.key, d]));
  const from = filter.from || tot.first || Date.now();
  const keys = tot.records ? dayKeys(from, filter.to || Date.now() + 1) : [];
  const pts = (fn: (g?: UsageGroup) => number[]) => keys.map((k) => ({ key: k, label: shortDay(k), values: fn(byDay.get(k)) }));
  let cum = 0;
  const cumulative = keys.map((k) => { cum += byDay.get(k)?.costNanos ?? 0; return { key: k, label: shortDay(k), value: cum }; });
  const cache = keys.map((k) => { const g = byDay.get(k); const r = g ? cacheRatio(g) : NaN; return { key: k, label: shortDay(k), value: isNaN(r) ? null : r }; });
  const tokFmt = (v: number) => fmtTokens(Math.round(v));
  const moneyFmt = (v: number) => fmtMoney(v, cur);
  const env = tot.byEnvironment ?? {};
  const envCost = tot.costByEnvironment ?? {};
  return (
    <div className={cn("flex flex-col gap-3", busy && "opacity-80")}>
      {(tot.unpriced > 0 || tot.unknownTokens > 0) && (
        <div className="flex items-start gap-2 rounded-md border border-warning/40 bg-warning/10 px-3 py-2 text-[12px]">
          <AlertIcon className="mt-0.5 size-3.5 shrink-0 text-warning" />
          <span>
            {tot.unpriced > 0 && <>{tot.unpriced.toLocaleString()} record(s) use a model without pricing; their cost is shown as unavailable, not as zero (add prices in Pricing). </>}
            {tot.unknownTokens > 0 && <>{tot.unknownTokens.toLocaleString()} record(s) lack some token counts.</>}
          </span>
        </div>
      )}
      <div className="grid grid-cols-2 gap-2 md:grid-cols-4 xl:grid-cols-6">
        <Tile label="Total tokens" value={fmtTokens(tot.totalTokens)} hint={`${tot.records.toLocaleString()} requests`} />
        <Tile label="Uncached input" value={fmtTokens(tot.inputTokens)} />
        <Tile label="Output" value={fmtTokens(tot.outputTokens)} hint={tot.reasoningTokens ? `incl. ${fmtTokens(tot.reasoningTokens)} reasoning` : undefined} />
        <Tile label="Cache read" value={fmtTokens(tot.cacheReadTokens)} />
        <Tile label="Cache write" value={fmtTokens(tot.cacheWriteTokens)} />
        <Tile label="Cache hit ratio" value={fmtPct(cacheRatio(tot))} hint="cached ÷ all input" />
        <Tile label="API-equivalent cost" value={fmtMoney(tot.costNanos, cur)} hint="hypothetical, at API rates" tone={tot.unpriced ? "warn" : undefined} />
        <Tile label="Estimated API expenditure" value={fmtMoney(tot.apiCostNanos, cur)} hint="API-key usage, not an invoice" />
        <Tile label="Subscriptions" value={subscriptionSpend(subs)} hint="configured price" />
        <Tile label="Sessions" value={tot.sessions.toLocaleString()} />
        <Tile label="Active workspaces" value={tot.workspaces.toLocaleString()} />
        <Tile label="Covered period" value={tot.first ? fmtDate(tot.first) : "–"} hint={tot.last ? `to ${fmtDate(tot.last)}` : undefined} />
      </div>
      {(env.host || 0) > 0 && (
        <div className="grid grid-cols-1 gap-2 md:grid-cols-3">
          {(["container", "host", "unknown"] as const).filter((e) => env[e]).map((e) => (
            <Tile key={e} label={envNames[e]} value={fmtTokens(env[e])} hint={fmtMoney(envCost[e] ?? 0, cur) + " API equivalent"} />
          ))}
        </div>
      )}
      <div className="grid grid-cols-1 gap-3 xl:grid-cols-2">
        <ChartCard title="Daily token consumption">
          <StackedBars series={tokenSeries} format={tokFmt} points={pts((g) => [g?.inputTokens ?? 0, g?.outputTokens ?? 0, g?.cacheReadTokens ?? 0, g?.cacheWriteTokens ?? 0])} />
        </ChartCard>
        <ChartCard title="Daily API-equivalent cost">
          <StackedBars series={[{ name: "Cost", color: palette[0] }]} format={moneyFmt} points={pts((g) => [g?.costNanos ?? 0])} />
        </ChartCard>
        <ChartCard title="Cumulative cost" subtitle="Running total over the selected range">
          <LineChart points={cumulative} format={moneyFmt} />
        </ChartCard>
        <ChartCard title="Cache efficiency over time" subtitle="Share of input served from the prompt cache">
          <LineChart points={cache} format={(v) => fmtPct(v)} max={1} color="var(--success)" />
        </ChartCard>
        <ChartCard title="Usage by agent">
          <BarList items={data.agents.map((g) => ({ key: g.key, label: agentName(g.key), value: g.totalTokens }))} format={fmtTokens} onSelect={(k) => onDrill("agents", k)}
            secondary={(k) => fmtMoney(data.agents.find((g) => g.key === k)?.costNanos ?? 0, cur)} />
        </ChartCard>
        <ChartCard title="Usage by model">
          <BarList items={data.models.map((g) => ({ key: g.key, label: modelName(g.key), value: g.totalTokens, hint: g.key }))} format={fmtTokens} onSelect={(k) => onDrill("models", k)}
            secondary={(k) => { const g = data.models.find((x) => x.key === k)!; return g.unpriced ? "price unavailable" : fmtMoney(g.costNanos, cur); }} />
        </ChartCard>
        <ChartCard title="Usage by workspace" subtitle="Usage without a workspace comes from the host or unassigned imports">
          <BarList items={data.workspaces.map((g) => ({ key: g.key, label: g.key ? g.label || g.key : "Unassigned (no workspace)", value: g.totalTokens }))} format={fmtTokens}
            onSelect={(k) => onDrill("workspaces", k)} secondary={(k) => fmtMoney(data.workspaces.find((g) => g.key === k)?.costNanos ?? 0, cur)} />
        </ChartCard>
        <ChartCard title="Top conversations">
          <BarList items={data.convs.map((g) => ({ key: g.key || "_none", label: g.label, value: g.totalTokens }))} format={fmtTokens}
            secondary={(k) => fmtMoney(data.convs.find((g) => (g.key || "_none") === k)?.costNanos ?? 0, cur)} />
        </ChartCard>
        <ChartCard title="Token distribution by category">
          <Distribution format={fmtTokens} parts={[
            { name: "Uncached input", value: tot.inputTokens, color: palette[0] }, { name: "Output", value: tot.outputTokens, color: palette[1] },
            { name: "Cache read", value: tot.cacheReadTokens, color: palette[4] }, { name: "Cache write", value: tot.cacheWriteTokens, color: palette[2] },
          ]} />
        </ChartCard>
      </div>
      <p className="text-[11px] text-muted-foreground">
        Only usage recorded in local agent session records is included: usage on other computers, in web or mobile apps or by unmonitored agents is not.
        API-equivalent cost is what the recorded usage would cost at the configured API rates; subscription users are not charged this amount.
      </p>
    </div>
  );
}

export type { UsageTotals };
