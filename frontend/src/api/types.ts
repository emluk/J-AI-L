// TypeScript mirrors of the Go types exchanged with the desktop controller.
// []byte fields arrive base64-encoded.

export type EventType =
  | "session.started" | "session.resumed" | "session.completed" | "session.failed"
  | "user.message" | "assistant.message.delta" | "assistant.message.completed"
  | "tool.started" | "tool.output" | "tool.completed" | "tool.failed"
  | "permission.requested" | "permission.resolved"
  | "file.created" | "file.modified" | "file.deleted"
  | "container.started" | "container.stopped" | "container.failed"
  | "preview.created" | "preview.updated" | "preview.stopped" | "preview.failed"
  | "remote_control.status" | "remote_control.failed" | "session.options"
  | "usage.updated" | "environment.status" | "error";

export interface AgentEvent {
  v: number;
  id: string;
  workspaceId: string;
  sessionId?: string;
  seq: number;
  ts: string;
  type: EventType;
  payload: any;
  environmentId?: string;
}

export interface Capabilities {
  resume: boolean;
  cancel: boolean;
  permissions: boolean;
  images: boolean;
  modelSelection: boolean;
  usage: boolean;
  partialMessages: boolean;
  fileChanges: string;
  permissionModes: string[];
  models: string[];
  remoteControl?: string;
}

export interface Hello {
  protocolVersion: number;
  workerVersion: string;
  os: string;
  user: string;
  uid: number;
  docker: { available: boolean; rootless: boolean; version?: string; socket: string; cgroupVersion?: string; error?: string };
  agents: Record<string, Capabilities>;
  lastSeq: number;
}

export interface Environment {
  id: string;
  name: string;
  kind: "local" | "ssh" | "wsl" | "macvm";
  config: any;
  lastSeq: number;
  createdAt: string;
  state: "connecting" | "connected" | "disconnected" | "failed";
  error?: string;
  hello?: Hello;
  hostKey?: { host: string; fingerprint: string; mismatch: boolean };
}

export interface Resources { cpus?: number; memoryMb?: number; pidsLimit?: number; turnTimeoutSec?: number }
export interface NetworkPolicy { internet: boolean; lan: boolean; hostServices: boolean; allowedHosts?: string[]; publishPorts?: number[] }

export interface Workspace {
  id: string;
  name: string;
  environmentId: string;
  template: string;
  agentProfileId: string;
  authProfileId: string;
  projectDir: string;
  networkId: string;
  resources: Resources;
  network: NetworkPolicy;
  allowDocker: boolean;
  env: Record<string, string>;
  archived: boolean;
  createdAt: string;
  updatedAt: string;
}

export interface WorkspaceRequest {
  name: string;
  environmentId: string;
  template: string;
  agent: string;
  model: string;
  permissionMode: string;
  /** "" = the agent's default. */
  effort: string;
  authProfileId: string;
  resources: Resources;
  network: NetworkPolicy;
  allowDocker: boolean;
  env: Record<string, string>;
}

export interface WorkspaceStatus {
  workspaceId: string;
  projectDir: string;
  networkId?: string;
  agentContainer?: string;
  state: string;
  image: string;
  imagePresent: boolean;
  diskBytes: number;
}

export interface AgentProfile { id: string; name: string; agent: string; model: string; permissionMode: string; effort?: string }

export interface WorkspaceDetails {
  workspace: Workspace;
  agentProfile?: AgentProfile;
  status?: WorkspaceStatus;
  statusError?: string;
}

export interface Session {
  id: string;
  workspaceId: string;
  title: string;
  agent: string;
  /** The user's choice: "default", an alias such as "opus", or a full model id. */
  model: string;
  /** The model the agent reports it is running, e.g. "claude-opus-5-5". */
  activeModel: string;
  /** "" = the agent's default. */
  effort: string;
  permissionMode: string;
  providerSessionId: string;
  status: "starting" | "idle" | "working" | "waiting" | "stopped" | "failed" | "remote";
  costUsd: number;
  contextTokens: number;
  contextWindow: number;
  createdAt: string;
  updatedAt: string;
}

export interface AuthProfile { id: string; name: string; scope: "shared" | "client" | "workspace"; kind: "subscription" | "apikey" }
export interface AuthStatus { authenticated: boolean; method: string; detail?: string }

export interface Template {
  name: string;
  title: string;
  description: string;
  image: string;
  dockerfile?: string;
  env?: Record<string, string>;
  resources: Resources;
  persistentDirs?: string[];
  startup?: string[];
  builtin: boolean;
  built: boolean;
  dependsOn?: string;
}

export interface FileEntry { name: string; path: string; dir: boolean; symlink: boolean; size: number; modTime: string }
export interface FilePreview { path: string; kind: "text" | "image" | "binary"; mediaType: string; text?: string; data?: string; size: number; truncated: boolean }

export interface GitFile { path: string; index: string; worktree: string }
export interface GitStatus { isRepo: boolean; branch: string; upstream?: string; ahead: number; behind: number; staged: GitFile[]; modified: GitFile[]; untracked: GitFile[] }
export interface GitCommit { hash: string; author: string; date: string; subject: string }
export interface SigningCommit extends GitCommit { signed: boolean; verified: boolean; pushed: boolean; merge: boolean }
/** Newest first-parent commits of the workspace branch; the newest `max` can be signed. */
export interface SigningPlan { branch: string; tip: string; commits: SigningCommit[]; default: number; max: number }
export interface GitDiff { diff: string; original: string; modified: string }

