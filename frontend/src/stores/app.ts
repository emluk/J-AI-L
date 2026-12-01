import { create } from "zustand";
import { api, describeError, events } from "../api/backend";
import { build, emptyTranscript, reduce, type Transcript } from "../features/conversation/transcript";
import type * as T from "../api/types";

export type RightTab = "files" | "git" | "previews" | "artifacts" | "containers" | "monitor" | "usage";
export type BottomTab = { id: string; kind: "terminal" | "logs" | "agentlog" | "diagnostics" | "progress"; title: string; termId?: string; containerId?: string };

export interface Toast { id: number; kind: "error" | "info" | "success"; title: string; detail?: string }

interface State {
  envs: T.Environment[];
  workspaces: T.Workspace[];
  templates: Record<string, T.Template[]>;
  sessions: Record<string, T.Session[]>; // by workspace
  transcripts: Record<string, Transcript>; // by session
  activeWorkspace?: string;
  activeSession?: string;
  rightTab: RightTab;
  showRight: boolean;
  showBottom: boolean;
  showSidebar: boolean;
  bottomTabs: BottomTab[];
  activeBottom?: string;
  dialog?: { kind: "workspace" | "environment" | "settings" | "setup"; editId?: string };
  toasts: Toast[];
  progress: string[];
  fileVersion: number; // bumped on file.* events to refresh explorers
  containerVersion: number;
  previewVersion: number;
  remote: Record<string, T.RemoteControlState>; // by session
  criticalChecks: Record<string, string[]>; // by environment
  pendingDrop?: { token: string; names: string[] };
  openFile?: { path: string; diff?: { staged: boolean } };
  theme: string; // active theme id, see features/settings/theme.ts
  /** "usage" shows the Usage & Costs dashboard instead of the workspace. */
  view: "main" | "usage";
  /** Bumped when stored usage changed (the backend throttles these events). */
  usageVersion: number;
  usageSettings?: T.UsageSettings;

  init(): Promise<void>;
  refreshEnvs(): Promise<void>;
  refreshWorkspaces(): Promise<void>;
  loadTemplates(envId: string): Promise<void>;
  selectWorkspace(id?: string): Promise<void>;
  refreshSessions(wsId: string): Promise<void>;
  selectSession(id?: string): Promise<void>;
  newSession(wsId: string): Promise<void>;
  set(p: Partial<State>): void;
  toast(kind: Toast["kind"], title: string, detail?: string): void;
  fail(title: string, e: unknown): void;
  openBottom(tab: BottomTab): void;
  reattachTerminals(wsId: string): Promise<void>;
  closeBottom(id: string): void;
}

let toastN = 0;

