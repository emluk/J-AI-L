import { useEffect, useRef } from "react";
import { DiffEditor, Editor } from "@monaco-editor/react";
import "../lib/monaco";
import { useStore } from "../stores/app";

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

export function CodeEditor({ value, language, readOnly, onChange, path }: { value: string; language: string; readOnly?: boolean; onChange?: (v: string) => void; path?: string }) {
  const theme = useStore((s) => s.theme);
  return (
    <Editor
      path={path}
      value={value}
      language={language}
      theme={theme === "dark" ? "vs-dark" : "vs"}
      onChange={(v) => onChange?.(v ?? "")}
      options={{ ...options, readOnly }}
    />
  );
}

export function DiffView({ original, modified, language }: { original: string; modified: string; language: string }) {
  const theme = useStore((s) => s.theme);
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
      theme={theme === "dark" ? "vs-dark" : "vs"}
      keepCurrentOriginalModel
      keepCurrentModifiedModel
      onMount={(ed) => (ref.current = ed)}
      options={{ ...options, readOnly: true, renderSideBySide: false }}
    />
  );
}
