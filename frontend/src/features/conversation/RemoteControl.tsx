import { useEffect, useState } from "react";
import { Copy, ExternalLink, QrCode, Smartphone, SquareTerminal } from "lucide-react";
import { api } from "../../api/backend";
import type { RemoteControlState } from "../../api/types";
import { useStore } from "../../stores/app";
import { copyText } from "../../lib/utils";
import { QRCode } from "../../components/QRCode";
import { Badge, Button, Spinner, StatusDot } from "../../components/ui";

const label: Record<RemoteControlState["state"], string> = {
  unsupported: "unsupported", disconnected: "off", connecting: "connecting", connected: "connected", failed: "failed",
};

/** Header control for Claude Remote Control on a conversation. */
export function RemoteControlButton({ sessionId }: { sessionId: string }) {
  const st = useStore();
  const state = st.remote[sessionId];
  const [open, setOpen] = useState(false);
  useEffect(() => {
    api.RemoteControlStatus(sessionId).then((s) => useStore.setState((x) => ({ remote: { ...x.remote, [sessionId]: s } }))).catch(() => {});
  }, [sessionId]);
  const s = state?.state ?? "disconnected";
  const dot = s === "connected" ? "ok" : s === "connecting" ? "busy" : s === "failed" ? "error" : "off";
  return (
    <div className="relative">
      <Button size="sm" variant="ghost" className="h-7" title="Claude Remote Control" onClick={() => setOpen(!open)}>
        <StatusDot status={dot} /> <Smartphone /> {label[s]}
      </Button>
      {open && <RemotePanel sessionId={sessionId} state={state} onClose={() => setOpen(false)} />}
    </div>
  );
}

function RemotePanel({ sessionId, state, onClose }: { sessionId: string; state?: RemoteControlState; onClose: () => void }) {
  const st = useStore();
  const [busy, setBusy] = useState(false);
  const [link, setLink] = useState<string>();
  const [showQR, setShowQR] = useState(false);
  const active = state?.state === "connecting" || state?.state === "connected";
  useEffect(() => setLink(undefined), [state?.hasLink]);
  const run = async (fn: () => Promise<unknown>, what: string) => {
    setBusy(true);
    try {
      await fn();
    } catch (e) {
      st.fail(what, e);
    } finally {
      setBusy(false);
    }
  };
  const revealLink = () => run(async () => setLink(await api.RemoteControlLink(sessionId)), "Getting the link failed");
  return (
    <div className="absolute right-0 top-8 z-30 w-80 rounded-md border bg-card p-3 text-[12.5px] shadow-xl">
      <div className="mb-2 flex items-center gap-2 font-medium">Remote Control <Badge>{state ? label[state.state] : "off"}</Badge><div className="flex-1" /><button onClick={onClose} className="text-muted-foreground">✕</button></div>
      <p className="mb-2 text-[11.5px] text-muted-foreground">
        {state?.mode === "terminal"
          ? "This Claude Code version cannot share a conversation, so it runs in a separate Remote Control session and the chat here is paused meanwhile. Permission prompts appear in the Remote Control client."
          : "Continue this conversation from the Claude app or web while it stays here: messages from both places appear in both, and permission prompts can be answered in either. Claude keeps running in the same sandbox. Not available in Bypass permissions mode."}
      </p>
      {state?.state === "unsupported" && <p className="mb-2 text-warning">{state.detail}</p>}
      {state?.state === "failed" && state.detail && <pre className="mb-2 max-h-28 overflow-auto whitespace-pre-wrap rounded bg-muted p-1.5 font-mono text-[10.5px]">{state.detail}</pre>}
      {active && state?.hasLink && (
        <div className="mb-2 space-y-2 rounded border p-2">
          <div className="text-[11.5px] text-muted-foreground">The session link grants access to this sandbox session. Treat it like a password.</div>
          {link ? (
            <>
              <div className="flex gap-1">
                <Button size="sm" variant="outline" onClick={async () => (await copyText(link)) && st.toast("info", "Link copied")}><Copy /> Copy</Button>
                <Button size="sm" variant="outline" onClick={() => api.OpenExternalURL(link).catch(() => {})}><ExternalLink /> Open</Button>
                <Button size="sm" variant="outline" onClick={() => setShowQR(!showQR)}><QrCode /> QR</Button>
              </div>
              {showQR && <div className="flex justify-center"><QRCode value={link} label="Remote Control session link" /></div>}
            </>
          ) : (
            <Button size="sm" variant="outline" onClick={revealLink}>Show session link</Button>
          )}
        </div>
      )}
      {active && state?.state === "connecting" && <div className="mb-2 flex items-center gap-2 text-muted-foreground"><Spinner /> Waiting for Claude to register the session…</div>}
      <div className="flex gap-2">
        {active ? (
          <>
            <Button size="sm" variant="destructive" disabled={busy} onClick={() => run(() => api.StopRemoteControl(sessionId), "Stopping Remote Control failed")}>Stop</Button>
            {state?.termId && <Button size="sm" variant="outline" onClick={() => st.openBottom({ id: state.termId!, kind: "terminal", title: "Remote Control", termId: state.termId })}><SquareTerminal /> Session terminal</Button>}
          </>
        ) : (
          <Button size="sm" disabled={busy || state?.state === "unsupported"} onClick={() => run(() => api.StartRemoteControl(sessionId), "Starting Remote Control failed")}>{busy && <Spinner />}Start Remote Control…</Button>
        )}
      </div>
    </div>
  );
}

/** True while Remote Control owns the conversation exclusively (fallback mode). */
export function remotePausesChat(state?: RemoteControlState) {
  return !!state && state.mode === "terminal" && (state.state === "connected" || state.state === "connecting");
}

/** Banner shown above the transcript while the conversation is remote. */
export function RemoteBanner({ sessionId }: { sessionId: string }) {
  const state = useStore((s) => s.remote[sessionId]);
  if (!state || (state.state !== "connected" && state.state !== "connecting")) return null;
  return (
    <div className="flex items-center gap-2 border-b bg-primary/8 px-4 py-1.5 text-[12px]">
      <Smartphone className="size-3.5 text-primary" />
      {remotePausesChat(state)
        ? "Remote Control is active — continue in the Claude app. The chat here resumes when you stop it; messages sent remotely are not shown here."
        : state.state === "connected"
          ? "Shared with Remote Control — you can continue here or in the Claude app."
          : "Starting Remote Control…"}
    </div>
  );
}
