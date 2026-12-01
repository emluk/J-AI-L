import { useEffect, useState } from "react";
import { Pencil, Plus, Trash } from "lucide-react";
import { api } from "../../api/backend";
import { useStore } from "../../stores/app";
import type { Budget, BudgetStatus, Subscription, SubscriptionComparison } from "../../api/types";
import { AlertIcon, Badge, Button, Checkbox, Field, Input, Select, Spinner } from "../../components/ui";
import { cn } from "../../lib/utils";
import type { Facets } from "./UsageDashboard";
import { useUsageLoad } from "./UsageDashboard";
import { agentName, fmtDate, fmtMoney, fmtTokens } from "./format";

const today = () => new Date().toISOString().slice(0, 10);

function SubscriptionForm({ initial, onDone }: { initial?: Subscription; onDone: () => void }) {
  const st = useStore();
  const [s, setS] = useState<Subscription>(initial ?? { id: "", provider: "anthropic", name: "", price: "", currency: "USD", interval: "monthly", cycleStart: today(), agents: [] });
  const save = async () => {
    try { await api.SaveSubscription({ ...s, currency: s.currency.toUpperCase() }); onDone(); } catch (e) { st.fail("Saving subscription failed", e); }
  };
  return (
    <div className="grid grid-cols-2 gap-3 rounded-lg border bg-card p-3 md:grid-cols-4">
      <Field label="Name"><Input value={s.name} placeholder="Claude Max" onChange={(e) => setS({ ...s, name: e.target.value })} /></Field>
      <Field label="Provider">
        <Select value={s.provider} onValueChange={(provider) => setS({ ...s, provider })} options={[{ value: "anthropic", label: "Anthropic" }, { value: "openai", label: "OpenAI" }]} />
      </Field>
      <Field label="Price per interval"><Input inputMode="decimal" value={s.price} placeholder="100" onChange={(e) => setS({ ...s, price: e.target.value.trim() })} /></Field>
      <Field label="Currency"><Input value={s.currency} maxLength={3} onChange={(e) => setS({ ...s, currency: e.target.value.toUpperCase() })} /></Field>
      <Field label="Billing interval">
        <Select value={s.interval} onValueChange={(v) => setS({ ...s, interval: v as Subscription["interval"] })} options={[{ value: "monthly", label: "Monthly" }, { value: "yearly", label: "Yearly" }]} />
      </Field>
      <Field label="Billing cycle start" hint="Any past cycle start date"><Input type="date" value={s.cycleStart} onChange={(e) => setS({ ...s, cycleStart: e.target.value })} /></Field>
      <Field label="Applicable agents" hint="None selected = all agents of the provider">
        <div className="flex flex-col gap-1 pt-1">
          {["claude-code", "codex"].map((a) => (
            <Checkbox key={a} label={agentName(a)} checked={s.agents.includes(a)} onChange={(on) => setS({ ...s, agents: on ? [...s.agents, a] : s.agents.filter((x) => x !== a) })} />
          ))}
        </div>
      </Field>
      <Field label="Included API credits (optional)" hint="Counted against API-key usage only"><Input inputMode="decimal" value={s.includedCredits ?? ""} onChange={(e) => setS({ ...s, includedCredits: e.target.value.trim() || undefined })} /></Field>
      <div className="col-span-full flex justify-end gap-2">
        <Button variant="ghost" size="sm" onClick={onDone}>Cancel</Button>
        <Button size="sm" onClick={save}>Save subscription</Button>
      </div>
    </div>
  );
}

function Stat({ label, value, tone }: { label: string; value: React.ReactNode; tone?: "good" | "bad" }) {
  return (
    <div>
      <div className="text-[11px] text-muted-foreground">{label}</div>
      <div className={cn("text-[15px] font-semibold tabular-nums", tone === "good" && "text-success", tone === "bad" && "text-destructive")}>{value}</div>
    </div>
  );
}

