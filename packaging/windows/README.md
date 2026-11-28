# Windows 11 packaging

Status: **incomplete, not yet validated on Windows.** The steps below are implemented and unit-tested, but
setup cannot run end to end yet: the provisioner requires administrator rights and the desktop does not elevate it
through UAC; programs such as `wsl.exe` are looked up in the Linux trusted `PATH`; installing WSL itself is not
automated; and the wizard does not yet supply the image URL and SHA-256 (there is no release manifest).

Build (on Windows, with Go, Node and a C toolchain for cgo; there is no installer project yet):

```powershell
make guest-binaries                                   # Linux worker/provisioner for the WSL2 guest
make frontend                                         # embedded into the desktop binary
go build -tags desktop,production -ldflags "-H windowsgui" -o jail.exe ./cmd/desktop
go build -o aw-provisioner.exe ./cmd/provisioner
```

Installer layout (next to `jail.exe`):

```
aw-provisioner.exe
guest/aw-worker-linux-amd64
guest/aw-provisioner-linux-amd64
```

Setup flow (`aw-provisioner --platform wsl`):

1. Checks WSL2; if it is missing or not ready, setup stops and asks you to install WSL (administrator rights and a
   restart), then resume.
2. Downloads the guest rootfs (URL and SHA-256 supplied in the setup options; planned to come from a release manifest), verifies the digest
   and imports a dedicated distribution `AgentWorkspace`. Existing distributions and Docker Desktop are not touched.
3. Writes `/etc/wsl.conf` (no drive automount, no interop, no Windows PATH, systemd) and restarts the distribution.
4. Copies the Linux binaries in over stdin (no host mount) and runs `aw-provisioner install --platform linux-guest`
   inside, which installs Docker from its signed repository and performs the shared Linux setup.
5. The desktop connects with `wsl.exe -d AgentWorkspace -u <user> --exec /usr/lib/agent-workspace/aw-worker dial-stdio`.

Open items: UAC elevation, trusted program lookup on Windows, release manifest, code signing, firewall rule ownership for LAN/VPN previews, and validation of WSL networking for phone access.
