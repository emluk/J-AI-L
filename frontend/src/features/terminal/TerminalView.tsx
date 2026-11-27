import { useEffect, useRef, useState } from "react";
import { Terminal as XTerm } from "@xterm/xterm";
import { FitAddon } from "@xterm/addon-fit";
import { Copy, ExternalLink, X } from "lucide-react";
import { api, b64ToBytes, events } from "../../api/backend";
import { useStore } from "../../stores/app";
import { cn, copyText, readClipboard } from "../../lib/utils";
import { Button } from "../../components/ui";

interface TermData { termId: string; offset: number; data?: string; exited: boolean; code: number; openUrl?: string }

export function TerminalView({ termId, active }: { termId: string; active: boolean }) {
  const host = useRef<HTMLDivElement>(null);
  const term = useRef<XTerm>(undefined);
  const fit = useRef<FitAddon>(undefined);
  const theme = useStore((s) => s.theme);
  const st = useStore();
  // A page a program in the sandbox asked to open (e.g. Claude's login page).
  const [openUrl, setOpenUrl] = useState<string>();

  useEffect(() => {
    const t = new XTerm({
      fontFamily: "JetBrains Mono, ui-monospace, monospace",
      fontSize: 12.5,
      cursorBlink: true,
      allowProposedApi: false,
      scrollback: 10000,
      rightClickSelectsWord: false,
      // Agent-controlled output: do not let OSC 8 hyperlinks open anything.
      linkHandler: { activate: () => {}, allowNonHttpProtocols: false },
    });
    const f = new FitAddon();
    t.loadAddon(f);
    t.open(host.current!);
    term.current = t;
    fit.current = f;
    setTimeout(() => f.fit(), 0);
    // Live chunks arriving before the scrollback is attached are buffered;
    // afterwards only chunks at or after the attach offset are applied.
    let attachedAt: number | undefined;
    const pending: TermData[] = [];
    const apply = (d: TermData) => {
      if (d.openUrl) setOpenUrl(d.openUrl);
      if (d.data && d.offset >= (attachedAt ?? 0)) t.write(b64ToBytes(d.data));
      if (d.exited) t.write(`\r\n\x1b[2m[process exited with code ${d.code}]\x1b[0m\r\n`);
    };
    const off = events.on("term:data", (d: TermData) => {
      if (d.termId !== termId) return;
      if (attachedAt === undefined) pending.push(d);
      else apply(d);
    });
    api.AttachTerminal(termId)
      .then((r) => {
        if (r.data) t.write(b64ToBytes(r.data));
        attachedAt = r.offset;
      })
      .catch(() => (attachedAt = 0))
      .finally(() => pending.splice(0).forEach(apply));
    const sub = t.onData((data) => void api.TerminalInput(termId, data).catch(() => {}));
    const rs = t.onResize(({ cols, rows }) => void api.TerminalResize(termId, cols, rows).catch(() => {}));
    const copy = () => {
      const sel = t.getSelection();
      if (sel) void copyText(sel);
      return !!sel;
    };
    const paste = () => void readClipboard().then((txt) => txt && t.paste(txt));
    t.attachCustomKeyEventHandler((e) => {
      if (e.type !== "keydown" || !e.ctrlKey) return true;
      // Ctrl+Shift+C / V always copy and paste; plain Ctrl+C copies when text
      // is selected and otherwise interrupts as usual.
      if (e.shiftKey && e.code === "KeyC") { copy(); return false; }
      if (e.shiftKey && e.code === "KeyV") { paste(); return false; }
      if (!e.shiftKey && e.code === "KeyC" && t.hasSelection()) { copy(); t.clearSelection(); return false; }
      return true;
    });
    // Right click: copy the selection, or paste when nothing is selected.
    const onContext = (e: MouseEvent) => {
      e.preventDefault();
      if (copy()) t.clearSelection();
      else paste();
    };
    host.current!.addEventListener("contextmenu", onContext);
    const el = host.current!;
    const ro = new ResizeObserver(() => { try { f.fit(); } catch { /* hidden */ } });
    ro.observe(el);
    return () => { off(); sub.dispose(); rs.dispose(); ro.disconnect(); el.removeEventListener("contextmenu", onContext); t.dispose(); };
  }, [termId]);

  useEffect(() => {
    if (!term.current) return;
    term.current.options.theme = theme === "dark" ? { background: "#16171b", foreground: "#e4e4e7", selectionBackground: "#3b4a7a" } : { background: "#ffffff", foreground: "#1f2328", cursor: "#1f2328", selectionBackground: "#c8d6ff" };
  }, [theme]);
  useEffect(() => { if (active) { setTimeout(() => { try { fit.current?.fit(); } catch { /* */ } term.current?.focus(); }, 0); } }, [active]);

  let host_ = "";
  try { host_ = openUrl ? new URL(openUrl).host : ""; } catch { /* validated by the controller */ }
  return (
    <div className={cn("flex h-full w-full flex-col", !active && "hidden")}>
      {openUrl && (
        <div className="flex shrink-0 items-center gap-2 border-b bg-muted/50 px-2 py-1 text-[12px]">
          <ExternalLink className="size-3.5 shrink-0 text-muted-foreground" />
          <span className="min-w-0 flex-1 truncate" title={openUrl}>
            A program in the sandbox wants to open a page on <b>{host_}</b>. If the page shows a code, paste it here (right-click or Ctrl+Shift+V).
          </span>
          <Button size="sm" variant="default" onClick={() => api.OpenExternalURL(openUrl).catch((e) => st.fail("Opening the page failed", e))}><ExternalLink /> Open in browser</Button>
          <Button size="sm" variant="outline" onClick={async () => (await copyText(openUrl)) ? st.toast("info", "Link copied") : st.fail("Copying failed", "clipboard unavailable")}><Copy /> Copy link</Button>
          <Button size="icon-sm" variant="ghost" title="Dismiss" onClick={() => setOpenUrl(undefined)}><X /></Button>
        </div>
      )}
      <div ref={host} className="min-h-0 w-full flex-1 px-2 py-1" />
    </div>
  );
}
