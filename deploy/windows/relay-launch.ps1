function Get-RelayLaunchOptions {
    param(
        [Parameter(Mandatory)][string]$PublicHost,
        [int]$Port,
        [string]$Listen,
        [Parameter(Mandatory)][string]$StateDir,
        [switch]$PlainHttp
    )

    if ([Uri]::CheckHostName($PublicHost) -eq [UriHostNameType]::Unknown) {
        throw 'PublicHost must be an IP address or DNS name without a scheme or port.'
    }
    if (-not $Listen) { $Listen = "0.0.0.0:$Port" }
    if ($Listen -notmatch '^(?:[^:\s"\[\]]*|\[[^\[\]\s"]+\]):([0-9]{1,5})$' -or
        [int]$Matches[1] -lt 1 -or [int]$Matches[1] -gt 65535) {
        throw 'Listen must be an address and TCP port, such as 0.0.0.0:443.'
    }
    $listenPort = [int]$Matches[1]
    $StateDir = $ExecutionContext.SessionState.Path.GetUnresolvedProviderPathFromPSPath($StateDir)
    $scheme = 'https'
    $wsScheme = 'wss'
    if ($PlainHttp) {
        $scheme = 'http'
        $wsScheme = 'ws'
    }
    $uri = [UriBuilder]::new($scheme, $PublicHost, $Port).Uri
    $publicUrl = $uri.GetLeftPart([UriPartial]::Authority)
    $relayWs = "${wsScheme}://$($uri.Authority)/ws/host"
    $relayArguments = @('--listen', $Listen, '--public-url', $publicUrl, '--state-dir', $StateDir, '--auto-enrollment-key')
    if (-not $PlainHttp) { $relayArguments += '--tls-self-signed' }
    [pscustomobject]@{
        StateDir = $StateDir
        ListenPort = $listenPort
        RelayWs = $relayWs
        PublicUrl = $publicUrl
        Arguments = $relayArguments
    }
}

function Get-RelayBinary {
    $root = Split-Path -Parent (Split-Path -Parent $PSScriptRoot)
    $binary = Join-Path $root 'bin\agy-relay.exe'
    if (-not (Test-Path -LiteralPath $binary -PathType Leaf)) {
        & (Join-Path $root 'scripts\build-backend.ps1')
    }
    if (-not (Test-Path -LiteralPath $binary -PathType Leaf)) {
        throw 'The backend build did not produce bin\agy-relay.exe.'
    }
    $binary
}

function Enable-RelayFirewall {
    param([string]$Binary, [int]$ListenPort)

    Assert-RelayElevated
    $ruleName = "AndroidAgyRelay-TCP-$ListenPort"
    $rule = @{
        Name = $ruleName
        Direction = 'Inbound'
        Action = 'Allow'
        Enabled = 'True'
        Protocol = 'TCP'
        LocalPort = $ListenPort
        Program = $Binary
    }
    if (Get-NetFirewallRule -Name $ruleName -ErrorAction SilentlyContinue) {
        Set-NetFirewallRule @rule
    } else {
        New-NetFirewallRule @rule -DisplayName "AndroidAgy Relay (TCP $ListenPort)" | Out-Null
    }
}

function Assert-RelayElevated {
    $admin = [Security.Principal.SecurityIdentifier]::new('S-1-5-32-544')
    $caller = [Security.Principal.WindowsPrincipal]::new([Security.Principal.WindowsIdentity]::GetCurrent())
    if (-not $caller.IsInRole($admin)) { throw 'Run this script in an elevated PowerShell session.' }
}

function Write-RelayConnectionInfo {
    param($Options, [switch]$PlainHttp)

    Write-Host "Relay URL: $($Options.PublicUrl)"
    Write-Host "Bridge WebSocket: $($Options.RelayWs)"
    Write-Host "Generated enrollment key file: $(Join-Path $Options.StateDir 'enrollment.key')"
    if (-not $PlainHttp) {
        Write-Host "SPKI pin file (available after startup): $(Join-Path $Options.StateDir 'tls\pin.txt')"
    }
    Write-Host 'On the Bridge PC, set relayWs, enrollmentKey and (for TLS) tlsPin in .androidagy\vps.json.'
    Write-Host 'Then run .\scripts\start-vps.ps1 on the Bridge PC and scan the pairing QR.'
}
