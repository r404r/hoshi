#!/usr/bin/env bash
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
OUT="$ROOT/dist/hoshi"

cd "$ROOT"
mkdir -p dist

if git rev-parse --is-inside-work-tree >/dev/null 2>&1; then
  VERSION="$(git describe --tags --always --dirty 2>/dev/null || echo dev)"
  COMMIT="$(git rev-parse --short HEAD)"
  BRANCH="$(git rev-parse --abbrev-ref HEAD)"
  if [[ -n "$(git status --porcelain 2>/dev/null)" && "$VERSION" != *-dirty ]]; then
    VERSION="${VERSION}-dirty"
  fi
else
  VERSION=dev
  COMMIT=unknown
  BRANCH=unknown
fi

GO_VERSION="$(go version | sed 's/^go version //')"
GOOS="$(go env GOOS)"
GOARCH="$(go env GOARCH)"
BUILD_TIME="$(date -u '+%Y-%m-%d %H:%M:%S UTC')"

echo "==> hoshi build"
echo "    version:  ${VERSION}"
echo "    commit:   ${COMMIT} (${BRANCH})"
echo "    go:       ${GO_VERSION}"
echo "    target:   ${GOOS}/${GOARCH}"
echo "    module:   github.com/iamcheyan/hoshi"
echo "    package:  ./cmd/hoshi"
echo "    time:     ${BUILD_TIME}"
echo "    output:   ${OUT}"
echo

LDFLAGS="-s -w -funcalign=8 -X main.version=${VERSION}"

echo "==> go build -trimpath -ldflags \"${LDFLAGS}\" -o dist/hoshi ./cmd/hoshi"
go build -trimpath -ldflags="${LDFLAGS}" -o "${OUT}" ./cmd/hoshi

SIZE_H="$(ls -lh "${OUT}" | awk '{print $5}')"
REPORTED="$("${OUT}" --version)"

echo
echo "==> done"
echo "    binary:   ${OUT} (${SIZE_H})"
echo "    version:  ${REPORTED}"