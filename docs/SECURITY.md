# Security model

## Boundaries

1. **Desktop user ↔ worker account.** The agent runs under a separate Unix account with
   its own rootless Docker daemon. It cannot read the desktop user's home (the provisioner
   proposes `chmod 700` with explicit approval; post-install validation probes it as the worker), has no SSH agent, no desktop session bus, no host environment.
2. **Worker ↔ controller.** The controller treats the worker as untrusted: it validates
   every event, ignores events for workspaces of other environments, never resolves a
   worker-supplied path on the desktop filesystem, and only writes files to locations
   the user chose in a native dialog (base names are sanitized, export is flattened).
3. **Frontend ↔ controller.** Agent Markdown is rendered without raw HTML and sanitized
   (no images, iframes, SVG, forms, styles; only http/https/mailto links, opened after a
   native confirmation). Production builds ship a strict CSP (no inline or remote
   scripts, no remote connections). Monaco and all assets are bundled locally. Bound
   methods are typed and validated; there is no generic exec. A test enumerates every
   bound method. Destructive, privilege-changing or outward-facing operations (for example
   deleting files, workspaces or conversations, removing containers, stop all, bypass
   permissions, trusting an SSH host key, setting the external editor, opening links,
   sharing previews, forwarding ports, Remote Control, signing and pushing) require a
   native dialog that the webview cannot fake.

## What Docker access means

Workspaces with *Allow Docker access* get the worker's rootless Docker socket. That is
equivalent to the worker account: the agent can start any container, mount anything
the worker account can read, and change networks, limits and other containers —
including those of other workspaces on the same worker. Consequences:

- Workspace networks and per-container limits are **not** a security boundary between
  projects sharing a worker. The UI labels such settings *advisory*.
- For stronger isolation use separate worker accounts, separate machines or VMs, or disable Docker access for the
  workspace.
- Container roles are derived from Docker state. The *agent* role is only ever assigned to the container the worker
  created by name, never taken from a label an agent can set.
- The rootless daemon itself confines all of this to the unprivileged worker UID.
  A rootful daemon would make the agent root-equivalent; the worker refuses rootful
  daemons unless started with `--allow-rootful-docker` (development only), and the
  validator fails if the worker account can reach `/var/run/docker.sock`.

## Network policy

Docker-level settings (internal network, loopback-only published ports) are applied
but can be changed by an agent with Docker access. Tamper-proof enforcement uses host
nftables rules matched on the worker UID — rootless Docker's user-mode networking runs
as that UID, so the rules cover every container and the agent cannot alter them:

```bash
sudo sh -c '/usr/lib/agent-workspace/aw-worker netpolicy --uid "$(id -u claude)" --allow-lan=false \
  > /etc/nftables.d/agent-workspace.nft'
```

Include the generated file from `/etc/nftables.conf` and reload nftables. Other flags: `--allow-internet`
(default `true`) and `--allow` (comma-separated IPs/CIDRs that are always allowed). LAN access is denied by default.

A per-hostname allow-list proxy is not implemented yet.

## Previews and exposure

- Containers publish previews on `127.0.0.1`. Sharing beyond this computer is done by worker-side TCP forwarders only
  after a native confirmation. The confirmation states the scope (local network, VPN, or both), that it follows new
  connections automatically, who can reach it ("everyone on the network" / "peers your VPN policy allows") and that
  previews are unauthenticated. For databases and admin services the confirmation adds an explicit warning.
- A scope only ever contains private addresses (RFC 1918, CGNAT, unique-local) of up LAN/VPN interfaces. Loopback,
  container bridges and public addresses are never used, and there is no all-interfaces binding.
- The controller stores approved exposures and reconciles the worker against them on every reconnect, withdrawing
  any exposure it did not approve. The worker is not trusted to enforce this policy itself.
- Diagnostics verify from the host that a loopback-only preview does not answer on any LAN or VPN address.
- An agent with Docker access can still publish ports itself; this is why exposure controls are advisory without
  host firewall rules (`aw-worker netpolicy`).

## Remote Control

The Remote Control session link grants access to the sandboxed session. It is held only in worker memory, fetched
on explicit request, and never written to events, logs or the database. Failure details are redacted.

