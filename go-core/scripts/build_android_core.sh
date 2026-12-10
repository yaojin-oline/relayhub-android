#!/usr/bin/env bash
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "$0")/../.." && pwd)"
GO_DIR="$ROOT_DIR/go-core"
JNILIBS="$ROOT_DIR/app/src/main/jniLibs"

mkdir -p "$JNILIBS/arm64-v8a" "$JNILIBS/x86_64"

cd "$GO_DIR"
go mod tidy

echo "==> Building librelayhub.so for android/arm64 (arm64-v8a)"
CGO_ENABLED=0 GOOS=android GOARCH=arm64 go build -trimpath -ldflags="-s -w" \
  -o "$JNILIBS/arm64-v8a/librelayhub.so" ./cmd/relayhub-android

echo "==> Building librelayhub.so for linux/amd64 (x86_64 emulator, static pure-Go)"
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags="-s -w" \
  -o "$JNILIBS/x86_64/librelayhub.so" ./cmd/relayhub-android

echo "Done! Native Go core binaries generated under app/src/main/jniLibs/"
