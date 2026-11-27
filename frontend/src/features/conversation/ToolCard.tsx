import { useState } from "react";
import { Check, ChevronRight, FileText, Pencil, Search, SquareTerminal, Globe, Wrench, Bot, X, ShieldCheck } from "lucide-react";
import type { Item } from "./transcript";
import { cn, formatDuration } from "../../lib/utils";
import { Badge, Button, Spinner, Textarea } from "../../components/ui";

type ToolItem = Extract<Item, { kind: "tool" }>;
type PermItem = Extract<Item, { kind: "permission" }>;

const icons: Record<string, typeof Wrench> = {
  Bash: SquareTerminal, Read: FileText, Write: FileText, Edit: Pencil, MultiEdit: Pencil, NotebookEdit: Pencil,
  Grep: Search, Glob: Search, WebFetch: Globe, WebSearch: Globe, Task: Bot, Agent: Bot,
};

/** A one-line human summary of a tool call's input. */
export function summarize(name: string, input: any, projectDir?: string): string {
  if (!input || typeof input !== "object") return "";
  const rel = (p: string) => (projectDir && p?.startsWith(projectDir + "/") ? p.slice(projectDir.length + 1) : p);
  switch (name) {
    case "Bash": return input.description ? `${input.description} — ${input.command}` : input.command ?? "";
    case "Read": case "Write": case "Edit": case "MultiEdit": return rel(input.file_path ?? "");
    case "NotebookEdit": return rel(input.notebook_path ?? "");
    case "Grep": return `${input.pattern ?? ""}${input.path ? " in " + rel(input.path) : ""}`;
    case "Glob": return input.pattern ?? "";
    case "WebFetch": return input.url ?? "";
    case "WebSearch": return input.query ?? "";
    case "Task": case "Agent": return input.description ?? "";
    case "TodoWrite": return `${input.todos?.length ?? 0} items`;
  }
  const first = Object.values(input).find((v) => typeof v === "string");
  return typeof first === "string" ? first : "";
}

function Pre({ children, className }: { children: string; className?: string }) {
  return <pre className={cn("max-h-80 overflow-auto whitespace-pre-wrap break-all rounded bg-muted/60 px-2.5 py-2 font-mono text-[11.5px] leading-relaxed", className)}>{children}</pre>;
}

export function ToolCard({ item, projectDir }: { item: ToolItem; projectDir?: string }) {
  const [open, setOpen] = useState(false);
  const Icon = icons[item.name] ?? Wrench;
  const summary = summarize(item.name, item.input, projectDir);
  return (
    <div className={cn("rounded-md border bg-card/60 text-[12.5px]", item.parentId && "ml-6")}>
      <button className="flex w-full items-center gap-2 px-2.5 py-1.5 text-left hover:bg-accent/40" onClick={() => setOpen(!open)} aria-expanded={open}>
        <ChevronRight className={cn("size-3.5 shrink-0 text-muted-foreground transition-transform", open && "rotate-90")} />
        <Icon className="size-3.5 shrink-0 text-muted-foreground" />
        <span className="shrink-0 font-medium">{item.name}</span>
        <span className="min-w-0 flex-1 truncate font-mono text-[11.5px] text-muted-foreground">{summary}</span>
        {item.durationMs !== undefined && item.status !== "running" && <span className="shrink-0 text-[11px] text-muted-foreground">{formatDuration(item.durationMs)}</span>}
        {item.status === "running" && <Spinner className="text-primary" />}
        {item.status === "done" && <Check className="size-3.5 shrink-0 text-success" />}
        {item.status === "failed" && <X className="size-3.5 shrink-0 text-destructive" />}
      </button>
      {open && (
        <div className="space-y-2 border-t px-2.5 py-2">
          <div>
            <div className="mb-1 text-[10.5px] font-semibold uppercase tracking-wide text-muted-foreground">Input</div>
            <Pre>{item.input === undefined ? "—" : JSON.stringify(item.input, null, 2)}</Pre>
          </div>
          {(item.output || item.error) && (
            <div>
              <div className="mb-1 flex items-center gap-2 text-[10.5px] font-semibold uppercase tracking-wide text-muted-foreground">
                {item.error ? "Error" : "Output"}
                {item.truncated && <Badge variant="warning">truncated</Badge>}
              </div>
              <Pre className={item.error ? "text-destructive" : undefined}>{item.error ?? item.output ?? ""}</Pre>
            </div>
          )}
          <div className="text-[11px] text-muted-foreground">
            Status: {item.status} · started {new Date(item.startedAt).toLocaleTimeString()}
            {item.durationMs !== undefined && ` · ${formatDuration(item.durationMs)}`}
          </div>
        </div>
      )}
    </div>
  );
}

export function PermissionCard({ item, onRespond, projectDir }: { item: PermItem; onRespond: (allow: boolean, message: string) => Promise<void>; projectDir?: string }) {
  const [busy, setBusy] = useState(false);
  const [msg, setMsg] = useState("");
  const [showDeny, setShowDeny] = useState(false);
  const summary = summarize(item.toolName, item.input, projectDir);
  const respond = async (allow: boolean) => {
    setBusy(true);
    try {
      await onRespond(allow, allow ? "" : msg);
    } finally {
      setBusy(false);
    }
  };
  if (item.decision) {
    return (
      <div className="flex items-center gap-2 px-1 text-[12px] text-muted-foreground">
        <ShieldCheck className="size-3.5" />
        {item.toolName || "Tool"} permission {({ allow: "granted", deny: "denied", elsewhere: "answered in Remote Control" } as Record<string, string>)[item.decision] ?? "cancelled"}
        {summary && <span className="truncate font-mono text-[11px]">· {summary}</span>}
      </div>
    );
  }
  return (
    <div className="rounded-md border border-warning/50 bg-warning/5 p-3 text-[13px]" role="alertdialog" aria-label="Permission request">
      <div className="mb-2 flex items-center gap-2 font-medium">
        <ShieldCheck className="size-4 text-warning" />
        Claude wants to use <span className="font-mono">{item.toolName}</span>
      </div>
      {summary && <div className="mb-2 break-all font-mono text-[12px] text-muted-foreground">{summary}</div>}
      {item.reason && <div className="mb-2 text-[12px] text-muted-foreground">{item.reason}</div>}
      <details className="mb-3">
        <summary className="cursor-pointer text-[11px] text-muted-foreground">Full input</summary>
        <Pre className="mt-1">{JSON.stringify(item.input, null, 2)}</Pre>
      </details>
      {showDeny && <Textarea rows={2} className="mb-2" placeholder="Optional: tell Claude what to do instead" value={msg} onChange={(e) => setMsg(e.target.value)} />}
      <div className="flex gap-2">
        <Button size="sm" disabled={busy} onClick={() => respond(true)}>Allow</Button>
        {showDeny ? (
          <Button size="sm" variant="outline" disabled={busy} onClick={() => respond(false)}>Deny</Button>
        ) : (
          <Button size="sm" variant="outline" disabled={busy} onClick={() => setShowDeny(true)}>Deny…</Button>
        )}
      </div>
    </div>
  );
}
