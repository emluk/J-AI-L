# J-AI-L

A desktop client for AI coding agents (Claude Code first) running in isolated, rootless-Docker
sandboxes, with development previews you can open on your phone and Claude Remote Control.

The package and command are `jail`. Internal names keep the original `agent-workspace` / `aw-`
prefix (data folder, `/usr/lib/agent-workspace`, the `aw-worker` service, Docker volumes and
labels, the Go module), so existing sandboxes, logins and conversations carry over unchanged.

```
desktop user                               dedicated worker account (unprivileged)
┌───────────────────────────────┐          ┌──────────────────────────────────────────────┐
│ React UI (Wails webview)      │          │ aw-worker ── rootless dockerd                 │
│   │ typed bindings only       │  unix /  │   │           ├─ aw-<ws>-agent (claude)       │
│ Go controller ─ SQLite ───────┼─ SSH / ──┼───┤           ├─ postgres, app, … (siblings)  │
│   keyring, logs, security gate│  WSL /   │   │           └─ aw-net-<ws> networks          │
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

See [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md), [docs/SECURITY.md](docs/SECURITY.md) and
[docs/PROVISIONING.md](docs/PROVISIONING.md).

## Build

Requirements: Go ≥ 1.25, Node ≥ 22; for the desktop on Linux `webkit2gtk-4.1` and `gtk3`.

```bash
make worker provisioner     # static binaries in bin/
make desktop                # frontend (into internal/ui/dist) + bin/jail
make test                   # go vet + go test + TypeScript + vitest
make test-integration AW_IT_ALLOW_ROOTFUL=1   # real Docker lifecycle test
make dev-ui                 # UI in a browser against a development mock
```

## Install on Arch Linux

Build and install the package from `packaging/arch/PKGBUILD`, start **J-AI-L**, and follow the
wizard. It offers:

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

## Status against specification v0.4

| Area | Status |
|---|---|
| Worker, rootless enforcement, workspaces, containers, Compose, files, Git, terminals | ✅ |
| Claude Code via stream-json + Agent SDK control protocol (approvals, interrupt, resume) | ✅ tested against a protocol fake; **not yet against the real CLI** |
| Launcher conventions (`PROJECT_PATH`, `AI_NETWORK`, shared `claude-home` volume, `/srv/ai-workspace`) | ✅ |
| Container roles from Docker state (agent identity never from labels) | ✅ |
| Development previews: discovery, readiness, port suggestions, logs, stop/restart, QR | ✅ |
| Preview sharing on your networks (LAN and/or any VPN, follows connections automatically) with confirmation and diagnostics | ✅ worker forwarder; phone access not yet tested on devices |
| Remote Control shared with the chat (phone messages appear in the app; link kept sensitive), terminal fallback for older Claude Code | ✅ verified against Claude Code 2.1.331 up to the session link; **a real phone session not yet tested** |
| Models and effort as reported by Claude Code; runtime model and mode changes; bypass and effort via resume | ✅ verified against Claude Code 2.1.331 |
| Persistent worker-owned terminals with detach/reattach | ✅ (not across worker restarts) |
| Provisioner: Arch install/adopt/validate/repair/uninstall, journal, approvals, AUR as user | ✅ unit-tested with a fake system; unprivileged `plan` run on a real adoptable host |
| Security gate blocking agent launch on critical validation failures | ✅ |
| Setup wizard (first run, adoption, repair, uninstall) | ✅ |
| Windows WSL2 provisioning + transport | ⚠️ implemented, untested on Windows |
| macOS Lima VM provisioning + pinned-key transport | ⚠️ implemented, untested on macOS |
| Installers, signing, notarization | ❌ documented in `packaging/`, not automated |

Deliberate deviations from the spec:

- **Docker access** uses a small purpose-built Engine API client (`internal/docker`) rather than the Docker Go SDK.
  This avoids the SDK's churn while keeping the same API surface; switching is local to that package.
- **Preview sharing** is approved per network scope (local network and VPN, local network only, or VPN only), not
  per interface or address. A trusted forwarder listens on every private address in the scope and follows
  connections as they come and go. It is product-agnostic: no Tailscale Serve/Funnel integration and no automatic VPN
  installation. The spec's optional `0.0.0.0` binding is dropped; the scope already covers every private network and
  never includes public addresses.

Platform acceptance tests that need real hardware are listed in [tests/acceptance.md](tests/acceptance.md).
