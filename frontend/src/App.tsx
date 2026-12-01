import { useEffect } from "react";
import { Group, Panel, Separator } from "react-resizable-panels";
import { FileText, GitBranch, Globe, Layers, Box, Activity, BarChart3, PanelLeft, PanelRight, PanelBottom, ShieldCheck, X } from "lucide-react";
import { api, isDemo } from "./api/backend";
import { activeWorkspace, envOf, useStore, type RightTab } from "./stores/app";
import { Sidebar } from "./features/sidebar/Sidebar";
import { Conversation } from "./features/conversation/Conversation";
import { FileExplorer } from "./features/files/FileExplorer";
import { GitPanel } from "./features/git/GitPanel";
import { ContainersPanel } from "./features/containers/ContainersPanel";
import { MonitorPanel } from "./features/containers/MonitorPanel";
import { ArtifactsPanel } from "./features/files/ArtifactsPanel";
import { BottomPanel } from "./features/terminal/BottomPanel";
import { EnvironmentDialog } from "./features/settings/EnvironmentDialog";
import { SettingsDialog } from "./features/settings/SettingsDialog";
import { WorkspaceDialog } from "./features/settings/WorkspaceDialog";
import { applyTheme } from "./features/settings/theme";
import { SetupWizard } from "./features/setup/SetupWizard";
import { PreviewsPanel } from "./features/previews/PreviewsPanel";
import { UsageDashboard } from "./features/usage/UsageDashboard";
import { UsagePanel } from "./features/usage/UsagePanel";
import { AlertIcon, Button, StatusDot } from "./components/ui";
import { cn } from "./lib/utils";

const rightTabs: { id: RightTab; title: string; icon: typeof FileText }[] = [
  { id: "files", title: "Files", icon: FileText },
  { id: "git", title: "Git", icon: GitBranch },
  { id: "previews", title: "Previews", icon: Globe },
  { id: "artifacts", title: "Artifacts", icon: Layers },
  { id: "containers", title: "Containers", icon: Box },
  { id: "monitor", title: "Monitor", icon: Activity },
  { id: "usage", title: "Usage", icon: BarChart3 },
];

function RightPanel() {
  const st = useStore();
  return (
    <div className="flex h-full min-h-0 flex-col overflow-hidden border-l bg-background">
      <div className="flex h-11 shrink-0 items-end gap-0.5 overflow-x-auto overflow-y-hidden border-b px-1.5 [scrollbar-width:none]">
        {rightTabs.map(({ id, title, icon: Icon }) => (
          <button key={id} onClick={() => st.set({ rightTab: id })} className={cn("relative flex h-9 shrink-0 items-center gap-1.5 px-2.5 text-xs font-medium", st.rightTab === id ? "text-foreground after:absolute after:inset-x-1 after:-bottom-px after:h-0.5 after:rounded after:bg-primary" : "text-muted-foreground hover:text-foreground")}>
            <Icon className="size-3.5" />{title}
          </button>
        ))}
      </div>
      <div className="min-h-0 flex-1">
        {st.rightTab === "files" && <FileExplorer />}
        {st.rightTab === "git" && <GitPanel />}
        {st.rightTab === "previews" && <PreviewsPanel />}
        {st.rightTab === "artifacts" && <ArtifactsPanel />}
        {st.rightTab === "containers" && <ContainersPanel />}
        {st.rightTab === "monitor" && <MonitorPanel />}
        {st.rightTab === "usage" && <UsagePanel />}
      </div>
    </div>
  );
}

function StatusBar() {
  const st = useStore();
  const ws = activeWorkspace(st);
  const env = envOf(st, ws);
  return (
    <div className="flex h-6 shrink-0 items-center gap-3 border-t bg-muted/40 px-2 text-[11px] text-muted-foreground">
      <Button variant="ghost" size="icon-sm" className="size-5" title="Toggle sidebar (Ctrl+B)" onClick={() => st.set({ showSidebar: !st.showSidebar })}><PanelLeft /></Button>
      {env && (
        <span className="flex items-center gap-1.5">
          <StatusDot status={env.state === "connected" ? (env.hello?.docker.rootless ? "ok" : "warn") : env.state === "connecting" ? "busy" : "error"} />
          {env.name}: {env.state === "connected" ? `worker ${env.hello?.workerVersion}, Docker ${env.hello?.docker.available ? (env.hello.docker.rootless ? "rootless" : "rootful") : "unavailable"}` : env.state}
        </span>
      )}
      {env?.state === "connected" && env.hello && !env.hello.docker.available && <span className="flex items-center gap-1 text-destructive"><AlertIcon className="size-3" />{env.hello.docker.error}</span>}
      <div className="flex-1" />
      <Button variant="ghost" size="icon-sm" className="size-5" title="Toggle bottom panel (Ctrl+`)" onClick={() => st.set({ showBottom: !st.showBottom })}><PanelBottom /></Button>
      <Button variant="ghost" size="icon-sm" className="size-5" title="Toggle right panel (Ctrl+J)" onClick={() => st.set({ showRight: !st.showRight })}><PanelRight /></Button>
    </div>
  );
}

