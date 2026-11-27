import { useEffect, useMemo, useState } from "react";
import { Check, Hammer, Server, ShieldCheck, Sparkles, Wrench, X } from "lucide-react";
import { api } from "../../api/backend";
import type { AURBuild, PlannedStep, ProvisionMessage, ProvisionPlan, ProvisionResult, SetupInfo, SetupOptions, StepStatus } from "../../api/types";
import { useStore } from "../../stores/app";
import { useBackendEvent } from "../../hooks/useBackendEvent";
import { cn } from "../../lib/utils";
import { AlertIcon, Badge, Button, Checkbox, Dialog, DialogContent, Field, Input, Spinner } from "../../components/ui";

type Mode = "install" | "adopt" | "repair" | "validate" | "uninstall";
type Stage = "choose" | "plan" | "apply" | "done";

const actionStyle: Record<string, string> = {
  none: "text-muted-foreground", adopt: "text-primary", create: "text-success", modify: "text-warning",
  remove: "text-destructive", manual: "text-destructive", unknown: "text-muted-foreground",
};

const approvalText: Record<string, string> = {
  packages: "Install the listed packages from the official Arch repositories",
  "home-permissions": "Make my home directory private (chmod 700)",
  "worker-groups": "Remove the worker account from privileged groups",
  "workspace-acl": "Grant both accounts access to the workspace directory (not recursive)",
};

function close() {
  useStore.setState({ dialog: undefined });
}

