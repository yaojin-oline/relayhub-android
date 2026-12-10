#!/usr/bin/env bash
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "$0")/../.." && pwd)"
GO_DIR="$ROOT_DIR/go-core"
LIBS_DIR="$ROOT_DIR/app/libs"

mkdir -p "$LIBS_DIR"
cd "$GO_DIR"

# Install gomobile & gobind
go install golang.org/x/mobile/cmd/gomobile@latest
go install golang.org/x/mobile/cmd/gobind@latest
export PATH="$(go env GOPATH)/bin:$PATH"

# Register gobind as a Go 1.24+ tool directive so go mod tidy keeps golang.org/x/mobile
go get -tool golang.org/x/mobile/cmd/gobind@latest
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
