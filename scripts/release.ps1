# Build & release script for Remote Agent (v1.9.1+)
# Examples:
#   .\scripts\release.ps1 -Version 1.9.1 -BuildServer
#   .\scripts\release.ps1 -Version 1.9.1 -Publish -ServerUrl https://agent.example.com
#   .\scripts\release.ps1 -Version 1.9.1 -Publish -ServerUrl $env:RA_SERVER_URL -Cookie $env:RA_SESSION -PushAll
param(
    [string]$Version = "1.18.0",
    [switch]$SkipTests,
    [string[]]$Platforms = @("windows/amd64", "linux/amd64"),
    [switch]$BuildServer,
    [switch]$Publish,
    [string]$ServerUrl = $env:RA_SERVER_URL,
    [string]$Username = "",
    [string]$Password = "",
    [string]$MfaCode = "",
    [string]$Cookie = "",
    [string]$Notes = "",
    [switch]$PushAll,
    [string[]]$CanaryDeviceIds = @(),
    [string]$ServerVersion = ""
)

$ErrorActionPreference = "Stop"
$serverFlags = "-s -w"
if ($ServerVersion) {
    if ($ServerVersion -notmatch '^[0-9A-Za-z.\-]{1,32}$') { throw "Invalid server version" }
    $serverFlags += " -X main.Version=$ServerVersion"
}
if ($Publish -and [string]::IsNullOrWhiteSpace($ServerUrl)) {
    throw "Set -ServerUrl or RA_SERVER_URL before publishing."
}
$Version = $Version.Trim().TrimStart('v')
if ($Version -notmatch '^[0-9A-Za-z.\-]{1,32}$') {
    throw "Invalid version format: $Version"
}

