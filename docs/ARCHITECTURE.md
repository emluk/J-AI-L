# Architecture

## Repository layout

```
cmd/desktop        Wails entry point (only code that links the webview)
cmd/worker         aw-worker CLI: serve, stdio, dial-stdio, call, validate, netpolicy, template build
cmd/provisioner    aw-provisioner CLI: plan, install, adopt, validate, repair, uninstall, aur-build

pkg/protocol       versioned worker wire protocol: frames, events, RPC types, validation
pkg/provision      versioned provisioner progress/result protocol
pkg/pathsafe       lexical path validation (os.Root does symlink-safe resolution)
pkg/redact         credential redaction for logs and diagnostics

internal/          — worker side —
  worker           composition root: wires services, serves connections (no feature logic)
  rpc              method router with strict parameter decoding
  eventlog         sequenced, persisted, replayable event log
  workspace        registration, agent container lifecycle, containers, Compose, templates
  sessions         structured agent sessions (via adapters) and agent authentication
  agents           adapter interface; agents/claude implements Claude Code
  usagescan        reads agent session records in auth volumes / agent containers, returns usage only
  terminal         worker-owned PTYs with scrollback (detach/reattach)
  remotecontrol    Claude Remote Control in a dedicated interactive session
  preview          preview discovery, readiness, VPN-agnostic exposure forwarder
  filesystem, git  confined file operations; Git inside the agent container (and bundle export for signing)
  browserbridge    lets sandbox programs ask the desktop to open a URL (BROWSER helper, confirmed natively)
  security         validator and nftables network policy
  docker           minimal Docker Engine API client

internal/          — desktop side —
  controller       trusted controller bound to the UI (one file per concern)
  storage          SQLite store (migrations in /migrations)
  transport        worker client (reconnect, replay); transport/{unix,ssh,wsl,macvm}
  logs, secrets    categorized redacted logs; OS keyring
  signing          desktop-side signing and pushing of workspace commits (see SECURITY.md)
  usage            usage monitoring service: collection, usage.db (usage/store), pricing registry
                   (usage/pricing), agent session parsers shared with the worker (usage/agentlog)
  ids              random identifiers
  ui               embedded frontend build

internal/provisioning   engine (plan → approve → apply → verify → journal)
  system                OS abstraction (+ fake for tests)
  state                 journal: application-owned vs pre-existing resources
  linux                 steps shared by Arch hosts and Linux guests
  arch, guest, wsl, macos   platform assemblies
  validation            post-install probes (critical failures block agent launch)

frontend/src
  api          bridge to the controller (+ development mock)
  stores       zustand application store
  hooks        small React hooks
  components   shared UI (shadcn-style primitives, Markdown, editor, QR code)
  lib          labels, Monaco setup, helpers
  features     conversation, sidebar, files, git, previews, containers, terminal, settings, setup, usage
images/        embedded container templates (pinned versions)
migrations/    versioned SQLite migrations (usage/ holds those of the usage database)
packaging/     arch, windows, macos, icons
scripts/       guest binary cross-compilation
tests/         manual acceptance checklist
```

## Dependency rules

- `pkg/*` depends on nothing internal. It is the contract between the desktop and the worker/provisioner.
- Worker services depend on **small interfaces they declare themselves** (e.g. `terminal.Workspaces`,
  `preview.Workspaces`), not on each other's concrete types. Only `internal/worker` knows all of them. Cross-service
  behaviour is wired there, for example sessions/terminals/Remote Control closing when the agent container stops
  (`workspace.Manager.OnAgentStop`), or Remote Control holding exclusive control of a conversation (`sessions.SetExclusive`).
- Each service registers its own RPC methods (`Register(*rpc.Router)`). The router rejects unknown methods and
  unknown parameter fields, so internal-only fields (terminal commands, callbacks) can never be set remotely.
- The controller never imports worker services. It talks to workers only through `internal/transport`.
- Provisioning steps never call `os/exec` directly; they go through `system.System`, so every step can be
  planned and tested against `system.Fake`.

