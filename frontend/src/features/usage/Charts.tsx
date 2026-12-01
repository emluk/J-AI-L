// Small dependency-free SVG charts themed with the application's CSS tokens.
import { useLayoutEffect, useRef, useState, type ReactNode } from "react";
import { cn } from "../../lib/utils";

export interface Series { name: string; color: string }

/** Series colours from the theme (work in all 16 themes, light and dark). */
export const palette = ["var(--primary)", "var(--success)", "var(--warning)", "var(--destructive)", "var(--muted-foreground)"];

function useWidth<T extends HTMLElement>(): [React.RefObject<T | null>, number] {
  const ref = useRef<T>(null);
  const [w, setW] = useState(600);
  useLayoutEffect(() => {
    if (!ref.current) return;
    const ro = new ResizeObserver((e) => setW(Math.max(120, Math.floor(e[0].contentRect.width))));
    ro.observe(ref.current);
    return () => ro.disconnect();
  }, []);
  return [ref, w];
}

function niceMax(v: number): number {
  if (v <= 0) return 1;
  const p = Math.pow(10, Math.floor(Math.log10(v)));
  for (const m of [1, 2, 2.5, 5, 10]) if (m * p >= v) return m * p;
  return 10 * p;
}

function Legend({ series }: { series: Series[] }) {
  return (
    <div className="flex flex-wrap gap-x-3 gap-y-1 text-[11px] text-muted-foreground">
      {series.map((s) => (
        <span key={s.name} className="flex items-center gap-1"><span className="inline-block size-2 rounded-sm" style={{ background: s.color }} />{s.name}</span>
      ))}
    </div>
  );
}

export function ChartCard({ title, subtitle, children, actions, className }: { title: string; subtitle?: ReactNode; children: ReactNode; actions?: ReactNode; className?: string }) {
  return (
    <div className={cn("flex min-w-0 flex-col gap-2 rounded-lg border bg-card p-3", className)}>
      <div className="flex items-start justify-between gap-2">
        <div>
          <div className="text-[12.5px] font-medium">{title}</div>
          {subtitle && <div className="text-[11px] text-muted-foreground">{subtitle}</div>}
        </div>
        {actions}
      </div>
      {children}
    </div>
  );
}