$Root = Split-Path -Parent $PSScriptRoot
Push-Location $Root
try {
    New-Item -ItemType Directory -Force -Path "bin" | Out-Null
    $env:CGO_ENABLED = "0"

    if (-not $SkipTests) {
        Write-Host "==> Running go vet & unit tests..." -ForegroundColor Cyan
        go vet ./...
        if ($LASTEXITCODE -ne 0) { throw "go vet failed" }
        go test ./...
        if ($LASTEXITCODE -ne 0) { throw "go test failed" }
    }

    if ($BuildServer) {
        Write-Host "==> Building embedded Web/PWA frontend..." -ForegroundColor Cyan
        Push-Location "web"
        if (-not (Test-Path "node_modules")) { npm install }
        npm run build
        if ($LASTEXITCODE -ne 0) { throw "web build failed" }
        Pop-Location
    }

    $builtAgents = @()

    foreach ($plat in $Platforms) {
        $parts = $plat.Split('/')
        if ($parts.Count -ne 2) { throw "Invalid platform '$plat' (expected os/arch)" }
        $osName = $parts[0].ToLowerInvariant()
        $arch = $parts[1].ToLowerInvariant()

        $name = "agentd-$osName-$arch"
        if ($osName -eq "windows") { $name += ".exe" }
        $outPath = Join-Path $Root "bin/$name"

        Write-Host "==> Building agent $plat -> bin/$name (v$Version)" -ForegroundColor Cyan
        $env:GOOS = $osName
        $env:GOARCH = $arch
        $ldflags = "-s -w -X main.Version=$Version"
        if ($osName -eq "windows") { $ldflags = "-s -w -H=windowsgui -X main.Version=$Version" }
        go build -trimpath -ldflags $ldflags -o $outPath ./cmd/agentd
        if ($LASTEXITCODE -ne 0) { throw "go build agent failed for $plat" }

        $hash = (Get-FileHash -Algorithm SHA256 $outPath).Hash.ToLowerInvariant()
        $size = (Get-Item $outPath).Length
        Write-Host ("    SHA256: {0}  ({1:N1} MB)" -f $hash, ($size / 1MB)) -ForegroundColor DarkGray
        $builtAgents += [pscustomobject]@{ OS = $osName; Arch = $arch; Path = $outPath; Name = $name; SHA256 = $hash }
    }

    if ($BuildServer) {
        Write-Host "==> Building Windows server (bin/remote-agent-server.exe)..." -ForegroundColor Cyan
        $env:GOOS = "windows"
        $env:GOARCH = "amd64"
        go build -trimpath -ldflags $serverFlags -o "bin/remote-agent-server.exe" ./cmd/server
        if ($LASTEXITCODE -ne 0) { throw "Windows server build failed" }

        Write-Host "==> Building Linux amd64 server (bin/remote-agent-server-linux-amd64)..." -ForegroundColor Cyan
        $env:GOOS = "linux"
        $env:GOARCH = "amd64"
        go build -trimpath -ldflags $serverFlags -o "bin/remote-agent-server-linux-amd64" ./cmd/server
        if ($LASTEXITCODE -ne 0) { throw "Linux server build failed" }
    }

    Remove-Item Env:GOOS, Env:GOARCH -ErrorAction SilentlyContinue

    Write-Host "`n==> Agent artifacts ready:" -ForegroundColor Green
    Get-ChildItem "bin" -Filter "agentd-*" | Select-Object Name, Length | Format-Table -AutoSize

    if ($Publish) {
        $ServerUrl = $ServerUrl.TrimEnd('/')
        $tmpDir = Join-Path $env:TEMP ("ra-release-" + [Guid]::NewGuid().ToString("N").Substring(0, 8))
        New-Item -ItemType Directory -Force -Path $tmpDir | Out-Null
        $cookieJar = Join-Path $tmpDir "cookies.txt"
        $loginJsonFile = Join-Path $tmpDir "login.json"
        try {
            $authArgs = @()
            if ($Cookie) {
                if ($Cookie -match '^ra_session=') {
                    $authArgs = @("-H", "Cookie: $Cookie")
                } else {
                    # Treat bare token as bearer token
                    $authArgs = @("-H", "Authorization: Bearer $Cookie")
                }
            } else {
                if (-not $Username) { $Username = Read-Host "Admin username" }
                if (-not $Password) {
                    $sec = Read-Host "Admin password" -AsSecureString
                    $bstr = [Runtime.InteropServices.Marshal]::SecureStringToBSTR($sec)
                    try { $Password = [Runtime.InteropServices.Marshal]::PtrToStringBSTR($bstr) }
                    finally { [Runtime.InteropServices.Marshal]::ZeroFreeBSTR($bstr) }
                }
                $loginObj = @{ username = $Username; password = $Password; totp_code = $MfaCode }
                $loginJson = $loginObj | ConvertTo-Json -Compress
                [System.IO.File]::WriteAllText($loginJsonFile, $loginJson, (New-Object System.Text.UTF8Encoding($false)))

                Write-Host "==> Logging in to $ServerUrl as $Username..." -ForegroundColor Cyan
                $loginResp = & curl.exe -sS -w "`n%{http_code}" -c $cookieJar -b $cookieJar `
                    -X POST "$ServerUrl/api/v1/auth/login" `
                    -H "Content-Type: application/json" `
                    --data-binary "@$loginJsonFile"
                $lines = $loginResp -split "`n"
                $code = ($lines[-1]).Trim()
                $bodyText = ($lines[0..($lines.Count - 2)] -join "`n")
                if ($code -eq "401" -and $bodyText -match '"mfa_required"\s*:\s*true') {
                    throw "Account requires 2FA (TOTP). Re-run with -MfaCode <6-digit-code>."
                }
                if ($code -ne "200") {
                    throw "Login failed (HTTP $code): $bodyText"
                }
                try {
                    $token = ($bodyText | ConvertFrom-Json).token
                    if ($token) { $authArgs = @("-H", "Authorization: Bearer $token") }
                } catch {
                    # fall back to cookie jar
                }
                if (-not $authArgs.Count) { $authArgs = @() }
            }

            foreach ($a in $builtAgents) {
                Write-Host "==> Publishing v$Version ($($a.OS)/$($a.Arch)) to $ServerUrl ..." -ForegroundColor Cyan
                $pubArgs = @("-sS", "-w", "`n%{http_code}") + $authArgs + @("-b", $cookieJar, "-X", "POST", "$ServerUrl/api/v1/agent/publish",
                    "-F", "file=@$($a.Path);filename=$($a.Name)",
                    "-F", "version=$Version",
                    "-F", "os=$($a.OS)",
                    "-F", "arch=$($a.Arch)",
                    "-F", "notes=$Notes")
                $pubOut = & curl.exe @pubArgs
                $plines = $pubOut -split "`n"
                $pcode = ($plines[-1]).Trim()
                $pbody = ($plines[0..($plines.Count - 2)] -join "`n")
                if ($pcode -lt "200" -or $pcode -ge "300") {
                    throw "Publish failed for $($a.Name) (HTTP $pcode): $pbody"
                }
                Write-Host "    Published OK: $pbody" -ForegroundColor Green
            }

            if ($CanaryDeviceIds.Count -gt 0) {
                $cleanIds = @($CanaryDeviceIds | ForEach-Object { $_.Trim() } | Where-Object { $_ -ne "" })
                if ($cleanIds.Count -gt 0) {
                    Write-Host "==> Pushing canary update to $($cleanIds.Count) device(s) ($ServerUrl)..." -ForegroundColor Cyan
                    $payload = (@{ device_ids = $cleanIds; version = $Version } | ConvertTo-Json -Compress)
                    $pushArgs = @("-sS", "-X", "POST", "$ServerUrl/api/v1/agent/push-update", "-H", "Content-Type: application/json", "--data-binary", $payload) + $authArgs + @("-b", $cookieJar)
                    $pushOut = & curl.exe @pushArgs
                    Write-Host "    Canary push result: $pushOut" -ForegroundColor Green
                }
            } elseif ($PushAll) {
                Write-Host "==> Pushing update to fleet ($ServerUrl)..." -ForegroundColor Cyan
                $pushArgs = @("-sS", "-X", "POST", "$ServerUrl/api/v1/agent/push-update", "-H", "Content-Type: application/json", "--data-binary", "{}") + $authArgs + @("-b", $cookieJar)
                $pushOut = & curl.exe @pushArgs
                Write-Host "    Push result: $pushOut" -ForegroundColor Green
            }
        } finally {
            Remove-Item -Recurse -Force $tmpDir -ErrorAction SilentlyContinue
        }
    }
}
finally {
    Pop-Location
}
