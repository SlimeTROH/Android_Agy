$ErrorActionPreference = 'Stop'
$root = Split-Path -Parent $PSScriptRoot
$src = Join-Path $root 'plugin\android-agy'
$dest = Join-Path $env:USERPROFILE '.gemini\config\plugins\android-agy'

if (-not (Test-Path -LiteralPath $src -PathType Container)) {
    throw "Plugin source not found: $src"
}

New-Item -ItemType Directory -Path $dest -Force | Out-Null
Get-ChildItem -LiteralPath $src -Force | ForEach-Object {
    Copy-Item -LiteralPath $_.FullName -Destination $dest -Recurse -Force
}

$config = @{ projectRoot = $root } | ConvertTo-Json -Depth 3
Set-Content -LiteralPath (Join-Path $dest 'config.json') -Value $config -Encoding UTF8

$mcpScript = (Join-Path $dest 'src\mcp-server.mjs') -replace '\\', '/'
$mcpConfig = @{
    mcpServers = @{
        'android-agy' = @{
            command = 'node'
            args    = @($mcpScript)
        }
    }
} | ConvertTo-Json -Depth 5
Set-Content -LiteralPath (Join-Path $dest 'mcp_config.json') -Value $mcpConfig -Encoding UTF8

Write-Host "Installed Antigravity plugin 'android-agy' to $dest (projectRoot=$root, auto-start MCP=$mcpScript)"
