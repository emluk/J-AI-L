import { useCallback, useEffect, useState } from "react";
import { Bot, Box, Database, FileText, Network, Play, RefreshCw, RotateCw, Square, SquareTerminal, Trash, Cpu, MemoryStick } from "lucide-react";
import { api } from "../../api/backend";
import { activeWorkspace, useStore } from "../../stores/app";
import type { ContainerInfo } from "../../api/types";
import { formatBytes } from "../../lib/utils";
import { Badge, Button, Empty, Input, SectionHeader, Spinner, StatusDot } from "../../components/ui";

const roles: { role: ContainerInfo["role"]; title: string; icon: typeof Box }[] = [
  { role: "agent", title: "Agent", icon: Bot },
  { role: "application", title: "Applications", icon: Box },
  { role: "database", title: "Databases", icon: Database },
  { role: "infrastructure", title: "Infrastructure", icon: Network },
];

export function ContainersPanel() {
  const st = useStore();
  const ws = activeWorkspace(st);
  const [list, setList] = useState<ContainerInfo[]>();
  const [err, setErr] = useState<string>();
  const [busy, setBusy] = useState<string>();
  const [compose, setCompose] = useState("docker-compose.yml");

  const refresh = useCallback(async () => {
    if (!ws) return;
    try { setList(await api.ListContainers(ws.id)); setErr(undefined); } catch (e: any) { setErr(String(e?.message ?? e)); }
  }, [ws?.id]);
  useEffect(() => {
    void refresh();
    const t = setInterval(refresh, 8000);
    return () => clearInterval(t);
  }, [refresh, st.containerVersion]);

  if (!ws) return <Empty title="No workspace" />;
  const act = async (c: ContainerInfo, action: string) => {
    setBusy(c.id);
    try { await api.ContainerAction(ws.id, c.id, action); await refresh(); } catch (e) { st.fail(`${action} ${c.name} failed`, e); } finally { setBusy(undefined); }
  };

  return (
    <div className="flex h-full min-h-0 flex-col">
      <div className="flex h-8 shrink-0 items-center gap-1 border-b px-2">
        <span className="flex-1 text-[11px] text-muted-foreground">{list ? `${list.filter((c) => c.state === "running").length} running · ${list.length} total` : ""}</span>
        <Button variant="ghost" size="sm" className="text-destructive" title="Stop every container of this workspace" onClick={async () => { try { await api.StopAllServices(ws.id); await refresh(); } catch (e) { st.fail("Stopping services failed", e); } }}><Square /> Stop all</Button>
        <Button variant="ghost" size="icon-sm" title="Refresh" onClick={refresh}><RefreshCw /></Button>
      </div>
      <div className="min-h-0 flex-1 overflow-y-auto pb-3">
        {err && <div className="p-3 text-[12px] text-destructive">{err}</div>}
        {!list && !err && <div className="flex justify-center p-6"><Spinner /></div>}
        {list?.length === 0 && <Empty icon={<Box />} title="No containers">Start the workspace environment. Containers Claude creates on the workspace network appear here.</Empty>}
        {list && roles.map(({ role, title, icon: Icon }) => {
          const items = list.filter((c) => c.role === role);
          if (!items.length) return null;
          return (
            <div key={role}>
              <SectionHeader><span className="flex items-center gap-1.5"><Icon className="size-3" />{title}</span></SectionHeader>
              {items.map((c) => (
                <div key={c.id} className="group mx-1.5 mb-1 rounded-md border bg-card/50 px-2.5 py-2">
                  <div className="flex items-center gap-2">
                    <StatusDot status={c.state === "running" ? (c.health === "unhealthy" ? "warn" : "ok") : c.state === "exited" ? "off" : "warn"} />
                    <span className="min-w-0 flex-1 truncate text-[12.5px] font-medium" title={c.id}>{c.name}</span>
                    {busy === c.id ? <Spinner /> : (
                      <div className="flex items-center opacity-60 group-hover:opacity-100">
                        {c.state !== "running" && <Button variant="ghost" size="icon-sm" title="Start" onClick={() => act(c, "start")}><Play /></Button>}
                        {c.state === "running" && <Button variant="ghost" size="icon-sm" title="Terminal" onClick={async () => {
                          try { const r = await api.OpenTerminal(ws.id, c.role === "agent" ? "agent" : "container", c.id, 120, 30); st.openBottom({ id: r.termId, kind: "terminal", title: c.name, termId: r.termId }); } catch (e) { st.fail("Opening terminal failed", e); }
                        }}><SquareTerminal /></Button>}
                        <Button variant="ghost" size="icon-sm" title="Logs" onClick={() => st.openBottom({ id: "logs:" + c.id, kind: "logs", title: `logs: ${c.name}`, containerId: c.id })}><FileText /></Button>
                        {c.state === "running" && <Button variant="ghost" size="icon-sm" title="Restart" onClick={() => act(c, "restart")}><RotateCw /></Button>}
                        {c.state === "running" && <Button variant="ghost" size="icon-sm" title="Stop" onClick={() => act(c, "stop")}><Square /></Button>}
                        <Button variant="ghost" size="icon-sm" title="Remove…" onClick={() => act(c, "remove")}><Trash /></Button>
                      </div>
                    )}
                  </div>
                  <div className="mt-1 flex flex-wrap items-center gap-x-3 gap-y-0.5 pl-4 text-[11px] text-muted-foreground">
                    <span className="truncate font-mono">{c.image}</span>
                    <span>{c.status}</span>
                    {c.state === "running" && <span className="flex items-center gap-1"><Cpu className="size-3" />{c.cpuPerc.toFixed(1)}%</span>}
                    {c.state === "running" && <span className="flex items-center gap-1"><MemoryStick className="size-3" />{formatBytes(c.memBytes)}{c.memLimit ? ` / ${formatBytes(c.memLimit)}` : ""}</span>}
                    {c.state === "running" && c.pids > 0 && <span>{c.pids} procs</span>}
                    {c.ports?.map((p) => <Badge key={p} variant={p.startsWith("127.0.0.1") ? "default" : "warning"} title={p.startsWith("127.0.0.1") ? "loopback only" : "published on all interfaces"}>{p}</Badge>)}
                  </div>
                </div>
              ))}
            </div>
          );
        })}
        <SectionHeader>Docker Compose</SectionHeader>
        <div className="flex gap-1.5 px-2">
          <Input className="h-7 font-mono text-xs" value={compose} onChange={(e) => setCompose(e.target.value)} />
          <Button size="sm" variant="outline" onClick={async () => { try { await api.Compose(ws.id, compose, true); st.toast("success", "Compose project started"); await refresh(); } catch (e) { st.fail("compose up failed", e); } }}>Up</Button>
          <Button size="sm" variant="outline" onClick={async () => { try { await api.Compose(ws.id, compose, false); await refresh(); } catch (e) { st.fail("compose down failed", e); } }}>Down</Button>
        </div>
      </div>
    </div>
  );
}
