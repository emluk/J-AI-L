import { BarChart3 } from "lucide-react";
import { api } from "../../api/backend";
import { activeWorkspace, useStore } from "../../stores/app";
import { Button, Empty, SectionHeader, Spinner } from "../../components/ui";
import { BarList } from "./Charts";
import { useUsageLoad } from "./UsageDashboard";
import { agentName, cacheRatio, fmtDate, fmtMoney, fmtPct, fmtTokens, modelName } from "./format";

/** Usage of the active workspace and its current conversation (right panel). */
export function UsagePanel() {
  const st = useStore();
  const ws = activeWorkspace(st);
  const sid = st.activeSession;
  const [r] = useUsageLoad(async () => (ws ? api.WorkspaceUsage(ws.id) : undefined), [ws?.id]);
  const [cur] = useUsageLoad(async () => (sid ? api.SessionUsage(sid) : undefined), [sid]);
  if (!ws) return <Empty title="No workspace" />;
  if (!r) return <div className="p-4"><Spinner /></div>;
  const c = r.currency;
  const t = r.lifetime;
  const row = (k: string, v: React.ReactNode) => <div className="flex justify-between gap-4 py-0.5 text-[12.5px]"><span className="text-muted-foreground">{k}</span><span className="tabular-nums">{v}</span></div>;
  const sessions = st.sessions[ws.id] ?? [];
  const title = (id: string) => sessions.find((s) => s.id === id)?.title ?? (id ? "Deleted conversation" : "Outside J-AI-L conversations");
  return (
    <div className="h-full overflow-y-auto p-3">
      {cur && cur.records > 0 && (
        <>
          <SectionHeader>Current conversation</SectionHeader>
          <div className="px-3">
            {row("Tokens", fmtTokens(cur.totalTokens))}
            {row(cur.authType === "api" ? "Estimated API cost" : "API equivalent", fmtMoney(cur.costNanos, cur.currency))}
            {row("Model", modelName(cur.model))}
            {row("Requests", cur.records.toLocaleString())}
          </div>
        </>
      )}
      <SectionHeader>Workspace lifetime</SectionHeader>
      <div className="px-3">
        {row("Tokens", fmtTokens(t.totalTokens))}
        {row("Input / output", `${fmtTokens(t.inputTokens)} / ${fmtTokens(t.outputTokens)}`)}
        {row("Cache read / write", `${fmtTokens(t.cacheReadTokens)} / ${fmtTokens(t.cacheWriteTokens)}`)}
        {row("Cache hit ratio", fmtPct(cacheRatio(t)))}
        {row("API-equivalent cost", fmtMoney(t.costNanos, c))}
        {t.apiCostNanos > 0 && row("Estimated API expenditure", fmtMoney(t.apiCostNanos, c))}
        {t.unpriced > 0 && row("Unpriced requests", <span className="text-warning">{t.unpriced}</span>)}
        {row("Since", fmtDate(t.first))}
      </div>
      <SectionHeader>By model</SectionHeader>
      <div className="px-2"><BarList items={(r.byModel ?? []).map((g) => ({ key: g.key, label: modelName(g.key), value: g.totalTokens }))} format={fmtTokens} secondary={(k) => fmtMoney(r.byModel?.find((g) => g.key === k)?.costNanos ?? 0, c)} /></div>
      {(r.byAgent?.length ?? 0) > 1 && (
        <>
          <SectionHeader>By agent</SectionHeader>
          <div className="px-2"><BarList items={(r.byAgent ?? []).map((g) => ({ key: g.key, label: agentName(g.key), value: g.totalTokens }))} format={fmtTokens} /></div>
        </>
      )}
      <SectionHeader>Conversations</SectionHeader>
      <div className="px-2">
        <BarList items={(r.sessions ?? []).map((g) => ({ key: g.key || "_", label: title(g.key), value: g.totalTokens }))} format={fmtTokens}
          onSelect={(k) => k !== "_" && sessions.some((s) => s.id === k) && st.selectSession(k)}
          secondary={(k) => fmtMoney(r.sessions?.find((g) => (g.key || "_") === k)?.costNanos ?? 0, c)} />
      </div>
      <p className="mt-3 rounded-md border bg-muted/40 p-2.5 text-[11.5px] text-muted-foreground">
        Usage is kept when the workspace or its container is deleted. With a subscription login the API-equivalent cost is hypothetical: it is what the same usage would cost at API rates.
      </p>
      <Button size="sm" variant="outline" className="mt-3" onClick={() => st.set({ view: "usage" })}><BarChart3 />Open Usage &amp; Costs</Button>
    </div>
  );
}
