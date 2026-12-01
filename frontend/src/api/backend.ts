// Typed bridge to the Go controller bound by Wails (window.go.controller.App)
// and to the Wails runtime event bus. When the page runs outside Wails (plain
// `vite dev` in a browser) an in-memory mock is used so the UI can be developed
// without a worker.
import type * as T from "./types";
import { createMock } from "./mock";

type Fn = (...args: any[]) => Promise<any>;

declare global {
  interface Window {
    go?: { controller?: { App?: Record<string, Fn> } };
    runtime?: {
      EventsOn: (name: string, cb: (...data: any[]) => void) => () => void;
      EventsOff?: (name: string) => void;
      ClipboardSetText?: (text: string) => Promise<boolean>;
      ClipboardGetText?: () => Promise<string>;
    };
  }
}

export interface Backend {
  // environments
  ListEnvironments(): Promise<T.Environment[]>;
  AddLocalEnvironment(name: string, socket: string): Promise<T.Environment>;
  AddSSHEnvironment(name: string, cfg: T.SSHConfig, secret: string): Promise<T.Environment>;
  AddWSLEnvironment(name: string, distro: string, user: string, workerPath: string): Promise<T.Environment>;
  RemoveEnvironment(id: string): Promise<void>;
  ReconnectEnvironment(id: string): Promise<void>;
  TrustHostKey(envId: string, fingerprint: string): Promise<void>;
  ValidateEnvironment(envId: string): Promise<{ checks: T.CheckResult[] }>;
  EnvironmentStats(envId: string): Promise<T.EnvStats>;
  ListTemplates(envId: string): Promise<T.Template[]>;
  SaveTemplate(envId: string, t: T.Template): Promise<void>;
  BuildTemplate(envId: string, name: string, noCache: boolean): Promise<void>;
  PullImage(envId: string, ref: string): Promise<void>;
  // workspaces
  ListWorkspaces(): Promise<T.Workspace[]>;
  CreateWorkspace(r: T.WorkspaceRequest): Promise<T.Workspace>;
  UpdateWorkspace(id: string, r: T.WorkspaceRequest): Promise<T.Workspace>;
  GetWorkspace(id: string): Promise<T.WorkspaceDetails>;
  SyncWorkspace(id: string): Promise<void>;
  StartWorkspace(id: string): Promise<T.WorkspaceStatus>;
  StopWorkspace(id: string): Promise<void>;
  RebuildWorkspace(id: string): Promise<T.WorkspaceStatus>;
  ArchiveWorkspace(id: string, archived: boolean): Promise<void>;
  DeleteWorkspace(id: string, deleteFiles: boolean, deleteVolumes: boolean): Promise<void>;
  ImportProject(id: string): Promise<number>;
  CloneRepository(id: string, url: string): Promise<void>;
  // sessions
  ListSessions(wsId: string): Promise<T.Session[]>;
  CreateSession(wsId: string, r: { title: string; model: string; permissionMode: string }): Promise<T.Session>;
  GetSession(id: string): Promise<T.Session>;
  ResumeSession(id: string): Promise<void>;
  RenameSession(id: string, title: string): Promise<void>;
  DeleteSession(id: string): Promise<void>;
  GetSessionEvents(id: string): Promise<T.AgentEvent[]>;
  SendPrompt(id: string, text: string, attachmentTokens: string[]): Promise<void>;
  PickAttachments(): Promise<T.AttachmentRef[]>;
  AttachDrop(token: string): Promise<T.AttachmentRef[]>;
  CancelSession(id: string): Promise<void>;
  StopSession(id: string): Promise<void>;
  RespondPermission(sessionId: string, requestId: string, allow: boolean, message: string): Promise<void>;
  SetPermissionMode(sessionId: string, mode: string): Promise<void>;
  SetSessionModel(sessionId: string, model: string): Promise<void>;
  SetSessionEffort(sessionId: string, effort: string): Promise<void>;
  // auth
  ListAuthProfiles(): Promise<T.AuthProfile[]>;
  CreateAuthProfile(name: string, scope: string, kind: string): Promise<T.AuthProfile>;
  AuthStatus(wsId: string): Promise<T.AuthStatus>;
  SetAPIKey(wsId: string, key: string): Promise<void>;
  Logout(wsId: string): Promise<void>;
  Login(wsId: string): Promise<T.TermOpenResult>;
  // files
  ListDir(wsId: string, dir: string): Promise<T.FileEntry[]>;
  ReadFile(wsId: string, path: string): Promise<T.FilePreview>;
  WriteTextFile(wsId: string, path: string, content: string): Promise<void>;
  Mkdir(wsId: string, path: string): Promise<void>;
  RenamePath(wsId: string, from: string, to: string): Promise<void>;
  DeletePath(wsId: string, path: string): Promise<void>;
  UploadFiles(wsId: string, destDir: string): Promise<number>;
  UploadFolder(wsId: string, destDir: string): Promise<number>;
  UploadDrop(token: string, wsId: string, destDir: string): Promise<number>;
  DownloadFile(wsId: string, path: string): Promise<string>;
  ExportArtifacts(wsId: string, paths: string[]): Promise<number>;
  ListArtifacts(wsId: string): Promise<T.Artifact[]>;
  OpenInEditor(wsId: string, path: string): Promise<void>;
  OpenExternalURL(url: string): Promise<void>;
  // git
  GitStatus(wsId: string): Promise<T.GitStatus>;
  GitLog(wsId: string): Promise<T.GitCommit[]>;
  GitDiff(wsId: string, path: string, staged: boolean): Promise<T.GitDiff>;
  GitStage(wsId: string, paths: string[], unstage: boolean): Promise<void>;
  GitCommit(wsId: string, message: string): Promise<void>;
  GitCreateBranch(wsId: string, name: string, checkout: boolean): Promise<void>;
  PrepareSigning(wsId: string): Promise<T.SigningPlan>;
  SignCommits(wsId: string, tip: string, count: number): Promise<number>;
  GetPushTarget(wsId: string): Promise<string>;
  SetPushTarget(wsId: string, remote: string): Promise<void>;
  PushBranch(wsId: string): Promise<number>;
  SetGitIdentity(wsId: string, name: string, email: string): Promise<void>;
  // containers
  ListContainers(wsId: string): Promise<T.ContainerInfo[]>;
  ContainerAction(wsId: string, containerId: string, action: string): Promise<void>;
  StopAllServices(wsId: string): Promise<void>;
  ContainerLogs(wsId: string, containerId: string, tail: number): Promise<string>;
  Compose(wsId: string, file: string, up: boolean): Promise<string>;
  // terminals
  OpenTerminal(wsId: string, target: string, containerId: string, cols: number, rows: number): Promise<T.TermOpenResult>;
  TerminalInput(termId: string, data: string): Promise<void>;
  TerminalResize(termId: string, cols: number, rows: number): Promise<void>;
  CloseTerminal(termId: string): Promise<void>;
  // ports
  ForwardPort(wsId: string, port: number): Promise<T.Forward>;
  ListForwards(): Promise<T.Forward[]>;
  StopForward(id: string): Promise<void>;
  // previews
  ListPreviews(wsId: string): Promise<T.Preview[]>;
  ListNetworkInterfaces(wsId: string): Promise<T.NetInterface[]>;
  CheckPreviewPort(wsId: string, mode: T.ExposureScope, port: number): Promise<T.PortCheck>;
  DiagnosePreview(wsId: string, previewId: string): Promise<T.CheckResult[]>;
  ExposePreview(wsId: string, previewId: string, r: T.ExposeRequest): Promise<T.Preview>;
  OpenPreview(wsId: string, previewId: string): Promise<string>;
  // remote control & terminal reattach
  StartRemoteControl(sessionId: string): Promise<T.RemoteControlState>;
  StopRemoteControl(sessionId: string): Promise<void>;
  RemoteControlStatus(sessionId: string): Promise<T.RemoteControlState>;
  RemoteControlLink(sessionId: string): Promise<string>;
  ListTerminals(wsId: string): Promise<T.TermInfo[]>;
  AttachTerminal(termId: string): Promise<T.TermAttachResult>;
  // setup
  SetupInfo(): Promise<T.SetupInfo>;
  SetupPlan(mode: string, privileged: boolean, o: T.SetupOptions): Promise<T.ProvisionPlan>;
  SetupApply(mode: string, o: T.SetupOptions): Promise<T.ProvisionResult>;
  SetupBuildAUR(pkg: string): Promise<T.AURBuild>;
  // settings & diagnostics
  GetSettings(): Promise<T.Settings>;
  UpdateSettings(s: T.Settings): Promise<void>;
  GetLogs(category: string, lines: number): Promise<string[]>;
  ExportDiagnostics(): Promise<string>;
  // usage & costs
  GetUsageSettings(): Promise<T.UsageSettings>;
  UpdateUsageSettings(s: T.UsageSettings): Promise<void>;
  AddUsageDirectory(): Promise<T.UsageSettings>;
  UsageOverview(f: T.UsageFilter): Promise<T.UsageTotals>;
  UsageGroups(f: T.UsageFilter, by: string, p: T.UsagePage): Promise<{ groups: T.UsageGroup[]; total: number }>;
  UsageRecords(f: T.UsageFilter, p: T.UsagePage): Promise<{ records: T.UsageRecord[]; total: number }>;
  UsageFacets(): Promise<Record<string, T.UsageFacet[]>>;
  UsageDiagnostics(): Promise<T.UsageDiagnostics>;
  SessionUsage(sessionId: string): Promise<T.ConversationUsage>;
  WorkspaceUsage(wsId: string): Promise<T.WorkspaceUsageReport>;
  ListModelPricing(): Promise<T.PricingInfo>;
  SaveModelPricing(e: T.PriceEntry): Promise<T.PricingInfo>;
  DeleteModelPricing(provider: string, model: string, effectiveFrom: string): Promise<T.PricingInfo>;
  ResetModelPricing(): Promise<T.PricingInfo>;
  ImportModelPricing(): Promise<T.PricingInfo | null>;
  ExportModelPricing(): Promise<string>;
  RecalculateUsageCosts(): Promise<number>;
  ListSubscriptions(): Promise<T.Subscription[]>;
  SaveSubscription(s: T.Subscription): Promise<T.Subscription>;
  DeleteSubscription(id: string): Promise<void>;
  CompareSubscription(id: string, previous: boolean, environments: string[]): Promise<T.SubscriptionComparison>;
  ListBudgets(): Promise<T.BudgetStatus[]>;
  SaveBudget(b: T.Budget): Promise<T.Budget>;
  DeleteBudget(id: string): Promise<void>;
  StartUsageImport(r: { host: boolean; containers: boolean; directory: boolean }): Promise<string>;
  CancelUsageImport(id: string): Promise<void>;
  ListUsageImports(): Promise<T.ImportProgress[]>;
  ExportUsage(f: T.UsageFilter, format: "csv" | "json", groupBy: string): Promise<number>;
  DeleteUsage(d: T.UsageDeleteScope): Promise<number>;
  BackupUsage(): Promise<string>;
  RestoreUsage(): Promise<void>;
  UsageAgents(): Promise<string[]>;
}

