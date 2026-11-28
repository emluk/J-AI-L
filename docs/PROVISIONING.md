# Provisioning

`aw-provisioner` installs, adopts, validates, repairs and uninstalls the local sandbox. The desktop application
stays unprivileged and starts the provisioner through OS-native authorization (pkexec on Linux). Options go in on
stdin, and progress comes back as versioned JSON (`pkg/provision`).

## Engine

For each mode the engine:

1. **Plans** every step by inspecting the system, without making changes. Actions are `none`, `adopt`, `create`,
   `modify`, `manual` or `unknown`. `unknown` means the step could not be inspected without authorization.
2. **Stops safely** at any step that needs an approval the user has not given (`needs-approval`), that needs
   something only the user can do (`manual`), or that could not be inspected.
3. **Applies** the remaining steps, then **re-plans each one** to verify it is now satisfied.
4. **Journals** each step in `/var/lib/agent-workspace/provisioning.json`, recording whether the resource was
   created by the application or pre-existing.
5. **Validates** the result by probing as the worker and desktop accounts. Critical failures make the result
   not OK, and the desktop then blocks agent launch.

Re-running is idempotent: satisfied steps are skipped. Uninstall walks the journal in reverse and only removes
application-owned resources. Accounts and data (volumes, VM disks, WSL distributions) need separate explicit
flags.

## Approvals

| Approval | Change |
|---|---|
| `packages` | install missing official Arch packages |
| `aur:docker-rootless-extras` | install the AUR package the user built (`aur-build`), matching the approved SHA-256 |
| `home-permissions` | `chmod 700` the desktop user's home |
| `worker-groups` | remove the worker account from `wheel`, `sudo`, `docker`, `root` or `adm` |
| `workspace-acl` | add ACL entries (non-recursive) or remove other-user access on the workspace root |

## Arch Linux steps

`packages` → `aur:docker-rootless-extras` → `account` → `subids` → `home-isolation` → `linger` →
`cgroup-delegation` → `rootless-docker` (packaged user units, or `dockerd-rootless-setuptool.sh`) →
`workspace-root` → `worker-binary` (must be root-owned in `/usr/lib/agent-workspace`) → `worker-config`
(`/etc/agent-workspace/worker.env`, `/run/agent-workspace` with a default ACL for the desktop user; no group
membership, so no re-login) → `worker-service` (user unit of the worker account) → `auth-volume` → `agent-image`
→ `launcher` (detects an existing `ai` launcher).

The system Docker daemon, other users' daemons and existing projects are never changed.

### Restarting the worker after changes

The worker reads its binary and `/etc/agent-workspace/worker.env` only at startup. Re-running the provisioner
restarts it only when the unit file changed or the service is not running, so after you upgrade the package
(a new `aw-worker` binary) or edit `worker.env`, restart the worker yourself:

```bash
sudo systemctl --user -M claude@ restart aw-worker.service
```

Replace `claude` if your worker account has a different name. Worker-owned terminals do not survive a restart.
To check that it came back:

```bash
sudo systemctl --user -M claude@ status aw-worker.service
```

## Windows and macOS

> **Status: incomplete.** The steps below are implemented and unit-tested, but setup cannot run end to end yet:
> the engine requires root, and there is no UAC or macOS elevation; the guest image URL and SHA-256 are not
> supplied by the wizard (there is no release manifest yet), so the WSL distribution and Lima VM steps stay
> `manual`; on Windows, programs are looked up in the Linux trusted `PATH`, so `wsl.exe` is not found.

Both create a dedicated Linux guest with host integration disabled: no drive mounts or interop on WSL; on macOS
no mounts, no agent forwarding and no automatic port forwards. They then copy the Linux worker and provisioner into
the guest over stdin and run `aw-provisioner install --platform linux-guest` inside it, relaying its steps as
`guest:*`. See `packaging/windows` and `packaging/macos`.
