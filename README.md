<p align="center">
  <img src="packaging/icons/jail.svg" alt="J-AI-L logo: a mischievous robot in a cage" width="160">
</p>

# J-AI-L

A desktop client for AI coding agents (Claude Code first) running in isolated, rootless-Docker
sandboxes, with development previews you can open on your phone and Claude Remote Control.

**Usage instructions and feature overview: <https://software.emluk.de/J-AI-L/docs>**

The package and command are `jail`. Internal names keep the original `agent-workspace` / `aw-`
prefix (data folder, `/usr/lib/agent-workspace`, the `aw-worker` service, Docker volumes and
labels, the Go module), so existing sandboxes, logins and conversations carry over unchanged.

```
desktop user                               dedicated worker account (unprivileged)
┌───────────────────────────────┐          ┌──────────────────────────────────────────────┐
│ React UI (Wails webview)      │          │ aw-worker ── rootless dockerd                 │
│   │ typed bindings only       │  unix /  │   │           ├─ aw-<ws>-agent (claude)       │
│ Go controller ─ SQLite ───────┼─ SSH / ──┼───┤           ├─ postgres, app, … (siblings)  │
│   keyring, logs, security gate│  WSL /   │   │           └─ aw-net-<ws> network           │
│   preview policy, wizard      │  VM      │ /srv/ai-workspace/<project> (same path in agent)│
└──────────┬────────────────────┘          └──────────────────────────────────────────────┘
           │ pkexec / UAC (setup only)
   aw-provisioner (trusted installer: install · adopt · validate · repair · uninstall)
```

Binaries (`cmd/`):

| Binary | Role |
|---|---|
| `jail` (`cmd/desktop`) | Wails GUI + trusted controller |
| `aw-worker` (`cmd/worker`) | restricted worker, independently deployable (also `call`, `netpolicy`, `template build`) |
| `aw-provisioner` (`cmd/provisioner`) | installation and adoption; never reachable by agents |

## Features

- **Conversations with Claude Code** inside the sandbox: streaming output, tool cards, permission prompts,
  interrupt and resume, model, permission mode and effort per conversation (with a default model and effort per
  workspace).
- **Workspaces** with their own agent container, network and resource limits; templates for base, Node, Python,
  Go and .NET (`images/`).
- **Files, Git and terminals**: file explorer with upload of files and folders, Monaco editor, Git panel, and
  persistent terminals you can detach from and reattach to.
