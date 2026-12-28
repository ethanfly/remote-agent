# Build script for Windows (produces Windows agentd.exe + Linux/Windows server binaries)
param(
    [string]$Version = "1.13.0",
    [string]$ServerVersion = ""
)
$ErrorActionPreference = "Stop"
$serverFlags = "-s -w"
if ($ServerVersion) {
    if ($ServerVersion -notmatch '^[0-9A-Za-z.\-]{1,32}$') { throw "Invalid server version" }
    $serverFlags += " -X main.Version=$ServerVersion"
}

$Root = Split-Path -Parent $PSScriptRoot
Push-Location $Root
try {
    Write-Host "==> Building Web/PWA frontend..." -ForegroundColor Cyan
    Push-Location "web"
    if (-not (Test-Path "node_modules")) {
        npm install
    }
    npm run build
    Pop-Location

    New-Item -ItemType Directory -Force -Path "bin" | Out-Null

    Write-Host "==> Building Windows daemon (bin/agentd.exe)..." -ForegroundColor Cyan
    $env:CGO_ENABLED = "0"
    $env:GOOS = "windows"
    $env:GOARCH = "amd64"
    go build -trimpath -ldflags="-s -w -H=windowsgui -X main.Version=$Version" -o "bin/agentd.exe" ./cmd/agentd

    Write-Host "==> Building Windows server (bin/remote-agent-server.exe)..." -ForegroundColor Cyan
    go build -trimpath -ldflags $serverFlags -o "bin/remote-agent-server.exe" ./cmd/server

    Write-Host "==> Cross-compiling Linux amd64 server (bin/remote-agent-server-linux-amd64)..." -ForegroundColor Cyan
    $env:GOOS = "linux"
    $env:GOARCH = "amd64"
    go build -trimpath -ldflags $serverFlags -o "bin/remote-agent-server-linux-amd64" ./cmd/server

    Write-Host "==> Done! Artifacts in ./bin:" -ForegroundColor Green
    Get-ChildItem "bin" | Select-Object Name, Length
}
finally {
    Pop-Location
}
