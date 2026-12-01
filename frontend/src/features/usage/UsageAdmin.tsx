import { useEffect, useState } from "react";
import { Archive, Download, FolderPlus, HardDriveDownload, Import, Trash, X } from "lucide-react";
import { api } from "../../api/backend";
import { useStore } from "../../stores/app";
import { useBackendEvent } from "../../hooks/useBackendEvent";
import type { CollectorStatus, ImportProgress, UsageDeleteScope, UsageDiagnostics, UsageFilter, UsageSettings } from "../../api/types";
import { AlertIcon, Badge, Button, Checkbox, Field, Input, Select, SectionHeader, Spinner } from "../../components/ui";
import { formatBytes } from "../../lib/utils";
import type { Facets } from "./UsageDashboard";
import { agentName, fmtDate, fmtTokens } from "./format";

function Section({ title, children }: { title: string; children: React.ReactNode }) {
  return (
    <section className="flex flex-col gap-2 rounded-lg border bg-card p-3">
      <h3 className="text-[13px] font-medium">{title}</h3>
      {children}
    </section>
  );
}

export function DataPanel({ filter, facets }: { filter: UsageFilter; facets: Facets }) {
  const st = useStore();
  const [src, setSrc] = useState({ host: true, containers: true });
  const [job, setJob] = useState<ImportProgress>();
  const [del, setDel] = useState<UsageDeleteScope>({ all: false, from: 0, to: 0, workspaceId: "", agent: "", environment: "", allowReimport: false });
  const [range, setRange] = useState({ from: "", to: "" });
  useBackendEvent<ImportProgress>("usage:import", (p) => setJob(p));
  useEffect(() => { api.ListUsageImports().then((l) => setJob(l.sort((a, b) => b.started - a.started)[0])).catch(() => {}); }, []);
  const start = async (directory: boolean) => {
    try {
      const id = await api.StartUsageImport({ host: !directory && src.host, containers: !directory && src.containers, directory });
      setJob({ id, state: "running", phase: "starting", filesDone: 0, filesTotal: 0, imported: 0, updated: 0, duplicates: 0, skipped: 0, invalid: 0, errors: 0, started: Date.now() });
    } catch (e) { st.fail("Import could not start", e); }
  };
  const parse = (s: string, end = false) => { if (!s) return 0; const [y, m, d] = s.split("-").map(Number); return new Date(y, m - 1, d + (end ? 1 : 0)).getTime(); };
  const doDelete = async (scope: UsageDeleteScope) => {
    try { const n = await api.DeleteUsage(scope); st.toast("success", `Deleted ${n.toLocaleString()} records`); } catch (e) { st.fail("Deleting usage failed", e); }
  };
  const pct = job && job.filesTotal ? Math.round((job.filesDone / job.filesTotal) * 100) : 0;
  return (
    <div className="grid max-w-5xl grid-cols-1 gap-3 lg:grid-cols-2">
      <Section title="Import historical usage">
        <p className="text-[12px] text-muted-foreground">Reads token counts from existing agent session records. Source files are never changed; importing again only adds what is new.</p>
        <Checkbox label="Agents installed on this computer" hint="Claude Code (~/.claude) and Codex CLI (~/.codex)" checked={src.host} onChange={(host) => setSrc({ ...src, host })} />
        <Checkbox label="J-AI-L containers and agent volumes" hint="All connected workers, including volumes of deleted workspaces" checked={src.containers} onChange={(containers) => setSrc({ ...src, containers })} />
        <div className="flex gap-2">
          <Button size="sm" disabled={job?.state === "running" || (!src.host && !src.containers)} onClick={() => start(false)}><Import />Import</Button>
          <Button size="sm" variant="outline" disabled={job?.state === "running"} onClick={() => start(true)}><FolderPlus />Import a directory…</Button>
        </div>
        {job && (
          <div className="rounded-md border bg-muted/30 p-2 text-[12px]">
            <div className="flex items-center gap-2">
              {job.state === "running" ? <Spinner /> : <Badge variant={job.state === "done" ? "success" : job.state === "failed" ? "destructive" : "warning"}>{job.state}</Badge>}
              <span className="flex-1 truncate">{job.state === "running" ? `${job.phase} · ${job.filesDone}/${job.filesTotal} files` : `Finished ${fmtDate(job.finished ?? 0, true)}`}</span>
              {job.state === "running" && <Button size="sm" variant="ghost" onClick={() => api.CancelUsageImport(job.id).catch((e) => st.fail("Cancel failed", e))}><X />Cancel</Button>}
            </div>
            {job.state === "running" && <div className="mt-1.5 h-1.5 overflow-hidden rounded-full bg-muted"><div className="h-full bg-primary" style={{ width: `${pct}%` }} /></div>}
            <div className="mt-1.5 grid grid-cols-5 gap-1 text-[11px] text-muted-foreground">
              <span>{job.imported.toLocaleString()} imported</span><span>{job.duplicates.toLocaleString()} duplicate</span>
              <span>{job.skipped.toLocaleString()} skipped</span><span>{job.invalid.toLocaleString()} invalid</span><span>{job.errors} errors</span>
            </div>
            {job.lastError && <div className="mt-1 text-[11px] text-destructive">{job.lastError}</div>}
          </div>
        )}
      </Section>
      <Section title="Export">
        <p className="text-[12px] text-muted-foreground">Exports the records matching the current dashboard filters. Unknown values are left empty, not written as zero.</p>
        <div className="flex flex-wrap gap-2">
          {(["csv", "json"] as const).map((f) => (
            <Button key={f} size="sm" variant="outline" onClick={async () => { try { const n = await api.ExportUsage(filter, f, ""); if (n) st.toast("success", `Exported ${n.toLocaleString()} records`); } catch (e) { st.fail("Export failed", e); } }}><Download />Records ({f.toUpperCase()})</Button>
          ))}
          <Button size="sm" variant="outline" onClick={async () => { try { await api.ExportUsage(filter, "csv", "day"); } catch (e) { st.fail("Export failed", e); } }}><Download />Daily report (CSV)</Button>
        </div>
      </Section>
      <Section title="Delete usage history">
        <div className="grid grid-cols-2 gap-2">
          <Field label="From"><Input type="date" value={range.from} onChange={(e) => setRange({ ...range, from: e.target.value })} /></Field>
          <Field label="To (inclusive)"><Input type="date" value={range.to} onChange={(e) => setRange({ ...range, to: e.target.value })} /></Field>
          <Field label="Workspace"><Select value={del.workspaceId || "_"} onValueChange={(v) => setDel({ ...del, workspaceId: v === "_" ? "" : v })}
            options={[{ value: "_", label: "Any" }, ...(facets.workspaces ?? []).filter((w) => w.value).map((w) => ({ value: w.value, label: w.label || w.value }))]} /></Field>
          <Field label="Agent"><Select value={del.agent || "_"} onValueChange={(v) => setDel({ ...del, agent: v === "_" ? "" : v })}
            options={[{ value: "_", label: "Any" }, ...(facets.agents ?? []).map((a) => ({ value: a.value, label: agentName(a.value) }))]} /></Field>
        </div>
        <Checkbox label="Allow re-import from existing session files" hint="Otherwise deleted usage is remembered and not collected again" checked={del.allowReimport} onChange={(allowReimport) => setDel({ ...del, allowReimport })} />
        <div className="flex flex-wrap gap-2">
          <Button size="sm" variant="destructive" disabled={!range.from && !range.to && !del.workspaceId && !del.agent}
            onClick={() => doDelete({ ...del, all: false, from: parse(range.from), to: parse(range.to, true) })}><Trash />Delete selection</Button>
          <Button size="sm" variant="outline" onClick={() => doDelete({ ...del, all: false, from: 0, to: 0, workspaceId: "", agent: "", environment: "host" })}><Trash />Delete host usage</Button>
          <Button size="sm" variant="outline" onClick={() => doDelete({ ...del, all: true, from: 0, to: 0, workspaceId: "", agent: "", environment: "" })}><Trash />Delete all</Button>
        </div>
      </Section>
      <Section title="Backup and restore">
        <p className="text-[12px] text-muted-foreground">The backup contains usage records, pricing, subscriptions, budgets and settings, but no conversation content.</p>
        <div className="flex gap-2">
          <Button size="sm" variant="outline" onClick={async () => { try { const p = await api.BackupUsage(); if (p) st.toast("success", "Backup written", p); } catch (e) { st.fail("Backup failed", e); } }}><Archive />Back up…</Button>
          <Button size="sm" variant="outline" onClick={async () => { try { await api.RestoreUsage(); st.toast("success", "Usage database restored"); } catch (e) { st.fail("Restore failed", e); } }}><HardDriveDownload />Restore…</Button>
        </div>
      </Section>
    </div>
  );
}

