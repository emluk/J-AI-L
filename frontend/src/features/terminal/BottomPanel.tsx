import { useState } from "react";
import { Activity, FileText, Plus, ShieldCheck, SquareTerminal, X, Hammer } from "lucide-react";
import { api } from "../../api/backend";
import { activeWorkspace, useStore, type BottomTab } from "../../stores/app";
import { cn } from "../../lib/utils";
import { Button, Select } from "../../components/ui";
import { TerminalView } from "./TerminalView";
import { LogsView } from "./LogViews";
import { AppLogsView } from "./LogViews";
import { ProgressView } from "./LogViews";
import { DiagnosticsView } from "./DiagnosticsView";

const fixedTabs: BottomTab[] = [
  { id: "diagnostics", kind: "diagnostics", title: "Diagnostics" },
  { id: "agentlog", kind: "agentlog", title: "App logs" },
  { id: "progress", kind: "progress", title: "Builds" },
];

export function BottomPanel() {
  const st = useStore();
  const ws = activeWorkspace(st);
  const tabs = [...st.bottomTabs, ...fixedTabs.filter((f) => !st.bottomTabs.some((t) => t.id === f.id))];
  const active = st.activeBottom ?? tabs[0]?.id;
  const [target, setTarget] = useState("agent");

  const newTerminal = async () => {
    if (!ws) return;
    try {
      const r = await api.OpenTerminal(ws.id, target, "", 120, 30);
      st.openBottom({ id: r.termId, kind: "terminal", title: r.title || target, termId: r.termId });
    } catch (e) {
      st.fail("Opening terminal failed", e);
    }
  };

  const iconFor = (k: BottomTab["kind"]) => ({ terminal: SquareTerminal, logs: FileText, agentlog: Activity, diagnostics: ShieldCheck, progress: Hammer })[k];

  return (
    <div className="flex h-full min-h-0 flex-col bg-background">
      <div className="flex h-8 shrink-0 items-center gap-0.5 overflow-x-auto border-b px-1.5">
        {tabs.map((t) => {
          const Icon = iconFor(t.kind);
          return (
            <div key={t.id} className={cn("group flex h-7 shrink-0 items-center gap-1.5 rounded px-2 text-[12px]", active === t.id ? "bg-accent text-foreground" : "text-muted-foreground hover:bg-accent/50")}>
              <button className="flex items-center gap-1.5" onClick={() => st.set({ activeBottom: t.id })}><Icon className="size-3.5" />{t.title}</button>
              {st.bottomTabs.some((b) => b.id === t.id) && <button className="opacity-0 group-hover:opacity-70" onClick={() => st.closeBottom(t.id)} aria-label="Close tab"><X className="size-3" /></button>}
            </div>
          );
        })}
        <div className="flex-1" />
        <Select className="h-6 text-xs" value={target} onValueChange={setTarget} title="Where new terminals run"
          options={[{ value: "agent", label: "Agent container" }, { value: "worker", label: "Worker account (restricted)" }]} />
        <Button variant="ghost" size="icon-sm" title="New terminal" disabled={!ws} onClick={newTerminal}><Plus /></Button>
        <Button variant="ghost" size="icon-sm" title="Hide panel (Ctrl+`)" onClick={() => st.set({ showBottom: false })}><X /></Button>
      </div>
      <div className="relative min-h-0 flex-1">
        {st.bottomTabs.filter((t) => t.kind === "terminal").map((t) => <TerminalView key={t.id} termId={t.termId!} active={active === t.id} />)}
        {tabs.map((t) => active === t.id && t.kind !== "terminal" && (
          <div key={t.id} className="absolute inset-0">
            {t.kind === "logs" && <LogsView containerId={t.containerId!} />}
            {t.kind === "agentlog" && <AppLogsView />}
            {t.kind === "diagnostics" && <DiagnosticsView />}
            {t.kind === "progress" && <ProgressView />}
          </div>
        ))}
      </div>
    </div>
  );
}
