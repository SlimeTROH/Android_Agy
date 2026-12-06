param(
    [Parameter(Mandatory)][string]$PublicHost,
    [ValidateRange(1, 65535)][int]$Port = 443,
    [string]$Listen,
    [string]$StateDir,
    [switch]$OpenFirewall,
    [switch]$PlainHttp,
    [string]$WriteBridgeConfig
)

$ErrorActionPreference = 'Stop'
. (Join-Path $PSScriptRoot 'relay-launch.ps1')

if (-not $StateDir) {
    $root = Split-Path -Parent (Split-Path -Parent $PSScriptRoot)
    $StateDir = Join-Path $root '.androidagy\relay'
}
$options = Get-RelayLaunchOptions -PublicHost $PublicHost -Port $Port -Listen $Listen -StateDir $StateDir -PlainHttp:$PlainHttp
$binary = Get-RelayBinary
if ($OpenFirewall) {
    Enable-RelayFirewall -Binary $binary -ListenPort $options.ListenPort
}

$relayArguments = $options.Arguments
if ($WriteBridgeConfig) {
    $configPath = $ExecutionContext.SessionState.Path.GetUnresolvedProviderPathFromPSPath($WriteBridgeConfig)
    $relayArguments += @('--write-bridge-config', $configPath)
    Write-Host "Writing Bridge configuration (contains enrollment key) to $configPath"
}
Write-RelayConnectionInfo -Options $options -PlainHttp:$PlainHttp
& $binary @relayArguments
exit $LASTEXITCODE
