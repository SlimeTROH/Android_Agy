param(
    [string]$Listen = '0.0.0.0:8787',
    [int]$PairPort = 8788,
    [string]$StateDirectory,
    [string[]]$Workspace,
    [string]$PublicUrl
)

$ErrorActionPreference = 'Stop'
$root = Split-Path -Parent $PSScriptRoot
$bridge = Join-Path $root 'bin\agy-bridge.exe'
if (-not (Test-Path -LiteralPath $bridge -PathType Leaf)) {
    & (Join-Path $PSScriptRoot 'build-backend.ps1')
}
if (-not $StateDirectory) { $StateDirectory = Join-Path $root '.androidagy\bridge' }
if (-not $Workspace) { $Workspace = @($root) }
$bridgeArgs = @('--mode', 'direct', '--listen', $Listen, '--pair-port', "$PairPort", '--state-dir', $StateDirectory)
foreach ($path in $Workspace) { $bridgeArgs += @('--workspace', $path) }
if ($PublicUrl) { $bridgeArgs += @('--public-url', $PublicUrl) }
& $bridge @bridgeArgs
exit $LASTEXITCODE
