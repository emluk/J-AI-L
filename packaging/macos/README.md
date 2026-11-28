# macOS packaging (Apple Silicon and Intel)

Status: **incomplete, not yet validated on macOS hardware.** The steps below are implemented and unit-tested, but
setup cannot run end to end yet: the provisioner engine refuses to apply changes without root; the wizard does not
yet supply the VM image URL and SHA-256 (there is no release manifest); and there is no host-side forwarder for
LAN/VPN preview sharing (the worker's forwarder runs inside the VM). There is no `Info.plist` or bundle script yet.

App bundle layout:

```
J-AI-L.app/Contents/MacOS/jail                   (universal: arm64 + amd64)
J-AI-L.app/Contents/MacOS/aw-provisioner
J-AI-L.app/Contents/MacOS/guest/aw-worker-linux-<arch>
J-AI-L.app/Contents/MacOS/guest/aw-provisioner-linux-<arch>
J-AI-L.app/Contents/MacOS/lima/bin/limactl        (pinned Lima release, license reviewed)
```

Build:

```sh
make guest-binaries frontend
CGO_ENABLED=1 GOARCH=arm64 go build -tags desktop,production -o jail-arm64 ./cmd/desktop
CGO_ENABLED=1 GOARCH=amd64 go build -tags desktop,production -o jail-amd64 ./cmd/desktop
lipo -create -output jail jail-arm64 jail-amd64
go build -o aw-provisioner ./cmd/provisioner        # likewise for both architectures
codesign --options runtime --entitlements entitlements.plist --sign "Developer ID Application: …" "J-AI-L.app"
xcrun notarytool submit J-AI-L.dmg --keychain-profile notary --wait
```

Setup flow (`aw-provisioner --platform macos`, designed to run without administrator rights once the root check above is lifted for this platform):

1. Checks hardware virtualization and the bundled `limactl`.
2. Creates the Lima VM `agent-workspace` from a digest-verified image (URL and SHA-256 from the setup options)
   (Virtualization.framework on Apple Silicon, QEMU on Intel) with **no mounts, no SSH agent forwarding and
   automatic port forwarding disabled for all guest ports**.
3. Installs the worker into the guest over stdin and runs the Linux guest setup inside.
4. Records the guest SSH host key fingerprint; the desktop pins it (`internal/transport/macvm`).
5. Previews are forwarded to host loopback only on request. LAN/VPN exposure from the Mac is not implemented yet.

Uninstall stops the VM and keeps its disk (projects, logins) unless data deletion is explicitly chosen.