/** Shown when the active environment failed critical security checks. */
function SecurityBanner() {
  const st = useStore();
  const env = envOf(st, activeWorkspace(st));
  const failed = env ? st.criticalChecks[env.id] ?? [] : [];
  if (!failed.length) return null;
  return (
    <div className="flex items-center gap-2 border-b border-destructive/40 bg-destructive/10 px-3 py-1.5 text-[12.5px]">
      <AlertIcon className="size-4 shrink-0 text-destructive" />
      <span className="min-w-0 flex-1 truncate">Agent launch is blocked on {env!.name}: {failed.join("; ")}</span>
      <Button size="sm" variant="outline" onClick={() => st.set({ dialog: { kind: "setup", editId: "repair" } })}><ShieldCheck /> Repair…</Button>
    </div>
  );
}

/** Development builds in a browser use scripted fake data; say so plainly. */
function DemoBanner() {
  if (!isDemo) return null;
  return (
    <div className="flex items-center gap-2 border-b border-warning/40 bg-warning/10 px-3 py-1.5 text-[12.5px]">
      <AlertIcon className="size-4 shrink-0 text-warning" />
      <span className="min-w-0 flex-1 truncate">
        Demo mode: fake data and scripted replies, no agent runs and no files change. Install the package and start the J-AI-L app to use Claude.
      </span>
    </div>
  );
}

function Toasts() {
  const toasts = useStore((s) => s.toasts);
  return (
    <div className="pointer-events-none fixed bottom-8 right-4 z-[60] flex w-96 flex-col gap-2">
      {toasts.map((t) => (
        <div key={t.id} className={cn("pointer-events-auto rounded-md border bg-card px-3 py-2.5 text-[12.5px] shadow-lg", t.kind === "error" && "border-destructive/50")}>
          <div className="flex items-start gap-2">
            <div className="min-w-0 flex-1">
              <div className={cn("font-medium", t.kind === "error" && "text-destructive", t.kind === "success" && "text-success")}>{t.title}</div>
              {t.detail && <div className="mt-0.5 break-words text-[11.5px] text-muted-foreground">{t.detail}</div>}
            </div>
            <button onClick={() => useStore.setState((s) => ({ toasts: s.toasts.filter((x) => x.id !== t.id) }))}><X className="size-3.5 opacity-60" /></button>
          </div>
        </div>
      ))}
    </div>
  );
}

export default function App() {
  const st = useStore();

  useEffect(() => {
    void st.init();
    api.GetSettings().then((s) => applyTheme(s.theme)).catch(() => applyTheme("system"));
    const mq = window.matchMedia("(prefers-color-scheme: dark)");
    const onMq = () => api.GetSettings().then((s) => s.theme === "system" && applyTheme("system")).catch(() => {});
    mq.addEventListener("change", onMq);
    return () => mq.removeEventListener("change", onMq);
  }, []);

  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      const s = useStore.getState();
      if (!(e.ctrlKey || e.metaKey)) return;
      if (e.key === "b") { e.preventDefault(); s.set({ showSidebar: !s.showSidebar }); }
      else if (e.key === "j") { e.preventDefault(); s.set({ showRight: !s.showRight }); }
      else if (e.key === "`") { e.preventDefault(); s.set({ showBottom: !s.showBottom }); }
      else if (e.key === "n" && !e.shiftKey && s.activeWorkspace) { e.preventDefault(); void s.newSession(s.activeWorkspace); }
      else if (e.key === "T" && e.shiftKey && s.activeWorkspace) {
        e.preventDefault();
        api.OpenTerminal(s.activeWorkspace, "agent", "", 120, 30).then((r) => s.openBottom({ id: r.termId, kind: "terminal", title: "agent", termId: r.termId })).catch((er) => s.fail("Opening terminal failed", er));
      }
    };
    window.addEventListener("keydown", onKey);
    // Never let the webview navigate away (e.g. a dropped file or a stray link).
    const block = (e: DragEvent) => e.preventDefault();
    window.addEventListener("dragover", block);
    window.addEventListener("drop", block);
    return () => { window.removeEventListener("keydown", onKey); window.removeEventListener("dragover", block); window.removeEventListener("drop", block); };
  }, []);

  return (
    <div className="flex h-full flex-col">
      <DemoBanner />
      <SecurityBanner />
      <div className="min-h-0 flex-1">
        {st.view === "usage" ? <UsageDashboard /> : (
        <Group orientation="horizontal" id="main-h">
          {st.showSidebar && (
            <>
              <Panel id="sidebar" defaultSize="18%" minSize={200} maxSize={420}><Sidebar /></Panel>
              <Separator className="resize-handle w-px" />
            </>
          )}
          <Panel id="center" defaultSize="50%" minSize={360}>
            <Group orientation="vertical" id="center-v">
              <Panel id="conversation" defaultSize="68%" minSize={200}><Conversation /></Panel>
              {st.showBottom && (
                <>
                  <Separator className="resize-handle h-px" />
                  <Panel id="bottom" defaultSize="32%" minSize={120}><BottomPanel /></Panel>
                </>
              )}
            </Group>
          </Panel>
          {st.showRight && (
            <>
              <Separator className="resize-handle w-px" />
              <Panel id="right" defaultSize="32%" minSize={280}><RightPanel /></Panel>
            </>
          )}
        </Group>
        )}
      </div>
      <StatusBar />
      <Toasts />
      {st.dialog?.kind === "workspace" && <WorkspaceDialog editId={st.dialog.editId} />}
      {st.dialog?.kind === "environment" && <EnvironmentDialog editId={st.dialog.editId} />}
      {st.dialog?.kind === "settings" && <SettingsDialog />}
      {st.dialog?.kind === "setup" && <SetupWizard initialMode={st.dialog.editId as any} />}
    </div>
  );
}
