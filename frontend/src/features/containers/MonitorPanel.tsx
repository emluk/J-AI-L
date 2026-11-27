import { useCallback, useEffect, useState } from "react";
import { HardDrive, Upload } from "lucide-react";
import { api } from "../../api/backend";
import { activeWorkspace, envOf, useStore } from "../../stores/app";
import type { EnvStats, WorkspaceDetails } from "../../api/types";
import { cn, formatBytes } from "../../lib/utils";
import { Button, Empty, SectionHeader } from "../../components/ui";

export function MonitorPanel() {
  const st = useStore();
  const ws = activeWorkspace(st);
  const env = envOf(st, ws);
  const [stats, setStats] = useState<EnvStats>();
  const [details, setDetails] = useState<WorkspaceDetails>();
  const refresh = useCallback(async () => {
    if (!ws || env?.state !== "connected") return;
    api.EnvironmentStats(env.id).then(setStats).catch(() => setStats(undefined));
    api.GetWorkspace(ws.id).then(setDetails).catch(() => {});
  }, [ws?.id, env?.id, env?.state]);
  useEffect(() => { void refresh(); const t = setInterval(refresh, 15000); return () => clearInterval(t); }, [refresh]);
  if (!ws) return <Empty title="No workspace" />;
  const row = (k: string, v: React.ReactNode) => <div className="flex justify-between gap-4 py-0.5 text-[12.5px]"><span className="text-muted-foreground">{k}</span><span className="truncate text-right font-mono text-[12px]">{v}</span></div>;
  const r = ws.resources;
  return (
    <div className="h-full overflow-y-auto p-3">
      <SectionHeader>Workspace</SectionHeader>
      <div className="px-3">
        {row("Agent container", details?.status?.state ?? details?.statusError ?? "…")}
        {row("Image", details?.status?.image ?? ws.template)}
        {row("Project size", details?.status ? formatBytes(details.status.diskBytes) : "…")}
        {row("CPU limit", r.cpus ? `${r.cpus} cores` : "template default")}
        {row("Memory limit", r.memoryMb ? formatBytes(r.memoryMb * 1048576) : "template default")}
        {row("Process limit", r.pidsLimit || "template default")}
        {row("Turn timeout", r.turnTimeoutSec ? `${r.turnTimeoutSec}s` : "none")}
        {row("Docker access", ws.allowDocker ? "rootless socket" : "disabled")}
        {row("Internet", ws.network.internet ? "allowed" : "blocked (Docker-level)")}
      </div>
      <SectionHeader>Environment {env?.name}</SectionHeader>
      <div className="px-3">
        {stats ? (
          <>
            {row("Containers", `${stats.running} running / ${stats.containers}`)}
            {row("Images", stats.images)}
            {row("Volumes", stats.volumes)}
            {row(<span className="flex items-center gap-1"><HardDrive className="size-3" />Workspaces on disk</span> as any, formatBytes(stats.workspaceDisk))}
            {row("Free disk", formatBytes(stats.freeDisk))}
          </>
        ) : <div className="text-[12px] text-muted-foreground">{env?.state === "connected" ? "Loading…" : "Worker not connected"}</div>}
      </div>
      <p className={cn("mt-3 rounded-md border bg-muted/40 p-2.5 text-[11.5px] text-muted-foreground")}>
        Limits are applied by the worker's rootless Docker daemon. Containers the agent starts itself through its Docker socket are not bound by them, so these limits are not tamper-proof.
      </p>
      <div className="mt-3 flex gap-2">
        <Button size="sm" variant="outline" onClick={async () => { try { const n = await api.ImportProject(ws.id); if (n) st.toast("success", `Imported ${n} files`); } catch (e) { st.fail("Import failed", e); } }}><Upload /> Import project…</Button>
      </div>
    </div>
  );
}
