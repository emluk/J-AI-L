import { useStore } from "../../stores/app";
import type { Settings } from "../../api/types";

/** CSS custom properties a theme may override (defaults for light and dark live in index.css). */
export const THEME_VARS = ["background", "foreground", "card", "muted", "muted-foreground", "border", "input", "primary",
  "primary-foreground", "accent", "destructive", "success", "warning", "ring", "code-bg"] as const;
type Vars = Partial<Record<(typeof THEME_VARS)[number], string>>;

type AnsiName = "black" | "red" | "green" | "yellow" | "blue" | "magenta" | "cyan" | "white" | "brightBlack";
export const SYNTAX_ROLES = ["keyword", "string", "number", "comment", "function", "type", "constant", "tag", "attribute"] as const;
type SyntaxRole = (typeof SYNTAX_ROLES)[number];

export interface ThemeDef {
  id: string;
  label: string;
  kind: "light" | "dark";
  /** Overrides on top of the light/dark defaults in index.css; empty for the two built-in themes. */
  vars: Vars;
  /** Hex colours for widgets that cannot read CSS variables (xterm, Monaco); optional ANSI palette. */
  terminal: { background: string; foreground: string; cursor: string; selectionBackground: string } & Partial<Record<AnsiName, string>>;
  /** Syntax colours for the editor and (dark themes) chat code blocks; omitted = Monaco/highlight.js defaults. */
  syntax?: Record<SyntaxRole, string>;
  /** Picker swatches: background, card, primary. */
  swatch: [string, string, string];
}

