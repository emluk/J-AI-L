import { useEffect, useLayoutEffect, useRef, useState } from "react";
import { FileText, Image as ImageIcon, Paperclip, Send, Square, X } from "lucide-react";
import { api, b64ToBytes } from "../../api/backend";
import { useStore } from "../../stores/app";
import type { AttachmentRef } from "../../api/types";
import { formatBytes } from "../../lib/utils";
import { Button, Spinner } from "../../components/ui";

export function Composer({ sessionId, busy, workspaceId }: { sessionId: string; busy: boolean; workspaceId: string }) {
  const [text, setText] = useState("");
  const [atts, setAtts] = useState<AttachmentRef[]>([]);
  const [sending, setSending] = useState(false);
  const ref = useRef<HTMLTextAreaElement>(null);
  const { fail, pendingDrop } = useStore();

  useEffect(() => ref.current?.focus(), [sessionId]);
  // Auto-grow with the content; re-measure when the column width changes.
  useLayoutEffect(() => {
    const el = ref.current;
    if (!el) return;
    const fit = () => {
      el.style.height = "0px";
      el.style.height = Math.min(Math.max(el.scrollHeight, 40), 260) + "px";
    };
    fit();
    const ro = new ResizeObserver(fit);
    ro.observe(el.parentElement!);
    return () => ro.disconnect();
  }, [text]);

  const send = async () => {
    if ((!text.trim() && !atts.length) || sending || busy) return;
    setSending(true);
    try {
      await api.SendPrompt(sessionId, text, atts.map((a) => a.token));
      setText("");
      setAtts([]);
    } catch (e) {
      fail("Sending the prompt failed", e);
    } finally {
      setSending(false);
    }
  };

  const attachDrop = async (mode: "attach" | "upload") => {
    if (!pendingDrop) return;
    const tok = pendingDrop.token;
    useStore.setState({ pendingDrop: undefined });
    try {
      if (mode === "attach") setAtts([...atts, ...(await api.AttachDrop(tok))]);
      else {
        const n = await api.UploadDrop(tok, workspaceId, "");
        useStore.getState().toast("success", `Uploaded ${n} file${n === 1 ? "" : "s"} to the workspace`);
      }
    } catch (e) {
      fail("Dropped files could not be used", e);
    }
  };

  return (
    <div className="border-t bg-background px-4 pb-3 pt-2">
      {pendingDrop && (
        <div className="mb-2 flex items-center gap-2 rounded-md border border-primary/40 bg-primary/5 px-3 py-2 text-[12.5px]">
          <span className="min-w-0 flex-1 truncate">Dropped: {pendingDrop.names.join(", ")}</span>
          <Button size="sm" onClick={() => attachDrop("attach")}>Attach to prompt</Button>
          <Button size="sm" variant="outline" onClick={() => attachDrop("upload")}>Upload to workspace</Button>
          <Button size="icon-sm" variant="ghost" onClick={() => useStore.setState({ pendingDrop: undefined })}><X /></Button>
        </div>
      )}
      <div className="rounded-lg border bg-card focus-within:ring-2 focus-within:ring-ring">
        {atts.length > 0 && (
          <div className="flex flex-wrap gap-1.5 border-b px-2.5 py-2">
            {atts.map((a) => (
              <div key={a.token} className="flex items-center gap-1.5 rounded bg-muted px-1.5 py-1 text-[11.5px]">
                {a.preview ? <img src={URL.createObjectURL(new Blob([b64ToBytes(a.preview) as BlobPart], { type: a.mediaType }))} className="size-6 rounded object-cover" alt="" /> : a.mediaType.startsWith("image/") ? <ImageIcon className="size-3.5" /> : <FileText className="size-3.5" />}
                <span className="max-w-40 truncate">{a.name}</span>
                <span className="text-muted-foreground">{formatBytes(a.size)}</span>
                <button onClick={() => setAtts(atts.filter((x) => x.token !== a.token))} aria-label="Remove attachment"><X className="size-3" /></button>
              </div>
            ))}
          </div>
        )}
        <textarea
          ref={ref}
          rows={1}
          value={text}
          onChange={(e) => setText(e.target.value)}
          onKeyDown={(e) => {
            if (e.key === "Enter" && !e.shiftKey && !e.nativeEvent.isComposing) {
              e.preventDefault();
              void send();
            }
            if (e.key === "Escape" && busy) void api.CancelSession(sessionId);
          }}
          placeholder={busy ? "Claude is working… (Esc to cancel)" : "Ask Claude to build, fix or explain something…"}
          className="block max-h-64 w-full resize-none bg-transparent px-3 py-2.5 text-[13.5px] outline-none placeholder:text-muted-foreground"
        />
        <div className="flex items-center gap-1 px-2 pb-2">
          <Button variant="ghost" size="icon-sm" title="Attach files" onClick={async () => {
            try { setAtts([...atts, ...(await api.PickAttachments())]); } catch (e) { fail("Attaching failed", e); }
          }}><Paperclip /></Button>
          <span className="text-[11px] text-muted-foreground">Enter to send · Shift+Enter for a new line</span>
          <div className="flex-1" />
          {busy ? (
            <Button size="sm" variant="secondary" onClick={() => api.CancelSession(sessionId).catch((e) => fail("Cancel failed", e))}>
              <Square className="fill-current" /> Stop
            </Button>
          ) : (
            <Button size="sm" onClick={send} disabled={sending || (!text.trim() && !atts.length)}>
              {sending ? <Spinner /> : <Send />} Send
            </Button>
          )}
        </div>
      </div>
    </div>
  );
}
