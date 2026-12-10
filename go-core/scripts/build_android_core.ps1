$ErrorActionPreference = "Stop"

$RootDir = (Resolve-Path "$PSScriptRoot\..\..").Path
$GoDir = Join-Path $RootDir "go-core"
$JniLibs = Join-Path $RootDir "app\src\main\jniLibs"

New-Item -ItemType Directory -Force -Path (Join-Path $JniLibs "arm64-v8a") | Out-Null
New-Item -ItemType Directory -Force -Path (Join-Path $JniLibs "armeabi-v7a") | Out-Null
New-Item -ItemType Directory -Force -Path (Join-Path $JniLibs "x86_64") | Out-Null

Push-Location $GoDir
try {
    go mod tidy

    $env:CGO_ENABLED = "0"
    $env:GOOS = "android"

    Write-Host "==> Building librelayhub.so for android/arm64 (arm64-v8a)"
    $env:GOARCH = "arm64"
    go build -trimpath -ldflags="-s -w" -o (Join-Path $JniLibs "arm64-v8a\librelayhub.so") ./cmd/relayhub-android

    Write-Host "==> Building librelayhub.so for android/arm (armeabi-v7a)"
    $env:GOARCH = "arm"
    $env:GOARM = "7"
    go build -trimpath -ldflags="-s -w" -o (Join-Path $JniLibs "armeabi-v7a\librelayhub.so") ./cmd/relayhub-android
    Remove-Item Env:GOARM -ErrorAction SilentlyContinue

    Write-Host "==> Building librelayhub.so for android/amd64 (x86_64)"
    $env:GOARCH = "amd64"
    go build -trimpath -ldflags="-s -w" -o (Join-Path $JniLibs "x86_64\librelayhub.so") ./cmd/relayhub-android

    Write-Host "Done! Native Go core binaries generated under app\src\main\jniLibs\"
} finally {
    Pop-Location
}
