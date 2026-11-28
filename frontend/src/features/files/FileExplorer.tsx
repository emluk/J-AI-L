import { lazy, Suspense, useCallback, useEffect, useState } from "react";
import { ChevronDown, ChevronRight, Copy, Download, ExternalLink, File, Folder, FolderOpen, FolderPlus, FolderUp, Pencil, RefreshCw, Save, Trash, Upload, X, Eye, Code } from "lucide-react";
import { api, b64ToBytes } from "../../api/backend";
import { activeWorkspace, useStore } from "../../stores/app";
import type { FileEntry, FilePreview } from "../../api/types";
import { cn, copyText, formatBytes, languageFor } from "../../lib/utils";
import { Markdown } from "../../components/Markdown";
import { Button, Empty, Input, Spinner } from "../../components/ui";

const CodeEditor = lazy(() => import("../../components/Editor").then((m) => ({ default: m.CodeEditor })));

function TreeNode({ entry, depth, selected, onSelect, version }: { entry: FileEntry; depth: number; selected?: string; onSelect: (e: FileEntry) => void; version: number }) {
  const ws = useStore((s) => s.activeWorkspace)!;
  const [open, setOpen] = useState(false);
  const [children, setChildren] = useState<FileEntry[]>();
  const load = useCallback(async () => {
    try { setChildren(await api.ListDir(ws, entry.path)); } catch { setChildren([]); }
  }, [ws, entry.path]);
  useEffect(() => { if (open) void load(); }, [open, load, version]);
  return (
    <div>
      <button
        className={cn("flex w-full items-center gap-1 rounded px-1 py-[3px] text-left text-[12.5px] hover:bg-accent/60", selected === entry.path && "bg-primary/10")}
        style={{ paddingLeft: 4 + depth * 12 }}
        onClick={() => (entry.dir ? setOpen(!open) : onSelect(entry))}
        onDoubleClick={() => entry.dir && onSelect(entry)}
        title={entry.path + (entry.symlink ? " (symbolic link)" : "")}
      >
        {entry.dir ? (open ? <ChevronDown className="size-3 shrink-0 text-muted-foreground" /> : <ChevronRight className="size-3 shrink-0 text-muted-foreground" />) : <span className="w-3 shrink-0" />}
        {entry.dir ? (open ? <FolderOpen className="size-3.5 shrink-0 text-primary/80" /> : <Folder className="size-3.5 shrink-0 text-primary/80" />) : <File className="size-3.5 shrink-0 text-muted-foreground" />}
        <span className={cn("truncate", entry.symlink && "italic")}>{entry.name}</span>
      </button>
      {open && children?.map((c) => <TreeNode key={c.path} entry={c} depth={depth + 1} selected={selected} onSelect={onSelect} version={version} />)}
    </div>
  );
}

function Preview({ path, onClose }: { path: string; onClose: () => void }) {
  const st = useStore();
  const ws = activeWorkspace(st)!;
  const [file, setFile] = useState<FilePreview>();
  const [err, setErr] = useState<string>();
  const [draft, setDraft] = useState<string>();
  const [renaming, setRenaming] = useState<string>();
  const [mdView, setMdView] = useState(true);

  useEffect(() => {
    let cancel = false;
    setFile(undefined); setErr(undefined); setDraft(undefined);
    api.ReadFile(ws.id, path).then((f) => !cancel && setFile(f)).catch((e) => !cancel && setErr(String(e?.message ?? e)));
    return () => { cancel = true; };
  }, [ws.id, path, st.fileVersion]);

  const imgURL = file?.kind === "image" && file.data ? URL.createObjectURL(new Blob([b64ToBytes(file.data) as BlobPart], { type: file.mediaType })) : undefined;
  useEffect(() => () => { if (imgURL) URL.revokeObjectURL(imgURL); }, [imgURL]);
  const isMd = file?.mediaType === "text/markdown";
  const dirty = draft !== undefined && draft !== file?.text;

  const act = async (fn: () => Promise<unknown>, ok?: string, failMsg = "Action failed") => {
    try { await fn(); if (ok) st.toast("success", ok); } catch (e) { st.fail(failMsg, e); }
  };

  return (
    <div className="flex h-full min-h-0 flex-col">
      <div className="flex h-8 shrink-0 items-center gap-1 border-b px-2">
        {renaming !== undefined ? (
          <Input autoFocus className="h-6 text-xs" value={renaming} onChange={(e) => setRenaming(e.target.value)} onKeyDown={async (e) => {
            if (e.key === "Escape") setRenaming(undefined);
            if (e.key === "Enter") {
              await act(() => api.RenamePath(ws.id, path, renaming), "Renamed", "Rename failed");
              setRenaming(undefined);
              st.set({ openFile: { path: renaming }, fileVersion: st.fileVersion + 1 });
            }
          }} />
        ) : (
          <span className="min-w-0 flex-1 truncate font-mono text-[11.5px]" title={path}>{path}{dirty && " •"}</span>
        )}
        {file && <span className="shrink-0 text-[10.5px] text-muted-foreground">{formatBytes(file.size)}</span>}
        {isMd && <Button variant="ghost" size="icon-sm" title={mdView ? "Show source" : "Show preview"} onClick={() => setMdView(!mdView)}>{mdView ? <Code /> : <Eye />}</Button>}
        {dirty && <Button variant="ghost" size="icon-sm" title="Save" onClick={() => act(async () => { await api.WriteTextFile(ws.id, path, draft!); setFile({ ...file!, text: draft }); }, "Saved", "Save failed")}><Save /></Button>}
        {file?.kind === "text" && <Button variant="ghost" size="icon-sm" title="Copy contents" onClick={async () => { if (await copyText(draft ?? file.text ?? "")) st.toast("info", "Copied to clipboard"); }}><Copy /></Button>}
        <Button variant="ghost" size="icon-sm" title="Rename" onClick={() => setRenaming(path)}><Pencil /></Button>
        <Button variant="ghost" size="icon-sm" title="Download…" onClick={() => act(() => api.DownloadFile(ws.id, path))}><Download /></Button>
        <Button variant="ghost" size="icon-sm" title="Open in external editor" onClick={() => act(() => api.OpenInEditor(ws.id, path))}><ExternalLink /></Button>
        <Button variant="ghost" size="icon-sm" title="Delete…" onClick={() => act(async () => { await api.DeletePath(ws.id, path); onClose(); st.set({ fileVersion: st.fileVersion + 1 }); }, "Deleted", "Delete failed")}><Trash /></Button>
        <Button variant="ghost" size="icon-sm" title="Close" onClick={onClose}><X /></Button>
      </div>
      <div className="min-h-0 flex-1 overflow-hidden">
        {err && <div className="p-3 text-[12px] text-destructive">{err}</div>}
        {!file && !err && <div className="flex justify-center p-6"><Spinner /></div>}
        {file?.kind === "image" && imgURL && <div className="flex h-full items-center justify-center overflow-auto bg-[repeating-conic-gradient(var(--muted)_0_25%,transparent_0_50%)] bg-[length:16px_16px] p-4"><img src={imgURL} alt={path} className="max-h-full max-w-full object-contain" /></div>}
        {file?.kind === "binary" && <Empty icon={<File />} title="Binary file">{formatBytes(file.size)} — download it to open locally.</Empty>}
        {file?.kind === "text" && isMd && mdView && <div className="h-full overflow-auto p-4 text-[13px]"><Markdown text={file.text ?? ""} /></div>}
        {file?.kind === "text" && !(isMd && mdView) && (
          <Suspense fallback={<div className="flex justify-center p-6"><Spinner /></div>}>
            <CodeEditor path={`${ws.id}/${path}`} value={draft ?? file.text ?? ""} language={languageFor(path)} readOnly={file.truncated} onChange={setDraft} />
          </Suspense>
        )}
        {file?.truncated && <div className="border-t px-2 py-1 text-[11px] text-warning">Large file: showing the first {formatBytes((file.text ?? "").length)} read-only.</div>}
      </div>
    </div>
  );
}

