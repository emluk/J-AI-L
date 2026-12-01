import { useState } from "react";
import { Archive, BarChart3, Box, Wrench, ChevronDown, ChevronRight, MessageSquare, Play, Plus, RefreshCw, Server, Settings, Square, Trash, Hammer, Cog } from "lucide-react";
import { api } from "../../api/backend";
import { envOf, useStore } from "../../stores/app";
import type { Environment, Session } from "../../api/types";
import { cn, relTime } from "../../lib/utils";
import { Button, SectionHeader, Spinner, StatusDot } from "../../components/ui";

function envStatus(e?: Environment): "ok" | "warn" | "error" | "busy" | "off" {
  if (!e) return "off";
  if (e.state === "connecting") return "busy";
  if (e.state !== "connected") return "error";
  if (!e.hello?.docker.available) return "error";
  if (!e.hello.docker.rootless) return "warn";
  return "ok";
}

function sessionDot(s: Session): "ok" | "warn" | "error" | "busy" | "off" {
  switch (s.status) {
    case "working": case "starting": return "busy";
    case "waiting": return "warn";
    case "failed": return "error";
    case "remote": return "busy";
    case "idle": return "ok";
    default: return "off";
  }
}

export function Sidebar() {
  const st = useStore();
  const [busyWs, setBusyWs] = useState<string>();
  const [showArchived, setShowArchived] = useState(false);
  const active = st.workspaces.find((w) => w.id === st.activeWorkspace);
  const sessions = active ? st.sessions[active.id] ?? [] : [];

  const lifecycle = async (fn: () => Promise<unknown>, label: string, id: string) => {
    setBusyWs(id);
    try {
      await fn();
      st.toast("success", label);
    } catch (e) {
      st.fail(label + " failed", e);
    } finally {
      setBusyWs(undefined);
      st.set({ containerVersion: st.containerVersion + 1 });
    }
  };

  const visible = st.workspaces.filter((w) => showArchived || !w.archived);

  return (
    <div className="flex h-full flex-col bg-muted/30">
      <div className="flex h-11 shrink-0 items-center gap-2 border-b px-3">
        <div className="flex size-6 items-center justify-center rounded bg-primary text-primary-foreground"><Box className="size-3.5" /></div>
        <span className="font-semibold">J-AI-L</span>
        <div className="flex-1" />
        <Button variant="ghost" size="icon-sm" title="Usage & Costs" onClick={() => st.set({ view: st.view === "usage" ? "main" : "usage" })}><BarChart3 /></Button>
        <Button variant="ghost" size="icon-sm" title="Settings" onClick={() => st.set({ dialog: { kind: "settings" } })}><Settings /></Button>
      </div>

      <SectionHeader actions={<Button variant="ghost" size="icon-sm" title="Add environment" onClick={() => st.set({ dialog: { kind: "environment" } })}><Plus /></Button>}>Environments</SectionHeader>
      <div className="px-1.5 pb-2">
        {st.envs.map((e) => (
          <button key={e.id} className="flex w-full items-center gap-2 rounded px-2 py-1 text-left text-[12.5px] hover:bg-accent" onClick={() => st.set({ dialog: { kind: "environment", editId: e.id } })} title={e.error ?? ""}>
            <StatusDot status={envStatus(e)} />
            <Server className="size-3.5 text-muted-foreground" />
            <span className="min-w-0 flex-1 truncate">{e.name}</span>
            <span className="text-[10.5px] text-muted-foreground">{e.state === "connected" ? (e.hello?.docker.rootless ? "rootless" : e.hello?.docker.available ? "rootful!" : "no docker") : e.state}</span>
          </button>
        ))}
        {st.envs.length === 0 && <div className="px-2 py-1 text-[12px] text-muted-foreground">No environments configured.</div>}
      </div>

      <SectionHeader
        actions={
          <>
            <Button variant="ghost" size="icon-sm" title={showArchived ? "Hide archived" : "Show archived"} onClick={() => setShowArchived(!showArchived)}><Archive className={cn(showArchived && "text-primary")} /></Button>
            <Button variant="ghost" size="icon-sm" title="New workspace" onClick={() => st.set({ dialog: { kind: "workspace" } })}><Plus /></Button>
          </>
        }
      >
        Workspaces
      </SectionHeader>
      <div className="min-h-0 flex-1 overflow-y-auto px-1.5 pb-2">
        {visible.map((w) => {
          const isActive = w.id === st.activeWorkspace;
          const env = envOf(st, w);
          return (
            <div key={w.id} className="mb-0.5">
              <div className={cn("group flex items-center gap-1.5 rounded px-2 py-1.5 text-[13px]", isActive ? "bg-accent" : "hover:bg-accent/60")}>
                <button className="flex min-w-0 flex-1 items-center gap-1.5 text-left" onClick={() => st.selectWorkspace(w.id)}>
                  {isActive ? <ChevronDown className="size-3.5 shrink-0 text-muted-foreground" /> : <ChevronRight className="size-3.5 shrink-0 text-muted-foreground" />}
                  <span className={cn("truncate font-medium", w.archived && "text-muted-foreground line-through")}>{w.name}</span>
                </button>
                {busyWs === w.id ? <Spinner className="text-muted-foreground" /> : (
                  <div className="hidden items-center gap-0.5 group-hover:flex">
                    <Button variant="ghost" size="icon-sm" title="Start environment" disabled={env?.state !== "connected"} onClick={() => lifecycle(() => api.StartWorkspace(w.id), `Started ${w.name}`, w.id)}><Play /></Button>
                    <Button variant="ghost" size="icon-sm" title="Stop agent container" disabled={env?.state !== "connected"} onClick={() => lifecycle(() => api.StopWorkspace(w.id), `Stopped ${w.name}`, w.id)}><Square /></Button>
                    <Button variant="ghost" size="icon-sm" title="Rebuild agent container" disabled={env?.state !== "connected"} onClick={() => lifecycle(() => api.RebuildWorkspace(w.id), `Rebuilt ${w.name}`, w.id)}><Hammer /></Button>
                    <Button variant="ghost" size="icon-sm" title="Workspace settings" onClick={() => st.set({ dialog: { kind: "workspace", editId: w.id } })}><Cog /></Button>
                  </div>
                )}
              </div>
              {isActive && (
                <div className="ml-3 border-l pl-1.5">
                  <button
                    className="flex w-full items-center gap-1.5 rounded px-2 py-1 text-left text-[12.5px] text-primary hover:bg-accent/60 disabled:opacity-50"
                    disabled={env?.state !== "connected"}
                    onClick={() => st.newSession(w.id)}
                  >
                    <Plus className="size-3.5" /> New conversation
                  </button>
                  {sessions.map((s) => (
                    <div key={s.id} className={cn("group/s flex items-center gap-1.5 rounded px-2 py-1 text-[12.5px]", s.id === st.activeSession ? "bg-primary/10 text-foreground" : "text-muted-foreground hover:bg-accent/60 hover:text-foreground")}>
                      <button className="flex min-w-0 flex-1 items-center gap-1.5 text-left" onClick={() => st.selectSession(s.id)} title={`${s.title}\n${s.status} · ${relTime(s.updatedAt)}`}>
                        <StatusDot status={sessionDot(s)} />
                        <MessageSquare className="size-3 shrink-0 opacity-60" />
                        <span className="truncate">{s.title}</span>
                      </button>
                      <button className="hidden shrink-0 opacity-60 hover:opacity-100 group-hover/s:block" title="Delete conversation" onClick={async () => {
                        try { await api.DeleteSession(s.id); await st.refreshSessions(w.id); if (st.activeSession === s.id) st.set({ activeSession: undefined }); } catch (e) { st.fail("Delete failed", e); }
                      }}><Trash className="size-3" /></button>
                    </div>
                  ))}
                  {sessions.length === 0 && <div className="px-2 py-1 text-[11.5px] text-muted-foreground">No conversations yet</div>}
                </div>
              )}
            </div>
          );
        })}
        {visible.length === 0 && (
          <div className="px-2 py-3 text-[12px] text-muted-foreground">
            No workspaces. <button className="text-primary underline" onClick={() => st.set({ dialog: { kind: "workspace" } })}>Create one</button>
          </div>
        )}
      </div>
      <div className="flex items-center gap-1 border-t px-2 py-1.5">
        <Button variant="ghost" size="sm" className="text-muted-foreground" onClick={async () => { await st.refreshEnvs(); await st.refreshWorkspaces(); }}><RefreshCw /> Refresh</Button>
        <div className="flex-1" />
        <Button variant="ghost" size="sm" className="text-muted-foreground" title="Install, adopt, repair or uninstall the local sandbox" onClick={() => st.set({ dialog: { kind: "setup" } })}><Wrench /> Setup</Button>
      </div>
    </div>
  );
}
