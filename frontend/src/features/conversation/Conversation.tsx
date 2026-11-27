import { useEffect, useLayoutEffect, useMemo, useRef, useState } from "react";
import { ArrowDown, Bot, MessageSquare, Play } from "lucide-react";
import { activeWorkspace, envOf, useStore } from "../../stores/app";
import { Button, Empty, Spinner } from "../../components/ui";
import { ItemView } from "./ItemView";
import { Composer } from "./Composer";
import { RemoteBanner, remotePausesChat } from "./RemoteControl";
import { Header } from "./ConversationHeader";

export function Conversation() {
  const st = useStore();
  const ws = activeWorkspace(st);
  const env = envOf(st, ws);
  const sid = st.activeSession;
  const t = sid ? st.transcripts[sid] : undefined;
  const session = ws && sid ? st.sessions[ws.id]?.find((s) => s.id === sid) : undefined;
  const scroller = useRef<HTMLDivElement>(null);
  const [stick, setStick] = useState(true);
  const items = t?.items ?? [];
  const remoteActive = remotePausesChat(st.remote[sid ?? ""]);
  const busy = !!t?.busy || session?.status === "working" || session?.status === "waiting";
  const last = items[items.length - 1];
  const lastKey = useMemo(() => (last ? `${items.length}:${last.kind === "assistant" ? last.text.length : last.kind === "tool" ? last.status : ""}` : ""), [items.length, last]);

  useLayoutEffect(() => {
    const el = scroller.current;
    if (el && stick) el.scrollTop = el.scrollHeight;
  }, [lastKey, stick, sid]);
  useEffect(() => setStick(true), [sid]);

  if (!ws) {
    return (
      <Empty icon={<Bot />} title="No workspace selected">
        Create a workspace to start an isolated Claude Code environment for a project.
        <div className="mt-3"><Button onClick={() => st.set({ dialog: { kind: "workspace" } })}>Create workspace</Button></div>
      </Empty>
    );
  }
  if (!sid || !session) {
    return (
      <Empty icon={<MessageSquare />} title={ws.name}>
        {env?.state !== "connected" ? <>The worker for this workspace is {env?.state ?? "not configured"}. {env?.error}</> : "Start a conversation with Claude in this workspace."}
        <div className="mt-3"><Button disabled={env?.state !== "connected"} onClick={() => st.newSession(ws.id)}><Play /> New conversation</Button></div>
      </Empty>
    );
  }
  return (
    <div className="flex h-full min-h-0 flex-col">
      <Header sessionId={sid} />
      <RemoteBanner sessionId={sid} />
      <div className="relative min-h-0 flex-1">
        <div
          ref={scroller}
          className="h-full overflow-y-auto"
          onScroll={(e) => {
            const el = e.currentTarget;
            setStick(el.scrollHeight - el.scrollTop - el.clientHeight < 40);
          }}
        >
          <div className="mx-auto flex max-w-3xl flex-col gap-3.5 px-5 py-5">
            {!t && <div className="flex justify-center py-10"><Spinner /></div>}
            {t && items.length === 0 && <div className="py-16 text-center text-sm text-muted-foreground">Send a message to start. Claude runs inside the workspace container and can only see <span className="font-mono">{ws.projectDir || "the project directory"}</span>.</div>}
            {items.map((it) => <ItemView key={it.id} item={it} sessionId={sid} projectDir={ws.projectDir} />)}
            {busy && last?.kind !== "permission" && !(last?.kind === "assistant" && last.streaming) && (
              <div className="flex items-center gap-2 pl-9 text-[12px] text-muted-foreground"><Spinner /> Working…</div>
            )}
          </div>
        </div>
        {!stick && (
          <Button size="sm" variant="secondary" className="absolute bottom-3 left-1/2 -translate-x-1/2 shadow-md" onClick={() => setStick(true)}>
            <ArrowDown /> Latest
          </Button>
        )}
      </div>
      {!remoteActive && <Composer sessionId={sid} busy={busy} workspaceId={ws.id} />}
    </div>
  );
}
