param([string]$ToolchainRoot)

$ErrorActionPreference = 'Stop'
$root = Split-Path -Parent $PSScriptRoot
$android = Join-Path $root 'android'
if (-not $ToolchainRoot) {
    if (Test-Path -LiteralPath 'D:\Android\jdk-17\bin\java.exe' -PathType Leaf) {
        $ToolchainRoot = 'D:\Android'
    } else {
        $ToolchainRoot = Join-Path $root '.work\android-toolchain'
    }
}
$ToolchainRoot = [IO.Path]::GetFullPath($ToolchainRoot)
$jdk = Join-Path $ToolchainRoot 'jdk-17'
$sdk = Join-Path $ToolchainRoot 'Sdk'
$buildTools = Join-Path $sdk 'build-tools\35.0.0'
$androidUser = Join-Path $root '.work\android-user'
$gradleUser = Join-Path $root '.work\android-gradle'
$keys = Join-Path $android 'keystore'
$dist = Join-Path $root 'dist'
$bridge = $env:ANDROIDAGY_LIVE_BRIDGE
$buildLiveBridge = -not $bridge
if ($buildLiveBridge) {
    $bridge = Join-Path $root '.work\android-live-bridge.exe'
}
$javaExe = Join-Path $jdk 'bin\java.exe'
if (-not (Test-Path -LiteralPath $javaExe -PathType Leaf) -or -not (Test-Path -LiteralPath (Join-Path $buildTools 'aapt2.exe') -PathType Leaf)) {
    & (Join-Path $PSScriptRoot 'setup-android-toolchain.ps1') -ToolchainRoot $ToolchainRoot
}

$settings = @('JAVA_HOME', 'ANDROID_HOME', 'ANDROID_SDK_ROOT', 'ANDROID_USER_HOME', 'GRADLE_USER_HOME', 'JAVA_TOOL_OPTIONS',
    'ANDROIDAGY_LIVE_BRIDGE', 'ANDROIDAGY_LIVE_AGY', 'ANDROIDAGY_WORKSPACE', 'ANDROIDAGY_KEY_PASSWORD',
    'TEMP', 'TMP', 'GOCACHE', 'GOMODCACHE', 'GOTMPDIR', 'GOTELEMETRY')
$previous = @{}
foreach ($name in $settings) { $previous[$name] = [Environment]::GetEnvironmentVariable($name, 'Process') }

function Assert-NativeExit([string]$Command, [int]$Code) {
    Write-Host "$Command exited $Code"
    if ($Code -ne 0) { throw "$Command failed with exit code $Code" }
}

function Get-JavaProxyOptions([string]$Scheme, [string]$Proxy) {
    if ($Proxy) {
        $address = [Uri]$Proxy
        if ($address.Host -and -not $address.UserInfo) {
            "-D$Scheme.proxyHost=$($address.Host)"
            "-D$Scheme.proxyPort=$($address.Port)"
        }
    }
}

