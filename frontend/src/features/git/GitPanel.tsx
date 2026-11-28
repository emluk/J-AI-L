import { lazy, Suspense, useCallback, useEffect, useState } from "react";
import { CloudUpload, GitBranch, GitCommitHorizontal, Minus, Plus, RefreshCw, Signature, UserPen, X } from "lucide-react";
import { AuthorView, PushView, SignView } from "./SignPush";
import { api } from "../../api/backend";
import { activeWorkspace, useStore } from "../../stores/app";
import type { GitCommit, GitDiff, GitFile, GitStatus } from "../../api/types";
import { cn, languageFor, relTime } from "../../lib/utils";
import { Badge, Button, Empty, Input, SectionHeader, Spinner, Textarea } from "../../components/ui";

const DiffView = lazy(() => import("../../components/Editor").then((m) => ({ default: m.DiffView })));

function statusLetter(f: GitFile, staged: boolean) {
  const c = staged ? f.index : f.worktree;
  return c === "?" ? "U" : c;
}

function FileRow({ f, staged, onOpen, onToggle, active }: { f: GitFile; staged: boolean; onOpen: () => void; onToggle: () => void; active: boolean }) {
  const letter = statusLetter(f, staged);
  return (
    <div className={cn("group flex items-center gap-1.5 rounded px-2 py-[3px] text-[12.5px] hover:bg-accent/60", active && "bg-primary/10")}>
      <button className="min-w-0 flex-1 truncate text-left font-mono text-[11.5px]" onClick={onOpen} title={f.path}>{f.path}</button>
      <button className="hidden shrink-0 text-muted-foreground hover:text-foreground group-hover:block" title={staged ? "Unstage" : "Stage"} onClick={onToggle}>{staged ? <Minus className="size-3.5" /> : <Plus className="size-3.5" />}</button>
      <span className={cn("w-3 shrink-0 text-center font-mono text-[11px] font-semibold", letter === "A" || letter === "U" ? "text-success" : letter === "D" ? "text-destructive" : "text-warning")}>{letter}</span>
    </div>
  );
}