export const THEMES: ThemeDef[] = [
  {
    id: "light", label: "Light", kind: "light", vars: {},
    terminal: { background: "#ffffff", foreground: "#1f2328", cursor: "#1f2328", selectionBackground: "#c8d6ff" },
    swatch: ["#fcfcfd", "#ffffff", "#4f5fd6"],
  },
  {
    id: "dark", label: "Dark", kind: "dark", vars: {},
    terminal: { background: "#16171b", foreground: "#e4e4e7", cursor: "#e4e4e7", selectionBackground: "#3b4a7a" },
    swatch: ["#16171b", "#1d1e23", "#7d8ef0"],
  },
  {
    id: "paper", label: "Paper", kind: "light",
    vars: {
      background: "#f7f3ea", foreground: "#3a3226", card: "#fbf8f1", muted: "#efe9dc", "muted-foreground": "#73675a",
      border: "#e2d9c6", input: "#ddd3be", primary: "#9a5b2a", "primary-foreground": "#fffaf2", accent: "#eee3cf",
      destructive: "#b8432f", success: "#4f7d3a", warning: "#b98a1e", ring: "#b0733f", "code-bg": "#2b261f",
    },
    terminal: { background: "#fbf8f1", foreground: "#3a3226", cursor: "#3a3226", selectionBackground: "#e8d4b4" },
    swatch: ["#f7f3ea", "#fbf8f1", "#9a5b2a"],
  },
  {
    id: "glacier", label: "Glacier", kind: "light",
    vars: {
      background: "#f2f7fa", foreground: "#1b2a36", card: "#ffffff", muted: "#e6eff5", "muted-foreground": "#5a6f80",
      border: "#d5e2eb", input: "#cddbe5", primary: "#0f7c99", "primary-foreground": "#f5fdff", accent: "#dcedf4",
      destructive: "#c2413a", success: "#1f8a5b", warning: "#c28a12", ring: "#2a95b3", "code-bg": "#14212b",
    },
    terminal: { background: "#ffffff", foreground: "#1b2a36", cursor: "#1b2a36", selectionBackground: "#bfe2ee" },
    swatch: ["#f2f7fa", "#ffffff", "#0f7c99"],
  },
  {
    id: "midnight", label: "Midnight", kind: "dark",
    vars: {
      background: "#0d1220", foreground: "#dbe3f4", card: "#121a2c", muted: "#172035", "muted-foreground": "#8592ad",
      border: "#222d47", input: "#28344f", primary: "#5cc8ff", "primary-foreground": "#06121d", accent: "#1b2a46",
      destructive: "#ff6b6b", success: "#4fd6a0", warning: "#f5c25b", ring: "#5cc8ff", "code-bg": "#080c16",
    },
    terminal: { background: "#0d1220", foreground: "#dbe3f4", cursor: "#5cc8ff", selectionBackground: "#24406a" },
    swatch: ["#0d1220", "#121a2c", "#5cc8ff"],
  },
  {
    id: "forest", label: "Forest", kind: "dark",
    vars: {
      background: "#121815", foreground: "#dde6df", card: "#17201b", muted: "#1c2620", "muted-foreground": "#8a9c90",
      border: "#27342c", input: "#2d3b32", primary: "#6fcf8f", "primary-foreground": "#0b140e", accent: "#203328",
      destructive: "#ef7a6a", success: "#7fd99a", warning: "#e5c06a", ring: "#6fcf8f", "code-bg": "#0b100d",
    },
    terminal: { background: "#121815", foreground: "#dde6df", cursor: "#6fcf8f", selectionBackground: "#2e4a38" },
    swatch: ["#121815", "#17201b", "#6fcf8f"],
  },
  {
    id: "ember", label: "Ember", kind: "dark",
    vars: {
      background: "#1a1513", foreground: "#ece2da", card: "#211a17", muted: "#271f1b", "muted-foreground": "#a3928a",
      border: "#352a25", input: "#3b2f29", primary: "#ff9a52", "primary-foreground": "#1d0f05", accent: "#38261c",
      destructive: "#ff6a5c", success: "#9fcf6f", warning: "#ffc45a", ring: "#ff9a52", "code-bg": "#110d0b",
    },
    terminal: { background: "#1a1513", foreground: "#ece2da", cursor: "#ff9a52", selectionBackground: "#5a3a26" },
    swatch: ["#1a1513", "#211a17", "#ff9a52"],
  },
  {
    id: "violet", label: "Violet", kind: "dark",
    vars: {
      background: "#16121f", foreground: "#e6def4", card: "#1c1727", muted: "#221c30", "muted-foreground": "#9a8fb2",
      border: "#2f2742", input: "#352c4a", primary: "#b591ff", "primary-foreground": "#140b24", accent: "#2b2042",
      destructive: "#ff6f91", success: "#6fdcb0", warning: "#f2c46b", ring: "#b591ff", "code-bg": "#0e0b15",
    },
    terminal: { background: "#16121f", foreground: "#e6def4", cursor: "#b591ff", selectionBackground: "#44336b" },
    swatch: ["#16121f", "#1c1727", "#b591ff"],
  },
  {
    id: "contrast", label: "High contrast", kind: "dark",
    vars: {
      background: "#000000", foreground: "#ffffff", card: "#0a0a0a", muted: "#141414", "muted-foreground": "#c8c8c8",
      border: "#6b6b6b", input: "#8a8a8a", primary: "#ffd23f", "primary-foreground": "#000000", accent: "#262626",
      destructive: "#ff5c5c", success: "#5cff9d", warning: "#ffd23f", ring: "#ffd23f", "code-bg": "#000000",
    },
    terminal: { background: "#000000", foreground: "#ffffff", cursor: "#ffd23f", selectionBackground: "#5a4a00" },
    swatch: ["#000000", "#0a0a0a", "#ffd23f"],
  },
  {
    id: "github-light", label: "GitHub Light", kind: "light",
    vars: {
      background: "#ffffff", foreground: "#1f2328", card: "#ffffff", muted: "#f6f8fa", "muted-foreground": "#59636e",
      border: "#d1d9e0", input: "#d1d9e0", primary: "#0969da", "primary-foreground": "#ffffff", accent: "#ddf4ff",
      destructive: "#d1242f", success: "#1a7f37", warning: "#9a6700", ring: "#0969da", "code-bg": "#0d1117",
    },
    terminal: {
      background: "#ffffff", foreground: "#1f2328", cursor: "#0969da", selectionBackground: "#b6e3ff",
      black: "#24292f", red: "#cf222e", green: "#116329", yellow: "#4d2d00", blue: "#0969da", magenta: "#8250df", cyan: "#1b7c83", white: "#6e7781", brightBlack: "#57606a",
    },
    syntax: { keyword: "#cf222e", string: "#0a3069", number: "#0550ae", comment: "#59636e", function: "#8250df", type: "#953800", constant: "#0550ae", tag: "#116329", attribute: "#0550ae" },
    swatch: ["#f6f8fa", "#ffffff", "#0969da"],
  },
  {
    id: "github-dark", label: "GitHub Dark", kind: "dark",
    vars: {
      background: "#0d1117", foreground: "#f0f6fc", card: "#151b23", muted: "#212830", "muted-foreground": "#9198a1",
      border: "#3d444d", input: "#3d444d", primary: "#4493f8", "primary-foreground": "#0d1117", accent: "#1c2a3d",
      destructive: "#f85149", success: "#3fb950", warning: "#d29922", ring: "#1f6feb", "code-bg": "#010409",
    },
    terminal: {
      background: "#0d1117", foreground: "#f0f6fc", cursor: "#2f81f7", selectionBackground: "#264f78",
      black: "#484f58", red: "#ff7b72", green: "#3fb950", yellow: "#d29922", blue: "#58a6ff", magenta: "#bc8cff", cyan: "#39c5cf", white: "#b1bac4", brightBlack: "#6e7681",
    },
    syntax: { keyword: "#ff7b72", string: "#a5d6ff", number: "#79c0ff", comment: "#9198a1", function: "#d2a8ff", type: "#ffa657", constant: "#79c0ff", tag: "#7ee787", attribute: "#79c0ff" },
    swatch: ["#0d1117", "#151b23", "#4493f8"],
  },
  {
    id: "darcula", label: "Darcula", kind: "dark",
    vars: {
      background: "#2b2b2b", foreground: "#bbbbbb", card: "#313335", muted: "#3c3f41", "muted-foreground": "#999999",
      border: "#4b4d4f", input: "#5e6060", primary: "#589df6", "primary-foreground": "#1e1e1e", accent: "#2f3d52",
      destructive: "#e0605a", success: "#6a9955", warning: "#bbb529", ring: "#589df6", "code-bg": "#232525",
    },
    terminal: {
      background: "#2b2b2b", foreground: "#a9b7c6", cursor: "#bbbbbb", selectionBackground: "#214283",
      black: "#000000", red: "#ff6b68", green: "#a8c023", yellow: "#d6bf55", blue: "#5394ec", magenta: "#ae8abe", cyan: "#299999", white: "#ffffff", brightBlack: "#555555",
    },
    syntax: { keyword: "#cc7832", string: "#6a8759", number: "#6897bb", comment: "#808080", function: "#ffc66d", type: "#a9b7c6", constant: "#9876aa", tag: "#e8bf6a", attribute: "#bababa" },
    swatch: ["#2b2b2b", "#3c3f41", "#589df6"],
  },
  {
    id: "monokai", label: "Monokai", kind: "dark",
    vars: {
      background: "#272822", foreground: "#f8f8f2", card: "#2d2e27", muted: "#3e3d32", "muted-foreground": "#a59f85",
      border: "#49483e", input: "#575649", primary: "#a6e22e", "primary-foreground": "#272822", accent: "#3e3d32",
      destructive: "#f92672", success: "#a6e22e", warning: "#fd971f", ring: "#66d9ef", "code-bg": "#1e1f1c",
    },
    terminal: {
      background: "#272822", foreground: "#f8f8f2", cursor: "#f8f8f0", selectionBackground: "#49483e",
      black: "#272822", red: "#f92672", green: "#a6e22e", yellow: "#f4bf75", blue: "#66d9ef", magenta: "#ae81ff", cyan: "#a1efe4", white: "#f8f8f2", brightBlack: "#75715e",
    },
    syntax: { keyword: "#f92672", string: "#e6db74", number: "#ae81ff", comment: "#75715e", function: "#a6e22e", type: "#66d9ef", constant: "#ae81ff", tag: "#f92672", attribute: "#a6e22e" },
    swatch: ["#272822", "#3e3d32", "#a6e22e"],
  },
  {
    id: "dracula", label: "Dracula", kind: "dark",
    vars: {
      background: "#282a36", foreground: "#f8f8f2", card: "#21222c", muted: "#2f3241", "muted-foreground": "#a1a8c8",
      border: "#44475a", input: "#4f5369", primary: "#bd93f9", "primary-foreground": "#282a36", accent: "#383a4a",
      destructive: "#ff5555", success: "#50fa7b", warning: "#f1fa8c", ring: "#bd93f9", "code-bg": "#1e1f29",
    },
    terminal: {
      background: "#282a36", foreground: "#f8f8f2", cursor: "#f8f8f2", selectionBackground: "#44475a",
      black: "#21222c", red: "#ff5555", green: "#50fa7b", yellow: "#f1fa8c", blue: "#bd93f9", magenta: "#ff79c6", cyan: "#8be9fd", white: "#f8f8f2", brightBlack: "#6272a4",
    },
    syntax: { keyword: "#ff79c6", string: "#f1fa8c", number: "#bd93f9", comment: "#6272a4", function: "#50fa7b", type: "#8be9fd", constant: "#bd93f9", tag: "#ff79c6", attribute: "#50fa7b" },
    swatch: ["#282a36", "#21222c", "#bd93f9"],
  },
  {
    id: "one-dark", label: "One Dark", kind: "dark",
    vars: {
      background: "#282c34", foreground: "#d7dae0", card: "#21252b", muted: "#2c313a", "muted-foreground": "#9da5b4",
      border: "#3e4451", input: "#4b5263", primary: "#61afef", "primary-foreground": "#1e2127", accent: "#2c313c",
      destructive: "#e06c75", success: "#98c379", warning: "#e5c07b", ring: "#528bff", "code-bg": "#1e2127",
    },
    terminal: {
      background: "#282c34", foreground: "#abb2bf", cursor: "#528bff", selectionBackground: "#3e4451",
      black: "#3f4451", red: "#e06c75", green: "#98c379", yellow: "#e5c07b", blue: "#61afef", magenta: "#c678dd", cyan: "#56b6c2", white: "#d7dae0", brightBlack: "#5c6370",
    },
    syntax: { keyword: "#c678dd", string: "#98c379", number: "#d19a66", comment: "#7f848e", function: "#61afef", type: "#e5c07b", constant: "#d19a66", tag: "#e06c75", attribute: "#d19a66" },
    swatch: ["#282c34", "#21252b", "#61afef"],
  },
  {
    id: "nord", label: "Nord", kind: "dark",
    vars: {
      background: "#2e3440", foreground: "#eceff4", card: "#343a46", muted: "#3b4252", "muted-foreground": "#a3abbd",
      border: "#434c5e", input: "#4c566a", primary: "#88c0d0", "primary-foreground": "#2e3440", accent: "#434c5e",
      destructive: "#bf616a", success: "#a3be8c", warning: "#ebcb8b", ring: "#88c0d0", "code-bg": "#272c36",
    },
    terminal: {
      background: "#2e3440", foreground: "#d8dee9", cursor: "#d8dee9", selectionBackground: "#434c5e",
      black: "#3b4252", red: "#bf616a", green: "#a3be8c", yellow: "#ebcb8b", blue: "#81a1c1", magenta: "#b48ead", cyan: "#88c0d0", white: "#e5e9f0", brightBlack: "#4c566a",
    },
    syntax: { keyword: "#81a1c1", string: "#a3be8c", number: "#b48ead", comment: "#7b88a1", function: "#88c0d0", type: "#8fbcbb", constant: "#b48ead", tag: "#81a1c1", attribute: "#8fbcbb" },
    swatch: ["#2e3440", "#3b4252", "#88c0d0"],
  },
];