Push-Location -LiteralPath $root
try {
    . (Join-Path $PSScriptRoot 'use-backend-env.ps1')
    foreach ($path in @($keys, $dist, $androidUser, $gradleUser)) {
        New-Item -ItemType Directory -Path $path -Force | Out-Null
    }
    $env:JAVA_HOME = $jdk
    $env:ANDROID_HOME = $sdk
    $env:ANDROID_SDK_ROOT = $sdk
    $env:ANDROID_USER_HOME = $androidUser
    $env:GRADLE_USER_HOME = $gradleUser
    $javaOptions = @("-Duser.home=`"$androidUser`"", '-Dhttp.nonProxyHosts="localhost|127.*|[::1]"')
    $javaOptions += Get-JavaProxyOptions 'http' $env:HTTP_PROXY
    $javaOptions += Get-JavaProxyOptions 'https' $env:HTTPS_PROXY
    if ($env:HTTPS_PROXY) { $javaOptions += '-Djdk.tls.client.protocols=TLSv1.2' }
    $env:JAVA_TOOL_OPTIONS = $javaOptions -join ' '
    $env:ANDROIDAGY_WORKSPACE = $root

    $keyFile = Join-Path $keys 'androidagy-release.p12'
    $properties = Join-Path $keys 'signing.properties'
    if ((Test-Path -LiteralPath $keyFile) -ne (Test-Path -LiteralPath $properties)) {
        throw 'Release signing requires both keystore/androidagy-release.p12 and keystore/signing.properties.'
    }
    if (-not (Test-Path -LiteralPath $keyFile)) {
        $password = [Guid]::NewGuid().ToString('N') + [Guid]::NewGuid().ToString('N')
        $env:ANDROIDAGY_KEY_PASSWORD = $password
        try {
            & (Join-Path $jdk 'bin\keytool.exe') -genkeypair -noprompt -storetype PKCS12 -keystore $keyFile -storepass:env ANDROIDAGY_KEY_PASSWORD -alias androidagy -keyalg RSA -keysize 3072 -validity 10000 -dname 'CN=AndroidAgy Local Release'
            Assert-NativeExit 'keytool -genkeypair' $LASTEXITCODE
            [IO.File]::WriteAllText($properties, "storePassword=$password`n", [Text.Encoding]::ASCII)
        } finally {
            Remove-Item Env:ANDROIDAGY_KEY_PASSWORD -ErrorAction SilentlyContinue
        }
    }

    if ($buildLiveBridge) {
        go build -o $bridge ./cmd/bridge
        Assert-NativeExit 'go build ./cmd/bridge' $LASTEXITCODE
    } elseif (-not (Test-Path -LiteralPath $bridge -PathType Leaf)) {
        throw 'ANDROIDAGY_LIVE_BRIDGE must refer to a built Bridge executable.'
    }
    $env:ANDROIDAGY_LIVE_BRIDGE = $bridge
    if (-not $env:ANDROIDAGY_LIVE_AGY) {
        $installedAgy = Join-Path $env:LOCALAPPDATA 'agy\bin\agy.exe'
        if (Test-Path -LiteralPath $installedAgy -PathType Leaf) {
            $env:ANDROIDAGY_LIVE_AGY = $installedAgy
        } else {
            $env:ANDROIDAGY_LIVE_AGY = (Get-Command agy -ErrorAction Stop).Source
        }
    }

    Push-Location -LiteralPath $android
    try {
        & .\gradlew.bat --no-daemon --console=plain testDebugUnitTest assembleDebug assembleRelease
        Assert-NativeExit 'gradlew testDebugUnitTest assembleDebug assembleRelease' $LASTEXITCODE
    } finally {
        Pop-Location
    }

    $aapt = Join-Path $buildTools 'aapt2.exe'
    $signer = Join-Path $buildTools 'apksigner.bat'
    $zipalign = Join-Path $buildTools 'zipalign.exe'
    foreach ($variant in @('debug', 'release')) {
        $apk = Join-Path $dist "AndroidAgy-$variant.apk"
        Copy-Item -LiteralPath (Join-Path $android "app\build\outputs\apk\$variant\app-$variant.apk") -Destination $apk -Force
        $badging = & $aapt dump badging $apk
        Assert-NativeExit "aapt2 dump badging AndroidAgy-$variant.apk" $LASTEXITCODE
        $badging | Select-String -Pattern '^(package:|minSdkVersion:|sdkVersion:|targetSdkVersion:)'
        & $zipalign -c -P 16 4 $apk
        Assert-NativeExit "zipalign -c -P 16 4 AndroidAgy-$variant.apk" $LASTEXITCODE
        & $signer verify --verbose --print-certs $apk
        Assert-NativeExit "apksigner verify AndroidAgy-$variant.apk" $LASTEXITCODE
        Write-Host "$apk $((Get-Item -LiteralPath $apk).Length) bytes"
    }
} finally {
    Pop-Location
    foreach ($name in $previous.Keys) { [Environment]::SetEnvironmentVariable($name, $previous[$name], 'Process') }
}
