import { describe, expect, it } from "vitest";
import { cacheRatio, costLabel, dayKeys, fmtMoney, fmtTokens, modelName, rangeBounds } from "./format";

describe("usage formatting", () => {
  it("formats tokens compactly and never shows unknown as zero", () => {
    expect(fmtTokens(2_400_000)).toBe("2.4M");
    expect(fmtTokens(812_000)).toBe("812k");
    expect(fmtTokens(950)).toBe("950");
    expect(fmtTokens(null)).toBe("unknown");
  });
  it("formats money from nano-units and marks missing prices", () => {
    expect(fmtMoney(1_825_000_000, "USD")).toMatch(/1\.83/);
    expect(fmtMoney(null)).toBe("unavailable");
  });
  it("names models", () => {
    expect(modelName("claude-opus-5-5")).toBe("Opus 5.5");
    expect(modelName("claude-sonnet-4-5-20250929")).toBe("Sonnet 4.5");
    expect(modelName("claude-opus-4-20250514")).toBe("Opus 4");
    expect(modelName("gpt-5.3-codex")).toBe("GPT-5.3 Codex");
    expect(modelName("my-local")).toBe("my-local");
  });
  it("labels costs by authentication", () => {
    expect(costLabel("subscription")).toBe("API equivalent");
    expect(costLabel("api")).toBe("estimated API cost");
  });
  it("computes the cache hit ratio over all input", () => {
    expect(cacheRatio({ inputTokens: 10, cacheReadTokens: 80, cacheWriteTokens: 10 })).toBeCloseTo(0.8);
    expect(cacheRatio({ inputTokens: 0, cacheReadTokens: 0, cacheWriteTokens: 0 })).toBeNaN();
  });
  it("resolves time ranges in local time", () => {
    const now = new Date(2026, 10, 30, 15, 0);
    expect(rangeBounds("today", now).from).toBe(new Date(2026, 10, 30).getTime());
    expect(rangeBounds("7d", now).from).toBe(new Date(2026, 10, 24).getTime());
    const prev = rangeBounds("prevMonth", now);
    expect([prev.from, prev.to]).toEqual([new Date(2026, 9, 1).getTime(), new Date(2026, 10, 1).getTime()]);
    const c = rangeBounds("custom", now, { from: "2026-11-01", to: "2026-11-02" });
    expect(c.to - c.from).toBe(2 * 86400000);
    expect(rangeBounds("all", now)).toEqual({ from: 0, to: 0 });
  });
  it("lists days without gaps", () => {
    const k = dayKeys(new Date(2026, 1, 27).getTime(), new Date(2026, 2, 2).getTime());
    expect(k).toEqual(["2026-02-27", "2026-02-28", "2026-03-01"]);
  });
});
