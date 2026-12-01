// Reconstructs a conversation from the normalized event stream. Used for both
// live streaming and for rebuilding history from stored events.
import type { AgentEvent, SessionOptions } from "../../api/types";

export type Item =
  | { kind: "user"; id: string; text: string; attachments?: string[]; remote?: boolean; ts: string }
  | { kind: "assistant"; id: string; text: string; streaming: boolean; ts: string }
  | { kind: "tool"; id: string; name: string; input: any; output?: string; error?: string; status: "running" | "done" | "failed"; durationMs?: number; startedAt: string; parentId?: string; truncated?: boolean }
  | { kind: "permission"; id: string; toolName: string; input: any; reason?: string; decision?: string; ts: string }
  | { kind: "notice"; id: string; level: "info" | "error" | "warn"; text: string; detail?: string; code?: string; ts: string }
  | { kind: "files"; id: string; changes: { path: string; type: string }[]; ts: string };

export interface Usage {
  contextTokens: number;
  contextWindow: number;
  costUsd: number;
  inputTokens: number;
  outputTokens: number;
}

export interface Transcript {
  items: Item[];
  index: Record<string, number>; // item id -> position
  busy: boolean;
  usage: Usage;
  model?: string;
  /** What the running agent offers (models, effort levels, modes). */
  options?: SessionOptions;
  pendingPermissions: string[];
  lastSeq: number;
}

export const emptyTranscript = (): Transcript => ({
  items: [], index: {}, busy: false, pendingPermissions: [], lastSeq: 0,
  usage: { contextTokens: 0, contextWindow: 0, costUsd: 0, inputTokens: 0, outputTokens: 0 },
});

function upsert(t: Transcript, item: Item, merge?: (prev: Item) => Item): Transcript {
  const pos = t.index[item.id];
  if (pos === undefined) {
    return { ...t, items: [...t.items, item], index: { ...t.index, [item.id]: t.items.length } };
  }
  const items = t.items.slice();
  items[pos] = merge ? merge(items[pos]) : item;
  return { ...t, items };
}

