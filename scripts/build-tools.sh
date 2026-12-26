#!/bin/sh
# Run from the repository root to build the Go CLI for each default target.
set -e
for target in linux/amd64 windows/amd64 darwin/arm64 wasip1/wasm; do
  os=${target%/*}
  arch=${target#*/}
  ext=
  case "$os" in
    windows) ext=.exe ;;
    wasip1) ext=.wasm ;;
  esac
  CGO_ENABLED=0 GOOS=$os GOARCH=$arch go build -trimpath -o "bin/$os-$arch/ovid$ext" ./cmd/ovid
done
