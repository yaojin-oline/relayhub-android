$ErrorActionPreference = "Stop"

$RootDir = (Resolve-Path "$PSScriptRoot\..\..").Path
$GoDir = Join-Path $RootDir "go-core"
$JniLibs = Join-Path $RootDir "app\src\main\jniLibs"

New-Item -ItemType Directory -Force -Path (Join-Path $JniLibs "arm64-v8a") | Out-Null
New-Item -ItemType Directory -Force -Path (Join-Path $JniLibs "x86_64") | Out-Null

Push-Location $GoDir
try {
    go mod tidy
    $env:CGO_ENABLED = "0"

    Write-Host "==> Building librelayhub.so for android/arm64 (arm64-v8a)"
    $env:GOOS = "android"
    $env:GOARCH = "arm64"
    go build -trimpath -ldflags="-s -w" -o (Join-Path $JniLibs "arm64-v8a\librelayhub.so") ./cmd/relayhub-android

    Write-Host "==> Building librelayhub.so for linux/amd64 (x86_64 emulator, static pure-Go)"
    $env:GOOS = "linux"
    $env:GOARCH = "amd64"
    go build -trimpath -ldflags="-s -w" -o (Join-Path $JniLibs "x86_64\librelayhub.so") ./cmd/relayhub-android

    Write-Host "Done! Native Go core binaries generated under app\src\main\jniLibs\"
} finally {
    Pop-Location
}
