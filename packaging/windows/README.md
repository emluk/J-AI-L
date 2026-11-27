# Windows 11 packaging

Status: implemented, **not yet validated on Windows**.

Build (on Windows, with Go, Node and the Wails CLI):

```powershell
make guest-binaries            # Linux worker/provisioner for the WSL2 guest
wails build -tags webkit2_41 -nsis -o agent-workspace.exe   # from cmd/desktop, or go build + NSIS
go build -o aw-provisioner.exe ./cmd/provisioner
```

Installer layout (next to `agent-workspace.exe`):

```
aw-provisioner.exe
guest/aw-worker-linux-amd64
guest/aw-provisioner-linux-amd64
```

Setup flow (`aw-provisioner --platform wsl`):

1. Checks WSL2; if missing, the wizard asks for approval to run `wsl --install --no-distribution`
   (UAC and a restart), then resumes.
2. Downloads the pinned Debian rootfs (URL and SHA-256 from the release manifest), verifies the digest
   and imports a dedicated distribution `AgentWorkspace`. Existing distributions and Docker Desktop are not touched.
3. Writes `/etc/wsl.conf` (no drive automount, no interop, no Windows PATH, systemd) and restarts the distribution.
4. Copies the Linux binaries in over stdin (no host mount) and runs `aw-provisioner install --platform linux-guest`
   inside, which installs Docker from its signed repository and performs the shared Linux setup.
5. The desktop connects with `wsl.exe -d AgentWorkspace -u <user> --exec aw-worker dial-stdio`.

Open items: code signing, firewall rule ownership for LAN/VPN previews, and validation of WSL networking for phone access.
