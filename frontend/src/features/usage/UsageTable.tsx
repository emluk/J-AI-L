import { useState } from "react";
import { ArrowDown, ArrowUp, Download } from "lucide-react";
import { api } from "../../api/backend";
import { useStore } from "../../stores/app";
import type { UsageFilter, UsageGroup, UsageRecord } from "../../api/types";
import { Badge, Button, Select, Spinner } from "../../components/ui";
import { cn } from "../../lib/utils";
import { useUsageLoad } from "./UsageDashboard";
import { agentName, authNames, costLabel, envNames, fmtDate, fmtMoney, fmtTokens, modelName } from "./format";

const groupings: { value: string; label: string; drill?: string }[] = [
  { value: "", label: "Individual requests" },
  { value: "day", label: "By day" }, { value: "week", label: "By week" }, { value: "month", label: "By month" },
  { value: "workspace", label: "By workspace", drill: "workspaces" }, { value: "conversation", label: "By conversation" },
  { value: "session", label: "By agent session" }, { value: "project", label: "By project", drill: "projects" },
  { value: "agent", label: "By agent", drill: "agents" }, { value: "model", label: "By model", drill: "models" },
  { value: "provider", label: "By provider", drill: "providers" }, { value: "environment", label: "By environment" },
  { value: "auth", label: "By authentication", drill: "authTypes" }, { value: "execution", label: "Main agent vs. subagents" },
];

const PAGE = 50;

function groupLabel(by: string, g: UsageGroup): string {
  switch (by) {
    case "agent": return agentName(g.key);
    case "model": return modelName(g.key) + (modelName(g.key) !== g.key ? ` (${g.key})` : "");
    case "workspace": return g.key ? g.label || g.key : "Unassigned (no workspace)";
    case "environment": return envNames[g.key] ?? g.key;
    case "auth": return authNames[g.key] ?? g.key;
    case "project": return g.key ? `${g.label || g.key}` : "No project";
    case "session": { const [a, id] = [g.key.split(":")[0], g.key.split(":").slice(1).join(":")]; return `${agentName(a)} · ${id ? id.slice(0, 13) : "unknown"}${g.label ? " · " + g.label : ""}`; }
    default: return g.label || g.key || "–";
  }
}

