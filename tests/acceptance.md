# Acceptance checklist (spec §18, §22.7)

Automated tests live next to the code (`go test ./...`, `cd frontend && npx vitest run`) and the
Docker integration test runs with `make test-integration`. The checks below need real platforms.

## Arch Linux (Wayland and X11)
- [ ] Fresh install: package → launch → wizard (automatic setup) → no shell commands needed
- [ ] Adoption of an existing `claude` / `/srv/ai-workspace` sandbox keeps projects, `claude-home` and the launcher working
- [ ] Re-running setup reports no changes; interrupting and re-running resumes
- [ ] Validation blocks agent launch when the worker can read the personal home or the rootful socket
- [ ] Log in once; restart the agent container; resume without logging in again
- [ ] Claude creates a PostgreSQL sibling container on the workspace network
- [ ] Hot-reload web preview opens on localhost; default loopback binding is **not** reachable via the LAN address
- [ ] Shared preview reachable from a phone on the same Wi-Fi and through the VPN after one approval; still reachable
      after reconnecting the VPN and after restarting the service, without a new approval; stop the preview independently
- [ ] Remote Control in a supported mode: prompt from the phone runs in the same sandbox; detach GUI and reattach
- [ ] Preview survives agent exit and GUI restart
- [ ] Uninstall keeps projects, volumes and the account by default

## Windows 11 (WSL2) — same flows plus
- [ ] WSL missing → approved install → reboot → setup resumes
- [ ] `/mnt/c` absent and Windows executables not runnable inside the distribution after restart
- [ ] Other distributions and Docker Desktop unaffected

## macOS (Apple Silicon and Intel) — same flows plus
- [ ] Signed, notarized app; wizard provisions the VM without Terminal
- [ ] No host directories mounted in the guest; no automatic port forwards
- [ ] Repair after host restart; uninstall keeps the VM disk by default

## Remote
- [ ] SSH worker: host key confirmation, no agent forwarding, reconnect after network loss, approved port forwards