export interface ContainerInfo {
  id: string;
  name: string;
  image: string;
  state: string;
  status: string;
  role: "agent" | "application" | "database" | "infrastructure";
  ports?: string[];
  labels?: Record<string, string>;
  created: string;
  cpuPerc: number;
  memBytes: number;
  memLimit: number;
  pids: number;
  health?: string;
}

export interface CheckResult { id: string; title: string; status: "pass" | "warn" | "fail" | "info"; detail: string; advisory?: boolean }
export interface EnvStats { containers: number; running: number; images: number; volumes: number; workspaceDisk: number; freeDisk: number }
export interface Artifact { workspaceId: string; sessionId: string; path: string; kind: string; createdAt: string }
export interface AttachmentRef { token: string; name: string; size: number; mediaType: string; preview?: string }
export interface TermOpenResult { termId: string; title: string }
export interface Settings { theme: string /* "system" or a theme id */; retentionDays: number; externalEditor: string[]; defaultModel: string }
export interface Forward { id: string; workspaceId: string; remotePort: number; localAddr: string }
export interface SSHConfig { host: string; port: number; user: string; auth: "agent" | "key" | "password"; keyPath?: string; workerPath?: string }

// ---- previews -----------------------------------------------------------------

/** Where a shared preview is reachable: both kinds of network, or only one. */
export type ExposureScope = "private" | "lan" | "vpn";

export interface Endpoint { address: string; class: "lan" | "vpn"; label: string; url: string }

export interface Exposure {
  mode: ExposureScope;
  port: number;
  endpoints: Endpoint[];
  /** Preferred endpoint for the QR code (VPN first: it also works away from home). */
  url?: string;
  status: "listening" | "waiting" | "failed";
  error?: string;
  since: string;
}

export interface Preview {
  id: string;
  workspaceId: string;
  service: string;
  containerId: string;
  containerName: string;
  image: string;
  role: ContainerInfo["role"];
  protocol: string;
  internalPort: number;
  hostIp: string;
  hostPort: number;
  url: string;
  running: boolean;
  ready: boolean;
  readyDetail?: string;
  allInterfaces: boolean;
  sensitive: boolean;
  exposure?: Exposure;
}

export interface NetInterface { name: string; class: "loopback" | "lan" | "vpn" | "public"; kind: string; up: boolean; addresses: string[]; label: string }
export interface PortCheck { available: boolean; suggestion: number }
export interface ExposeRequest { mode: "local" | ExposureScope; port: number }

// ---- remote control & terminals --------------------------------------------------

/** What the running agent offers, reported by the agent itself. */
export interface ModelOption { value: string; label: string; description?: string; resolved?: string; effortLevels?: string[] }
export interface SessionOptions { models: ModelOption[]; permissionModes: string[]; remoteControl: boolean; agentVersion?: string }

export interface RemoteControlState {
  sessionId: string;
  state: "unsupported" | "disconnected" | "connecting" | "connected" | "failed";
  /** "session": shared with the app; "terminal": fallback that pauses the chat. */
  mode?: "session" | "terminal";
  termId?: string;
  hasLink: boolean;
  detail?: string;
}

export interface TermInfo { termId: string; workspaceId: string; sessionId?: string; title: string; kind: "shell" | "login" | "remote-control" }
export interface TermAttachResult { data?: string; offset: number }

// ---- setup / provisioning -----------------------------------------------------------

export type ProvisionAction = "none" | "create" | "adopt" | "modify" | "remove" | "manual" | "unknown";
export interface PlannedStep { id: string; title: string; action: ProvisionAction; privileged: boolean; changes?: string[]; approval?: string; detail?: string; preexisting?: boolean }
export interface ProvisionPlan { platform: string; mode: string; steps: PlannedStep[] }
export type StepState = "pending" | "running" | "done" | "skipped" | "failed" | "needs-approval" | "manual";
export interface StepStatus { id: string; state: StepState; message?: string }
export interface ProvisionCheck { id: string; title: string; status: "pass" | "warn" | "fail" | "info"; detail: string; critical: boolean }
export interface ProvisionResult { ok: boolean; checks?: ProvisionCheck[]; residual?: string[]; socketPath?: string }
export interface ProvisionMessage { v: number; ts: string; type: "plan" | "step" | "log" | "result" | "error"; plan?: ProvisionPlan; step?: StepStatus; line?: string; result?: ProvisionResult; error?: string }
export interface SetupInfo {
  platform: "arch" | "wsl" | "macos" | "linux";
  provisioner: string;
  available: boolean;
  reason?: string;
  needsElevation: boolean;
  desktopUser: string;
  hasEnvironments: boolean;
  defaults: { workerUser: string; workspaceRoot: string; authVolume: string };
}
export interface SetupOptions {
  workerUser: string;
  workspaceRoot: string;
  authVolume: string;
  approvals: string[];
  aur: Record<string, { file: string; sha256: string }>;
  deleteAccount: boolean;
  deleteData: boolean;
  imageUrl: string;
  imageSha256: string;
}
export interface AURBuild { package: string; file: string; sha256: string; pkgbuildSha256: string; pkgbuild: string }
