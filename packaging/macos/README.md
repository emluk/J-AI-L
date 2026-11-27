# macOS packaging (Apple Silicon and Intel)

Status: implemented, **not yet validated on macOS hardware**.

App bundle layout:

```
Agent Workspace.app/Contents/MacOS/agent-workspace        (universal: arm64 + amd64)
Agent Workspace.app/Contents/MacOS/aw-provisioner
Agent Workspace.app/Contents/MacOS/guest/aw-worker-linux-<arch>
Agent Workspace.app/Contents/MacOS/guest/aw-provisioner-linux-<arch>
Agent Workspace.app/Contents/MacOS/lima/bin/limactl        (pinned Lima release, license reviewed)
```

Build:

```sh
make guest-binaries
GOARCH=arm64 go build -tags desktop,production -o agent-workspace-arm64 ./cmd/desktop
GOARCH=amd64 go build -tags desktop,production -o agent-workspace-amd64 ./cmd/desktop
lipo -create -output agent-workspace agent-workspace-arm64 agent-workspace-amd64
codesign --options runtime --entitlements entitlements.plist --sign "Developer ID Application: …" "Agent Workspace.app"
xcrun notarytool submit agent-workspace.dmg --keychain-profile notary --wait
```

Setup flow (`aw-provisioner --platform macos`, runs without administrator rights):

1. Checks hardware virtualization and the bundled `limactl`.
2. Creates the Lima VM `agent-workspace` from a pinned, digest-verified Debian image
   (Virtualization.framework on Apple Silicon, QEMU on Intel) with **no mounts, no SSH agent forwarding and
   automatic port forwarding disabled for all guest ports**.
3. Installs the worker into the guest over stdin and runs the Linux guest setup inside.
4. Records the guest SSH host key fingerprint; the desktop pins it (`internal/transport/macvm`).
5. Previews are forwarded to host loopback only on request; LAN/VPN exposure uses the trusted host forwarder.

Uninstall stops the VM and keeps its disk (projects, logins) unless data deletion is explicitly chosen.