function ComparisonCard({ sub, envs, onEdit, onDelete }: { sub: Subscription; envs: string[]; onEdit: () => void; onDelete: () => void }) {
  const [previous, setPrevious] = useState(false);
  const [c] = useUsageLoad(() => api.CompareSubscription(sub.id, previous, envs), [sub, previous, JSON.stringify(envs)]);
  const m = (n?: number) => fmtMoney(n ?? 0, c?.currency);
  return (
    <div className="rounded-lg border bg-card p-3">
      <div className="flex flex-wrap items-center gap-2">
        <span className="font-medium">{sub.name}</span>
        <Badge>{fmtMoney(Number(sub.price) * 1e9, sub.currency)} / {sub.interval === "yearly" ? "year" : "month"}</Badge>
        {sub.agents.length > 0 && <span className="text-[11px] text-muted-foreground">{sub.agents.map(agentName).join(", ")}</span>}
        <div className="flex-1" />
        <Select className="h-7 text-xs" value={previous ? "prev" : "cur"} onValueChange={(v) => setPrevious(v === "prev")} options={[{ value: "cur", label: "Current period" }, { value: "prev", label: "Previous period" }]} />
        <Button variant="ghost" size="icon-sm" title="Edit" onClick={onEdit}><Pencil /></Button>
        <Button variant="ghost" size="icon-sm" title="Delete" onClick={onDelete}><Trash /></Button>
      </div>
      {!c ? <div className="p-4"><Spinner /></div> : <ComparisonBody c={c} m={m} previous={previous} />}
    </div>
  );
}

function ComparisonBody({ c, m, previous }: { c: SubscriptionComparison; m: (n?: number) => string; previous: boolean }) {
  const pct = c.subscriptionNanos ? Math.min(100, (c.apiEquivalentNanos / c.subscriptionNanos) * 100) : 0;
  return (
    <div className="mt-2 flex flex-col gap-3">
      <div className="text-[11.5px] text-muted-foreground">
        {fmtDate(c.periodStart)} – {fmtDate(c.periodEnd - 1)} · {previous ? "complete period" : `day ${Math.ceil(c.elapsedDays)} of ${Math.round(c.totalDays)}`} · {fmtTokens(c.tokens)} tokens
      </div>
      <div>
        <div className="h-2.5 overflow-hidden rounded-full bg-muted"><div className={cn("h-full rounded-full", pct >= 100 ? "bg-success" : "bg-primary")} style={{ width: `${pct}%` }} /></div>
        <div className="mt-1 flex justify-between text-[11px] text-muted-foreground"><span>API-equivalent usage {m(c.apiEquivalentNanos)}</span><span>subscription price {fmtMoney(c.subscriptionNanos, c.subscription.currency)}</span></div>
      </div>
      <div className="grid grid-cols-2 gap-3 md:grid-cols-4">
        <Stat label="Hypothetical API expenditure" value={m(c.apiEquivalentNanos)} />
        <Stat label="Subscription expenditure" value={fmtMoney(c.subscriptionNanos, c.subscription.currency)} />
        {c.comparable ? (
          <Stat label={c.savingsNanos >= 0 ? "Estimated savings" : "Additional expenditure vs. API"} value={m(Math.abs(c.savingsNanos))} tone={c.savingsNanos >= 0 ? "good" : "bad"} />
        ) : <Stat label="Savings" value="not comparable" />}
        <Stat label="Usage-to-price ratio" value={c.comparable ? `${c.ratio.toFixed(2)}×` : "–"} />
        <Stat label="Break-even" value={c.breakEven ? fmtDate(c.breakEven) : c.projectedBreakEven ? `projected ${fmtDate(c.projectedBreakEven)}` : "not reached"} />
        <Stat label="Average per day" value={m(c.avgDailyNanos)} />
        {!previous && <Stat label="Projected for the period" value={m(c.projectedNanos)} />}
        {c.creditsNanos ? <Stat label="Included credits left" value={`${m(c.creditsRemaining)} of ${m(c.creditsNanos)}`} /> : null}
      </div>
      {c.warnings.length > 0 && (
        <ul className="flex flex-col gap-1 text-[11.5px] text-muted-foreground">
          {c.warnings.map((w) => <li key={w} className="flex gap-1.5"><AlertIcon className="mt-0.5 size-3 shrink-0 text-warning" />{w}</li>)}
        </ul>
      )}
    </div>
  );
}

