import { useEffect, useState } from "react";
import { RefreshCw, ShieldCheck, Download } from "lucide-react";
import { api } from "../../api/backend";
import { activeWorkspace, envOf, useStore } from "../../stores/app";
import type { CheckResult } from "../../api/types";
import { AlertIcon, Badge, Button, Spinner } from "../../components/ui";
import { ChecksList } from "../../components/ChecksList";

export function DiagnosticsView() {
  const st = useStore();
  const ws = activeWorkspace(st);
  const env = envOf(st, ws) ?? st.envs[0];
  const [checks, setChecks] = useState<CheckResult[]>();
  const [busy, setBusy] = useState(false);
  const run = async () => {
    if (!env) return;
    setBusy(true);
    try { setChecks((await api.ValidateEnvironment(env.id)).checks); } catch (e) { st.fail("Validation failed", e); } finally { setBusy(false); }
  };
  useEffect(() => { if (env?.state === "connected") void run(); }, [env?.id, env?.state]);
  const failed = checks?.filter((c) => c.status === "fail").length ?? 0;
  return (
    <div className="flex h-full flex-col">
      <div className="flex items-center gap-2 border-b px-2 py-1">
        <ShieldCheck className="size-3.5 text-muted-foreground" />
        <span className="text-[12px]">Security validation for <b>{env?.name ?? "—"}</b></span>
        {checks && (failed ? <Badge variant="destructive"><AlertIcon className="size-3" />{failed} failing</Badge> : <Badge variant="success">no failures</Badge>)}
        <div className="flex-1" />
        <Button size="sm" variant="ghost" onClick={run} disabled={busy || env?.state !== "connected"}>{busy ? <Spinner /> : <RefreshCw />} Re-run</Button>
        <Button size="sm" variant="ghost" onClick={async () => { try { const p = await api.ExportDiagnostics(); if (p) st.toast("success", "Diagnostics exported", p); } catch (e) { st.fail("Export failed", e); } }}><Download /> Export diagnostics…</Button>
      </div>
      <div className="min-h-0 flex-1 overflow-auto p-2">{checks ? <ChecksList checks={checks} /> : <div className="p-2 text-[12px] text-muted-foreground">{env?.state === "connected" ? "Running checks…" : "Connect to a worker to run checks."}</div>}</div>
    </div>
  );
}
