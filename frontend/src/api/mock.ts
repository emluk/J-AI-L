// In-browser mock of the controller used only when running outside Wails
// (`npm run dev` in a normal browser). It simulates a connected worker and a
// streaming agent so the interface can be developed and reviewed.
import type { Backend, EventBus } from "./backend";
import type * as T from "./types";
import { createUsageMock } from "./usageMock";

let pushTarget = "";

export function createMock(): { backend: Backend; bus: EventBus } {
  const listeners = new Map<string, Set<(...a: any[]) => void>>();
  const emit = (name: string, data: any) => listeners.get(name)?.forEach((cb) => cb(data));
  const bus: EventBus = {
    on(name, cb) {
      if (!listeners.has(name)) listeners.set(name, new Set());
      listeners.get(name)!.add(cb);
      return () => listeners.get(name)!.delete(cb);
    },
  };
  const now = () => new Date().toISOString();
  let seq = 100;
  const enc = (s: string) => btoa(unescape(encodeURIComponent(s)));

  const env: T.Environment = {
    id: "env-local", name: "Local worker", kind: "local", config: { socket: "/run/agent-workspace/worker.sock" }, lastSeq: 0, createdAt: now(),
    state: "connected",
    hello: {
      protocolVersion: 1, workerVersion: "0.1.0-dev", os: "linux/amd64", user: "agentws", uid: 960, lastSeq: 0,
      docker: { available: true, rootless: true, version: "29.1.0", socket: "/run/user/960/docker.sock", cgroupVersion: "2" },
      agents: { "claude-code": { resume: true, cancel: true, permissions: true, images: true, modelSelection: true, usage: true, partialMessages: true, fileChanges: "heuristic", permissionModes: ["default", "acceptEdits", "auto", "plan", "bypassPermissions"], models: ["default", "opus", "sonnet", "haiku"], remoteControl: "probe" } },
    },
  };
  const ws: T.Workspace = {
    id: "ws-demo1", name: "billing-service", environmentId: env.id, template: "node", agentProfileId: "agent-demo1", authProfileId: "auth-shared",
    projectDir: "/home/agentws/workspaces/ws-demo1/project", networkId: "n1", resources: { cpus: 4, memoryMb: 8192, pidsLimit: 4096 },
    network: { internet: true, lan: false, hostServices: false }, allowDocker: true, env: {}, archived: false, createdAt: now(), updatedAt: now(),
  };
  const workspaces = [ws];
  // Shapes as reported by Claude Code's initialize response.
  const allEfforts = ["low", "medium", "high", "xhigh", "max"];
  const demoOptions: T.SessionOptions = {
    permissionModes: ["default", "acceptEdits", "auto", "plan", "bypassPermissions"], remoteControl: true, agentVersion: "2.1.331",
    models: [
      { value: "default", label: "Default (recommended)", description: "Opus 5.5 · Best for everyday, complex tasks", resolved: "claude-opus-5-5", effortLevels: allEfforts },
      { value: "opus", label: "Opus 5.5", description: "Best for everyday, complex tasks", resolved: "claude-opus-5-5", effortLevels: allEfforts },
      { value: "fable", label: "Fable 5.2", description: "Most capable for your hardest and longest-running tasks", resolved: "claude-fable-5-2", effortLevels: allEfforts },
      { value: "sonnet", label: "Sonnet 5.5", description: "Efficient for routine tasks", resolved: "claude-sonnet-5-5", effortLevels: allEfforts },
      { value: "haiku", label: "Haiku 5.5", description: "Fastest for quick answers", resolved: "claude-haiku-5-5", effortLevels: allEfforts },
      { value: "claude-opus-5", label: "Opus 5", description: "Best for everyday, complex tasks", resolved: "claude-opus-5", effortLevels: allEfforts },
      { value: "claude-haiku-4-5-20251001", label: "Haiku 4.5", description: "Fastest for quick answers", resolved: "claude-haiku-4-5-20251001" },
    ],
  };
  const sessions: T.Session[] = [
    { id: "s-demo1", workspaceId: ws.id, title: "Add invoice PDF export", agent: "claude-code", model: "default", activeModel: "claude-opus-5-5", effort: "", permissionMode: "default", providerSessionId: "p1", status: "idle", costUsd: 0.42, contextTokens: 38000, contextWindow: 200000, createdAt: now(), updatedAt: now() },
  ];
  const history: Record<string, T.AgentEvent[]> = { "s-demo1": [] };
  const ev = (sid: string, type: T.EventType, payload: any): T.AgentEvent => ({ v: 1, id: "e" + ++seq, workspaceId: ws.id, sessionId: sid, seq, ts: now(), type, payload, environmentId: env.id });
  const push = (sid: string, type: T.EventType, payload: any) => {
    const e = ev(sid, type, payload);
    if (type !== "assistant.message.delta") (history[sid] ??= []).push(e);
    emit("agent:event", e);
    return e;
  };
  history["s-demo1"].push(
    ev("s-demo1", "session.options", demoOptions),
    ev("s-demo1", "session.started", { agent: "claude-code", model: "claude-opus-5-5", providerSessionId: "p1" }),
    ev("s-demo1", "user.message", { text: "Set up a PostgreSQL container for local development and add a migration for the invoices table." }),
    ev("s-demo1", "assistant.message.completed", { messageId: "m1", text: "I'll start a PostgreSQL container on the workspace network and create the migration.\n\n```bash\ndocker run -d --name billing-db --network aw-net-ws-demo1 \\\n  --label aw.workspace=ws-demo1 --label aw.role=database \\\n  -e POSTGRES_PASSWORD=dev postgres:17\n```" }),
    ev("s-demo1", "tool.started", { toolId: "t1", name: "Bash", input: { command: "docker run -d --name billing-db --network aw-net-ws-demo1 postgres:17", description: "Start PostgreSQL" } }),
    ev("s-demo1", "tool.completed", { toolId: "t1", name: "Bash", output: "9f2c1d0b7e4a…\n", durationMs: 2140 }),
    ev("s-demo1", "tool.started", { toolId: "t2", name: "Write", input: { file_path: ws.projectDir + "/migrations/001_invoices.sql" } }),
    ev("s-demo1", "tool.completed", { toolId: "t2", name: "Write", output: "File created successfully", durationMs: 12 }),
    ev("s-demo1", "file.created", { path: "migrations/001_invoices.sql" }),
    ev("s-demo1", "assistant.message.completed", { messageId: "m2", text: "Done. The database is reachable as `billing-db:5432` from the agent container, and the migration is in `migrations/001_invoices.sql`." }),
    ev("s-demo1", "usage.updated", { inputTokens: 1200, outputTokens: 800, contextTokens: 38000 }),
    ev("s-demo1", "session.completed", { reason: "turn", subtype: "success", durationMs: 15400, costUsd: 0.42 }),
  );
  const files: Record<string, string> = {
    "README.md": "# billing-service\n\nInvoices and payments API.\n\n- `npm run dev`\n- `npm test`\n",
    "package.json": '{\n  "name": "billing-service",\n  "version": "1.0.0"\n}\n',
    "src/index.ts": 'import { serve } from "../lib/server";\n\nserve(3000);\n',
    "src/server.ts": 'export function serve(port: number) {\n  console.log(`listening on ${port}`);\n}\n',
    "migrations/001_invoices.sql": "CREATE TABLE invoices (\n  id SERIAL PRIMARY KEY,\n  total_cents INTEGER NOT NULL\n);\n",
  };
  const list = (dir: string): T.FileEntry[] => {
    const prefix = dir === "." || dir === "" ? "" : dir.replace(/\/$/, "") + "/";
    const seen = new Map<string, T.FileEntry>();
    for (const p of Object.keys(files)) {
      if (!p.startsWith(prefix)) continue;
      const rest = p.slice(prefix.length);
      const [head, ...tail] = rest.split("/");
      const isDir = tail.length > 0;
      seen.set(head, { name: head, path: prefix + head, dir: isDir, symlink: false, size: isDir ? 0 : files[p].length, modTime: now() });
    }
    return [...seen.values()].sort((a, b) => (a.dir === b.dir ? a.name.localeCompare(b.name) : a.dir ? -1 : 1));
  };
  const containers: T.ContainerInfo[] = [
    { id: "a1b2c3d4e5f6", name: "aw-ws-demo1-agent", image: "agentws/node:0.1.0", state: "running", status: "Up 2 hours", role: "agent", created: now(), cpuPerc: 3.2, memBytes: 512e6, memLimit: 8192e6, pids: 41 },
    { id: "9f2c1d0b7e4a", name: "billing-db", image: "postgres:17", state: "running", status: "Up 1 hour (healthy)", role: "database", ports: ["127.0.0.1:5432->5432/tcp"], created: now(), cpuPerc: 0.4, memBytes: 80e6, memLimit: 8192e6, pids: 9, health: "healthy" },
    { id: "77aa55cc33ee", name: "mailpit", image: "axllent/mailpit", state: "exited", status: "Exited (0) 5 minutes ago", role: "infrastructure", created: now(), cpuPerc: 0, memBytes: 0, memLimit: 0, pids: 0 },
  ];

  const previews: T.Preview[] = [
    { id: "ws-demo1:web:5173-tcp", workspaceId: ws.id, service: "web", containerId: "c0ffee000001", containerName: "billing-web-1", image: "node:22", role: "application", protocol: "http", internalPort: 5173, hostIp: "127.0.0.1", hostPort: 5173, url: "http://127.0.0.1:5173", running: true, ready: true, readyDetail: "HTTP 200 OK", allInterfaces: false, sensitive: false },
    { id: "ws-demo1:api:3000-tcp", workspaceId: ws.id, service: "api", containerId: "c0ffee000002", containerName: "billing-api-1", image: "billing-api:dev", role: "application", protocol: "http", internalPort: 3000, hostIp: "127.0.0.1", hostPort: 3000, url: "http://127.0.0.1:3000", running: true, ready: false, readyDetail: "not accepting connections", allInterfaces: false, sensitive: false },
    { id: "ws-demo1:billing-db:5432-tcp", workspaceId: ws.id, service: "billing-db", containerId: "9f2c1d0b7e4a", containerName: "billing-db", image: "postgres:17", role: "database", protocol: "tcp", internalPort: 5432, hostIp: "127.0.0.1", hostPort: 5432, url: "http://127.0.0.1:5432", running: true, ready: true, readyDetail: "TCP open", allInterfaces: false, sensitive: true },
  ];
  const remote: Record<string, T.RemoteControlState> = {};
  const sleep = (ms: number) => new Promise((r) => setTimeout(r, ms));
  let pendingPerm: ((allow: boolean) => void) | null = null;

  async function runTurn(sid: string, text: string) {
    const s = sessions.find((x) => x.id === sid)!;
    s.status = "working";
    push(sid, "user.message", { text });
    const mid = "m" + Date.now();
    const reply = `Let me look at the project structure first.`;
    for (const w of reply.split(/(?<= )/)) {
      push(sid, "assistant.message.delta", { messageId: mid, text: w });
      await sleep(40);
    }
    push(sid, "assistant.message.completed", { messageId: mid, text: reply });
    push(sid, "tool.started", { toolId: "tl" + seq, name: "Bash", input: { command: "ls -la src", description: "List sources" } });
    await sleep(500);
    push(sid, "tool.completed", { toolId: "tl" + (seq - 1), name: "Bash", output: "index.ts\nserver.ts\n", durationMs: 480 });
    const tid = "tw" + seq;
    push(sid, "tool.started", { toolId: tid, name: "Edit", input: { file_path: ws.projectDir + "/src/server.ts", old_string: "console.log", new_string: "logger.info" } });
    const rid = "req-" + seq;
    s.status = "waiting";
    push(sid, "permission.requested", { requestId: rid, toolName: "Edit", toolId: tid, input: { file_path: ws.projectDir + "/src/server.ts" } });
    const allowed = await new Promise<boolean>((r) => (pendingPerm = r));
    push(sid, "permission.resolved", { requestId: rid, decision: allowed ? "allow" : "deny" });
    if (allowed) {
      push(sid, "tool.completed", { toolId: tid, name: "Edit", output: "The file has been updated.", durationMs: 30 });
      push(sid, "file.modified", { path: "src/server.ts" });
    } else push(sid, "tool.failed", { toolId: tid, name: "Edit", error: "The user denied this action.", durationMs: 0 });
    const m2 = "m" + Date.now();
    push(sid, "assistant.message.completed", { messageId: m2, text: allowed ? "Updated `src/server.ts` to use the structured logger." : "Understood — I left `src/server.ts` unchanged." });
    push(sid, "usage.updated", { inputTokens: 900, outputTokens: 150, contextTokens: s.contextTokens + 4000 });
    s.contextTokens += 4000;
    push(sid, "usage.updated", { cumulative: true, costUsd: 0.03, contextWindow: 200000 });
    push(sid, "session.completed", { reason: "turn", subtype: "success", durationMs: 4000 });
    s.status = "idle";
  }

  const ok = async () => undefined;
  const backend: Backend = {
    ListEnvironments: async () => [env],
    AddLocalEnvironment: async () => env,
    AddSSHEnvironment: async () => env,
    AddWSLEnvironment: async () => env,
    RemoveEnvironment: ok, ReconnectEnvironment: ok, TrustHostKey: ok,
    ValidateEnvironment: async () => ({
      checks: [
        { id: "worker.uid", title: "Worker runs unprivileged", status: "pass", detail: "uid 960" },
        { id: "docker.rootless", title: "Docker daemon is rootless", status: "pass", detail: "Docker 29.1.0" },
        { id: "docker.rootful.unreachable", title: "Rootful Docker socket unreachable", status: "pass", detail: "/var/run/docker.sock: permission denied" },
        { id: "host.homes", title: "Other users' home directories are private", status: "pass", detail: "" },
        { id: "docker.cgroup", title: "Resource limits enforceable", status: "warn", detail: "pids controller not delegated", advisory: true },
        { id: "disclosure.docker", title: "Docker socket access", status: "info", detail: "Workspaces with Docker access can control every container of the worker account.", advisory: true },
      ],
    }),
    EnvironmentStats: async () => ({ containers: 3, running: 2, images: 6, volumes: 4, workspaceDisk: 182e6, freeDisk: 120e9 }),
    ListTemplates: async () => [
      { name: "base", title: "General-purpose development", description: "Debian, Git, Node.js, Docker CLI, Claude Code", image: "agentws/base:0.1.0", resources: {}, builtin: true, built: true },
      { name: "node", title: "Node.js and TypeScript", description: "pnpm, TypeScript, tsx", image: "agentws/node:0.1.0", resources: {}, builtin: true, built: true },
      { name: "python", title: "Python", description: "Python 3 and uv", image: "agentws/python:0.1.0", resources: {}, builtin: true, built: false },
      { name: "dotnet", title: ".NET", description: ".NET SDK", image: "agentws/dotnet:0.1.0", resources: {}, builtin: true, built: false },
      { name: "go", title: "Go", description: "Go toolchain", image: "agentws/go:0.1.0", resources: {}, builtin: true, built: false },
    ],
    SaveTemplate: ok, BuildTemplate: ok, PullImage: ok,
    ListWorkspaces: async () => workspaces,
    CreateWorkspace: async (r) => {
      const w = { ...ws, id: "ws-" + Math.random().toString(16).slice(2, 8), name: r.name, template: r.template, createdAt: now() };
      workspaces.push(w);
      return w;
    },
    UpdateWorkspace: async () => ws,
    GetWorkspace: async (id) => ({ workspace: workspaces.find((w) => w.id === id)!, agentProfile: { id: "a", name: "Claude", agent: "claude-code", model: "", permissionMode: "default", effort: "" }, status: { workspaceId: id, projectDir: ws.projectDir, state: "running", image: "agentws/node:0.1.0", imagePresent: true, diskBytes: 182e6 } }),
    SyncWorkspace: ok,
    StartWorkspace: async (id) => ({ workspaceId: id, projectDir: ws.projectDir, state: "running", image: "agentws/node:0.1.0", imagePresent: true, diskBytes: 0 }),
    StopWorkspace: ok,
    RebuildWorkspace: async (id) => ({ workspaceId: id, projectDir: ws.projectDir, state: "running", image: "agentws/node:0.1.0", imagePresent: true, diskBytes: 0 }),
    ArchiveWorkspace: ok, DeleteWorkspace: ok, ImportProject: async () => 0, CloneRepository: ok,
    ListSessions: async (wid) => sessions.filter((s) => s.workspaceId === wid),
    CreateSession: async (wid, r) => {
      const s: T.Session = { id: "s-" + Date.now(), workspaceId: wid, title: r.title || "New conversation", agent: "claude-code", model: r.model || "default", activeModel: "", effort: "", permissionMode: r.permissionMode || "default", providerSessionId: "", status: "idle", costUsd: 0, contextTokens: 0, contextWindow: 200000, createdAt: now(), updatedAt: now() };
      sessions.unshift(s);
      history[s.id] = [];
      setTimeout(() => push(s.id, "session.options", demoOptions), 100);
      setTimeout(() => push(s.id, "session.started", { agent: "claude-code", model: "claude-opus-5-5" }), 200);
      return s;
    },
    GetSession: async (id) => sessions.find((s) => s.id === id)!,
    ResumeSession: ok,
    RenameSession: async (id, title) => { sessions.find((s) => s.id === id)!.title = title; },
    DeleteSession: async (id) => { sessions.splice(sessions.findIndex((s) => s.id === id), 1); },
    GetSessionEvents: async (id) => history[id] ?? [],
    SendPrompt: async (id, text) => { void runTurn(id, text); },
    PickAttachments: async () => [], AttachDrop: async () => [],
    CancelSession: async (id) => { pendingPerm?.(false); push(id, "session.completed", { reason: "turn", subtype: "interrupted" }); },
    StopSession: ok,
    RespondPermission: async (_s, _r, allow) => { pendingPerm?.(allow); pendingPerm = null; },
    SetPermissionMode: async (id, mode) => { sessions.find((s) => s.id === id)!.permissionMode = mode; },
    SetSessionModel: async (id, model) => { sessions.find((s) => s.id === id)!.model = model; },
    SetSessionEffort: async (id, effort) => { sessions.find((s) => s.id === id)!.effort = effort; },
    ListAuthProfiles: async () => [{ id: "auth-shared", name: "Shared Claude login", scope: "shared", kind: "subscription" }],
    CreateAuthProfile: async (name, scope, kind) => ({ id: "auth-x", name, scope: scope as any, kind: kind as any }),
    AuthStatus: async () => ({ authenticated: true, method: "oauth", detail: "Subscription credentials stored in volume aw-auth-auth-shared" }),
    SetAPIKey: ok, Logout: ok,
    Login: async () => {
      // Like `claude /login`: prints a prompt and asks the desktop to open the sign-in page.
      setTimeout(() => emit("term:data", { termId: "term-login", offset: 0, data: enc("Opening browser to sign in…\r\nPaste code here if prompted > "), exited: false, code: 0 }), 300);
      setTimeout(() => emit("term:data", { termId: "term-login", offset: 0, exited: false, code: 0, openUrl: "https://claude.ai/oauth/authorize?code=true&redirect_uri=https%3A%2F%2Fplatform.claude.com%2Foauth%2Fcode%2Fcallback&state=demo" }), 400);
      return { termId: "term-login", title: "login" };
    },
    ListDir: async (_w, d) => list(d),
    ReadFile: async (_w, p) => ({ path: p, kind: "text", mediaType: p.endsWith(".md") ? "text/markdown" : "text/plain", text: files[p] ?? "", size: (files[p] ?? "").length, truncated: false }),
    WriteTextFile: async (_w, p, c) => { files[p] = c; },
    Mkdir: ok, RenamePath: ok, DeletePath: async (_w, p) => { delete files[p]; },
    UploadFiles: async () => 0, UploadFolder: async () => 0, UploadDrop: async () => 0, DownloadFile: async () => "", ExportArtifacts: async () => 0,
    ListArtifacts: async () => [{ workspaceId: ws.id, sessionId: "s-demo1", path: "migrations/001_invoices.sql", kind: "created", createdAt: now() }, { workspaceId: ws.id, sessionId: "s-demo1", path: "src/server.ts", kind: "modified", createdAt: now() }],
    OpenInEditor: ok,
    OpenExternalURL: async (u) => { window.open(u, "_blank", "noopener"); },
    GitStatus: async () => ({ isRepo: true, branch: "feature/invoice-pdf", upstream: "origin/feature/invoice-pdf", ahead: 1, behind: 0, staged: [{ path: "migrations/001_invoices.sql", index: "A", worktree: "." }], modified: [{ path: "src/server.ts", index: ".", worktree: "M" }], untracked: [{ path: "notes.txt", index: "?", worktree: "?" }] }),
    GitLog: async () => [{ hash: "3f9a2c1e", author: "Dev", date: now(), subject: "Add invoices endpoint" }, { hash: "a17bb02d", author: "Dev", date: now(), subject: "Initial commit" }],
    GitDiff: async (_w, p) => ({ diff: "", original: (files[p] ?? "").replace("logger.info", "console.log"), modified: (files[p] ?? "").replace("console.log", "logger.info") }),
    GitStage: ok, GitCommit: ok, GitCreateBranch: ok,
    PrepareSigning: async () => {
      const c = (hash: string, subject: string, extra: Partial<T.SigningCommit> = {}): T.SigningCommit =>
        ({ hash: hash.repeat(40 / hash.length), subject, author: "Claude <claude@example.com>", date: new Date().toISOString(), signed: false, verified: false, pushed: false, merge: false, ...extra });
      return { branch: "main", tip: "c".repeat(40), default: 2, max: 3, commits: [
        c("c", "Add invoice PDF export"), c("b", "Add invoices migration"), c("a", "Set up PostgreSQL container", { signed: true, verified: true }),
        c("9", "Initial commit", { signed: true, verified: true, pushed: true }),
      ] };
    },
    SignCommits: async (_ws: string, _tip: string, n: number) => n,
    GetPushTarget: async () => pushTarget,
    SetPushTarget: async (_ws: string, r: string) => { pushTarget = r; },
    PushBranch: async () => 2,
    SetGitIdentity: ok,
    ListContainers: async () => containers,
    ContainerAction: ok, StopAllServices: ok,
    ContainerLogs: async () => "2026-11-27T10:00:00Z database system is ready to accept connections\n",
    Compose: async () => "",
    OpenTerminal: async () => {
      const id = "term-" + Date.now();
      setTimeout(() => emit("term:data", { termId: id, data: enc("\x1b[32magent@aw-ws-demo1\x1b[0m:\x1b[34m/project\x1b[0m$ "), exited: false, code: 0 }), 100);
      return { termId: id, title: "agent" };
    },
    TerminalInput: async (id, d) => { emit("term:data", { termId: id, data: enc(d === "\r" ? "\r\n$ " : d), exited: false, code: 0 }); },
    TerminalResize: ok, CloseTerminal: ok,
    ForwardPort: async (_w, port) => ({ id: "f1", workspaceId: ws.id, remotePort: port, localAddr: "127.0.0.1:" + (40000 + port) }),
    ListForwards: async () => [], StopForward: ok,
    GetSettings: async () => ({ theme: "system", retentionDays: 90, externalEditor: [], defaultModel: "" }),
    UpdateSettings: ok,
    GetLogs: async (c) => [`{"time":"${now()}","level":"INFO","msg":"worker state","category":"${c}","state":"connected"}`],
    ExportDiagnostics: async () => "",
    ...createUsageMock(),
    ListPreviews: async () => previews,
    ListNetworkInterfaces: async () => [
      { name: "lo", class: "loopback", kind: "loopback", up: true, addresses: ["127.0.0.1", "::1"], label: "Loopback (lo)" },
      { name: "wlan0", class: "lan", kind: "wifi", up: true, addresses: ["192.168.1.20"], label: "Wi-Fi (wlan0)" },
      { name: "wt0", class: "vpn", kind: "wireguard", up: true, addresses: ["100.92.10.4"], label: "WireGuard (wt0)" },
    ],
    CheckPreviewPort: async (_w, _a, port) => ({ available: port !== 3000, suggestion: port === 3000 ? 3001 : port }),
    DiagnosePreview: async () => [
      { id: "running", title: "Container running", status: "pass", detail: "billing-web-1" },
      { id: "ready", title: "Service responding", status: "pass", detail: "HTTP 200 OK" },
      { id: "binding", title: "Published on loopback only", status: "pass", detail: "127.0.0.1:5173" },
      { id: "unreachable.wlan0", title: "Not reachable via Wi-Fi (wlan0)", status: "pass", detail: "192.168.1.20:5173 refused (checked from this host)" },
    ],
    ExposePreview: async (_w, id, r) => {
      const pv = previews.find((p) => p.id === id)!;
      const port = r.port || pv.hostPort;
      const all: T.Endpoint[] = [
        { address: "192.168.1.20", class: "lan", label: "Wi-Fi (wlan0)", url: `http://192.168.1.20:${port}` },
        { address: "100.92.10.4", class: "vpn", label: "WireGuard (wt0)", url: `http://100.92.10.4:${port}` },
      ];
      const endpoints = r.mode === "local" ? [] : all.filter((e) => r.mode === "private" || e.class === r.mode);
      pv.exposure = r.mode === "local" ? undefined : { mode: r.mode, port, endpoints, url: (endpoints.find((e) => e.class === "vpn") ?? endpoints[0])?.url, status: "listening", since: now() };
      emit("agent:event", { v: 1, id: "e" + ++seq, workspaceId: ws.id, seq, ts: now(), type: "preview.updated", payload: pv });
      return pv;
    },
    OpenPreview: async (_w, id) => { const u = previews.find((p) => p.id === id)!.url; window.open(u, "_blank", "noopener"); return u; },
    StartRemoteControl: async (sid) => {
      // Shared with the conversation; a message "from the phone" arrives later.
      remote[sid] = { sessionId: sid, state: "connecting", mode: "session", hasLink: true };
      push(sid, "remote_control.status", remote[sid]);
      setTimeout(() => { remote[sid] = { ...remote[sid], state: "connected" }; push(sid, "remote_control.status", remote[sid]); }, 1200);
      setTimeout(() => {
        if (remote[sid]?.state !== "connected") return;
        push(sid, "user.message", { text: "Can you also add a test for the PDF footer?", origin: "remote" });
        push(sid, "assistant.message.completed", { messageId: "m-rc-" + Date.now(), text: "Sure — I'll add `invoice-footer.test.ts` next." });
        push(sid, "session.completed", { reason: "turn", subtype: "success" });
      }, 3500);
      return remote[sid];
    },
    StopRemoteControl: async (sid) => { remote[sid] = { sessionId: sid, state: "disconnected", mode: "session", hasLink: false }; push(sid, "remote_control.status", remote[sid]); },
    RemoteControlStatus: async (sid) => remote[sid] ?? { sessionId: sid, state: "disconnected", hasLink: false },
    RemoteControlLink: async () => "https://claude.ai/code/session_mock_link",
    ListTerminals: async () => [],
    AttachTerminal: async () => ({ data: "", offset: 0 }),
    SetupInfo: async () => ({ platform: "arch", provisioner: "/usr/lib/agent-workspace/aw-provisioner", available: true, needsElevation: true, desktopUser: "dev", hasEnvironments: true, defaults: { workerUser: "claude", workspaceRoot: "/srv/ai-workspace", authVolume: "claude-home" } }),
    SetupPlan: async (mode) => ({ platform: "arch", mode, steps: [
      { id: "packages", title: "Required system packages", action: "none", privileged: false },
      { id: "account", title: "Dedicated unprivileged worker account", action: "adopt", privileged: false, preexisting: true, detail: "uid 1001, home /home/claude" },
      { id: "home-isolation", title: "Personal home directory is private", action: "none", privileged: false },
      { id: "cgroup-delegation", title: "Resource limit delegation (cgroup v2)", action: "create", privileged: true, changes: ["write /etc/systemd/system/user@.service.d/agent-workspace-delegate.conf"] },
      { id: "rootless-docker", title: "Dedicated rootless Docker daemon", action: "adopt", privileged: false, preexisting: true },
      { id: "workspace-root", title: "Shared workspace directory", action: "adopt", privileged: false, preexisting: true, detail: "/srv/ai-workspace" },
      { id: "worker-config", title: "Worker configuration and restricted socket", action: "create", privileged: true, changes: ["write /etc/agent-workspace/worker.env"] },
      { id: "worker-service", title: "Worker service", action: "create", privileged: true, changes: ["enable aw-worker.service for claude"] },
    ] }),
    SetupApply: async () => {
      for (const id of ["cgroup-delegation", "worker-config", "worker-service"]) {
        emit("setup:progress", { v: 1, ts: now(), type: "step", step: { id, state: "running" } });
        await sleep(500);
        emit("setup:progress", { v: 1, ts: now(), type: "step", step: { id, state: "done" } });
      }
      const result = { ok: true, checks: [{ id: "isolation.home", title: "Worker cannot read /home/dev", status: "pass", detail: "", critical: true }, { id: "docker.rootless", title: "Worker daemon is rootless", status: "pass", detail: "", critical: true }] } as T.ProvisionResult;
      emit("setup:progress", { v: 1, ts: now(), type: "result", result });
      return result;
    },
    SetupBuildAUR: async (pkg) => ({ package: pkg, file: "/home/dev/.cache/agent-workspace/aur/x.pkg.tar.zst", sha256: "ab".repeat(32), pkgbuildSha256: "cd".repeat(32), pkgbuild: "pkgname=" + pkg }),
  };
  return { backend, bus };
}