export function SettingsPanel({ settings, onChange }: { settings: UsageSettings; onChange: () => void }) {
  const st = useStore();
  // Older backends sent null for empty lists; never let that crash the panel.
  const norm = (v: UsageSettings): UsageSettings => ({ ...v, extraDirs: v.extraDirs ?? [], hostAuth: v.hostAuth ?? {} });
  const [s, setS] = useState(() => norm(settings));
  useEffect(() => setS(norm(settings)), [settings]);
  const save = async (next: UsageSettings) => {
    try { await api.UpdateUsageSettings(next); setS(next); onChange(); } catch (e) { st.fail("Saving settings failed", e); onChange(); }
  };
  return (
    <div className="flex max-w-3xl flex-col gap-3">
      <Section title="Collection">
        <Checkbox label="Collect agent usage" hint="Records token counts from J-AI-L conversations and agent session files. Nothing is sent anywhere." checked={s.enabled} onChange={(enabled) => save({ ...s, enabled })} />
        <Checkbox label="Include usage from agents running on the host system"
          hint="Reads usage records of Claude Code and Codex installed on this computer (outside J-AI-L containers), including past usage. Off by default. Development containers never get access to these files."
          checked={s.hostMonitoring} onChange={(hostMonitoring) => save({ ...s, hostMonitoring })} />
        <Checkbox label="Show live usage in conversations" checked={s.liveIndicator} onChange={(liveIndicator) => save({ ...s, liveIndicator })} />
        <Field label="Check session files every (seconds)">
          <Input type="number" min={15} max={3600} className="w-32" value={s.scanIntervalSec} onChange={(e) => setS({ ...s, scanIntervalSec: Number(e.target.value) })} onBlur={() => save(s)} />
        </Field>
      </Section>
      <Section title="Host agents">
        <p className="text-[12px] text-muted-foreground">Session files do not say whether a subscription or an API key was used. Choose what host usage counts as:</p>
        {["claude-code", "codex"].map((a) => (
          <div key={a} className="flex items-center gap-3 text-[12.5px]">
            <span className="w-28">{agentName(a)}</span>
            <Select className="h-7 text-xs" value={s.hostAuth[a] ?? "unknown"} onValueChange={(v) => save({ ...s, hostAuth: { ...s.hostAuth, [a]: v as any } })}
              options={[{ value: "unknown", label: "Unknown" }, { value: "subscription", label: "Subscription" }, { value: "api", label: "API key" }]} />
          </div>
        ))}
        <SectionHeader actions={<Button size="sm" variant="ghost" onClick={async () => { try { await api.AddUsageDirectory(); onChange(); } catch (e) { st.fail("Adding directory failed", e); } }}><FolderPlus />Add…</Button>}>Additional directories</SectionHeader>
        {s.extraDirs.length === 0 && <p className="px-3 text-[12px] text-muted-foreground">None. Add an agent configuration or session directory if it was not detected automatically.</p>}
        {s.extraDirs.map((d) => (
          <div key={d} className="flex items-center gap-2 px-3 font-mono text-[11.5px]">
            <span className="flex-1 truncate">{d}</span>
            <Button variant="ghost" size="icon-sm" title="Remove" onClick={() => save({ ...s, extraDirs: s.extraDirs.filter((x) => x !== d) })}><X /></Button>
          </div>
        ))}
      </Section>
      <Section title="Retention">
        <Field label="Delete usage older than (days, 0 = keep forever)">
          <Input type="number" min={0} className="w-32" value={s.retentionDays} onChange={(e) => setS({ ...s, retentionDays: Number(e.target.value) })} onBlur={() => save(s)} />
        </Field>
      </Section>
    </div>
  );
}

