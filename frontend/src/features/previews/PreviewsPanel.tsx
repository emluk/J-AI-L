import { useCallback, useState } from "react";
import { Copy, ExternalLink, FileText, Globe, Play, QrCode, RefreshCw, RotateCw, ShieldCheck, Square } from "lucide-react";
import { api } from "../../api/backend";
import type { CheckResult, Preview } from "../../api/types";
import { activeWorkspace, useStore } from "../../stores/app";
import { useInterval } from "../../hooks/useInterval";
import { copyText } from "../../lib/utils";
import { QRCode } from "../../components/QRCode";
import { ChecksList } from "../../components/ChecksList";
import { AlertIcon, Badge, Button, Empty, Spinner, StatusDot } from "../../components/ui";
import { ExposureEditor } from "./ExposureEditor";

function PreviewCard({ pv, onChanged }: { pv: Preview; onChanged: () => void }) {
  const st = useStore();
  const [editing, setEditing] = useState(false);
  const [qr, setQr] = useState<string>();
  const [checks, setChecks] = useState<CheckResult[]>();
  const ex = pv.exposure;
  const act = async (fn: () => Promise<unknown>, label: string) => {
    try {
      await fn();
      onChanged();
    } catch (e) {
      st.fail(label, e);
    }
  };
  return (
    <div className="mx-1.5 mb-1.5 rounded-md border bg-card/50 px-2.5 py-2 text-[12.5px]">
      <div className="flex items-center gap-2">
        <StatusDot status={!pv.running ? "off" : pv.ready ? "ok" : "busy"} />
        <span className="min-w-0 flex-1 truncate font-medium" title={pv.containerName}>{pv.service}</span>
        <Badge>{pv.protocol}</Badge>
        {pv.running ? <Badge variant={pv.ready ? "success" : "warning"} title={pv.readyDetail}>{pv.ready ? "ready" : "starting"}</Badge> : <Badge>stopped</Badge>}
      </div>
      <div className="mt-1 flex flex-wrap gap-x-3 pl-4 text-[11px] text-muted-foreground">
        <span className="font-mono">{pv.containerName}</span>
        <span>container :{pv.internalPort} → {pv.hostIp || "0.0.0.0"}:{pv.hostPort}</span>
        {pv.readyDetail && <span>{pv.readyDetail}</span>}
      </div>
      {pv.allInterfaces && (
        <div className="mt-1.5 flex gap-1.5 pl-4 text-[11.5px] text-warning"><AlertIcon className="mt-0.5 size-3 shrink-0" />Published on all interfaces by its container configuration. Publish on 127.0.0.1 instead.</div>
      )}
      <div className="mt-1.5 flex items-center gap-1 pl-3">
        <Button size="sm" variant="ghost" disabled={!pv.running} onClick={() => act(() => api.OpenPreview(pv.workspaceId, pv.id), "Opening preview failed")}><ExternalLink /> Open</Button>
        <Button size="icon-sm" variant="ghost" title="Copy local URL" onClick={async () => (await copyText(pv.url)) && st.toast("info", "URL copied", pv.url)}><Copy /></Button>
        <Button size="icon-sm" variant="ghost" title="Logs" onClick={() => st.openBottom({ id: "logs:" + pv.containerId, kind: "logs", title: `logs: ${pv.containerName}`, containerId: pv.containerId })}><FileText /></Button>
        {pv.running ? (
          <>
            <Button size="icon-sm" variant="ghost" title="Restart service" onClick={() => act(() => api.ContainerAction(pv.workspaceId, pv.containerId, "restart"), "Restart failed")}><RotateCw /></Button>
            <Button size="icon-sm" variant="ghost" title="Stop this service only" onClick={() => act(() => api.ContainerAction(pv.workspaceId, pv.containerId, "stop"), "Stop failed")}><Square /></Button>
          </>
        ) : (
          <Button size="icon-sm" variant="ghost" title="Start" onClick={() => act(() => api.ContainerAction(pv.workspaceId, pv.containerId, "start"), "Start failed")}><Play /></Button>
        )}
        <Button size="icon-sm" variant="ghost" title="Diagnose" onClick={() => api.DiagnosePreview(pv.workspaceId, pv.id).then(setChecks).catch((e) => st.fail("Diagnostics failed", e))}><ShieldCheck /></Button>
        <div className="flex-1" />
        <Button size="sm" variant="outline" onClick={() => setEditing(!editing)}><Globe /> {ex ? "Shared" : "Local only"}</Button>
      </div>
      {ex && (
        <div className="mt-2 rounded border bg-muted/30 px-2.5 py-2">
          <div className="flex items-center gap-2 text-[11px] text-muted-foreground">
            <StatusDot status={ex.status === "listening" ? "ok" : ex.status === "waiting" ? "busy" : "error"} />
            <span className="min-w-0 flex-1">
              {{ private: "Shared on your local network and VPN", lan: "Shared on your local network", vpn: "Shared on your VPN" }[ex.mode]}
              {ex.error ? ` — ${ex.error}` : ""}
            </span>
          </div>
          {ex.endpoints.map((e) => (
            <div key={e.address} className="mt-1 flex items-center gap-2">
              <span className="min-w-0 flex-1 truncate font-mono text-[11.5px]" title={e.label}>{e.url}</span>
              <span className="shrink-0 text-[10.5px] text-muted-foreground">{e.class === "vpn" ? "VPN" : "LAN"}</span>
              <Button size="icon-sm" variant="ghost" title="Copy URL" onClick={async () => (await copyText(e.url)) && st.toast("info", "URL copied")}><Copy /></Button>
              <Button size="icon-sm" variant={qr === e.url ? "secondary" : "ghost"} title="QR code for your phone" onClick={() => setQr(qr === e.url ? undefined : e.url)}><QrCode /></Button>
            </div>
          ))}
          {qr && ex.endpoints.some((e) => e.url === qr) && <div className="mt-2 flex justify-center"><QRCode value={qr} label={`QR code for ${qr}`} /></div>}
        </div>
      )}
      {editing && <div className="mt-2"><ExposureEditor preview={pv} onDone={() => { setEditing(false); onChanged(); }} /></div>}
      {checks && <div className="mt-2 border-t pt-1.5"><ChecksList checks={checks} /></div>}
    </div>
  );
}

