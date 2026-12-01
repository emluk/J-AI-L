import { useEffect, useState } from "react";
import { Download, Pencil, Plus, RefreshCw, RotateCcw, Trash, Upload } from "lucide-react";
import { api } from "../../api/backend";
import { useStore } from "../../stores/app";
import type { PriceEntry, PricingInfo } from "../../api/types";
import { Badge, Button, Field, Input, Spinner } from "../../components/ui";
import { modelName } from "./format";

const rateFields: [keyof PriceEntry, string][] = [["input", "Input"], ["output", "Output"], ["cacheRead", "Cache read"], ["cacheWrite5m", "Cache write 5m"], ["cacheWrite1h", "Cache write 1h"]];

function EntryForm({ initial, onSave, onCancel }: { initial?: PriceEntry; onSave: (e: PriceEntry) => void; onCancel: () => void }) {
  const [e, setE] = useState<PriceEntry>(initial ? { ...initial, custom: undefined } : { provider: "anthropic", model: "", input: "", output: "", source: "custom" });
  const set = (k: keyof PriceEntry, v: string) => setE({ ...e, [k]: v.trim() || undefined });
  return (
    <div className="grid grid-cols-2 gap-3 rounded-lg border bg-card p-3 md:grid-cols-6">
      <Field label="Provider"><Input value={e.provider} disabled={!!initial} onChange={(x) => setE({ ...e, provider: x.target.value.trim().toLowerCase() })} /></Field>
      <Field label="Model id"><Input className="font-mono text-xs" value={e.model} disabled={!!initial} onChange={(x) => setE({ ...e, model: x.target.value.trim() })} /></Field>
      <Field label="Effective from" hint="Empty = always"><Input type="date" value={e.effectiveFrom ?? ""} onChange={(x) => set("effectiveFrom", x.target.value)} /></Field>
      {rateFields.map(([k, label]) => (
        <Field key={k} label={`${label} / MTok`}><Input inputMode="decimal" value={(e[k] as string) ?? ""} onChange={(x) => set(k, x.target.value)} /></Field>
      ))}
      <Field label="Source / note"><Input value={e.source ?? ""} onChange={(x) => set("source", x.target.value)} /></Field>
      <div className="col-span-full flex items-center justify-between gap-2">
        <span className="text-[11px] text-muted-foreground">Prices in USD per million tokens. Tiers, fast-mode and regional rates of the default entry are kept only when editing via an imported file.</span>
        <div className="flex gap-2">
          <Button variant="ghost" size="sm" onClick={onCancel}>Cancel</Button>
          <Button size="sm" onClick={() => onSave({ ...e, tiers: initial?.tiers, variants: initial?.variants, multipliers: initial?.multipliers, aliases: initial?.aliases })}>Save price</Button>
        </div>
      </div>
    </div>
  );
}

