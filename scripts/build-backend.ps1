param([string]$OutputDirectory)

$ErrorActionPreference = 'Stop'
$root = Split-Path -Parent $PSScriptRoot
. (Join-Path $PSScriptRoot 'use-backend-env.ps1')
if (-not $OutputDirectory) { $OutputDirectory = Join-Path $root 'bin' }
$OutputDirectory = [IO.Path]::GetFullPath($OutputDirectory)
New-Item -ItemType Directory -Path $OutputDirectory -Force | Out-Null
$previousGOOS = $env:GOOS
$previousGOARCH = $env:GOARCH
$previousCGO = $env:CGO_ENABLED

function Build-Backend([string]$Target, [string]$Package) {
    go build -trimpath -o (Join-Path $OutputDirectory $Target) $Package
    if ($LASTEXITCODE -ne 0) { throw "go build $Package ($env:GOOS/$env:GOARCH) exited $LASTEXITCODE" }
}

Push-Location -LiteralPath $root
try {
    $env:GOARCH = 'amd64'
    $env:CGO_ENABLED = '0'
    $env:GOOS = 'windows'
    Build-Backend 'agy-relay.exe' './cmd/relay'
    Build-Backend 'agy-bridge.exe' './cmd/bridge'
    $env:GOOS = 'linux'
    Build-Backend 'agy-relay-linux-amd64' './cmd/relay'
    Write-Host "Backend binaries built in $OutputDirectory"
} finally {
    $env:GOOS = $previousGOOS
    $env:GOARCH = $previousGOARCH
    $env:CGO_ENABLED = $previousCGO
    Pop-Location
}
