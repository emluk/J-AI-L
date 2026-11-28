import { useEffect, useRef } from "react";
import { DiffEditor, Editor } from "@monaco-editor/react";
import "../lib/monaco";
import { monaco } from "../lib/monaco";
import { useTheme, type ThemeDef } from "../features/settings/theme";

const options = {
  minimap: { enabled: false },
  fontSize: 12.5,
  fontFamily: "JetBrains Mono, ui-monospace, monospace",
  scrollBeyondLastLine: false,
  renderWhitespace: "selection" as const,
  automaticLayout: true,
  links: false, // agent-controlled content: no clickable links in the editor
  wordWrap: "off" as const,
};

// Monarch token prefixes (basic-languages) for each syntax role; a rule matches the token and its sub-scopes.
const TOKENS: Record<keyof NonNullable<ThemeDef["syntax"]>, string[]> = {
  keyword: ["keyword", "storage"], string: ["string", "attribute.value"], number: ["number"], comment: ["comment"],
  function: ["function", "entity.name.function"], type: ["type", "type.identifier", "class"], constant: ["constant", "variable.predefined", "predefined"],
  tag: ["tag", "metatag"], attribute: ["attribute.name"],
};
function monacoRules(t: ThemeDef) {
  const syn = t.syntax;
  if (!syn) return [];
  return [
    { token: "", foreground: t.terminal.foreground.slice(1) },
    ...Object.entries(TOKENS).flatMap(([role, toks]) => toks.map((token) => ({
      token, foreground: syn[role as keyof typeof syn].slice(1), ...(role === "comment" ? { fontStyle: "italic" } : {}),
    }))),
  ];
}

/** Monaco theme name for a J-AI-L theme; custom themes are registered on first use. */
const defined = new Set<string>();
function monacoTheme(t: ThemeDef): string {
  const base = t.kind === "dark" ? "vs-dark" : "vs";
  if (!Object.keys(t.vars).length) return base;
  const name = "jail-" + t.id;
  if (!defined.has(name)) {
    const c = t.terminal;
    monaco.editor.defineTheme(name, {
      base, inherit: true, rules: monacoRules(t),
      colors: {
        "editor.background": c.background,
        "editor.foreground": c.foreground,
        "editorCursor.foreground": c.cursor,
        "editor.selectionBackground": c.selectionBackground,
        "editorGutter.background": c.background,
        "editorLineNumber.foreground": t.vars["muted-foreground"] ?? c.foreground,
        "editorWidget.background": t.vars.card ?? c.background,
        "editorWidget.border": t.vars.border ?? c.background,
      },
    });
    defined.add(name);
  }
  return name;
}

export function CodeEditor({ value, language, readOnly, onChange, path }: { value: string; language: string; readOnly?: boolean; onChange?: (v: string) => void; path?: string }) {
  const theme = monacoTheme(useTheme());
  return (
    <Editor
      path={path}
      value={value}
      language={language}
      theme={theme}
      onChange={(v) => onChange?.(v ?? "")}
      options={{ ...options, readOnly }}
    />
  );
}

export function DiffView({ original, modified, language }: { original: string; modified: string; language: string }) {
  const theme = monacoTheme(useTheme());
  const ref = useRef<any>(null);
  // @monaco-editor/react disposes the models before detaching them from the
  // diff editor, which throws on unmount. Keep the models and detach first.
  useEffect(() => () => {
    const ed = ref.current;
    if (!ed) return;
    try {
      const m = ed.getModel();
      ed.setModel(null);
      m?.original?.dispose();
      m?.modified?.dispose();
    } catch {
      /* editor already disposed */
    }
  }, []);
  return (
    <DiffEditor
      original={original}
      modified={modified}
      language={language}
      theme={theme}
      keepCurrentOriginalModel
      keepCurrentModifiedModel
      onMount={(ed) => (ref.current = ed)}
      options={{ ...options, readOnly: true, renderSideBySide: false }}
    />
  );
}