export function SetupWizard({ initialMode }: { initialMode?: Mode }) {
  const st = useStore();
  const [info, setInfo] = useState<SetupInfo>();
  const [stage, setStage] = useState<Stage>(initialMode ? "plan" : "choose");
  const [mode, setMode] = useState<Mode>(initialMode ?? "install");
  const [opts, setOpts] = useState<SetupOptions>({ workerUser: "claude", workspaceRoot: "/srv/ai-workspace", authVolume: "claude-home", approvals: [], aur: {}, deleteAccount: false, deleteData: false, imageUrl: "", imageSha256: "" });
  const [plan, setPlan] = useState<ProvisionPlan>();
  const [privileged, setPrivileged] = useState(false);
  const [busy, setBusy] = useState(false);
  const [progress, setProgress] = useState<Record<string, StepStatus>>({});
  const [log, setLog] = useState<string[]>([]);
  const [result, setResult] = useState<ProvisionResult>();
  const [aurBuild, setAurBuild] = useState<AURBuild>();

  useEffect(() => {
    api.SetupInfo().then((i) => {
      setInfo(i);
      setOpts((o) => ({ ...o, ...i.defaults }));
    }).catch((e) => st.fail("Setup is unavailable", e));
  }, []);

  useBackendEvent<ProvisionMessage>("setup:progress", (m) => {
    if (m.type === "step" && m.step) setProgress((p) => ({ ...p, [m.step!.id]: m.step! }));
    if (m.type === "log" && m.line) setLog((l) => [...l.slice(-300), m.line!]);
    if (m.type === "error" && m.error) setLog((l) => [...l, "error: " + m.error]);
  });

  const loadPlan = async (priv: boolean, o = opts) => {
    setBusy(true);
    try {
      setPlan(await api.SetupPlan(mode === "validate" ? "repair" : mode, priv, o));
      setPrivileged(priv);
      setStage("plan");
    } catch (e) {
      st.fail("Planning failed", e);
    } finally {
      setBusy(false);
    }
  };

  const approvals = useMemo(() => [...new Set((plan?.steps ?? []).filter((s) => s.approval && s.action !== "none" && s.action !== "adopt").map((s) => s.approval!))], [plan]);
  const unknown = (plan?.steps ?? []).some((s) => s.action === "unknown");
  const toggle = (a: string, on: boolean) => setOpts((o) => ({ ...o, approvals: on ? [...o.approvals, a] : o.approvals.filter((x) => x !== a) }));

  const buildAUR = async (step: PlannedStep) => {
    setBusy(true);
    try {
      setAurBuild(await api.SetupBuildAUR(step.id.slice(4)));
    } catch (e) {
      st.fail("AUR build failed", e);
    } finally {
      setBusy(false);
    }
  };

  const apply = async () => {
    setBusy(true);
    setStage("apply");
    setProgress({});
    setLog([]);
    try {
      const r = await api.SetupApply(mode, opts);
      setResult(r);
      setStage("done");
      await st.refreshEnvs();
      if (r.ok && mode !== "uninstall") st.toast("success", "Sandbox ready", "You can now create a workspace.");
    } catch (e) {
      st.fail("Setup did not complete", e);
      setStage("plan");
    } finally {
      setBusy(false);
    }
  };

  const unavailable = info && !info.available;
  return (
    <Dialog open onOpenChange={(o) => !o && !busy && close()}>
      <DialogContent title={stage === "choose" ? "Set up Agent Workspace" : `Setup — ${mode}`} description="Agents run in an isolated sandbox under a dedicated account; nothing changes without your approval." wide>
        {stage === "choose" && (
          <div className="space-y-4">
            {unavailable && <div className="flex gap-2 rounded-md border border-warning/50 bg-warning/5 p-3 text-[12.5px]"><AlertIcon className="mt-0.5 size-4 shrink-0 text-warning" />{info!.reason}</div>}
            <div className="grid grid-cols-3 gap-3">
              {([
                ["install", Sparkles, "Automatic setup", "Create the worker account, rootless Docker, shared workspace and worker service."],
                ["adopt", Wrench, "Use my existing sandbox", "Adopt an existing account, daemon and workspace without touching projects or logins."],
                ["remote", Server, "Remote worker", "Connect to a worker on another machine over SSH."],
              ] as const).map(([m, Icon, title, text]) => (
                <button key={m} disabled={m !== "remote" && unavailable}
                  className="rounded-md border p-3 text-left hover:bg-accent/50 disabled:opacity-50"
                  onClick={() => { if (m === "remote") st.set({ dialog: { kind: "environment" } }); else { setMode(m); void loadPlan(false); } }}>
                  <Icon className="mb-2 size-5 text-primary" />
                  <div className="font-medium">{title}</div>
                  <div className="mt-1 text-[11.5px] text-muted-foreground">{text}</div>
                </button>
              ))}
            </div>
            <details className="text-[12.5px]">
              <summary className="cursor-pointer text-muted-foreground">Advanced options</summary>
              <div className="mt-3 grid grid-cols-3 gap-3">
                <Field label="Worker account"><Input value={opts.workerUser} onChange={(e) => setOpts({ ...opts, workerUser: e.target.value })} /></Field>
                <Field label="Workspace directory"><Input value={opts.workspaceRoot} onChange={(e) => setOpts({ ...opts, workspaceRoot: e.target.value })} /></Field>
                <Field label="Authentication volume"><Input value={opts.authVolume} onChange={(e) => setOpts({ ...opts, authVolume: e.target.value })} /></Field>
              </div>
            </details>
            {busy && <div className="flex items-center gap-2 text-[12.5px] text-muted-foreground"><Spinner /> Inspecting this computer…</div>}
          </div>
        )}

        {stage === "plan" && plan && (
          <div className="space-y-3 text-[12.5px]">
            {unknown && (
              <div className="flex items-center gap-3 rounded-md border bg-muted/40 p-2.5">
                <span className="flex-1">Some parts of the worker account can only be inspected with administrator rights.</span>
                <Button size="sm" variant="outline" disabled={busy} onClick={() => loadPlan(true)}><ShieldCheck /> Inspect with authorization</Button>
              </div>
            )}
            <div className="divide-y rounded-md border">
              {plan.steps.map((s) => (
                <div key={s.id} className="px-3 py-2">
                  <div className="flex items-center gap-2">
                    <span className={cn("w-16 shrink-0 text-[11px] font-semibold uppercase", actionStyle[s.action])}>{s.action === "none" ? "ok" : s.action}</span>
                    <span className="flex-1 font-medium">{s.title}</span>
                    {s.privileged && s.action !== "none" && s.action !== "adopt" && <Badge>admin</Badge>}
                    {s.preexisting && <Badge variant="primary">existing</Badge>}
                  </div>
                  {s.changes?.map((c) => <div key={c} className="ml-[4.5rem] text-[11.5px] text-muted-foreground">• {c}</div>)}
                  {s.detail && <div className="ml-[4.5rem] text-[11.5px] text-muted-foreground">{s.detail}</div>}
                  {s.id.startsWith("aur:") && s.action === "manual" && (
                    <div className="ml-[4.5rem] mt-1.5">
                      <Button size="sm" variant="outline" disabled={busy} onClick={() => buildAUR(s)}><Hammer /> Build {s.id.slice(4)} as {info?.desktopUser}</Button>
                    </div>
                  )}
                </div>
              ))}
            </div>
            {aurBuild && (
              <div className="space-y-2 rounded-md border border-warning/50 bg-warning/5 p-3">
                <div className="font-medium">Review {aurBuild.package} (AUR, community-maintained)</div>
                <div className="font-mono text-[11px]">package sha256 {aurBuild.sha256}<br />PKGBUILD sha256 {aurBuild.pkgbuildSha256}</div>
                <details><summary className="cursor-pointer text-[11.5px]">PKGBUILD</summary><pre className="mt-1 max-h-60 overflow-auto rounded bg-muted p-2 font-mono text-[11px]">{aurBuild.pkgbuild}</pre></details>
                <Checkbox label={`Install this package (digest ${aurBuild.sha256.slice(0, 12)}…)`} checked={opts.approvals.includes("aur:" + aurBuild.package)}
                  onChange={(on) => {
                    const next = { ...opts, aur: { ...opts.aur, [aurBuild.package]: { file: aurBuild.file, sha256: aurBuild.sha256 } }, approvals: on ? [...opts.approvals, "aur:" + aurBuild.package] : opts.approvals.filter((a) => a !== "aur:" + aurBuild.package) };
                    setOpts(next);
                    if (on) void loadPlan(privileged, next);
                  }} />
              </div>
            )}
            {approvals.length > 0 && (
              <div className="space-y-1.5 rounded-md border p-3">
                <div className="font-medium">Your approval is needed for</div>
                {approvals.map((a) => <Checkbox key={a} label={approvalText[a] ?? a} checked={opts.approvals.includes(a)} onChange={(on) => toggle(a, on)} />)}
              </div>
            )}
            {mode === "uninstall" && (
              <div className="space-y-1.5 rounded-md border border-destructive/40 p-3">
                <div className="text-muted-foreground">Projects, logins and the worker account are kept unless you choose otherwise.</div>
                <Checkbox label="Also delete the worker account" checked={opts.deleteAccount} onChange={(v) => setOpts({ ...opts, deleteAccount: v })} />
                <Checkbox label="Also delete persistent data (volumes, VM disk or WSL distribution)" checked={opts.deleteData} onChange={(v) => setOpts({ ...opts, deleteData: v })} />
              </div>
            )}
            <div className="flex justify-end gap-2 border-t pt-3">
              {!initialMode && <Button variant="ghost" onClick={() => setStage("choose")}>Back</Button>}
              <Button disabled={busy} onClick={apply}>{busy && <Spinner />}{mode === "uninstall" ? "Uninstall…" : mode === "validate" ? "Validate" : "Apply…"}</Button>
            </div>
          </div>
        )}

        {(stage === "apply" || stage === "done") && (
          <div className="space-y-3 text-[12.5px]">
            <div className="divide-y rounded-md border">
              {(plan?.steps ?? []).map((s) => s.id).concat(Object.keys(progress).filter((id) => !plan?.steps.some((s) => s.id === id))).map((id) => {
                const p = progress[id];
                const title = plan?.steps.find((s) => s.id === id)?.title ?? id;
                return (
                  <div key={id} className="flex items-center gap-2 px-3 py-1.5">
                    {p?.state === "running" ? <Spinner className="text-primary" /> : p?.state === "done" || p?.state === "skipped" ? <Check className="size-3.5 text-success" /> : p ? <X className="size-3.5 text-destructive" /> : <span className="size-3.5" />}
                    <span className="flex-1">{title}</span>
                    {p?.message && <span className="max-w-[50%] truncate text-[11px] text-muted-foreground" title={p.message}>{p.message}</span>}
                  </div>
                );
              })}
            </div>
            {log.length > 0 && <pre className="max-h-40 overflow-auto rounded bg-muted p-2 font-mono text-[11px]">{log.join("\n")}</pre>}
            {result && (
              <div className="space-y-1 rounded-md border p-3">
                <div className={cn("font-medium", result.ok ? "text-success" : "text-destructive")}>{result.ok ? "Setup completed and validated" : "Setup needs attention"}</div>
                {result.checks?.map((c) => (
                  <div key={c.id} className="flex gap-2">
                    <Badge variant={c.status === "pass" ? "success" : c.status === "fail" ? "destructive" : "warning"} className="w-10 justify-center">{c.status}</Badge>
                    <span>{c.title}{c.critical && c.status === "fail" && <b className="text-destructive"> (blocks agent launch)</b>}</span>
                  </div>
                ))}
                {result.residual && result.residual.length > 0 && <div className="text-[11.5px] text-muted-foreground">Kept: {result.residual.join(", ")}</div>}
              </div>
            )}
            {stage === "done" && (
              <div className="flex justify-end gap-2">
                {!result?.ok && <Button variant="outline" onClick={() => loadPlan(privileged)}>Review plan</Button>}
                <Button onClick={() => { close(); if (result?.ok && mode !== "uninstall") st.set({ dialog: { kind: "workspace" } }); }}>{result?.ok && mode !== "uninstall" ? "Create a workspace" : "Close"}</Button>
              </div>
            )}
          </div>
        )}
      </DialogContent>
    </Dialog>
  );
}