export function SubscriptionsPanel({ subs, onChange, hostMonitoring }: { subs: Subscription[]; onChange: () => void; hostMonitoring: boolean }) {
  const st = useStore();
  const [editing, setEditing] = useState<Subscription | "new">();
  const [includeHost, setIncludeHost] = useState(true);
  const envs = hostMonitoring && !includeHost ? ["container", "unknown"] : [];
  return (
    <div className="flex max-w-5xl flex-col gap-3">
      <p className="text-[12.5px] text-muted-foreground">
        Compare what you pay for a subscription with what the same usage would have cost at API rates. The API-equivalent value is hypothetical; you were not charged it.
        Usage with API-key authentication is excluded and counted against included credits instead.
      </p>
      <div className="flex items-center gap-3">
        <Button size="sm" onClick={() => setEditing("new")}><Plus />Add subscription</Button>
        {hostMonitoring && <Checkbox label="Include host system usage" checked={includeHost} onChange={setIncludeHost} />}
      </div>
      {editing && <SubscriptionForm initial={editing === "new" ? undefined : editing} onDone={() => { setEditing(undefined); onChange(); }} />}
      {subs.length === 0 && !editing && <div className="rounded-lg border border-dashed p-6 text-center text-[12.5px] text-muted-foreground">No subscriptions configured.</div>}
      {subs.map((s) => (
        <ComparisonCard key={s.id} sub={s} envs={envs} onEdit={() => setEditing(s)}
          onDelete={async () => { try { await api.DeleteSubscription(s.id); onChange(); } catch (e) { st.fail("Deleting failed", e); } }} />
      ))}
    </div>
  );
}

const metricLabels: Record<Budget["metric"], string> = { api_cost: "Estimated API expenditure (API-key usage)", api_equivalent: "API-equivalent usage", tokens: "Token consumption" };

function BudgetForm({ initial, subs, facets, onDone }: { initial?: Budget; subs: Subscription[]; facets: Facets; onDone: () => void }) {
  const st = useStore();
  const [b, setB] = useState<Budget>(initial ?? { id: "", name: "", metric: "api_cost", limit: "", period: "month", thresholds: [50, 80, 100] });
  const [th, setTh] = useState(b.thresholds.join(", "));
  const save = async () => {
    const thresholds = th.split(/[ ,;]+/).filter(Boolean).map(Number);
    try { await api.SaveBudget({ ...b, thresholds }); onDone(); } catch (e) { st.fail("Saving budget failed", e); }
  };
  const ws = facets.workspaces?.filter((w) => w.value) ?? [];
  return (
    <div className="grid grid-cols-2 gap-3 rounded-lg border bg-card p-3 md:grid-cols-4">
      <Field label="Name"><Input value={b.name} onChange={(e) => setB({ ...b, name: e.target.value })} /></Field>
      <Field label="Type"><Select value={b.metric} onValueChange={(v) => setB({ ...b, metric: v as Budget["metric"] })} options={Object.entries(metricLabels).map(([value, label]) => ({ value, label }))} /></Field>
      <Field label={b.metric === "tokens" ? "Limit (tokens)" : "Limit (USD)"}><Input inputMode="decimal" value={b.limit} onChange={(e) => setB({ ...b, limit: e.target.value.trim() })} /></Field>
      <Field label="Notify at (percent)"><Input value={th} onChange={(e) => setTh(e.target.value)} /></Field>
      <Field label="Period">
        <Select value={b.period === "subscription" ? b.subscriptionId ?? "" : "month"} onValueChange={(v) => setB(v === "month" ? { ...b, period: "month", subscriptionId: undefined } : { ...b, period: "subscription", subscriptionId: v })}
          options={[{ value: "month", label: "Calendar month" }, ...subs.map((s) => ({ value: s.id, label: `Billing period of ${s.name}` }))]} />
      </Field>
      <Field label="Provider"><Select value={b.provider || "_"} onValueChange={(v) => setB({ ...b, provider: v === "_" ? undefined : v })} options={[{ value: "_", label: "All" }, ...(facets.providers ?? []).map((p) => ({ value: p.value, label: p.value }))]} /></Field>
      <Field label="Agent"><Select value={b.agent || "_"} onValueChange={(v) => setB({ ...b, agent: v === "_" ? undefined : v })} options={[{ value: "_", label: "All" }, { value: "claude-code", label: "Claude Code" }, { value: "codex", label: "Codex CLI" }]} /></Field>
      <Field label="Workspace"><Select value={b.workspaceId || "_"} onValueChange={(v) => setB({ ...b, workspaceId: v === "_" ? undefined : v })} options={[{ value: "_", label: "All" }, ...ws.map((w) => ({ value: w.value, label: w.label || w.value }))]} /></Field>
      <div className="col-span-full flex items-center justify-between gap-2">
        <span className="text-[11px] text-muted-foreground">Budgets only notify inside J-AI-L. They never stop agents, and local estimates cannot prevent charges by the provider.</span>
        <div className="flex gap-2">
          <Button variant="ghost" size="sm" onClick={onDone}>Cancel</Button>
          <Button size="sm" onClick={save}>Save budget</Button>
        </div>
      </div>
    </div>
  );
}