- **Sign and push** from the desktop: the agent commits unsigned in the sandbox; you sign and push with your own
  key and credentials, each step confirmed in a native dialog (see [docs/SECURITY.md](docs/SECURITY.md#signing-and-pushing-commits)).
- **Development previews**: the app finds published ports, checks readiness, shows logs and a QR code, and can share
  a preview on your LAN and/or VPN once you approve it.
- **Claude Remote Control** shared with the desktop chat, so you can continue a conversation from your phone.
- **Usage & Costs**: token usage of Claude Code and Codex per workspace, conversation, model and agent, with
  API-equivalent costs from a local pricing registry, subscription comparisons, budgets and exports. Collection is
  automatic and local-only. It can include agents running directly on your computer (opt-in). See
  [docs/USAGE.md](docs/USAGE.md).
- **Sibling containers** (databases, services) on the workspace network, including Compose.
- **Guided setup** that installs a dedicated, unprivileged worker account with rootless Docker, or adopts an
  existing one, and a security check that blocks agents from starting if a critical check fails.
- 16 colour themes plus *System*, applied to the UI, terminal and editor.

## Documentation

For usage instructions and a full feature overview, see the documentation at
**<https://software.emluk.de/J-AI-L/docs>**.

The technical documentation for developers is in this repository: [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md),
[docs/SECURITY.md](docs/SECURITY.md), [docs/PROVISIONING.md](docs/PROVISIONING.md) and
[docs/USAGE.md](docs/USAGE.md) (usage monitoring and cost analytics).

## Build

Requirements: Go ≥ 1.26, Node ≥ 22; for the desktop on Linux `webkit2gtk-4.1` and `gtk3`.

```bash
make worker provisioner     # static binaries in bin/
make desktop                # frontend (into internal/ui/dist) + bin/jail
make test                   # go vet + go test + TypeScript + vitest (run as a normal user, not root)
make test-integration AW_IT_ALLOW_ROOTFUL=1   # real Docker lifecycle test
make dev-ui                 # UI in a browser against a development mock
```

## Install on Arch Linux

```bash
git clone https://github.com/emluk/J-AI-L.git && cd J-AI-L
make arch-package                                # builds dist/arch/jail-<version>-*.pkg.tar.zst
sudo pacman -U dist/arch/jail-*.pkg.tar.zst
```

Start **J-AI-L** and follow the wizard. It offers:

- **Automatic setup**: creates the `claude` account, its rootless Docker daemon, `/srv/ai-workspace` with
  ACLs for both accounts, and the worker user service.
- **Use my existing sandbox**: adopts an existing account, daemon, workspace and `claude-home` volume
  without changing projects or logins.
- **Remote worker**: connects to a worker on another machine over SSH.

Every change is shown first. Changes to pre-existing things (packages, your home permissions, ACLs) need an
explicit checkbox approval, privileged steps go through polkit, and the AUR helper is built as your user
with its PKGBUILD and digest shown for review. Headless:

```bash
sudo /usr/lib/agent-workspace/aw-provisioner plan            # what would change
sudo /usr/lib/agent-workspace/aw-provisioner adopt --approve workspace-acl
/usr/lib/agent-workspace/aw-provisioner aur-build docker-rootless-extras   # as your user
```

After upgrading the package or editing `/etc/agent-workspace/worker.env`, restart the worker service, because
it does not pick up changes on its own:

```bash
sudo systemctl --user -M claude@ restart aw-worker.service
```

See [docs/PROVISIONING.md](docs/PROVISIONING.md#restarting-the-worker-after-changes).

## Status

| Area | Status |
|---|---|
| Worker, rootless enforcement, workspaces, containers, Compose, files, Git, terminals | ✅ |
| Claude Code via stream-json + Agent SDK control protocol (approvals, interrupt, resume) | ✅ in daily use with the real CLI; unit-tested against a protocol fake |
| Launcher conventions (`PROJECT_PATH`, `AI_NETWORK`, shared `claude-home` volume, `/srv/ai-workspace`) | ✅ |
| Container roles from Docker state (agent identity never from labels) | ✅ |
| Development previews: discovery, readiness, port suggestions, logs, stop/restart, QR | ✅ |
| Preview sharing on your networks (LAN and/or any VPN, follows connections automatically) with confirmation and diagnostics | ✅ worker forwarder; phone access not yet tested on devices |
| Remote Control shared with the chat (phone messages appear in the app; link kept sensitive), terminal fallback for older Claude Code | ✅ verified against Claude Code 2.1.331 up to the session link; **a real phone session not yet tested** |
| Models and effort as reported by Claude Code; runtime model and mode changes; bypass and effort via resume | ✅ verified against Claude Code 2.1.331 |
| Persistent worker-owned terminals with detach/reattach | ✅ (not across worker restarts) |
| Usage monitoring and cost analytics (live, agent volumes, opt-in host agents, pricing, subscriptions, budgets) | ✅ unit-tested with synthetic session records; formats of Claude Code 2.1 and Codex 0.6x |
| Provisioner: Arch install/adopt/validate/repair/uninstall, journal, approvals, AUR as user | ✅ unit-tested with a fake system; unprivileged `plan` run on a real adoptable host |
| Security gate blocking agent launch on critical validation failures | ✅ |
| Setup wizard (first run, adoption, repair, uninstall) | ✅ |
| Windows WSL2 provisioning + transport | 🚧 incomplete: install cannot run yet (no UAC elevation, no image manifest, `wsl.exe` lookup uses the Linux `PATH`); untested on Windows |
| macOS Lima VM provisioning + pinned-key transport | 🚧 incomplete: install cannot run yet (provisioner requires root, no image manifest, no host-side LAN/VPN forwarder); untested on macOS |
| Installers, app code signing, notarization | ❌ sketched in `packaging/`, not automated |

Deliberate design choices:

- **Docker access** uses a small purpose-built Engine API client (`internal/docker`) rather than the Docker Go SDK.
  This avoids the SDK's churn while covering the API surface the worker needs; switching is local to that package.
- **Preview sharing** is approved per network scope (local network and VPN, local network only, or VPN only), not
  per interface or address. A trusted forwarder listens on every private address in the scope and follows
  connections as they come and go. It is product-agnostic: no Tailscale Serve/Funnel integration and no automatic VPN
  installation. There is no `0.0.0.0` binding; the scope already covers every private network and never includes public
  addresses.

Platform acceptance tests that need real hardware are listed in [tests/acceptance.md](tests/acceptance.md).

## License

[MIT](LICENSE)
