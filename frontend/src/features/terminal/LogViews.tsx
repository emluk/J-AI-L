import { useCallback, useEffect, useRef, useState } from "react";
import { api } from "../../api/backend";
import { activeWorkspace, useStore } from "../../stores/app";
import { Select } from "../../components/ui";

export function LogsView({ containerId }: { containerId: string }) {
  const st = useStore();
  const ws = activeWorkspace(st);
  const [text, setText] = useState<string>();
  const load = useCallback(async () => {
    if (!ws) return;
    try { setText(await api.ContainerLogs(ws.id, containerId, 1000)); } catch (e: any) { setText(String(e?.message ?? e)); }
  }, [ws?.id, containerId]);
  useEffect(() => { void load(); const t = setInterval(load, 4000); return () => clearInterval(t); }, [load]);
  return <pre className="h-full overflow-auto whitespace-pre-wrap px-3 py-2 font-mono text-[11.5px]">{text ?? "Loading…"}</pre>;
}

const categories = ["controller", "worker", "agent", "containers", "transfers", "connection"];

export function AppLogsView() {
  const [cat, setCat] = useState("agent");
  const [lines, setLines] = useState<string[]>([]);
  const load = useCallback(() => api.GetLogs(cat, 500).then((l) => setLines(l ?? [])).catch((e) => setLines([String(e)])), [cat]);
  useEffect(() => { void load(); const t = setInterval(load, 5000); return () => clearInterval(t); }, [load]);
  return (
    <div className="flex h-full flex-col">
      <div className="flex items-center gap-2 border-b px-2 py-1">
        <Select className="h-6 text-xs" value={cat} onValueChange={setCat} options={categories.map((c) => ({ value: c, label: c }))} />
        <span className="text-[11px] text-muted-foreground">Credentials are redacted before logs are written.</span>
      </div>
      <pre className="min-h-0 flex-1 overflow-auto px-3 py-2 font-mono text-[11px] leading-relaxed">{lines.length ? lines.join("\n") : "No log entries."}</pre>
    </div>
  );
}

export function ProgressView() {
  const lines = useStore((s) => s.progress);
  const ref = useRef<HTMLPreElement>(null);
  useEffect(() => { if (ref.current) ref.current.scrollTop = ref.current.scrollHeight; }, [lines.length]);
  return <pre ref={ref} className="h-full overflow-auto whitespace-pre-wrap px-3 py-2 font-mono text-[11px]">{lines.length ? lines.join("\n") : "Image builds and pulls stream their output here."}</pre>;
}