/** Stacked daily bars with a hover readout. */
export function StackedBars({ points, series, format, height = 160, emptyText = "No usage in this range" }: {
  points: { key: string; label: string; values: number[] }[];
  series: Series[];
  format: (v: number) => string;
  height?: number;
  emptyText?: string;
}) {
  const [ref, width] = useWidth<HTMLDivElement>();
  const [hover, setHover] = useState<number>();
  const totals = points.map((p) => p.values.reduce((a, b) => a + b, 0));
  const max = niceMax(Math.max(0, ...totals));
  const padL = 44, padB = 18, h = height, w = width;
  const plotW = w - padL, plotH = h - padB;
  const bw = points.length ? plotW / points.length : 0;
  const any = totals.some((t) => t > 0);
  const labelEvery = Math.max(1, Math.ceil(points.length / Math.max(1, Math.floor(plotW / 56))));
  const hp = hover !== undefined ? points[hover] : undefined;
  return (
    <div ref={ref} className="relative w-full">
      {series.length > 1 && <Legend series={series} />}
      <svg width={w} height={h + 8} className="mt-1 block" role="img" aria-label="Daily chart" onMouseLeave={() => setHover(undefined)}>
        <g transform="translate(0,8)">
        {[0, 0.5, 1].map((f) => (
          <g key={f}>
            <line x1={padL} x2={w} y1={plotH - f * plotH} y2={plotH - f * plotH} stroke="var(--border)" strokeDasharray={f ? "2 3" : undefined} />
            <text x={padL - 6} y={plotH - f * plotH + 3} textAnchor="end" fontSize={10} fill="var(--muted-foreground)">{format(max * f)}</text>
          </g>
        ))}
        {points.map((p, i) => {
          let y = plotH;
          return (
            <g key={p.key} onMouseEnter={() => setHover(i)}>
              <rect x={padL + i * bw} y={0} width={bw} height={plotH} fill={hover === i ? "var(--accent)" : "transparent"} />
              {p.values.map((v, j) => {
                const bh = (v / max) * plotH;
                y -= bh;
                return v > 0 ? <rect key={j} x={padL + i * bw + bw * 0.15} y={y} width={Math.max(1, bw * 0.7)} height={bh} fill={series[j]?.color ?? palette[j % palette.length]} rx={1} /> : null;
              })}
              {i % labelEvery === 0 && <text x={padL + i * bw + bw / 2} y={h - 4} textAnchor="middle" fontSize={10} fill="var(--muted-foreground)">{p.label}</text>}
            </g>
          );
        })}
        {!any && <text x={padL + plotW / 2} y={plotH / 2} textAnchor="middle" fontSize={12} fill="var(--muted-foreground)">{emptyText}</text>}
        </g>
      </svg>
      {hp && (
        <div className="pointer-events-none absolute right-1 top-0 rounded-md border bg-card px-2 py-1 text-[11px] shadow">
          <div className="font-medium">{hp.label}</div>
          {series.map((s, j) => hp.values[j] > 0 && <div key={s.name} className="flex justify-between gap-3"><span style={{ color: s.color }}>{s.name}</span><span className="tabular-nums">{format(hp.values[j])}</span></div>)}
          {series.length > 1 && <div className="flex justify-between gap-3 border-t pt-0.5"><span>Total</span><span className="tabular-nums">{format(totals[hover!])}</span></div>}
        </div>
      )}
    </div>
  );
}

/** Line chart (cumulative cost, ratios). Values may be null (gap). */
export function LineChart({ points, format, height = 160, max: fixedMax, reference, color = "var(--primary)" }: {
  points: { key: string; label: string; value: number | null }[];
  format: (v: number) => string;
  height?: number;
  max?: number;
  reference?: { value: number; label: string };
  color?: string;
}) {
  const [ref, width] = useWidth<HTMLDivElement>();
  const [hover, setHover] = useState<number>();
  const vals = points.map((p) => p.value ?? 0);
  const max = fixedMax ?? niceMax(Math.max(0, ...vals, reference?.value ?? 0));
  const padL = 44, padB = 18, h = height, w = width;
  const plotW = w - padL, plotH = h - padB;
  const x = (i: number) => padL + (points.length > 1 ? (i / (points.length - 1)) * plotW : plotW / 2);
  const y = (v: number) => plotH - (v / max) * plotH;
  let d = "";
  points.forEach((p, i) => { if (p.value !== null) d += `${d && points[i - 1]?.value !== null ? "L" : "M"}${x(i)},${y(p.value)}`; });
  const labelEvery = Math.max(1, Math.ceil(points.length / Math.max(1, Math.floor(plotW / 56))));
  const hp = hover !== undefined ? points[hover] : undefined;
  return (
    <div ref={ref} className="relative w-full">
      <svg width={w} height={h + 8} className="block" role="img" aria-label="Line chart"
        onMouseMove={(e) => { const r = (e.currentTarget as SVGSVGElement).getBoundingClientRect(); const i = Math.round(((e.clientX - r.left - padL) / plotW) * (points.length - 1)); setHover(i >= 0 && i < points.length ? i : undefined); }}
        onMouseLeave={() => setHover(undefined)}>
        <g transform="translate(0,8)">
        {[0, 0.5, 1].map((f) => (
          <g key={f}>
            <line x1={padL} x2={w} y1={plotH - f * plotH} y2={plotH - f * plotH} stroke="var(--border)" strokeDasharray={f ? "2 3" : undefined} />
            <text x={padL - 6} y={plotH - f * plotH + 3} textAnchor="end" fontSize={10} fill="var(--muted-foreground)">{format(max * f)}</text>
          </g>
        ))}
        {reference && reference.value <= max && (
          <g>
            <line x1={padL} x2={w} y1={y(reference.value)} y2={y(reference.value)} stroke="var(--warning)" strokeDasharray="4 3" />
            <text x={w - 4} y={y(reference.value) - 4} textAnchor="end" fontSize={10} fill="var(--warning)">{reference.label}</text>
          </g>
        )}
        <path d={d} fill="none" stroke={color} strokeWidth={2} strokeLinejoin="round" />
        {hp && hp.value !== null && <circle cx={x(hover!)} cy={y(hp.value)} r={3.5} fill={color} />}
        {points.map((p, i) => i % labelEvery === 0 && <text key={p.key} x={x(i)} y={h - 4} textAnchor="middle" fontSize={10} fill="var(--muted-foreground)">{p.label}</text>)}
        </g>
      </svg>
      {hp && (
        <div className="pointer-events-none absolute right-1 top-0 rounded-md border bg-card px-2 py-1 text-[11px] shadow">
          <span className="font-medium">{hp.label}</span>: <span className="tabular-nums">{hp.value === null ? "no data" : format(hp.value)}</span>
        </div>
      )}
    </div>
  );
}

