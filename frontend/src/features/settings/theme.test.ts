import { readFileSync } from "node:fs";
import { describe, expect, it } from "vitest";
import { THEMES, THEME_VARS } from "./theme";

// Relative luminance / contrast ratio per WCAG 2.x, for #rrggbb colours.
function lum(hex: string) {
  const c = [1, 3, 5].map((i) => parseInt(hex.slice(i, i + 2), 16) / 255).map((v) => (v <= 0.03928 ? v / 12.92 : ((v + 0.055) / 1.055) ** 2.4));
  return 0.2126 * c[0] + 0.7152 * c[1] + 0.0722 * c[2];
}
const contrast = (a: string, b: string) => { const [x, y] = [lum(a), lum(b)].sort((p, q) => q - p); return (x + 0.05) / (y + 0.05); };

describe("themes", () => {
  it("matches the ids the controller accepts", () => {
    const go = readFileSync(new URL("../../../../internal/controller/settings.go", import.meta.url), "utf8");
    const list = /var Themes = \[\]string\{([^}]*)\}/.exec(go)?.[1];
    expect(list).toBeDefined();
    expect(list!.match(/"([^"]+)"/g)!.map((s) => s.slice(1, -1))).toEqual(THEMES.map((t) => t.id));
  });

  it("has unique ids and no reserved id", () => {
    const ids = THEMES.map((t) => t.id);
    expect(new Set(ids).size).toBe(ids.length);
    expect(ids).not.toContain("system");
  });

  for (const t of THEMES.filter((t) => Object.keys(t.vars).length)) {
    it(`${t.id} defines every variable with readable contrast`, () => {
      for (const n of THEME_VARS) expect(t.vars[n], n).toMatch(/^#[0-9a-f]{6}$/);
      const v = t.vars as Record<(typeof THEME_VARS)[number], string>;
      expect(contrast(v.foreground, v.background)).toBeGreaterThanOrEqual(7);
      expect(contrast(v["muted-foreground"], v.background)).toBeGreaterThanOrEqual(4.5);
      expect(contrast(v["primary-foreground"], v.primary)).toBeGreaterThanOrEqual(4.5);
      expect(contrast(t.terminal.foreground, t.terminal.background)).toBeGreaterThanOrEqual(4.5);
      for (const [role, c] of Object.entries(t.syntax ?? {})) {
        expect(c, role).toMatch(/^#[0-9a-f]{6}$/);
        // comments are deliberately subdued in most palettes
        expect(contrast(c, t.terminal.background), role).toBeGreaterThanOrEqual(role === "comment" ? 2.5 : 3);
      }
    });
  }
});
