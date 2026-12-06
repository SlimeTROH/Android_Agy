param([string]$ToolchainRoot = 'D:\Android')

$ErrorActionPreference = 'Stop'
$root = Split-Path -Parent $PSScriptRoot
$ToolchainRoot = [IO.Path]::GetFullPath($ToolchainRoot)
$jdk = Join-Path $ToolchainRoot 'jdk-17'
$sdk = Join-Path $ToolchainRoot 'Sdk'
$downloads = Join-Path $root '.work\android-downloads'
$androidUser = Join-Path $root '.work\android-user'
foreach ($path in @($jdk, $sdk, $downloads, $androidUser)) {
    New-Item -ItemType Directory -Path $path -Force | Out-Null
}

function Get-Archive([string]$Url, [string]$Name, [string]$Sha256) {
    $path = Join-Path $downloads $Name
    if (-not (Test-Path -LiteralPath $path) -or (Get-FileHash -LiteralPath $path -Algorithm SHA256).Hash -ne $Sha256) {
        curl.exe --fail --location --retry 3 --silent --show-error --output $path $Url
        if ($LASTEXITCODE -ne 0) { throw "Download $Name exited $LASTEXITCODE" }
    }
    if ((Get-FileHash -LiteralPath $path -Algorithm SHA256).Hash -ne $Sha256) { throw "Invalid SHA-256 for $Name" }
    return $path
}

if (-not (Test-Path -LiteralPath (Join-Path $jdk 'bin\javac.exe'))) {
    $assetUrl = 'https://api.adoptium.net/v3/assets/latest/17/hotspot?architecture=x64&image_type=jdk&os=windows&vendor=eclipse'
    $asset = (Invoke-RestMethod -Uri $assetUrl)[0].binary.package
    if (-not $asset.checksum -or -not $asset.link) { throw 'Adoptium did not return the Windows JDK ZIP and checksum' }
    $jdkArchive = Get-Archive $asset.link $asset.name $asset.checksum
    tar.exe -xf $jdkArchive -C $jdk --strip-components 1
    if ($LASTEXITCODE -ne 0) { throw "JDK extraction exited $LASTEXITCODE" }
}

$tools = Join-Path $sdk 'cmdline-tools\latest'
$manager = Join-Path $tools 'bin\sdkmanager.bat'
if (-not (Test-Path -LiteralPath $manager)) {
    $toolsZip = 'commandlinetools-win-15859902_latest.zip'
    $toolsArchive = Get-Archive "https://dl.google.com/android/repository/$toolsZip" $toolsZip '90ae805d20434428bffcb699c290860f19bb5f66a67e6b330067e3de801fb04a'
    New-Item -ItemType Directory -Path $tools -Force | Out-Null
    tar.exe -xf $toolsArchive -C $tools --strip-components 1
    if ($LASTEXITCODE -ne 0) { throw "Android Command-Line Tools extraction exited $LASTEXITCODE" }
}

$previous = @{}
foreach ($name in @('JAVA_HOME', 'ANDROID_HOME', 'ANDROID_SDK_ROOT', 'ANDROID_USER_HOME', 'TEMP', 'TMP', 'JAVA_TOOL_OPTIONS')) {
    $previous[$name] = [Environment]::GetEnvironmentVariable($name, 'Process')
}
try {
    $env:JAVA_HOME = $jdk
    $env:ANDROID_HOME = $sdk
    $env:ANDROID_SDK_ROOT = $sdk
    $env:ANDROID_USER_HOME = $androidUser
    $env:TEMP = $downloads
    $env:TMP = $downloads
    $env:JAVA_TOOL_OPTIONS = "-Duser.home=`"$androidUser`""
    & (Join-Path $jdk 'bin\java.exe') -version
    if ($LASTEXITCODE -ne 0) { throw "Portable Java exited $LASTEXITCODE" }
    $answers = 1..40 | ForEach-Object { 'y' }
    $answers | & $manager "--sdk_root=$sdk" --licenses
    if ($LASTEXITCODE -ne 0) { throw "sdkmanager --licenses exited $LASTEXITCODE" }
    & $manager "--sdk_root=$sdk" 'platforms;android-35' 'build-tools;35.0.0' 'platform-tools'
    if ($LASTEXITCODE -ne 0) { throw "sdkmanager package install exited $LASTEXITCODE" }
    foreach ($file in @('platforms\android-35\android.jar', 'build-tools\35.0.0\aapt2.exe', 'build-tools\35.0.0\apksigner.bat', 'platform-tools\adb.exe')) {
        if (-not (Test-Path -LiteralPath (Join-Path $sdk $file) -PathType Leaf)) { throw "SDK installation is missing $file" }
    }
    Write-Host "Portable JDK 17 and Android SDK 35 installed under $ToolchainRoot"
} finally {
    foreach ($name in $previous.Keys) { [Environment]::SetEnvironmentVariable($name, $previous[$name], 'Process') }
}