/** Applies one event; returns the same object when nothing changed. */
export function reduce(t: Transcript, e: AgentEvent): Transcript {
  if (e.seq && e.seq <= t.lastSeq && e.type !== "assistant.message.delta") return t;
  const p = e.payload ?? {};
  let next = t;
  switch (e.type) {
    case "session.started":
    case "session.resumed":
      next = { ...t, model: p.model || t.model };
      if (e.type === "session.resumed") {
        next = upsert(next, { kind: "notice", id: e.id, level: "info", text: "Session resumed", ts: e.ts });
      }
      break;
    case "user.message":
      next = upsert({ ...t, busy: true }, { kind: "user", id: e.id, text: p.text ?? "", attachments: p.attachments, remote: p.origin === "remote", ts: e.ts });
      break;
    case "session.options":
      next = { ...t, options: p as SessionOptions };
      break;
    case "assistant.message.delta": {
      const id = "a:" + p.messageId;
      next = upsert(t, { kind: "assistant", id, text: p.text ?? "", streaming: true, ts: e.ts }, (prev) =>
        prev.kind === "assistant" && prev.streaming ? { ...prev, text: prev.text + (p.text ?? "") } : prev,
      );
      break;
    }
    case "assistant.message.completed": {
      const id = "a:" + p.messageId;
      next = upsert(t, { kind: "assistant", id, text: p.text ?? "", streaming: false, ts: e.ts }, (prev) => ({ ...(prev as any), text: p.text ?? "", streaming: false }));
      break;
    }
    case "tool.started":
      next = upsert(t, { kind: "tool", id: "t:" + p.toolId, name: p.name ?? "tool", input: p.input, status: "running", startedAt: e.ts, parentId: p.parentId });
      break;
    case "tool.output":
      next = upsert(t, { kind: "tool", id: "t:" + p.toolId, name: p.name ?? "tool", input: undefined, status: "running", startedAt: e.ts }, (prev) =>
        prev.kind === "tool" ? { ...prev, output: (prev.output ?? "") + (p.output ?? "") } : prev,
      );
      break;
    case "tool.completed":
    case "tool.failed": {
      const failed = e.type === "tool.failed";
      next = upsert(t, { kind: "tool", id: "t:" + p.toolId, name: p.name ?? "tool", input: undefined, status: failed ? "failed" : "done", output: p.output, error: p.error, durationMs: p.durationMs, startedAt: e.ts, truncated: p.truncated }, (prev) =>
        prev.kind === "tool" ? { ...prev, status: failed ? "failed" : "done", output: p.output ?? prev.output, error: p.error, durationMs: p.durationMs, truncated: p.truncated } : prev,
      );
      break;
    }
    case "permission.requested":
      next = upsert({ ...t, pendingPermissions: [...t.pendingPermissions, p.requestId] }, { kind: "permission", id: "p:" + p.requestId, toolName: p.toolName, input: p.input, reason: p.reason, ts: e.ts });
      break;
    case "permission.resolved":
      next = upsert({ ...t, pendingPermissions: t.pendingPermissions.filter((r) => r !== p.requestId) }, { kind: "permission", id: "p:" + p.requestId, toolName: p.toolName ?? "", input: undefined, decision: p.decision, ts: e.ts }, (prev) => ({ ...(prev as any), decision: p.decision }));
      break;
    case "file.created":
    case "file.modified":
    case "file.deleted": {
      const type = e.type.split(".")[1];
      const last = t.items[t.items.length - 1];
      if (last && last.kind === "files") {
        const items = t.items.slice();
        items[items.length - 1] = { ...last, changes: [...last.changes.filter((c) => c.path !== p.path), { path: p.path, type }] };
        next = { ...t, items };
      } else {
        next = upsert(t, { kind: "files", id: "f:" + e.id, changes: [{ path: p.path, type }], ts: e.ts });
      }
      break;
    }
    case "usage.updated":
      if (p.parentToolUseId) break; // subagent requests do not describe this conversation's context
      next = {
        ...t,
        usage: p.cumulative
          ? { ...t.usage, costUsd: t.usage.costUsd + (p.costUsd ?? 0), contextWindow: p.contextWindow || t.usage.contextWindow }
          : { ...t.usage, contextTokens: p.contextTokens || t.usage.contextTokens, inputTokens: t.usage.inputTokens + (p.inputTokens ?? 0), outputTokens: t.usage.outputTokens + (p.outputTokens ?? 0) },
      };
      break;
    case "session.completed": {
      // Finalize any message still marked as streaming.
      const items = t.items.map((it) => (it.kind === "assistant" && it.streaming ? { ...it, streaming: false } : it));
      next = { ...t, items, busy: false, pendingPermissions: [] };
      if (p.reason === "turn" && p.subtype && p.subtype !== "success") {
        next = upsert(next, { kind: "notice", id: e.id, level: "warn", text: `Turn ended: ${p.subtype.replace(/_/g, " ")}`, ts: e.ts });
      }
      if (p.reason === "exited") {
        next = upsert(next, { kind: "notice", id: e.id, level: "info", text: "Agent process stopped. Sending a prompt resumes the session.", ts: e.ts });
      }
      break;
    }
    case "session.failed":
      next = upsert({ ...t, busy: false }, {
        kind: "notice", id: e.id, level: "error", ts: e.ts, code: p.kind,
        text: p.kind === "auth" ? "Authentication required — open Settings → Authentication to log in." : `Agent failure: ${p.message ?? "unknown error"}`,
        detail: p.detail,
      });
      break;
    case "error":
      next = upsert(t, { kind: "notice", id: e.id, level: "error", text: p.message ?? "Error", detail: p.detail, code: p.code, ts: e.ts });
      break;
    default:
      return t;
  }
  if (e.seq && e.type !== "assistant.message.delta") next = { ...next, lastSeq: Math.max(next.lastSeq, e.seq) };
  return next;
}

export function build(events: AgentEvent[]): Transcript {
  return events.reduce(reduce, emptyTranscript());
}