export function PreviewsPanel() {
  const st = useStore();
  const ws = activeWorkspace(st);
  const [list, setList] = useState<Preview[]>();
  const [err, setErr] = useState<string>();
  const load = useCallback(async () => {
    if (!ws) return;
    try {
      setList(await api.ListPreviews(ws.id));
      setErr(undefined);
    } catch (e: any) {
      setErr(String(e?.message ?? e));
    }
  }, [ws?.id]);
  useInterval(load, 6000, [load, st.previewVersion]);

  if (!ws) return <Empty title="No workspace" />;
  return (
    <div className="flex h-full min-h-0 flex-col">
      <div className="flex h-8 shrink-0 items-center gap-1 border-b px-2">
        <span className="flex-1 text-[11px] text-muted-foreground">{list ? `${list.filter((p) => p.running).length} running` : ""}</span>
        <Button variant="ghost" size="icon-sm" title="Refresh" onClick={load}><RefreshCw /></Button>
      </div>
      <div className="min-h-0 flex-1 overflow-y-auto py-1.5">
        {err && <div className="p-3 text-[12px] text-destructive">{err}</div>}
        {!list && !err && <div className="flex justify-center p-6"><Spinner /></div>}
        {list?.length === 0 && (
          <Empty icon={<Globe />} title="No previews">
            Published ports of workspace services appear here. Ask Claude to start the app with Compose and publish it on loopback, e.g. <span className="font-mono">"127.0.0.1:3000:3000"</span>.
          </Empty>
        )}
        {list?.map((pv) => <PreviewCard key={pv.id} pv={pv} onChanged={load} />)}
      </div>
    </div>
  );
}