export const useStore = create<State>((set, get) => ({
  envs: [], workspaces: [], templates: {}, sessions: {}, transcripts: {},
  rightTab: "files", showRight: true, showBottom: false, showSidebar: true,
  bottomTabs: [], toasts: [], progress: [], fileVersion: 0, containerVersion: 0, previewVersion: 0, remote: {}, criticalChecks: {}, theme: "dark",
  view: "main", usageVersion: 0,

  set: (p) => set(p),

  toast(kind, title, detail) {
    const id = ++toastN;
    set((s) => ({ toasts: [...s.toasts, { id, kind, title, detail }] }));
    setTimeout(() => set((s) => ({ toasts: s.toasts.filter((t) => t.id !== id) })), kind === "error" ? 9000 : 4000);
  },

  fail(title, e) {
    const d = describeError(e);
    if (d.kind === "cancelled") return;
    if (d.kind === "blocked") {
      get().toast("error", "Blocked by security checks", d.message);
      return;
    }
    const prefix = d.kind === "connection" ? "Connection to worker failed — " : "";
    get().toast("error", title, prefix + d.message);
  },

  async init() {
    events.on("env:state", (env: T.Environment) => {
      set((s) => ({ envs: s.envs.some((e) => e.id === env.id) ? s.envs.map((e) => (e.id === env.id ? env : e)) : [...s.envs, env] }));
    });
    events.on("agent:event", (e: T.AgentEvent) => {
      const sid = e.sessionId;
      if (e.type.startsWith("file.")) set((s) => ({ fileVersion: s.fileVersion + 1 }));
      if (e.type.startsWith("container.")) set((s) => ({ containerVersion: s.containerVersion + 1 }));
      if (e.type.startsWith("preview.")) set((s) => ({ previewVersion: s.previewVersion + 1 }));
      if (e.type === "preview.failed") get().toast("error", "Preview exposure failed", `${e.payload.service}: ${e.payload.exposure?.error ?? ""}`);
      if (e.type === "remote_control.status" && sid) set((s) => ({ remote: { ...s.remote, [sid]: e.payload } }));
      if (e.type === "remote_control.failed") get().toast("error", "Remote Control stopped", e.payload.detail);
      if (!sid) {
        if (e.type === "container.failed") get().toast("error", "Container failed", `${e.payload.name ?? e.payload.containerId}: ${e.payload.error ?? ""}`);
        return;
      }
      set((s) => {
        const cur = s.transcripts[sid];
        if (!cur) return {};
        const next = reduce(cur, e);
        return next === cur ? {} : { transcripts: { ...s.transcripts, [sid]: next } };
      });
      if (["session.completed", "session.started", "session.resumed", "session.failed", "user.message", "permission.requested"].includes(e.type)) {
        const ws = e.workspaceId;
        if (ws) void get().refreshSessions(ws);
      }
    });
    events.on("progress", (p: { channel: string; line: string }) => {
      set((s) => ({ progress: [...s.progress.slice(-2000), `[${p.channel}] ${p.line.trimEnd()}`] }));
    });
    events.on("usage:changed", () => set((s) => ({ usageVersion: s.usageVersion + 1 })));
    events.on("usage:status", () => { api.GetUsageSettings().then((u) => set({ usageSettings: u })).catch(() => {}); });
    events.on("usage:budget", (a: { name: string; threshold: number; percent: number; metric: string }) => {
      const what = a.metric === "tokens" ? "token" : a.metric === "api_cost" ? "estimated API cost" : "API-equivalent";
      get().toast(a.threshold >= 100 ? "error" : "info", `Budget “${a.name}” reached ${a.threshold}%`,
        `Currently at ${a.percent.toFixed(0)}% of the ${what} budget. Agents keep running; this is a local notification only.`);
    });
    api.GetUsageSettings().then((u) => set({ usageSettings: u })).catch(() => {});
    events.on("file:drop", (d: { token: string; names: string[] }) => set({ pendingDrop: d }));
    events.on("env:validation", (v: { environmentId: string; critical: string[] | null }) => {
      set((s) => ({ criticalChecks: { ...s.criticalChecks, [v.environmentId]: v.critical ?? [] } }));
    });
    await get().refreshEnvs();
    await get().refreshWorkspaces();
    if (get().envs.length === 0) set({ dialog: { kind: "setup" } });
    const first = get().workspaces.find((w) => !w.archived);
    if (first) await get().selectWorkspace(first.id);
  },

  async refreshEnvs() {
    try {
      set({ envs: await api.ListEnvironments() });
    } catch (e) {
      get().fail("Loading environments failed", e);
    }
  },

  async refreshWorkspaces() {
    try {
      set({ workspaces: await api.ListWorkspaces() });
    } catch (e) {
      get().fail("Loading workspaces failed", e);
    }
  },

  async loadTemplates(envId) {
    try {
      const t = await api.ListTemplates(envId);
      set((s) => ({ templates: { ...s.templates, [envId]: t } }));
    } catch (e) {
      get().fail("Loading templates failed", e);
    }
  },

  async selectWorkspace(id) {
    set({ activeWorkspace: id, activeSession: undefined, openFile: undefined });
    if (!id) return;
    await get().refreshSessions(id);
    void get().reattachTerminals(id);
    const first = get().sessions[id]?.[0];
    if (first) await get().selectSession(first.id);
  },

  async refreshSessions(wsId) {
    try {
      const list = await api.ListSessions(wsId);
      set((s) => ({ sessions: { ...s.sessions, [wsId]: list } }));
    } catch (e) {
      get().fail("Loading conversations failed", e);
    }
  },

  async selectSession(id) {
    set({ activeSession: id });
    if (!id) return;
    try {
      const evs = await api.GetSessionEvents(id);
      set((s) => {
        // Merge with anything that streamed in while loading.
        const live = s.transcripts[id];
        let t = build(evs);
        if (live) for (const it of live.items) if (t.index[it.id] === undefined && it.kind === "assistant" && it.streaming) t = { ...t, items: [...t.items, it], index: { ...t.index, [it.id]: t.items.length } };
        return { transcripts: { ...s.transcripts, [id]: t } };
      });
    } catch (e) {
      set((s) => ({ transcripts: { ...s.transcripts, [id]: emptyTranscript() } }));
      get().fail("Loading conversation failed", e);
    }
  },

  async newSession(wsId) {
    try {
      const s = await api.CreateSession(wsId, { title: "", model: "", permissionMode: "" });
      set((st) => ({ transcripts: { ...st.transcripts, [s.id]: emptyTranscript() } }));
      await get().refreshSessions(wsId);
      await get().selectSession(s.id);
    } catch (e) {
      get().fail("Starting a new conversation failed", e);
      await get().refreshSessions(wsId);
    }
  },

  openBottom(tab) {
    set((s) => ({ bottomTabs: s.bottomTabs.some((t) => t.id === tab.id) ? s.bottomTabs : [...s.bottomTabs, tab], activeBottom: tab.id, showBottom: true }));
  },

  // Worker-owned terminals survive GUI restarts; reopen tabs for them.
  async reattachTerminals(wsId) {
    try {
      const list = await api.ListTerminals(wsId);
      for (const t of list) {
        if (!get().bottomTabs.some((b) => b.termId === t.termId)) {
          set((s) => ({ bottomTabs: [...s.bottomTabs, { id: t.termId, kind: "terminal", title: t.title, termId: t.termId }] }));
        }
      }
    } catch {
      /* worker unavailable */
    }
  },

  closeBottom(id) {
    const tab = get().bottomTabs.find((t) => t.id === id);
    if (tab?.termId) void api.CloseTerminal(tab.termId).catch(() => {});
    set((s) => {
      const tabs = s.bottomTabs.filter((t) => t.id !== id);
      return { bottomTabs: tabs, activeBottom: s.activeBottom === id ? tabs[tabs.length - 1]?.id : s.activeBottom, showBottom: tabs.length > 0 && s.showBottom };
    });
  },
}));

export function activeWorkspace(s: State): T.Workspace | undefined {
  return s.workspaces.find((w) => w.id === s.activeWorkspace);
}

export function envOf(s: State, ws?: T.Workspace): T.Environment | undefined {
  return ws ? s.envs.find((e) => e.id === ws.environmentId) : undefined;
}
