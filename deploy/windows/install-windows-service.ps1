param(
    [Parameter(Mandatory)][string]$PublicHost,
    [ValidateRange(1, 65535)][int]$Port = 443,
    [string]$Listen,
    [string]$StateDir,
    [switch]$OpenFirewall,
    [switch]$PlainHttp
)

$ErrorActionPreference = 'Stop'
. (Join-Path $PSScriptRoot 'relay-launch.ps1')

Assert-RelayElevated

$defaultStateDir = -not $StateDir
if ($defaultStateDir) {
    $StateDir = Join-Path ([Environment]::GetFolderPath('CommonApplicationData')) 'AndroidAgy\relay'
}
$options = Get-RelayLaunchOptions -PublicHost $PublicHost -Port $Port -Listen $Listen -StateDir $StateDir -PlainHttp:$PlainHttp
$sourceBinary = Get-RelayBinary
$installDir = Join-Path ([Environment]::GetFolderPath('ProgramFiles')) 'AndroidAgy'
$binary = Join-Path $installDir 'agy-relay.exe'
$localService = [Security.Principal.SecurityIdentifier]::new('S-1-5-19')
$taskName = 'AndroidAgyRelay'

if ($defaultStateDir) {
    New-Item -ItemType Directory -Path $options.StateDir -Force | Out-Null
    $acl = Get-Acl -LiteralPath $options.StateDir
    $acl.SetAccessRuleProtection($true, $false)
    $rights = @{
        'S-1-5-32-544' = 'FullControl'
        'S-1-5-18' = 'FullControl'
        $localService.Value = 'Modify'
    }
    foreach ($account in $rights.GetEnumerator()) {
        $identity = [Security.Principal.SecurityIdentifier]::new($account.Key)
        $rule = [Security.AccessControl.FileSystemAccessRule]::new(
            $identity, $account.Value, 'ContainerInherit,ObjectInherit', 'None', 'Allow')
        $acl.SetAccessRule($rule)
    }
    Set-Acl -LiteralPath $options.StateDir -AclObject $acl
} elseif (-not (Test-Path -LiteralPath $options.StateDir -PathType Container)) {
    throw 'Create the custom StateDir first and grant Local Service Modify access.'
}

if (Get-ScheduledTask -TaskName $taskName -TaskPath '\' -ErrorAction SilentlyContinue) {
    Stop-ScheduledTask -TaskName $taskName -TaskPath '\'
}
New-Item -ItemType Directory -Path $installDir -Force | Out-Null
Copy-Item -LiteralPath $sourceBinary -Destination $binary -Force
if ($OpenFirewall) {
    Enable-RelayFirewall -Binary $binary -ListenPort $options.ListenPort
}

$taskArguments = ($options.Arguments | ForEach-Object {
    '"' + ($_ -replace '(\\+)$', '$1$1') + '"'
}) -join ' '
$action = New-ScheduledTaskAction -Execute $binary -Argument $taskArguments -WorkingDirectory $installDir
$principal = New-ScheduledTaskPrincipal -UserId $localService.Value -LogonType ServiceAccount
$trigger = New-ScheduledTaskTrigger -AtStartup
$settings = New-ScheduledTaskSettingsSet -Hidden -StartWhenAvailable -MultipleInstances IgnoreNew `
    -AllowStartIfOnBatteries -DontStopIfGoingOnBatteries -ExecutionTimeLimit ([TimeSpan]::Zero) `
    -RestartCount 20 -RestartInterval ([TimeSpan]::FromMinutes(1))
Register-ScheduledTask -TaskName $taskName -TaskPath '\' -Action $action -Trigger $trigger `
    -Settings $settings -Principal $principal -Description 'AndroidAgy Relay server' -Force | Out-Null
Start-ScheduledTask -TaskName $taskName -TaskPath '\'

Write-Host "Installed and started scheduled task $taskName."
Write-RelayConnectionInfo -Options $options -PlainHttp:$PlainHttp