## Protocol

Newline-delimited JSON frames (`req`, `res`, `evt`, `term`) over a Unix socket (with `SO_PEERCRED` check), SSH
(`aw-worker dial-stdio`), WSL or the macOS VM (SSH with a pinned host key). Events carry version, id, workspace,
session, sequence, timestamp, type and payload. The controller validates every event and only accepts events for
workspaces of the sending environment. Replay by sequence covers reconnects and worker restarts. Terminal chunks carry
stream offsets so reattached views apply output exactly once.

## Agent sessions

Each conversation is one `claude -p --input-format stream-json --output-format stream-json --verbose
--include-partial-messages --permission-prompt-tool stdio --replay-user-messages` process (plus `--model`,
`--permission-mode`, `--effort`, `--resume` and `--append-system-prompt` as needed), normalized into protocol events (deltas, tool cards, permission requests, usage, file
changes). Settings go through Claude Code's stdio control protocol; requests are matched with their responses, so a
refusal reaches the user instead of being ignored.

- **Options** come from Claude Code itself: its `initialize` response lists the models (with versions and supported
  effort levels) and whether Remote Control is available. The adapter reports them as a `session.options` event.
- **Model** and most **permission modes** (`default`, `acceptEdits`, `auto`, `plan`) change in the running process.
  **Effort** is a launch option: changing it restarts a running process and resumes the conversation (a stopped
  conversation picks it up on its next start). **Bypass** can only be entered by a process launched in it; the adapter
  returns `agents.ErrRestartRequired` and the session manager restarts and resumes. New conversations start with the
  workspace's default model and effort.
- **Remote Control** is switched on inside the same process (`remote_control` control request): the phone/web client
  and the application share one conversation. Input from the client is echoed back (`--replay-user-messages`) and shown
  as a `user.message` with origin `remote`; the application's own prompts carry a uuid and are not shown twice. A
  permission prompt answered in the client is withdrawn here (`control_cancel_request`). Claude Code refuses Remote
  Control in bypass mode, and restarting would disconnect the client, so those combinations are refused with a clear
  message.
- **Fallback** for agents without in-session Remote Control: `claude --remote-control [--resume <id>]` in a
  worker-owned terminal. It stops the structured process and blocks it until Remote Control stops, so inputs cannot race.
  Support is probed in the container (`claude --help`) and reported as `unsupported` rather than simulated.

## Previews

The worker reconciles every 5 s: it lists workspace containers from Docker, maps published ports to previews, and
probes readiness (TCP, then an HTTP `HEAD` except for databases). Changes become `preview.*` events. Exposure intents
name a scope (`private` = LAN + VPN, `lan` or `vpn`), never an interface. On every pass the worker resolves the scope to
the host's current private addresses and opens or closes one forwarder per address, so connecting a VPN or changing
networks needs no user action. Intents are persisted by the worker and enforced by the controller: on every reconnect the controller compares the worker's exposures with the approvals in its `previews`
table and withdraws anything unapproved.

## Usage monitoring

The controller owns the usage service (`internal/usage`) and its own SQLite database, `usage.db`. It has no
foreign keys into the application database, so usage outlives workspaces and conversations.

Records arrive from three places:

1. **Live:** the Claude adapter emits a `usage.updated` event per API message, carrying the message id, the
   model, the cache TTL split and the parent tool call for subagents. The controller queues these events, and a
   writer stores them in batches at most once per second.
2. **Worker:** `usage.sources` lists session files in the agent authentication volumes, plus Codex rollout files
   in running agent containers when they are not in a volume. `usage.read` returns the usage records found
   after a checkpoint. The worker reads volumes through `os.Root` below their mountpoint and parses them with
   `usage/agentlog`. Only counters and identifiers cross the connection. The controller keeps the checkpoints and
   validates every record.
3. **Host (opt-in):** the controller reads the documented agent directories of the desktop user with the same
   parsers.

All three paths go through the same deduplication (by event key, reconciling instead of adding) and pricing. See
[USAGE.md](USAGE.md).