const statusTone: Record<CollectorStatus["status"], "success" | "warning" | "destructive" | "default"> = {
  active: "success", historical_only: "default", partial: "warning", unsupported: "warning", error: "destructive", disabled: "default", not_detected: "default",
};
const statusText: Record<CollectorStatus["status"], string> = {
  active: "Active", historical_only: "Historical import only", partial: "Partially supported", unsupported: "Unsupported version",
  error: "Collection error", disabled: "Disabled", not_detected: "Not detected",
};

function CollectorRow({ c }: { c: CollectorStatus }) {
  return (
    <tr className="border-t align-top">
      <td className="px-2 py-1.5"><div>{c.label}</div>{c.dir && <div className="font-mono text-[10.5px] text-muted-foreground">{c.dir}</div>}{c.lastError && <div className="text-[11px] text-destructive">{c.lastError}</div>}</td>
      <td className="px-2 py-1.5"><Badge variant={statusTone[c.status]}>{statusText[c.status]}</Badge></td>
      <td className="whitespace-nowrap px-2 py-1.5 text-muted-foreground">{c.lastSuccess ? fmtDate(c.lastSuccess, true) : "never"}</td>
      <td className="px-2 py-1.5 text-right tabular-nums">{c.files || "–"}{c.partialFiles ? <span className="text-muted-foreground"> ({c.partialFiles} open)</span> : null}</td>
      <td className="px-2 py-1.5 text-right tabular-nums">{c.processed.toLocaleString()}</td>
      <td className="px-2 py-1.5 text-right tabular-nums">{c.duplicates.toLocaleString()}</td>
      <td className="px-2 py-1.5 text-right tabular-nums">{c.skipped.toLocaleString()}</td>
      <td className="px-2 py-1.5 text-right tabular-nums">{c.invalid ? <span className="text-warning">{c.invalid}</span> : 0}</td>
      <td className="whitespace-nowrap px-2 py-1.5 text-muted-foreground">{c.earliest ? fmtDate(c.earliest) : "–"}</td>
    </tr>
  );
}