type Listener = (...data: any[]) => void;

export interface EventBus {
  on(name: string, cb: Listener): () => void;
}

export const isWails = typeof window !== "undefined" && !!window.go?.controller?.App;

function wailsBackend(): Backend {
  const app = window.go!.controller!.App!;
  return new Proxy({} as Backend, {
    get(_t, prop: string) {
      const fn = app[prop];
      if (typeof fn !== "function") {
        return () => Promise.reject(new Error(`backend method ${prop} is not available`));
      }
      return fn;
    },
  });
}

const wailsBus: EventBus = {
  on: (name, cb) => window.runtime!.EventsOn(name, cb),
};

// The mock is only included in development builds.
const mock = !isWails && import.meta.env.DEV ? createMock() : null;

const unavailable = new Proxy({} as Backend, { get: () => () => Promise.reject(new Error("backend not available")) });
export const api: Backend = isWails ? wailsBackend() : mock?.backend ?? unavailable;
export const events: EventBus = isWails ? wailsBus : mock?.bus ?? { on: () => () => {} };
/** True when the UI runs in a browser against the scripted demo backend. */
export const isDemo = mock !== null;

/** Splits "[worker:code] message" / "[connection] message" error strings. */
export function describeError(e: unknown): { kind: "connection" | "worker" | "cancelled" | "blocked" | "app"; code?: string; message: string } {
  const msg = typeof e === "string" ? e : e instanceof Error ? e.message : String(e);
  if (msg.includes("cancelled by user")) return { kind: "cancelled", message: "Cancelled" };
  const blocked = msg.match(/\[blocked\]\s*(.*)$/s);
  if (blocked) return { kind: "blocked", message: blocked[1] };
  const m = msg.match(/^\[(connection|worker)(?::([a-z_]+))?\]\s*(.*)$/s);
  if (m) return { kind: m[1] as "connection" | "worker", code: m[2], message: m[3] };
  return { kind: "app", message: msg };
}

export function b64ToBytes(b64: string): Uint8Array {
  const bin = atob(b64);
  const out = new Uint8Array(bin.length);
  for (let i = 0; i < bin.length; i++) out[i] = bin.charCodeAt(i);
  return out;
}

export function b64ToText(b64: string): string {
  return new TextDecoder().decode(b64ToBytes(b64));
}
