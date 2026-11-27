import { describe, expect, it } from "vitest";
import { build, emptyTranscript, reduce } from "./transcript";
import type { AgentEvent, EventType } from "../../api/types";

let seq = 0;
const ev = (type: EventType, payload: any): AgentEvent => ({ v: 1, id: "e" + ++seq, workspaceId: "ws", sessionId: "s", seq, ts: new Date().toISOString(), type, payload });

describe("transcript", () => {
  it("streams deltas and replaces them with the completed text", () => {
    let t = emptyTranscript();
    t = reduce(t, ev("user.message", { text: "hi" }));
    t = reduce(t, ev("assistant.message.delta", { messageId: "m1", text: "Hel" }));
    t = reduce(t, ev("assistant.message.delta", { messageId: "m1", text: "lo" }));
    expect(t.items[1]).toMatchObject({ kind: "assistant", text: "Hello", streaming: true });
    t = reduce(t, ev("assistant.message.completed", { messageId: "m1", text: "Hello!" }));
    expect(t.items).toHaveLength(2);
    expect(t.items[1]).toMatchObject({ text: "Hello!", streaming: false });
    expect(t.busy).toBe(true);
    t = reduce(t, ev("session.completed", { reason: "turn", subtype: "success" }));
    expect(t.busy).toBe(false);
  });

  it("tracks tool lifecycle and permissions", () => {
    const t = build([
      ev("tool.started", { toolId: "t1", name: "Bash", input: { command: "ls" } }),
      ev("permission.requested", { requestId: "r1", toolName: "Bash", input: { command: "ls" } }),
      ev("permission.resolved", { requestId: "r1", decision: "allow" }),
      ev("tool.completed", { toolId: "t1", output: "a\nb", durationMs: 12 }),
      ev("tool.started", { toolId: "t2", name: "Edit" }),
      ev("tool.failed", { toolId: "t2", error: "denied" }),
    ]);
    expect(t.items.map((i) => i.kind)).toEqual(["tool", "permission", "tool"]);
    expect(t.items[0]).toMatchObject({ status: "done", output: "a\nb", durationMs: 12, input: { command: "ls" } });
    expect(t.items[1]).toMatchObject({ decision: "allow" });
    expect(t.items[2]).toMatchObject({ status: "failed", error: "denied" });
    expect(t.pendingPermissions).toEqual([]);
  });

  it("ignores replayed events and groups file changes", () => {
    const a = ev("file.created", { path: "a.txt" });
    const b = ev("file.modified", { path: "b.txt" });
    let t = build([a, b]);
    t = reduce(t, a); // duplicate after reconnect
    expect(t.items).toHaveLength(1);
    expect((t.items[0] as any).changes).toHaveLength(2);
  });

  it("accumulates usage", () => {
    const t = build([
      ev("usage.updated", { contextTokens: 5000, inputTokens: 10, outputTokens: 5 }),
      ev("usage.updated", { cumulative: true, costUsd: 0.25, contextWindow: 200000 }),
      ev("usage.updated", { cumulative: true, costUsd: 0.5 }),
    ]);
    expect(t.usage).toMatchObject({ contextTokens: 5000, contextWindow: 200000, costUsd: 0.75 });
  });

  it("labels auth failures distinctly", () => {
    const t = build([ev("session.failed", { kind: "auth", message: "exit 1" })]);
    expect(t.items[0]).toMatchObject({ kind: "notice", level: "error", code: "auth" });
  });

  it("keeps the agent's model options and marks Remote Control messages", () => {
    const t = build([
      ev("session.options", { models: [{ value: "claude-opus-5", label: "Opus 5", effortLevels: ["low", "max"] }], permissionModes: ["default", "auto"], remoteControl: true }),
      ev("user.message", { text: "from the app" }),
      ev("user.message", { text: "from the phone", origin: "remote" }),
    ]);
    expect(t.options?.models[0]).toMatchObject({ label: "Opus 5", effortLevels: ["low", "max"] });
    expect(t.items.map((i: any) => i.remote)).toEqual([false, true]);
  });
});