export const themeById = (id: string) => THEMES.find((t) => t.id === id);

/** Resolves a preference ("system" or a theme id) to a theme. Unknown ids behave like "system". */
export function resolveTheme(pref: Settings["theme"]): ThemeDef {
  const t = pref === "system" ? undefined : themeById(pref);
  return t ?? themeById(window.matchMedia("(prefers-color-scheme: dark)").matches ? "dark" : "light")!;
}

export function applyTheme(pref: Settings["theme"]) {
  const t = resolveTheme(pref);
  const root = document.documentElement;
  root.classList.toggle("dark", t.kind === "dark");
  root.dataset.theme = t.id;
  for (const n of THEME_VARS) {
    const v = t.vars[n];
    if (v) root.style.setProperty("--" + n, v);
    else root.style.removeProperty("--" + n);
  }
  // Chat code blocks sit on a dark background in every theme, so only dark themes recolour them.
  const syn = t.kind === "dark" ? t.syntax : undefined;
  if (syn) root.dataset.syntax = "";
  else delete root.dataset.syntax;
  for (const r of SYNTAX_ROLES) {
    if (syn) root.style.setProperty("--syn-" + r, syn[r]);
    else root.style.removeProperty("--syn-" + r);
  }
  useStore.setState({ theme: t.id });
}

/** The active theme definition. */
export function useTheme(): ThemeDef {
  const id = useStore((s) => s.theme);
  return themeById(id) ?? themeById("dark")!;
}
