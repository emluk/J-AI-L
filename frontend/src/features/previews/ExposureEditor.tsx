import { useEffect, useMemo, useState } from "react";
import { api } from "../../api/backend";
import type { ExposeRequest, ExposureScope, NetInterface, Preview } from "../../api/types";
import { useStore } from "../../stores/app";
import { AlertIcon, Button, Input, Select, Spinner } from "../../components/ui";

const scopeLabels: Record<ExposureScope, string> = {
  private: "Local network and VPN",
  lan: "Local network only",
  vpn: "VPN only",
};

const inScope = (scope: ExposureScope, cls: NetInterface["class"]) =>
  scope === "private" ? cls === "lan" || cls === "vpn" : cls === scope;

/**
 * Chooses who can reach a preview: this computer only, or the user's own
 * networks. Sharing is approved for a kind of network, never for a specific
 * interface or VPN product: whatever LAN or VPN connection the computer has at
 * the moment is used, and the worker follows changes automatically.
 * The controller asks for native confirmation before applying.
 */
export function ExposureEditor({ preview, onDone }: { preview: Preview; onDone: () => void }) {
  const st = useStore();
  const [ifaces, setIfaces] = useState<NetInterface[]>([]);
  const [shared, setShared] = useState(true);
  const [scope, setScope] = useState<ExposureScope>(preview.exposure?.mode ?? "private");
  const [port, setPort] = useState(preview.exposure?.port ?? preview.hostPort);
  const [conflict, setConflict] = useState<number>();
  const [busy, setBusy] = useState(false);

  useEffect(() => {
    api.ListNetworkInterfaces(preview.workspaceId).then(setIfaces).catch((e) => st.fail("Listing network connections failed", e));
  }, [preview.workspaceId]);
  const current = useMemo(() => ifaces.filter((i) => i.up && inScope(scope, i.class) && i.addresses.length > 0), [ifaces, scope]);

  const checkPort = async () => {
    if (!shared) return;
    try {
      const r = await api.CheckPreviewPort(preview.workspaceId, scope, port);
      setConflict(r.available ? undefined : r.suggestion);
    } catch {
      setConflict(undefined);
    }
  };

  const apply = async () => {
    setBusy(true);
    try {
      const req: ExposeRequest = shared ? { mode: scope, port } : { mode: "local", port: 0 };
      await api.ExposePreview(preview.workspaceId, preview.id, req);
      st.set({ previewVersion: st.previewVersion + 1 });
      onDone();
    } catch (e) {
      st.fail("Changing sharing failed", e);
    } finally {
      setBusy(false);
    }
  };

  return (
    <div className="space-y-2.5 rounded-md border bg-muted/30 p-2.5 text-[12.5px]">
      <div className="flex gap-1.5">
        <Button size="sm" variant={!shared ? "default" : "outline"} onClick={() => setShared(false)}>This computer only</Button>
        <Button size="sm" variant={shared ? "default" : "outline"} onClick={() => setShared(true)}>My networks</Button>
      </div>
      {!shared && <p className="text-muted-foreground">Reachable only from this computer at {preview.url}.</p>}
      {shared && (
        <>
          <div className="flex items-center gap-2">
            <Select className="h-7 min-w-0 flex-1 text-xs" value={scope} onValueChange={(v) => setScope(v as ExposureScope)} title="Which kinds of network may reach the preview"
              options={(Object.keys(scopeLabels) as ExposureScope[]).map((s) => ({ value: s, label: scopeLabels[s] }))} />
            <Input className="h-7 w-20 text-xs" type="number" min={1024} max={65535} value={port} onChange={(e) => setPort(Number(e.target.value))} onBlur={checkPort} title="Port other devices connect to" />
          </div>
          <p className="text-[11.5px] text-muted-foreground">
            {current.length === 0
              ? "No matching connection right now. Sharing starts automatically when one comes up."
              : <>Right now: {current.map((i) => `${i.label} ${i.addresses.find((a) => !a.includes(":")) ?? i.addresses[0]}`).join(" · ")}. Follows your connections automatically.</>}
          </p>
          {conflict !== undefined && (
            <p className="text-warning">Port {port} is in use. <button className="underline" onClick={() => { setPort(conflict); setConflict(undefined); }}>Use {conflict}</button></p>
          )}
          <div className="flex gap-2 text-[11.5px] text-muted-foreground">
            <AlertIcon className="mt-0.5 size-3.5 shrink-0 text-warning" />
            <span>
              Previews have no authentication. {scope !== "vpn" && "Everyone on your local network can reach it. "}{scope !== "lan" && "On the VPN, every peer its access policy allows can reach it."}
              {preview.sensitive && <b className="text-warning"> This is a database or admin service — use development data only.</b>}
            </span>
          </div>
        </>
      )}
      <div className="flex justify-end gap-2">
        <Button size="sm" variant="ghost" onClick={onDone}>Cancel</Button>
        <Button size="sm" disabled={busy} onClick={apply}>{busy && <Spinner />}Apply…</Button>
      </div>
    </div>
  );
}
