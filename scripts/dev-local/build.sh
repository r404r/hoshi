#!/usr/bin/env bash
set -euo pipefail
cd "$(git rev-parse --show-toplevel)"
out=dist/dev-local
mkdir -p "$out"
export GOOS=windows GOARCH=amd64 CGO_ENABLED=0
flags=(-mod=readonly -trimpath -buildvcs=false)
go build "${flags[@]}" -o "$out/hoshi.exe" ./cmd/hoshi
hash=$(sha256sum "$out/hoshi.exe" | cut -d' ' -f1)
go build "${flags[@]}" -ldflags "-X main.expectedSHA=$hash" -o "$out/Start-R8.exe" ./scripts/dev-local
cp scripts/dev-local/{start.go,README.txt} THIRD_PARTY_NOTICES.md "$out/"
git rev-parse HEAD > "$out/REVISION.txt"
printf 'A\r\nB' > "$out/paste.txt"
cd "$out"
sha256sum hoshi.exe Start-R8.exe README.txt REVISION.txt THIRD_PARTY_NOTICES.md paste.txt start.go > SHA256SUMS
sha256sum -c SHA256SUMS
