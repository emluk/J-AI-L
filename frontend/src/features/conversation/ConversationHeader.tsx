import { effortLabels, permissionLabels } from "../../lib/labels";
import { RemoteControlButton } from "./RemoteControl";
import { useState } from "react";
import { Pencil } from "lucide-react";
import { api } from "../../api/backend";
import { activeWorkspace, envOf, useStore } from "../../stores/app";
import { cn } from "../../lib/utils";
import { Badge, Input, Select, type SelectOption } from "../../components/ui";
import type { ModelOption } from "../../api/types";

export function ContextMeter({ used, window: win }: { used: number; window: number }) {
  if (!used) return null;
  const w = win || 200000;
  const pct = Math.min(100, Math.round((used / w) * 100));
  return (
    <div className="flex shrink-0 items-center gap-1.5 whitespace-nowrap text-[11px] text-muted-foreground" title={`${used.toLocaleString()} of ${w.toLocaleString()} tokens of context in use`}>
      <div className="h-1.5 w-16 overflow-hidden rounded-full bg-muted">
        <div className={cn("h-full rounded-full", pct > 85 ? "bg-destructive" : pct > 65 ? "bg-warning" : "bg-primary")} style={{ width: `${pct}%` }} />
      </div>
      {pct}% context
    </div>
  );
}

export function Header({ sessionId }: { sessionId: string }) {
  const st = useStore();
  const ws = activeWorkspace(st);
  const env = envOf(st, ws);
  const session = ws ? st.sessions[ws.id]?.find((s) => s.id === sessionId) : undefined;
  const t = st.transcripts[sessionId];
  const caps = env?.hello?.agents?.[session?.agent ?? "claude-code"];
  const [editing, setEditing] = useState(false);
  const [title, setTitle] = useState("");
  if (!session || !ws) return null;
  const rename = async () => {
    setEditing(false);
    if (title.trim() && title !== session.title) {
      try { await api.RenameSession(session.id, title.trim()); await st.refreshSessions(ws.id); } catch (e) { st.fail("Rename failed", e); }
    }
  };
  return (
    <div className="flex h-11 shrink-0 items-center gap-2 border-b px-4">
      {editing ? (
        <Input autoFocus className="h-7 max-w-sm" value={title} onChange={(e) => setTitle(e.target.value)} onBlur={rename} onKeyDown={(e) => { if (e.key === "Enter") void rename(); if (e.key === "Escape") setEditing(false); }} />
      ) : (
        <button className="group flex min-w-24 shrink items-center gap-1.5 font-medium" onClick={() => { setTitle(session.title); setEditing(true); }} title="Rename conversation">
          <span className="truncate">{session.title}</span>
          <Pencil className="size-3 shrink-0 opacity-0 group-hover:opacity-60" />
        </button>
      )}
      {(t?.model || session.model) && <Badge className="shrink-0">{t?.model || session.model}</Badge>}
      <div className="min-w-2 flex-1" />
      <ContextMeter used={t?.usage.contextTokens || session.contextTokens} window={t?.usage.contextWindow || session.contextWindow} />
      {(session.costUsd > 0 || (t?.usage.costUsd ?? 0) > 0) && <span className="text-[11px] text-muted-foreground" title="Reported API-equivalent cost">${Math.max(session.costUsd, t?.usage.costUsd ?? 0).toFixed(2)}</span>}
      {caps?.remoteControl && caps.remoteControl !== "none" && <RemoteControlButton sessionId={session.id} />}
      {caps?.modelSelection && (() => {
        // The running agent reports its models (with versions and effort
        // levels); before that, fall back to the adapter's static aliases.
        const models: ModelOption[] = t?.options?.models?.length ? t.options.models : (caps.models ?? ["default"]).map((m) => ({ value: m, label: m === "default" ? "Default model" : m }));
        const chosen = session.model || "default";
        const current = models.find((m) => m.value === chosen) ?? models.find((m) => m.resolved === chosen);
        const opts: SelectOption[] = models.map((m) => ({ value: m.value, label: m.label, description: m.description }));
        if (!current) opts.push({ value: chosen, label: chosen });
        const efforts = current?.effortLevels ?? [];
        return (
          <>
            <Select className="h-7 text-xs" value={current?.value ?? chosen} title="Model" options={opts} onValueChange={async (v) => {
              try { await api.SetSessionModel(session.id, v); await st.refreshSessions(ws.id); } catch (err) { st.fail("Changing model failed", err); }
            }} />
            {efforts.length > 0 && (
              <Select className="h-7 text-xs" value={session.effort || "default"} title="Effort (changing it restarts and resumes the agent)"
                options={[{ value: "default", label: "Default effort" }, ...efforts.map((e) => ({ value: e, label: effortLabels[e] ?? e }))]}
                onValueChange={async (v) => {
                  try { await api.SetSessionEffort(session.id, v === "default" ? "" : v); await st.refreshSessions(ws.id); } catch (err) { st.fail("Changing effort failed", err); }
                }} />
            )}
          </>
        );
      })()}
      {caps?.permissions && (
        <Select className="h-7 text-xs" value={session.permissionMode || "default"} title="Permission mode" onValueChange={async (v) => {
          try { await api.SetPermissionMode(session.id, v); await st.refreshSessions(ws.id); } catch (err) { st.fail("Changing permission mode failed", err); }
        }} options={(t?.options?.permissionModes ?? caps.permissionModes).map((m) => ({ value: m, label: permissionLabels[m] ?? m }))} />
      )}
    </div>
  );
}