export function GitPanel() {
  const st = useStore();
  const ws = activeWorkspace(st);
  const [status, setStatus] = useState<GitStatus>();
  const [log, setLog] = useState<GitCommit[]>([]);
  const [err, setErr] = useState<string>();
  const [msg, setMsg] = useState("");
  const [branch, setBranch] = useState<string>();
  const [diff, setDiff] = useState<{ path: string; staged: boolean; data?: GitDiff }>();
  const [loading, setLoading] = useState(false);
  const [view, setView] = useState<"sign" | "push" | "author">();

  const refresh = useCallback(async () => {
    if (!ws) return;
    setLoading(true);
    try {
      const [s, l] = await Promise.all([api.GitStatus(ws.id), api.GitLog(ws.id)]);
      setStatus(s); setLog(l ?? []); setErr(undefined);
    } catch (e: any) {
      setErr(String(e?.message ?? e));
    } finally {
      setLoading(false);
    }
  }, [ws?.id]);
  useEffect(() => { void refresh(); }, [refresh, st.fileVersion]);

  useEffect(() => {
    if (!ws || !diff || diff.data) return;
    api.GitDiff(ws.id, diff.path, diff.staged).then((d) => setDiff((cur) => (cur && cur.path === diff.path ? { ...cur, data: d } : cur))).catch((e) => st.fail("Loading diff failed", e));
  }, [diff?.path, diff?.staged]);

  if (!ws) return <Empty title="No workspace" />;
  if (err) return <div className="p-3 text-[12px] text-destructive">{err}<div className="mt-2"><Button size="sm" variant="outline" onClick={refresh}>Retry</Button></div></div>;
  if (!status) return <div className="flex justify-center p-6"><Spinner /></div>;
  if (!status.isRepo) return <Empty icon={<GitBranch />} title="Not a Git repository">Run <span className="font-mono">git init</span> in a workspace terminal or ask Claude to initialize one.</Empty>;

  const stage = async (paths: string[], unstage: boolean) => {
    try { await api.GitStage(ws.id, paths, unstage); await refresh(); } catch (e) { st.fail("Staging failed", e); }
  };

  if (view) {
    const done = (changed: boolean) => { setView(undefined); if (changed) void refresh(); };
    if (view === "sign") return <SignView wsId={ws.id} onClose={done} />;
    if (view === "push") return <PushView wsId={ws.id} onClose={done} />;
    return <AuthorView wsId={ws.id} onClose={done} />;
  }

  if (diff) {
    return (
      <div className="flex h-full min-h-0 flex-col">
        <div className="flex h-8 shrink-0 items-center gap-1 border-b px-2">
          <span className="min-w-0 flex-1 truncate font-mono text-[11.5px]">{diff.path}</span>
          <Badge>{diff.staged ? "staged" : "working tree"}</Badge>
          <Button variant="ghost" size="icon-sm" onClick={() => setDiff(undefined)}><X /></Button>
        </div>
        <div className="min-h-0 flex-1">
          {!diff.data ? <div className="flex justify-center p-6"><Spinner /></div> : (
            <Suspense fallback={<Spinner />}><DiffView original={diff.data.original} modified={diff.data.modified} language={languageFor(diff.path)} /></Suspense>
          )}
        </div>
      </div>
    );
  }

  const changes = status.modified.length + status.untracked.length;
  return (
    <div className="flex h-full min-h-0 flex-col">
      <div className="flex h-8 shrink-0 items-center gap-1.5 border-b px-2 text-[12.5px]">
        <GitBranch className="size-3.5 text-muted-foreground" />
        <span className="min-w-0 truncate font-medium">{status.branch}</span>
        {status.ahead > 0 && <Badge variant="primary">↑{status.ahead}</Badge>}
        {status.behind > 0 && <Badge variant="warning">↓{status.behind}</Badge>}
        <div className="flex-1" />
        <Button variant="ghost" size="icon-sm" title="Sign commits…" onClick={() => setView("sign")}><Signature /></Button>
        <Button variant="ghost" size="icon-sm" title="Push…" onClick={() => setView("push")}><CloudUpload /></Button>
        <Button variant="ghost" size="icon-sm" title="Commit author…" onClick={() => setView("author")}><UserPen /></Button>
        <Button variant="ghost" size="icon-sm" title="New branch" onClick={() => setBranch("")}><Plus /></Button>
        <Button variant="ghost" size="icon-sm" title="Refresh" onClick={refresh}>{loading ? <Spinner /> : <RefreshCw />}</Button>
      </div>
      {branch !== undefined && (
        <div className="border-b p-1.5">
          <Input autoFocus className="h-6 text-xs" placeholder="new-branch-name (Enter to create and switch)" value={branch} onChange={(e) => setBranch(e.target.value)} onKeyDown={async (e) => {
            if (e.key === "Escape") setBranch(undefined);
            if (e.key === "Enter" && branch) {
              try { await api.GitCreateBranch(ws.id, branch, true); setBranch(undefined); await refresh(); } catch (er) { st.fail("Creating branch failed", er); }
            }
          }} />
        </div>
      )}
      <div className="min-h-0 flex-1 overflow-y-auto pb-2">
        <div className="p-2">
          <Textarea rows={2} placeholder={`Commit message (${status.staged.length} staged)`} value={msg} onChange={(e) => setMsg(e.target.value)} />
          <Button size="sm" className="mt-1.5 w-full" disabled={!msg.trim() || status.staged.length === 0} onClick={async () => {
            try { await api.GitCommit(ws.id, msg); setMsg(""); st.toast("success", "Committed"); await refresh(); } catch (e) { st.fail("Commit failed", e); }
          }}><GitCommitHorizontal /> Commit</Button>
        </div>
        <SectionHeader actions={status.staged.length > 0 && <Button variant="ghost" size="icon-sm" title="Unstage all" onClick={() => stage(status.staged.map((f) => f.path), true)}><Minus /></Button>}>Staged ({status.staged.length})</SectionHeader>
        <div className="px-1">{status.staged.map((f) => <FileRow key={"s" + f.path} f={f} staged active={false} onOpen={() => setDiff({ path: f.path, staged: true })} onToggle={() => stage([f.path], true)} />)}</div>
        <SectionHeader actions={changes > 0 && <Button variant="ghost" size="icon-sm" title="Stage all" onClick={() => stage([...status.modified, ...status.untracked].map((f) => f.path), false)}><Plus /></Button>}>Changes ({changes})</SectionHeader>
        <div className="px-1">
          {status.modified.map((f) => <FileRow key={"m" + f.path} f={f} staged={false} active={false} onOpen={() => setDiff({ path: f.path, staged: false })} onToggle={() => stage([f.path], false)} />)}
          {status.untracked.map((f) => <FileRow key={"u" + f.path} f={f} staged={false} active={false} onOpen={() => st.set({ openFile: { path: f.path }, rightTab: "files" })} onToggle={() => stage([f.path], false)} />)}
        </div>
        <SectionHeader>History</SectionHeader>
        <div className="px-3">
          {log.length === 0 && <div className="text-[12px] text-muted-foreground">No commits yet</div>}
          {log.slice(0, 100).map((c) => (
            <div key={c.hash} className="flex items-baseline gap-2 py-0.5 text-[12px]" title={`${c.hash}\n${c.author}\n${c.date}`}>
              <span className="shrink-0 font-mono text-[11px] text-primary">{c.hash.slice(0, 7)}</span>
              <span className="min-w-0 flex-1 truncate">{c.subject}</span>
              <span className="shrink-0 text-[10.5px] text-muted-foreground">{relTime(c.date)}</span>
            </div>
          ))}
        </div>
      </div>
    </div>
  );
}
