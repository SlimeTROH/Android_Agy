param(
    [string]$Version = '1.0.0',
    [switch]$SkipBuild
)

$ErrorActionPreference = 'Stop'
$root = Split-Path -Parent $PSScriptRoot
$releaseDir = Join-Path $root "dist\release-v$Version"
$stageDir = Join-Path $root ".work\release-stage-v$Version"

if (-not $SkipBuild) {
    & (Join-Path $PSScriptRoot 'build-backend.ps1')
    if ($LASTEXITCODE -ne 0) { throw "build-backend.ps1 failed with exit code $LASTEXITCODE" }
    & (Join-Path $PSScriptRoot 'build-android.ps1')
    if ($LASTEXITCODE -ne 0) { throw "build-android.ps1 failed with exit code $LASTEXITCODE" }
}

$required = @(
    'dist\AndroidAgy-release.apk',
    'bin\agy-bridge.exe',
    'bin\agy-relay.exe',
    'bin\agy-relay-linux-amd64'
)
foreach ($rel in $required) {
    $full = Join-Path $root $rel
    if (-not (Test-Path -LiteralPath $full -PathType Leaf)) {
        throw "Missing build artifact: $full"
    }
}

if (Test-Path -LiteralPath $releaseDir) { Remove-Item -LiteralPath $releaseDir -Recurse -Force }
if (Test-Path -LiteralPath $stageDir) { Remove-Item -LiteralPath $stageDir -Recurse -Force }
New-Item -ItemType Directory -Path $releaseDir -Force | Out-Null
New-Item -ItemType Directory -Path $stageDir -Force | Out-Null

# 1. Standalone Release assets
Copy-Item -LiteralPath (Join-Path $root 'dist\AndroidAgy-release.apk') -Destination (Join-Path $releaseDir "AndroidAgy-v$Version.apk")
Copy-Item -LiteralPath (Join-Path $root 'bin\agy-bridge.exe') -Destination (Join-Path $releaseDir "agy-bridge-v$Version-windows-amd64.exe")
Copy-Item -LiteralPath (Join-Path $root 'bin\agy-relay.exe') -Destination (Join-Path $releaseDir "agy-relay-v$Version-windows-amd64.exe")
Copy-Item -LiteralPath (Join-Path $root 'bin\agy-relay-linux-amd64') -Destination (Join-Path $releaseDir "agy-relay-v$Version-linux-amd64")

# 2. All-in-one Windows bundle (zero private configs/secrets)
$bundleRoot = Join-Path $stageDir "AndroidAgy-windows-v$Version"
foreach ($sub in @('bin', 'scripts', 'deploy\windows', 'deploy\linux', 'plugin\android-agy\src', 'plugin\android-agy\sidecars\phone_panel', 'plugin\android-agy\skills\phone')) {
    New-Item -ItemType Directory -Path (Join-Path $bundleRoot $sub) -Force | Out-Null
}

Copy-Item -LiteralPath (Join-Path $root 'bin\agy-bridge.exe') -Destination (Join-Path $bundleRoot 'bin\agy-bridge.exe')
Copy-Item -LiteralPath (Join-Path $root 'bin\agy-relay.exe') -Destination (Join-Path $bundleRoot 'bin\agy-relay.exe')
foreach ($scriptName in @('install-plugin.ps1', 'start-direct.ps1', 'start-vps.ps1')) {
    Copy-Item -LiteralPath (Join-Path $root "scripts\$scriptName") -Destination (Join-Path $bundleRoot "scripts\$scriptName")
}
Copy-Item -LiteralPath (Join-Path $root 'deploy\vps.example.json') -Destination (Join-Path $bundleRoot 'deploy\vps.example.json')
Get-ChildItem -LiteralPath (Join-Path $root 'deploy\windows') -Force | ForEach-Object {
    Copy-Item -LiteralPath $_.FullName -Destination (Join-Path $bundleRoot 'deploy\windows') -Recurse -Force
}
Get-ChildItem -LiteralPath (Join-Path $root 'deploy\linux') -Force | ForEach-Object {
    Copy-Item -LiteralPath $_.FullName -Destination (Join-Path $bundleRoot 'deploy\linux') -Recurse -Force
}

