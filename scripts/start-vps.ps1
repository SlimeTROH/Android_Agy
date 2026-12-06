param(
    [string]$RelayWs,
    [string]$EnrollmentKey,
    [string]$TlsPin,
    [string[]]$Workspace
)

$ErrorActionPreference = 'Stop'
$root = Split-Path -Parent $PSScriptRoot
$configPath = Join-Path $root '.androidagy\vps.json'
$pinSpecified = $PSBoundParameters.ContainsKey('TlsPin')
if (Test-Path -LiteralPath $configPath -PathType Leaf) {
    $config = Get-Content -LiteralPath $configPath -Raw -Encoding UTF8 | ConvertFrom-Json
    if (-not $PSBoundParameters.ContainsKey('RelayWs')) { $RelayWs = $config.relayWs }
    if (-not $PSBoundParameters.ContainsKey('EnrollmentKey')) { $EnrollmentKey = $config.enrollmentKey }
    if (-not $pinSpecified -and $null -ne $config.tlsPin) {
        $TlsPin = $config.tlsPin
        $pinSpecified = $true
    }
    if (-not $PSBoundParameters.ContainsKey('Workspace')) { $Workspace = $config.workspace }
}
if (-not $Workspace) { $Workspace = @($root) }

$uri = $null
if (-not [Uri]::TryCreate($RelayWs, [UriKind]::Absolute, [ref]$uri) -or
    $uri.Scheme -notin @('ws', 'wss') -or -not $uri.Host -or $uri.AbsolutePath -cne '/ws/host' -or
    $uri.UserInfo -or $uri.Query -or $uri.Fragment) {
    throw 'Provide a ws:// or wss:// relay URL ending in /ws/host via -RelayWs or .androidagy/vps.json.'
}

$previousKey = [Environment]::GetEnvironmentVariable('AGY_RELAY_ENROLLMENT_KEY', 'Process')
Push-Location -LiteralPath $root
try {
    $bridge = Join-Path $root 'bin\agy-bridge.exe'
    if (-not (Test-Path -LiteralPath $bridge -PathType Leaf)) {
        & (Join-Path $PSScriptRoot 'build-backend.ps1')
    }
    if ($EnrollmentKey) { $env:AGY_RELAY_ENROLLMENT_KEY = $EnrollmentKey }
    $stateDirectory = Join-Path $root '.androidagy\bridge'
    $bridgeArgs = @('--mode', 'relay', '--relay', $RelayWs, '--state-dir', $stateDirectory)
    if ($pinSpecified) { $bridgeArgs += "--relay-tls-pin=$TlsPin" }
    foreach ($path in $Workspace) {
        $resolved = Resolve-Path -LiteralPath $path
        if (-not (Test-Path -LiteralPath $resolved.Path -PathType Container)) {
            throw "Workspace is not a directory: $path"
        }
        $bridgeArgs += @('--workspace', $resolved.Path)
    }
    & $bridge @bridgeArgs
    $bridgeExit = $LASTEXITCODE
} finally {
    [Environment]::SetEnvironmentVariable('AGY_RELAY_ENROLLMENT_KEY', $previousKey, 'Process')
    Pop-Location
}
exit $bridgeExit
