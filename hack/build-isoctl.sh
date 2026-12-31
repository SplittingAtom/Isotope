#!/usr/bin/env bash
# Builds the command-line client for each system that people have, into bin/.
# Usage: hack/build-isoctl.sh [commit]
set -euo pipefail
cd "$(dirname "$0")/.."
commit=${1:-unknown}
build() { # system processor file
  GOOS=$1 GOARCH=$2 CGO_ENABLED=0 go build -trimpath -o "bin/$3" \
    -ldflags "-s -w -X github.com/splittingatom/isotope/internal/version.Commit=$commit" ./cmd/isoctl
}
build linux amd64 isoctl-linux-amd64
build linux arm64 isoctl-linux-arm64
build darwin amd64 isoctl-darwin-amd64
build darwin arm64 isoctl-darwin-arm64
build windows amd64 isoctl-windows-amd64.exe