Remote Control runs inside the conversation's own Claude Code process, so the phone and the desktop send input to one
agent that orders it; permission prompts can be answered in either place, and the first answer wins. It is not
available in bypass mode (Claude Code refuses it). With older Claude Code versions the fallback terminal mode stops and
blocks the structured session while it runs, so inputs cannot race.

## Provisioning and the launch gate

- `aw-provisioner` is the only privileged component. It runs through pkexec (polkit action
  `org.agentworkspace.provisioner`), never as a persistent privileged service, and exposes no generic command
  bridge. (Elevation on Windows and macOS is not implemented yet.) Programs are resolved from a fixed trusted `PATH`;
  the provisioner and the installed worker binary must be root-owned and not writable by group or others; AUR
  packages are built as the user and installed only when the digest matches the one the user approved.
- Agent output cannot start provisioning. The wizard's actions are bound methods confirmed in native dialogs.
- A failed critical security check blocks starting agents and Remote Control until it is repaired
  (`AW_DEV_ALLOW_UNSAFE=1` exists for development only).

## Credentials

- Claude credentials live in the auth volume, readable by the agent (necessarily).
  Treat them, and any API key you store, as exposed to the agent; prefer scoped keys.
- SSH passwords/passphrases for remote workers are stored in the system keyring. The
  SSH client never requests agent forwarding, X11 or a PTY, and pins host keys in an
  app-managed `known_hosts` after you confirm the fingerprint.
- Logs and diagnostic exports are redacted (key/token/password fields, `sk-ant-…`,
  GitHub tokens, AWS keys, bearer tokens, private keys). Diagnostics are only exported
  on request and contain no prompts or environment variables.

## Filesystem

All worker file operations go through `os.Root` (traversal- and symlink-escape-safe)
after lexical validation (`pkg/pathsafe`). Writes refuse to follow symlinks. The one
exception is Compose: the Compose file is resolved with symlinks evaluated, checked to
lie inside the project, and passed to `docker compose` by absolute path. Deleting
the workspace root is impossible through the API. Imports from the desktop skip
symbolic links so nothing outside the chosen directory is read.

## Signing and pushing commits

Agents commit unsigned inside the sandbox. Signing and pushing are two separate actions
in the Git panel, each confirmed in a native dialog, and both run on the desktop as you,
with your own Git configuration, signing key, pinentry and credentials.

- Git is never run as the desktop user inside a project directory: the agent controls
  `.git/config`, hooks and `.gitattributes` there, so that would run agent-chosen programs
  outside the sandbox (Git's own "dubious ownership" check refuses it too).
- Instead the worker exports the branch as a git bundle (object data only) into a private
  temporary bare repository under the data directory, which is deleted afterwards. Hooks
  are disabled there and received objects are fsck-checked.
- Signing re-creates the newest commits with `git commit-tree -S` (no checkout, so no
  filters run). Authors, messages and content are unchanged; you become the committer.
  The worker only moves the branch if it still points at the reviewed commit and the
  signed tip has the identical tree. Commits reachable from remote-tracking refs (including
  `jail/<branch>`, recorded after each push) are never rewritten.
- Pushing asks the remote which commits it has, shows how many are unsigned, and pushes
  without force. The push target is stored on the desktop and must be `https://`, `ssh://`
  or `user@host:path` without embedded credentials; the workspace's own remotes are
  ignored. A remote that has moved on is reported, not overwritten.

## Usage monitoring

- Agent session records are untrusted input. Parsers extract only counters and identifiers, bound line sizes and
  per-read volume, survive malformed records, and never act on their content. Records from workers are validated
  again by the controller.
- The worker reads agent volumes from the worker side through `os.Root` (no symlink escapes) and only below the
  agents' usage directories. Codex files inside a container are read with `find`/`head`/`tail` in that container,
  and the output is parsed as untrusted. No mount, capability or privilege is added to any container, and the usage
  database is never exposed to containers.
- Host monitoring is off by default. Turning it on is confirmed natively. It reads only the agents' documented
  usage directories and directories the user picked in a native dialog; the frontend can remove such directories
  but cannot add any. It never reads credentials and never modifies agent files.
- No prompts, responses, tool output, code or credentials are stored. Usage data never leaves the computer.
  Deleting, restoring and recalculating usage need native confirmation. CSV exports neutralize spreadsheet
  formulas.

## Out of scope

Kernel/container-runtime escapes, strong multi-tenant isolation on a shared daemon,
and protection against a malicious worker *host* administrator.