export function FileExplorer() {
  const st = useStore();
  const ws = activeWorkspace(st);
  const [root, setRoot] = useState<FileEntry[]>();
  const [err, setErr] = useState<string>();
  const [newDir, setNewDir] = useState<string>();
  const selected = st.openFile?.path;

  const load = useCallback(async () => {
    if (!ws) return;
    try { setRoot(await api.ListDir(ws.id, "")); setErr(undefined); } catch (e: any) { setErr(String(e?.message ?? e)); }
  }, [ws?.id]);
  useEffect(() => { void load(); }, [load, st.fileVersion]);

  if (!ws) return <Empty title="No workspace" />;
  const upload = async (fn: (wsId: string, destDir: string) => Promise<number>) => {
    try {
      const n = await fn(ws.id, "");
      if (n) { st.toast("success", `Uploaded ${n} file${n === 1 ? "" : "s"}`); st.set({ fileVersion: st.fileVersion + 1 }); }
    } catch (e) { st.fail("Upload failed", e); }
  };
  return (
    <div className="flex h-full min-h-0 flex-col">
      <div className="flex h-8 shrink-0 items-center gap-0.5 border-b px-2">
        <span className="flex-1 truncate text-[11px] text-muted-foreground" title={ws.projectDir}>{ws.projectDir || "project"}</span>
        <Button variant="ghost" size="icon-sm" title="Upload files…" onClick={() => upload(api.UploadFiles)}><Upload /></Button>
        <Button variant="ghost" size="icon-sm" title="Upload folder…" onClick={() => upload(api.UploadFolder)}><FolderUp /></Button>
        <Button variant="ghost" size="icon-sm" title="New folder" onClick={() => setNewDir("")}><FolderPlus /></Button>
        <Button variant="ghost" size="icon-sm" title="Refresh" onClick={() => st.set({ fileVersion: st.fileVersion + 1 })}><RefreshCw /></Button>
      </div>
      {newDir !== undefined && (
        <div className="border-b p-1.5">
          <Input autoFocus className="h-6 text-xs" placeholder="path/to/new-folder" value={newDir} onChange={(e) => setNewDir(e.target.value)} onKeyDown={async (e) => {
            if (e.key === "Escape") setNewDir(undefined);
            if (e.key === "Enter" && newDir) {
              try { await api.Mkdir(ws.id, newDir); st.set({ fileVersion: st.fileVersion + 1 }); } catch (er) { st.fail("Creating folder failed", er); }
              setNewDir(undefined);
            }
          }} />
        </div>
      )}
      <div className={cn("min-h-0 overflow-y-auto p-1", selected ? "h-2/5 shrink-0 border-b" : "flex-1")}>
        {err && <div className="p-2 text-[12px] text-destructive">{err}</div>}
        {!root && !err && <div className="flex justify-center p-4"><Spinner /></div>}
        {root?.length === 0 && <div className="p-3 text-[12px] text-muted-foreground">The project directory is empty. Import a project or clone a repository from the workspace settings.</div>}
        {root?.map((e) => <TreeNode key={e.path} entry={e} depth={0} selected={selected} onSelect={(f) => !f.dir && st.set({ openFile: { path: f.path } })} version={st.fileVersion} />)}
      </div>
      {selected && <div className="min-h-0 flex-1"><Preview path={selected} onClose={() => st.set({ openFile: undefined })} /></div>}
    </div>
  );
}
