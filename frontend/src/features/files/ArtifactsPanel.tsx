import { useEffect, useState } from "react";
import { Layers, Download } from "lucide-react";
import { api } from "../../api/backend";
import { activeWorkspace, useStore } from "../../stores/app";
import type { Artifact } from "../../api/types";
import { relTime } from "../../lib/utils";
import { Badge, Button, Empty, Spinner } from "../../components/ui";

export function ArtifactsPanel() {
  const st = useStore();
  const ws = activeWorkspace(st);
  const [list, setList] = useState<Artifact[]>();
  const [sel, setSel] = useState<Set<string>>(new Set());
  useEffect(() => {
    if (ws) api.ListArtifacts(ws.id).then(setList).catch((e) => st.fail("Loading artifacts failed", e));
  }, [ws?.id, st.fileVersion]);
  if (!ws) return <Empty title="No workspace" />;
  if (!list) return <div className="flex justify-center p-6"><Spinner /></div>;
  if (!list.length) return <Empty icon={<Layers />} title="No artifacts yet">Files Claude creates or modifies appear here.</Empty>;
  return (
    <div className="flex h-full min-h-0 flex-col">
      <div className="flex h-8 shrink-0 items-center gap-1 border-b px-2">
        <span className="flex-1 text-[11px] text-muted-foreground">{sel.size ? `${sel.size} selected` : `${list.length} files`}</span>
        <Button size="sm" variant="ghost" disabled={!sel.size} onClick={async () => {
          try { const n = await api.ExportArtifacts(ws.id, [...sel]); if (n) st.toast("success", `Exported ${n} file(s)`); } catch (e) { st.fail("Export failed", e); }
        }}><Download /> Export…</Button>
      </div>
      <div className="min-h-0 flex-1 overflow-y-auto p-1">
        {list.map((a) => (
          <div key={a.path} className="flex items-center gap-2 rounded px-2 py-1 text-[12.5px] hover:bg-accent/60">
            <input type="checkbox" className="accent-[var(--primary)]" checked={sel.has(a.path)} onChange={(e) => { const n = new Set(sel); if (e.target.checked) n.add(a.path); else n.delete(a.path); setSel(n); }} />
            <button className="min-w-0 flex-1 truncate text-left font-mono text-[11.5px]" onClick={() => st.set({ openFile: { path: a.path }, rightTab: "files" })}>{a.path}</button>
            <Badge variant={a.kind === "created" ? "success" : "warning"}>{a.kind}</Badge>
            <span className="shrink-0 text-[10.5px] text-muted-foreground">{relTime(a.createdAt)}</span>
          </div>
        ))}
      </div>
    </div>
  );
}
