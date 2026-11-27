#!/usr/bin/env bash
# Cross-compiles the Linux worker and provisioner that the Windows (WSL2) and
# macOS (VM) applications install into their dedicated guests.
#   scripts/build-guest-binaries.sh OUTDIR VERSION
set -euo pipefail
out=${1:-bin/guest}
version=${2:-dev}
mkdir -p "$out"
for arch in amd64 arm64; do
  for cmd in worker provisioner; do
    name="aw-$cmd"
    CGO_ENABLED=0 GOOS=linux GOARCH=$arch go build -trimpath \
      -ldflags "-s -w -X agentws/internal/worker.Version=$version" \
      -o "$out/$name-linux-$arch" "./cmd/$cmd"
  done
done
( cd "$out" && sha256sum aw-* > SHA256SUMS )
echo "guest binaries in $out"
