import { Bot, FileText, Paperclip, Smartphone } from "lucide-react";
import { api } from "../../api/backend";
import { useStore } from "../../stores/app";
import type { Item } from "./transcript";
import { cn } from "../../lib/utils";
import { Markdown } from "../../components/Markdown";
import { PermissionCard, ToolCard } from "./ToolCard";
import { AlertIcon, Badge } from "../../components/ui";

export function ItemView({ item, sessionId, projectDir }: { item: Item; sessionId: string; projectDir?: string }) {
  const fail = useStore((s) => s.fail);
  switch (item.kind) {
    case "user":
      return (
        <div className="flex flex-col items-end gap-0.5">
          {item.remote && <span className="flex items-center gap-1 text-[10.5px] text-muted-foreground"><Smartphone className="size-3" /> via Remote Control</span>}
          <div className="max-w-[85%] rounded-lg bg-primary/12 px-3.5 py-2 text-[13.5px] whitespace-pre-wrap break-words">
            {item.text}
            {item.attachments?.length ? (
              <div className="mt-1.5 flex flex-wrap gap-1">
                {item.attachments.map((a) => <Badge key={a}><Paperclip className="size-3" />{a.split("/").pop()}</Badge>)}
              </div>
            ) : null}
          </div>
        </div>
      );
    case "assistant":
      return (
        <div className="flex gap-3">
          <div className="mt-0.5 flex size-6 shrink-0 items-center justify-center rounded-full bg-primary/15 text-primary"><Bot className="size-3.5" /></div>
          <div className="min-w-0 flex-1 text-[13.5px]">
            <Markdown text={item.text} />
            {item.streaming && <span className="ml-0.5 inline-block h-3.5 w-1.5 animate-pulse bg-foreground/60 align-middle" />}
          </div>
        </div>
      );
    case "tool":
      return <div className="pl-9"><ToolCard item={item} projectDir={projectDir} /></div>;
    case "permission":
      return (
        <div className="pl-9">
          <PermissionCard item={item} projectDir={projectDir} onRespond={(allow, msg) => api.RespondPermission(sessionId, item.id.slice(2), allow, msg).catch((e) => fail("Permission response failed", e))} />
        </div>
      );
    case "files":
      return (
        <div className="flex flex-wrap items-center gap-1.5 pl-9 text-[12px] text-muted-foreground">
          <FileText className="size-3.5" />
          {item.changes.map((c) => (
            <button key={c.path} className="rounded bg-muted px-1.5 py-0.5 font-mono text-[11px] hover:bg-accent" onClick={() => useStore.setState({ openFile: { path: c.path }, rightTab: "files", showRight: true })}>
              <span className={cn(c.type === "created" ? "text-success" : c.type === "deleted" ? "text-destructive" : "text-warning")}>{c.type === "created" ? "+" : c.type === "deleted" ? "−" : "~"}</span> {c.path}
            </button>
          ))}
        </div>
      );
    case "notice":
      return (
        <div className={cn("mx-9 flex items-start gap-2 rounded-md border px-3 py-2 text-[12.5px]", item.level === "error" ? "border-destructive/40 bg-destructive/5 text-destructive" : item.level === "warn" ? "border-warning/40 bg-warning/5" : "border-border bg-muted/40 text-muted-foreground")}>
          {item.level !== "info" && <AlertIcon className="mt-0.5 size-3.5 shrink-0" />}
          <div className="min-w-0">
            <div>{item.text}</div>
            {item.detail && (
              <details className="mt-1">
                <summary className="cursor-pointer text-[11px] opacity-80">Details</summary>
                <pre className="mt-1 max-h-48 overflow-auto whitespace-pre-wrap font-mono text-[11px]">{item.detail}</pre>
              </details>
            )}
          </div>
        </div>
      );
  }
}