export function DiagnosticsPanel() {
  const [d, setD] = useState<UsageDiagnostics>();
  const version = useStore((s) => s.usageVersion);
  useEffect(() => { api.UsageDiagnostics().then(setD).catch((e) => useStore.getState().fail("Loading diagnostics failed", e)); }, [version]);
  if (!d) return <Spinner />;
  const all = [...(d.collectors ?? []).filter((c) => c.kind !== "host"), ...(d.hostRoots ?? [])];
  return (
    <div className="flex max-w-6xl flex-col gap-3">
      <div className="grid grid-cols-2 gap-2 md:grid-cols-6">
        {[["Records", d.stats.records.toLocaleString()], ["Unpriced records", d.stats.unpriced.toLocaleString()], ["Files tracked", d.stats.files.toLocaleString()],
          ["Potentially incomplete sessions", d.incompleteCount.toLocaleString()], ["Earliest usage", fmtDate(d.stats.earliest)], ["Database", formatBytes(d.stats.sizeBytes)]].map(([k, v]) => (
          <div key={k} className="rounded-lg border bg-card px-3 py-2"><div className="text-[11px] text-muted-foreground">{k}</div><div className="font-semibold tabular-nums">{v}</div></div>
        ))}
      </div>
      <Section title="Collection sources">
        <div className="overflow-x-auto">
          <table className="w-full text-[12px]">
            <thead className="text-left text-[11px] text-muted-foreground">
              <tr><th className="px-2 py-1">Source</th><th className="px-2 py-1">Status</th><th className="px-2 py-1">Last success</th><th className="px-2 py-1 text-right">Files</th>
                <th className="px-2 py-1 text-right">Processed</th><th className="px-2 py-1 text-right">Duplicates</th><th className="px-2 py-1 text-right">Skipped lines</th><th className="px-2 py-1 text-right">Invalid</th><th className="px-2 py-1">Earliest</th></tr>
            </thead>
            <tbody>{all.map((c) => <CollectorRow key={c.id} c={c} />)}</tbody>
          </table>
        </div>
        <p className="text-[11px] text-muted-foreground">Pricing {d.pricingVersion} · database {d.databasePath}</p>
      </Section>
      {d.unpricedModels.length > 0 && (
        <Section title="Models without pricing">
          {d.unpricedModels.map((g) => <div key={g.key} className="flex justify-between text-[12px]"><span className="font-mono">{g.key || "(no model reported)"}</span><span>{g.unpriced.toLocaleString()} records · {fmtTokens(g.totalTokens)} tokens</span></div>)}
        </Section>
      )}
      {d.incomplete.length > 0 && (
        <Section title="Potentially incomplete sessions">
          {d.incomplete.map((i) => <div key={i.agent + i.sessionId} className="flex gap-3 text-[12px]"><span className="w-24">{agentName(i.agent)}</span><span className="w-72 truncate font-mono text-[11px]">{i.sessionId}</span><span className="flex-1 text-muted-foreground">{i.reason}</span><span className="text-muted-foreground">{fmtDate(i.at, true)}</span></div>)}
        </Section>
      )}
      <Section title="Known limitations">
        <ul className="flex flex-col gap-1 text-[12px] text-muted-foreground">
          {d.limitations.map((l) => <li key={l} className="flex gap-1.5"><AlertIcon className="mt-0.5 size-3 shrink-0" />{l}</li>)}
        </ul>
      </Section>
    </div>
  );
}