/** Ranked horizontal bars (usage by agent, model, workspace). */
export function BarList({ items, format, secondary, onSelect, empty = "No usage" }: {
  items: { key: string; label: string; value: number; hint?: string }[];
  format: (v: number) => string;
  secondary?: (key: string) => ReactNode;
  onSelect?: (key: string) => void;
  empty?: string;
}) {
  const max = Math.max(1, ...items.map((i) => i.value));
  if (!items.length) return <div className="py-6 text-center text-[12px] text-muted-foreground">{empty}</div>;
  return (
    <div className="flex flex-col gap-1.5">
      {items.map((it) => (
        <button key={it.key} type="button" disabled={!onSelect} onClick={() => onSelect?.(it.key)} title={it.hint}
          className={cn("group relative flex items-center gap-2 rounded px-1.5 py-1 text-left text-[12px]", onSelect && "hover:bg-accent")}>
          <div className="absolute inset-y-0.5 left-0 rounded bg-primary/15" style={{ width: `${(it.value / max) * 100}%` }} />
          <span className="relative min-w-0 flex-1 truncate">{it.label}</span>
          {secondary && <span className="relative shrink-0 text-[11px] text-muted-foreground">{secondary(it.key)}</span>}
          <span className="relative shrink-0 tabular-nums font-medium">{format(it.value)}</span>
        </button>
      ))}
    </div>
  );
}

/** Proportional bar of token categories. */
export function Distribution({ parts, format }: { parts: { name: string; value: number; color: string }[]; format: (v: number) => string }) {
  const total = parts.reduce((a, p) => a + p.value, 0);
  return (
    <div className="flex flex-col gap-2">
      <div className="flex h-3 w-full overflow-hidden rounded-full bg-muted">
        {total > 0 && parts.map((p) => p.value > 0 && <div key={p.name} style={{ width: `${(p.value / total) * 100}%`, background: p.color }} title={`${p.name}: ${format(p.value)}`} />)}
      </div>
      <div className="grid grid-cols-2 gap-x-4 gap-y-1 text-[11.5px]">
        {parts.map((p) => (
          <div key={p.name} className="flex items-center justify-between gap-2">
            <span className="flex items-center gap-1.5 text-muted-foreground"><span className="inline-block size-2 rounded-sm" style={{ background: p.color }} />{p.name}</span>
            <span className="tabular-nums">{format(p.value)}{total > 0 && <span className="ml-1 text-muted-foreground">{((p.value / total) * 100).toFixed(0)}%</span>}</span>
          </div>
        ))}
      </div>
    </div>
  );
}
