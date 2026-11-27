import { clsx, type ClassValue } from "clsx";
import { twMerge } from "tailwind-merge";

export function cn(...inputs: ClassValue[]) {
  return twMerge(clsx(inputs));
}

export function formatBytes(n: number): string {
  if (!n) return "0 B";
  const u = ["B", "KB", "MB", "GB", "TB"];
  const i = Math.min(u.length - 1, Math.floor(Math.log(n) / Math.log(1024)));
  return `${(n / Math.pow(1024, i)).toFixed(i ? 1 : 0)} ${u[i]}`;
}

export function formatDuration(ms?: number): string {
  if (ms === undefined || ms === null) return "";
  if (ms < 1000) return `${ms} ms`;
  if (ms < 60000) return `${(ms / 1000).toFixed(1)} s`;
  return `${Math.floor(ms / 60000)} m ${Math.round((ms % 60000) / 1000)} s`;
}

export function relTime(iso: string): string {
  const d = (Date.now() - new Date(iso).getTime()) / 1000;
  if (d < 60) return "just now";
  if (d < 3600) return `${Math.floor(d / 60)} min ago`;
  if (d < 86400) return `${Math.floor(d / 3600)} h ago`;
  return new Date(iso).toLocaleDateString();
}

export function languageFor(path: string): string {
  const ext = path.split(".").pop()?.toLowerCase() ?? "";
  const map: Record<string, string> = {
    ts: "typescript", tsx: "typescript", js: "javascript", jsx: "javascript", mjs: "javascript", json: "json", md: "markdown",
    py: "python", go: "go", rs: "rust", cs: "csharp", java: "java", kt: "kotlin", rb: "ruby", php: "php", sh: "shell", bash: "shell",
    yml: "yaml", yaml: "yaml", toml: "ini", ini: "ini", sql: "sql", html: "html", css: "css", scss: "scss", xml: "xml", svg: "xml",
    dockerfile: "dockerfile", c: "c", h: "c", cpp: "cpp", hpp: "cpp", swift: "swift", lua: "lua", graphql: "graphql",
  };
  if (path.toLowerCase().endsWith("dockerfile")) return "dockerfile";
  return map[ext] ?? "plaintext";
}

// The desktop webview does not grant the browser clipboard API, so the Wails
// runtime's native clipboard is used when present.
export async function copyText(text: string) {
  try {
    if (window.runtime?.ClipboardSetText) return await window.runtime.ClipboardSetText(text);
    await navigator.clipboard.writeText(text);
    return true;
  } catch {
    return false;
  }
}

export async function readClipboard(): Promise<string> {
  try {
    if (window.runtime?.ClipboardGetText) return await window.runtime.ClipboardGetText();
    return await navigator.clipboard.readText();
  } catch {
    return "";
  }
}
