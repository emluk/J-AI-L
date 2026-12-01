import { api } from "../../api/backend";
import { useStore } from "../../stores/app";
import { useUsageLoad } from "./UsageDashboard";
import { fmtMoney, fmtTokens, modelName } from "./format";

/** Compact live usage line, e.g. "Opus 5.5 · 2.4M tokens · $1.82 API equivalent". */
export function LiveUsage({ sessionId }: { sessionId: string }) {
  const enabled = useStore((s) => s.usageSettings?.liveIndicator ?? true);
  const [u] = useUsageLoad(async () => (enabled ? api.SessionUsage(sessionId) : undefined), [sessionId, enabled]);
  if (!enabled || !u || !u.records) return null;
  const api_ = u.authType === "api";
  const cost = u.unpriced === u.records ? "price unavailable" : `${fmtMoney(u.costNanos, u.currency)}${u.unpriced ? "+" : ""} ${api_ ? "est. API cost" : "API equivalent"}`;
  const tip = api_
    ? "Estimated cost of this conversation at the configured API rates (not a provider invoice)."
    : "Hypothetical: what this conversation would cost at the configured API rates. Subscription usage is not billed per token.";
  return (
    <button type="button" className="min-w-0 truncate whitespace-nowrap text-[11px] text-muted-foreground hover:text-foreground" title={`${tip}\n${u.records} requests · ${u.inputTokens.toLocaleString()} input · ${u.outputTokens.toLocaleString()} output · ${u.cacheReadTokens.toLocaleString()} cache read · ${u.cacheWriteTokens.toLocaleString()} cache write tokens`}
      onClick={() => useStore.getState().set({ rightTab: "usage", showRight: true })}>
      {modelName(u.model)} · {fmtTokens(u.totalTokens)} tokens · {cost}
    </button>
  );
}
