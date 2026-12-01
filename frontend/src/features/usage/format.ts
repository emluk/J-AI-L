import type { AuthType, UsageFilter } from "../../api/types";

/** 2.4M, 812k, 950 */
export function fmtTokens(n: number | null | undefined): string {
  if (n === null || n === undefined) return "unknown";
  const a = Math.abs(n);
  if (a >= 1e9) return (n / 1e9).toFixed(a >= 1e10 ? 0 : 1) + "B";
  if (a >= 1e6) return (n / 1e6).toFixed(a >= 1e7 ? 0 : 1) + "M";
  if (a >= 1e3) return (n / 1e3).toFixed(a >= 1e4 ? 0 : 1) + "k";
  return String(n);
}

/** Money from nano-units, e.g. 1_825_000_000 → "$1.83". */
export function fmtMoney(nanos: number | null | undefined, currency = "USD", precise = false): string {
  if (nanos === null || nanos === undefined) return "unavailable";
  const v = nanos / 1e9;
  const digits = precise || (Math.abs(v) < 1 && v !== 0) ? (Math.abs(v) < 0.01 ? 4 : 3) : 2;
  try {
    return new Intl.NumberFormat(undefined, { style: "currency", currency, minimumFractionDigits: 2, maximumFractionDigits: digits }).format(v);
  } catch {
    return `${v.toFixed(digits)} ${currency}`;
  }
}

export function fmtPct(x: number): string {
  if (!isFinite(x)) return "–";
  return (x * 100).toFixed(x < 0.1 ? 1 : 0) + "%";
}

export function fmtDate(ms: number, withTime = false): string {
  if (!ms) return "–";
  const d = new Date(ms);
  return withTime ? d.toLocaleString(undefined, { dateStyle: "medium", timeStyle: "short" }) : d.toLocaleDateString(undefined, { dateStyle: "medium" });
}

/** "claude-opus-5-5" → "Opus 5.5", "gpt-5.3-codex" → "GPT-5.3 Codex". */
export function modelName(m: string): string {
  if (!m) return "unknown model";
  const c = m.match(/^claude-(opus|sonnet|haiku|fable|mythos)-(\d+)(?:-(\d{1,2})(?!\d))?/);
  if (c) return `${c[1][0].toUpperCase()}${c[1].slice(1)} ${c[2]}${c[3] ? "." + c[3] : ""}`;
  const g = m.match(/^gpt-([\d.]+)(?:-(.+))?$/);
  if (g) return `GPT-${g[1]}${g[2] ? " " + g[2].split("-").map((p) => p[0].toUpperCase() + p.slice(1)).join(" ") : ""}`;
  return m;
}

export const agentNames: Record<string, string> = { "claude-code": "Claude Code", codex: "Codex CLI" };
export const agentName = (a: string) => agentNames[a] ?? a;
export const envNames: Record<string, string> = { container: "J-AI-L containers", host: "This computer", unknown: "Unknown" };
export const authNames: Record<AuthType | string, string> = { subscription: "Subscription", api: "API key", unknown: "Unknown" };

/** Cache hit ratio: cached input ÷ all input. */
export function cacheRatio(t: { inputTokens: number; cacheReadTokens: number; cacheWriteTokens: number }): number {
  const all = t.inputTokens + t.cacheReadTokens + t.cacheWriteTokens;
  return all ? t.cacheReadTokens / all : NaN;
}

/** Cost label that never presents API-equivalent values as charges. */
export function costLabel(auth: AuthType | undefined): string {
  return auth === "api" ? "estimated API cost" : "API equivalent";
}

export type RangeId = "today" | "7d" | "30d" | "month" | "prevMonth" | "billing" | "all" | "custom";

export const rangeLabels: Record<RangeId, string> = {
  today: "Today", "7d": "Last 7 days", "30d": "Last 30 days", month: "This month", prevMonth: "Last month",
  billing: "Current billing period", all: "All time", custom: "Custom range",
};

/** Resolves a time range in the local time zone to [from, to) unix ms. */
export function rangeBounds(id: RangeId, now = new Date(), custom?: { from: string; to: string }, billing?: { start: number; end: number }): { from: number; to: number } {
  const startOfDay = new Date(now.getFullYear(), now.getMonth(), now.getDate());
  switch (id) {
    case "today": return { from: startOfDay.getTime(), to: 0 };
    case "7d": return { from: new Date(startOfDay.getFullYear(), startOfDay.getMonth(), startOfDay.getDate() - 6).getTime(), to: 0 };
    case "30d": return { from: new Date(startOfDay.getFullYear(), startOfDay.getMonth(), startOfDay.getDate() - 29).getTime(), to: 0 };
    case "month": return { from: new Date(now.getFullYear(), now.getMonth(), 1).getTime(), to: 0 };
    case "prevMonth": return { from: new Date(now.getFullYear(), now.getMonth() - 1, 1).getTime(), to: new Date(now.getFullYear(), now.getMonth(), 1).getTime() };
    case "billing": return billing ? { from: billing.start, to: billing.end } : { from: new Date(now.getFullYear(), now.getMonth(), 1).getTime(), to: 0 };
    case "custom": {
      const parse = (s: string) => { const [y, m, d] = s.split("-").map(Number); return y ? new Date(y, m - 1, d).getTime() : 0; };
      const to = custom?.to ? parse(custom.to) + 86400000 : 0; // inclusive end day
      return { from: custom?.from ? parse(custom.from) : 0, to };
    }
    default: return { from: 0, to: 0 };
  }
}

export const emptyFilter = (): UsageFilter => ({ from: 0, to: 0, agents: [], providers: [], models: [], workspaces: [], authTypes: [], environments: [], projects: [], sessionId: "", appSessionId: "" });

/** Days of [from, to) as local YYYY-MM-DD keys, for gap-free daily charts. */
export function dayKeys(from: number, to: number, max = 400): string[] {
  const out: string[] = [];
  const d = new Date(from);
  d.setHours(0, 0, 0, 0);
  const end = to || Date.now();
  const pad = (n: number) => String(n).padStart(2, "0");
  while (d.getTime() < end && out.length < max) {
    out.push(`${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())}`);
    d.setDate(d.getDate() + 1);
  }
  return out;
}