export function BudgetsPanel({ subs, facets }: { subs: Subscription[]; facets: Facets }) {
  const st = useStore();
  const [editing, setEditing] = useState<Budget | "new">();
  const [list, , reload] = useUsageLoad(() => api.ListBudgets(), []);
  useEffect(() => { if (!editing) reload(); }, [editing]);
  const show = (s: BudgetStatus) => (s.budget.metric === "tokens" ? fmtTokens(s.used) + " / " + fmtTokens(s.limit) : `${fmtMoney(s.used, s.currency)} / ${fmtMoney(s.limit, s.currency)}`);
  return (
    <div className="flex max-w-5xl flex-col gap-3">
      <Button size="sm" className="self-start" onClick={() => setEditing("new")}><Plus />Add budget</Button>
      {editing && <BudgetForm initial={editing === "new" ? undefined : editing} subs={subs} facets={facets} onDone={() => setEditing(undefined)} />}
      {list?.length === 0 && !editing && <div className="rounded-lg border border-dashed p-6 text-center text-[12.5px] text-muted-foreground">No budgets configured.</div>}
      {list?.map((s) => (
        <div key={s.budget.id} className="rounded-lg border bg-card p-3">
          <div className="flex items-center gap-2">
            <span className="font-medium">{s.budget.name}</span>
            <Badge>{metricLabels[s.budget.metric]}</Badge>
            <span className="text-[11px] text-muted-foreground">{fmtDate(s.periodStart)} – {fmtDate(s.periodEnd - 1)}</span>
            <div className="flex-1" />
            <span className="text-[12px] tabular-nums">{show(s)}</span>
            <Button variant="ghost" size="icon-sm" title="Edit" onClick={() => setEditing(s.budget)}><Pencil /></Button>
            <Button variant="ghost" size="icon-sm" title="Delete" onClick={async () => { try { await api.DeleteBudget(s.budget.id); reload(); } catch (e) { st.fail("Deleting failed", e); } }}><Trash /></Button>
          </div>
          <div className="relative mt-2 h-2.5 overflow-hidden rounded-full bg-muted">
            <div className={cn("h-full rounded-full", s.percent >= 100 ? "bg-destructive" : s.percent >= 80 ? "bg-warning" : "bg-primary")} style={{ width: `${Math.min(100, s.percent)}%` }} />
            {s.budget.thresholds.filter((t) => t < 100).map((t) => <div key={t} className="absolute inset-y-0 w-px bg-foreground/40" style={{ left: `${t}%` }} />)}
          </div>
          <div className="mt-1 text-[11px] text-muted-foreground">
            {s.percent.toFixed(0)}% used{s.reached.length ? ` · thresholds reached: ${s.reached.join("%, ")}%` : ""}{s.unpriced ? ` · ${s.unpriced} unpriced record(s) not counted` : ""}
          </div>
        </div>
      ))}
    </div>
  );
}
