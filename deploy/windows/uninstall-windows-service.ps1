$ErrorActionPreference = 'Stop'
. (Join-Path $PSScriptRoot 'relay-launch.ps1')
Assert-RelayElevated

$taskName = 'AndroidAgyRelay'
if (Get-ScheduledTask -TaskName $taskName -TaskPath '\' -ErrorAction SilentlyContinue) {
    Stop-ScheduledTask -TaskName $taskName -TaskPath '\'
    Unregister-ScheduledTask -TaskName $taskName -TaskPath '\' -Confirm:$false
    Write-Host "Removed scheduled task $taskName. Relay state and firewall rules are preserved."
} else {
    Write-Host "Scheduled task $taskName is already absent."
}
