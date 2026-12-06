$workspaceRoot = Split-Path -Parent $PSScriptRoot
$workDirectory = Join-Path $workspaceRoot '.work'
foreach ($directory in @('gocache', 'gomodcache', 'tmp')) {
    New-Item -ItemType Directory -Path (Join-Path $workDirectory $directory) -Force | Out-Null
}
$env:GOCACHE = Join-Path $workDirectory 'gocache'
$env:GOMODCACHE = Join-Path $workDirectory 'gomodcache'
$env:GOTMPDIR = Join-Path $workDirectory 'tmp'
$env:TEMP = $env:GOTMPDIR
$env:TMP = $env:GOTMPDIR
$env:GOTELEMETRY = 'off'