export function PricingPanel() {
  const st = useStore();
  const [info, setInfo] = useState<PricingInfo>();
  const [editing, setEditing] = useState<PriceEntry | "new">();
  const [q, setQ] = useState("");
  useEffect(() => { api.ListModelPricing().then(setInfo).catch((e) => st.fail("Loading pricing failed", e)); }, []);
  const wrap = async (fn: () => Promise<PricingInfo | null | void>, ok?: string) => {
    try { const r = await fn(); if (r) setInfo(r); if (ok) st.toast("success", ok); } catch (e) { st.fail("Pricing update failed", e); }
  };
  if (!info) return <Spinner />;
  const list = info.entries.filter((e) => !q || (e.provider + " " + e.model + " " + modelName(e.model)).toLowerCase().includes(q.toLowerCase()));
  const changed = info.version !== info.defaultVersion;
  return (
    <div className="flex flex-col gap-3">
      <div className="flex flex-wrap items-center gap-2">
        <Badge variant={changed ? "warning" : "default"}>Pricing {info.version}</Badge>
        <Input className="h-7 w-56 text-xs" placeholder="Filter models" value={q} onChange={(e) => setQ(e.target.value)} />
        <div className="flex-1" />
        <Button size="sm" variant="outline" onClick={() => setEditing("new")}><Plus />Add model</Button>
        <Button size="sm" variant="outline" onClick={() => wrap(() => api.ImportModelPricing(), "Pricing imported")}><Upload />Import…</Button>
        <Button size="sm" variant="outline" onClick={() => wrap(async () => { const p = await api.ExportModelPricing(); if (p) st.toast("success", "Pricing exported", p); })}><Download />Export…</Button>
        <Button size="sm" variant="outline" disabled={!changed} onClick={() => wrap(() => api.ResetModelPricing(), "Default pricing restored")}><RotateCcw />Restore defaults</Button>
        <Button size="sm" onClick={() => wrap(async () => { const n = await api.RecalculateUsageCosts(); st.toast("success", `Recalculated ${n.toLocaleString()} records`); })}><RefreshCw />Recalculate history</Button>
      </div>
      <p className="text-[11.5px] text-muted-foreground">
        Price changes apply to newly collected usage. Stored costs keep the pricing they were calculated with until you choose “Recalculate history”.
        Models without a price are shown as “unavailable”, never as free. Pricing is never downloaded automatically.
      </p>
      {editing && <EntryForm initial={editing === "new" ? undefined : editing} onCancel={() => setEditing(undefined)}
        onSave={(e) => wrap(async () => { const r = await api.SaveModelPricing(e); setEditing(undefined); return r; }, "Price saved")} />}
      <div className="overflow-x-auto rounded-lg border">
        <table className="w-full text-[12px]">
          <thead className="bg-muted/50 text-left text-[11px] text-muted-foreground">
            <tr>
              <th className="px-2 py-1.5">Model</th><th className="px-2 py-1.5">Provider</th>
              {rateFields.map(([k, l]) => <th key={k} className="px-2 py-1.5 text-right">{l}</th>)}
              <th className="px-2 py-1.5">Rules</th><th className="px-2 py-1.5">Source</th><th />
            </tr>
          </thead>
          <tbody>
            {list.map((e) => (
              <tr key={e.provider + e.model + (e.effectiveFrom ?? "")} className="border-t align-top hover:bg-accent/40">
                <td className="px-2 py-1"><div className="font-medium">{modelName(e.model)}</div><div className="font-mono text-[10.5px] text-muted-foreground">{e.model}{e.effectiveFrom ? ` · from ${e.effectiveFrom}` : ""}</div></td>
                <td className="px-2 py-1">{e.provider}</td>
                {rateFields.map(([k]) => <td key={k} className="px-2 py-1 text-right tabular-nums">{(e[k] as string) ? `$${e[k]}` : <span className="text-muted-foreground">–</span>}</td>)}
                <td className="px-2 py-1 text-[11px] text-muted-foreground">
                  {e.tiers?.map((t) => <div key={t.abovePromptTokens}>&gt;{(t.abovePromptTokens / 1000).toFixed(0)}k prompt: ${t.input}/${t.output}</div>)}
                  {e.variants?.map((v) => <div key={JSON.stringify(v.match)}>{Object.values(v.match).join(", ")}: ${v.input}/${v.output}</div>)}
                  {e.multipliers?.map((m) => <div key={JSON.stringify(m.match)}>{Object.entries(m.match).map(([a, b]) => `${a}=${b}`).join(", ")}: ×{m.factor}</div>)}
                </td>
                <td className="max-w-60 px-2 py-1 text-[11px] text-muted-foreground" title={e.note}>
                  {e.custom ? <Badge variant="primary">custom</Badge> : e.source === "assumption" ? <Badge variant="warning">assumed</Badge> : null} {e.note ?? (e.source && e.source !== "assumption" ? e.source.replace(/^https?:\/\//, "") : "")}
                </td>
                <td className="whitespace-nowrap px-2 py-1 text-right">
                  <Button variant="ghost" size="icon-sm" title="Override price" onClick={() => setEditing(e)}><Pencil /></Button>
                  {e.custom && <Button variant="ghost" size="icon-sm" title="Remove custom price" onClick={() => wrap(() => api.DeleteModelPricing(e.provider, e.model, e.effectiveFrom ?? ""))}><Trash /></Button>}
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>
    </div>
  );
}
