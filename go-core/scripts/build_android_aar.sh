#!/usr/bin/env bash
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "$0")/../.." && pwd)"
GO_DIR="$ROOT_DIR/go-core"
LIBS_DIR="$ROOT_DIR/app/libs"

mkdir -p "$LIBS_DIR"
cd "$GO_DIR"

# Ensure gomobile & gobind are installed
go install golang.org/x/mobile/cmd/gomobile@latest
go install golang.org/x/mobile/cmd/gobind@latest
export PATH="$(go env GOPATH)/bin:$PATH"

# Ensure golang.org/x/mobile/bind is present in go.mod for gomobile bind
go get golang.org/x/mobile/bind@latest
go mod tidy

echo "==> Building relayhub-core.aar (in-process JNI, arm64 + amd64)"
gomobile bind \
  -target=android/arm64,android/amd64 \
  -androidapi=26 \
  -javapkg=com.relayhub.core \
  -ldflags="-s -w" \
  -o "$LIBS_DIR/relayhub-core.aar" \
  ./mobile

echo "Done! Direct JNI AAR generated at app/libs/relayhub-core.aar"