# Copy only clean tracked plugin sources (exclude machine-generated config.json & mcp_config.json)
Copy-Item -LiteralPath (Join-Path $root 'plugin\android-agy\plugin.json') -Destination (Join-Path $bundleRoot 'plugin\android-agy\plugin.json')
Copy-Item -LiteralPath (Join-Path $root 'plugin\android-agy\src\mcp-server.mjs') -Destination (Join-Path $bundleRoot 'plugin\android-agy\src\mcp-server.mjs')
Get-ChildItem -LiteralPath (Join-Path $root 'plugin\android-agy\sidecars\phone_panel') -Force | ForEach-Object {
    Copy-Item -LiteralPath $_.FullName -Destination (Join-Path $bundleRoot 'plugin\android-agy\sidecars\phone_panel') -Recurse -Force
}
Get-ChildItem -LiteralPath (Join-Path $root 'plugin\android-agy\skills\phone') -Force | ForEach-Object {
    Copy-Item -LiteralPath $_.FullName -Destination (Join-Path $bundleRoot 'plugin\android-agy\skills\phone') -Recurse -Force
}

foreach ($doc in @('README.md', 'LICENSE')) {
    Copy-Item -LiteralPath (Join-Path $root $doc) -Destination (Join-Path $bundleRoot $doc)
}

$zipPath = Join-Path $releaseDir "AndroidAgy-windows-v$Version.zip"
Compress-Archive -Path $bundleRoot -DestinationPath $zipPath -CompressionLevel Optimal
Remove-Item -LiteralPath $stageDir -Recurse -Force

# 3. SHA256SUMS.txt
$assets = Get-ChildItem -LiteralPath $releaseDir -File | Sort-Object Name
$checksumLines = foreach ($file in $assets) {
    $hash = (Get-FileHash -Algorithm SHA256 -LiteralPath $file.FullName).Hash.ToLowerInvariant()
    "$hash  $($file.Name)"
}
Set-Content -LiteralPath (Join-Path $releaseDir 'SHA256SUMS.txt') -Value ($checksumLines -join "`n") -Encoding UTF8

# 4. Release Notes
$notes = @"
# AndroidAgy v$Version

Antigravity 的原生 Android 远程控制与任务监控客户端（首个开源正式版）。

## 下载说明（开箱即用，无需编译）

| 文件 | 用途 |
| --- | --- |
| ``AndroidAgy-v$Version.apk`` | Android 8.0+ 正式签名客户端（无需 Google Play Services） |
| ``AndroidAgy-windows-v$Version.zip`` | Windows 一体包：含 ``agy-bridge.exe``、``agy-relay.exe``、一键启动/开机自启脚本与 Antigravity 插件 |
| ``agy-bridge-v$Version-windows-amd64.exe`` | 仅 PC Bridge 独立程序 |
| ``agy-relay-v$Version-windows-amd64.exe`` | 仅 Windows 原生 TLS 1.3 加密中转独立程序 |
| ``agy-relay-v$Version-linux-amd64`` | 仅 Linux amd64 加密中转独立程序 |
| ``SHA256SUMS.txt`` | 所有发布文件 SHA-256 校验值 |

## 核心特性

- **统一会话与项目分组**：桌面与手机创建的 Antigravity 会话统一展示、按项目分组，空闲时随时切换模型、思考强度、执行模式与审批策略。
- **丝滑实时流式展示 & 精准遥测**：Android 端 60fps 自适应流式逐字渲染 + 250ms 实时轮询，实时显示上下文占用比例、缓存命中率与输出速率（tok/s）。
- **Antigravity 原生插件内嵌配置与二维码**：运行 ``.\scripts\install-plugin.ps1`` 并重启 Antigravity 后，在侧边栏「手机远程」面板内即可直接配置局域网直连或公网中转，并直接在面板内扫码配对。
- **Windows / Linux 全平台加密中转**：支持局域网零配置直连、Windows 原生 TLS 1.3 自签名 + SPKI 公钥固定中转、以及 Linux Docker + Caddy 部署。
- **双向文件传输与 `/` 指令面板**：支持最高 20 MiB 图片/文件双向传输、工作区浏览与内置指令/技能搜索。

## 快速上手（30 秒）

1. 手机安装 ``AndroidAgy-v$Version.apk``。
2. 电脑解压 ``AndroidAgy-windows-v$Version.zip``，在目录内运行 ``.\scripts\install-plugin.ps1`` 并重启 Antigravity（或直接运行 ``.\scripts\start-direct.ps1``）。
3. 打开 Antigravity 侧边栏 **手机远程**，用手机 App 扫码即可完成配对。
"@
Set-Content -LiteralPath (Join-Path $releaseDir "RELEASE_NOTES_v$Version.md") -Value $notes -Encoding UTF8

Write-Host "Release v$Version packaged in $releaseDir"
Get-ChildItem -LiteralPath $releaseDir -File | Select-Object Name, Length | Format-Table -AutoSize