export function UsageTable({ filter, onDrill }: { filter: UsageFilter; onDrill: (key: string, value: string) => void }) {
  const st = useStore();
  const [by, setBy] = useState("conversation");
  const [sort, setSort] = useState({ col: "tokens", desc: true });
  const [page, setPage] = useState(0);
  const key = JSON.stringify(filter);
  const [data, busy] = useUsageLoad(async () => {
    const p = { offset: page * PAGE, limit: PAGE, sort: sort.col, desc: sort.desc };
    if (!by) return { kind: "records" as const, ...(await api.UsageRecords(filter, p)) };
    return { kind: "groups" as const, ...(await api.UsageGroups(filter, by, p)) };
  }, [key, by, sort.col, sort.desc, page]);
  const cur = "USD";
  const th = (col: string, label: string, right = true) => (
    <th className={cn("cursor-pointer select-none whitespace-nowrap px-2 py-1.5 font-medium", right && "text-right")}
      onClick={() => { setSort(sort.col === col ? { col, desc: !sort.desc } : { col, desc: true }); setPage(0); }}>
      <span className="inline-flex items-center gap-0.5">{label}{sort.col === col && (sort.desc ? <ArrowDown className="size-3" /> : <ArrowUp className="size-3" />)}</span>
    </th>
  );
  const num = (v: number | null) => <td className="whitespace-nowrap px-2 py-1 text-right tabular-nums">{v === null ? <span className="text-muted-foreground" title="Not reported by the agent">?</span> : fmtTokens(v)}</td>;
  const exportAs = async (format: "csv" | "json") => {
    try { const n = await api.ExportUsage(filter, format, by); if (n) st.toast("success", `Exported ${n.toLocaleString()} rows`); } catch (e) { st.fail("Export failed", e); }
  };
  const drill = groupings.find((g) => g.value === by)?.drill;
  const total = data?.total ?? 0;
  return (
    <div className="flex flex-col gap-2">
      <div className="flex flex-wrap items-center gap-2">
        <Select className="h-7 text-xs" value={by || "_records"} title="Aggregation" onValueChange={(v) => { setBy(v === "_records" ? "" : v); setPage(0); setSort({ col: v === "_records" ? "ts" : "tokens", desc: true }); }}
          options={groupings.map((g) => ({ value: g.value || "_records", label: g.label }))} />
        {busy && <Spinner />}
        <div className="flex-1" />
        <Button size="sm" variant="outline" onClick={() => exportAs("csv")}><Download />CSV</Button>
        <Button size="sm" variant="outline" onClick={() => exportAs("json")}><Download />JSON</Button>
      </div>
      <div className="overflow-x-auto rounded-lg border">
        <table className="w-full text-[12px]">
          <thead className="bg-muted/50 text-left text-[11px] text-muted-foreground">
            {data?.kind === "records" ? (
              <tr>
                {th("ts", "Date and time", false)}{th("workspace", "Workspace", false)}{th("agent", "Agent", false)}{th("model", "Model", false)}
                {th("session", "Session", false)}{th("auth", "Auth", false)}{th("input", "Input")}{th("output", "Output")}{th("cacheRead", "Cache read")}
                {th("cacheWrite", "Cache write")}{th("tokens", "Total")}{th("cost", "API-equivalent")}
              </tr>
            ) : (
              <tr>
                {th("key", (groupings.find((g) => g.value === by)?.label.replace(/^By (.)/, (_, c: string) => c.toUpperCase())) ?? "Group", false)}
                <th className="px-2 py-1.5 text-right font-medium">Requests</th><th className="px-2 py-1.5 text-right font-medium">Sessions</th>
                {th("input", "Input")}{th("output", "Output")}<th className="px-2 py-1.5 text-right font-medium">Cache read</th>
                <th className="px-2 py-1.5 text-right font-medium">Cache write</th>{th("tokens", "Total")}{th("cost", "API-equivalent")}
                {th("ts", "Last used")}
              </tr>
            )}
          </thead>
          <tbody>
            {data?.kind === "records" && (data.records as UsageRecord[]).map((r) => (
              <tr key={r.id} className="border-t hover:bg-accent/40">
                <td className="whitespace-nowrap px-2 py-1">{fmtDate(r.ts, true)}</td>
                <td className="max-w-40 truncate px-2 py-1" title={r.sourceProjectId}>{r.workspaceName || (r.executionEnvironment === "host" ? <span className="text-muted-foreground">host · {r.sourceProjectName || "?"}</span> : <span className="text-muted-foreground">unassigned</span>)}</td>
                <td className="whitespace-nowrap px-2 py-1">{agentName(r.agent)}{r.subagent && <Badge className="ml-1">subagent</Badge>}</td>
                <td className="whitespace-nowrap px-2 py-1" title={r.model}>{modelName(r.model)}</td>
                <td className="max-w-28 truncate px-2 py-1 font-mono text-[11px]" title={r.sessionId}>{r.sessionId.slice(0, 13) || "–"}</td>
                <td className="whitespace-nowrap px-2 py-1">{authNames[r.authType]}</td>
                {num(r.inputTokens)}{num(r.outputTokens)}{num(r.cacheReadTokens)}{num(r.cacheWriteTokens)}{num(r.totalTokens)}
                <td className="whitespace-nowrap px-2 py-1 text-right tabular-nums" title={`${costLabel(r.authType)} · pricing ${r.pricingVersion}`}>
                  {r.costNanos === null ? <span className="text-warning">unavailable</span> : fmtMoney(r.costNanos, r.currency || cur)}
                </td>
              </tr>
            ))}
            {data?.kind === "groups" && (data.groups as UsageGroup[]).map((g) => (
              <tr key={g.key} className={cn("border-t hover:bg-accent/40", drill && "cursor-pointer")} onClick={() => drill && onDrill(drill, g.key)} title={drill ? "Filter by this value" : undefined}>
                <td className="max-w-72 truncate px-2 py-1">{groupLabel(by, g)}</td>
                <td className="px-2 py-1 text-right tabular-nums">{g.records.toLocaleString()}</td>
                <td className="px-2 py-1 text-right tabular-nums">{g.sessions.toLocaleString()}</td>
                {num(g.inputTokens)}{num(g.outputTokens)}{num(g.cacheReadTokens)}{num(g.cacheWriteTokens)}{num(g.totalTokens)}
                <td className="whitespace-nowrap px-2 py-1 text-right tabular-nums">
                  {fmtMoney(g.costNanos, cur)}{g.unpriced > 0 && <span className="ml-1 text-warning" title={`${g.unpriced} record(s) without pricing are not included`}>+?</span>}
                </td>
                <td className="whitespace-nowrap px-2 py-1 text-right text-muted-foreground">{fmtDate(g.last)}</td>
              </tr>
            ))}
            {data && total === 0 && <tr><td colSpan={12} className="px-2 py-8 text-center text-muted-foreground">No usage matches the filters.</td></tr>}
          </tbody>
        </table>
      </div>
      {total > PAGE && (
        <div className="flex items-center justify-end gap-2 text-[12px] text-muted-foreground">
          <span>{(page * PAGE + 1).toLocaleString()}–{Math.min(total, (page + 1) * PAGE).toLocaleString()} of {total.toLocaleString()}</span>
          <Button size="sm" variant="outline" disabled={page === 0} onClick={() => setPage(page - 1)}>Previous</Button>
          <Button size="sm" variant="outline" disabled={(page + 1) * PAGE >= total} onClick={() => setPage(page + 1)}>Next</Button>
        </div>
      )}
    </div>
  );
}
