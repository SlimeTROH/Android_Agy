package com.androidagy.app.ui.pair

import android.Manifest
import android.content.Intent
import android.content.pm.PackageManager
import android.net.Uri
import android.os.Build
import android.provider.Settings
import androidx.activity.compose.rememberLauncherForActivityResult
import androidx.activity.result.contract.ActivityResultContracts
import androidx.compose.foundation.Canvas
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.aspectRatio
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.imePadding
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.foundation.verticalScroll
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.automirrored.rounded.ArrowBack
import androidx.compose.material.icons.rounded.Lock
import androidx.compose.material.icons.rounded.QrCodeScanner
import androidx.compose.material3.Button
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.FilterChip
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.LinearProgressIndicator
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedButton
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.Scaffold
import androidx.compose.material3.Surface
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.material3.TopAppBar
import androidx.compose.material3.TopAppBarDefaults
import androidx.compose.runtime.Composable
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.StrokeCap
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.input.ImeAction
import androidx.compose.ui.text.input.KeyboardType
import androidx.compose.ui.text.input.PasswordVisualTransformation
import androidx.compose.ui.text.input.VisualTransformation
import androidx.compose.ui.unit.dp
import androidx.core.content.ContextCompat
import androidx.lifecycle.Lifecycle
import androidx.lifecycle.LifecycleEventObserver
import androidx.lifecycle.compose.LocalLifecycleOwner
import com.androidagy.app.data.network.E2EECrypto
import com.androidagy.app.data.network.RelayAddresses
import com.androidagy.app.data.protocol.PairQrParser
import com.androidagy.app.ui.dashboard.InlineError

data class PairClaimInput(
    val origin: String,
    val pairCode: String? = null,
    val pairToken: String? = null,
    val deviceName: String,
    val rawQr: String? = null,
    val tlsPin: String? = null,
    val e2eeKey: String? = null,
) {
    override fun toString(): String = "PairClaimInput"
}

@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun PairScreen(
    pairing: Boolean,
    error: String?,
    onBack: (() -> Unit)?,
    onClaim: (PairClaimInput) -> Unit,
) {
    val context = LocalContext.current
    val lifecycle = LocalLifecycleOwner.current.lifecycle
    val hasCamera = remember(context) { context.packageManager.hasSystemFeature(PackageManager.FEATURE_CAMERA_ANY) }
    var scannerTab by rememberSaveable { mutableStateOf(hasCamera) }
    var deviceName by rememberSaveable { mutableStateOf(Build.MODEL.trim().take(64).ifBlank { "Android" }) }
    var url by remember { mutableStateOf("") }
    var tlsPin by rememberSaveable { mutableStateOf("") }
    var code by remember { mutableStateOf("") }
    var e2eeKey by remember { mutableStateOf("") }
    var scanEnabled by remember { mutableStateOf(false) }
    var permissionGranted by remember {
        mutableStateOf(ContextCompat.checkSelfPermission(context, Manifest.permission.CAMERA) == PackageManager.PERMISSION_GRANTED)
    }
    var permissionRequested by rememberSaveable { mutableStateOf(false) }
    var scanningError by remember { mutableStateOf<String?>(null) }
    var torchAvailable by remember { mutableStateOf(false) }
    var torchOn by remember { mutableStateOf(false) }

    val permissionLauncher = rememberLauncherForActivityResult(ActivityResultContracts.RequestPermission()) { granted ->
        permissionGranted = granted
        scanEnabled = granted
        permissionRequested = true
        scanningError = if (granted) null else "请允许使用相机，或切换到手动配对。"
    }
    DisposableEffect(lifecycle, context) {
        val observer = LifecycleEventObserver { _, event ->
            if (event == Lifecycle.Event.ON_RESUME) {
                permissionGranted = ContextCompat.checkSelfPermission(context, Manifest.permission.CAMERA) == PackageManager.PERMISSION_GRANTED
            }
        }
        lifecycle.addObserver(observer)
        onDispose { lifecycle.removeObserver(observer) }
    }

    Scaffold(
        containerColor = MaterialTheme.colorScheme.background,
        topBar = {
            TopAppBar(
                title = { Text("配对电脑主机") },
                navigationIcon = {
                    onBack?.let {
                        IconButton(onClick = it, enabled = !pairing) {
                            Icon(Icons.AutoMirrored.Rounded.ArrowBack, contentDescription = "返回")
                        }
                    }
                },
                colors = TopAppBarDefaults.topAppBarColors(containerColor = MaterialTheme.colorScheme.background),
            )
        },
    ) { insets ->
        Column(
            modifier = Modifier.fillMaxSize().padding(insets).imePadding()
                .verticalScroll(rememberScrollState()).padding(horizontal = 20.dp, vertical = 8.dp),
            verticalArrangement = Arrangement.spacedBy(16.dp),
        ) {
            Row(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                FilterChip(scannerTab, { scannerTab = true }, { Text("扫码配对") }, enabled = !pairing)
                FilterChip(
                    !scannerTab,
                    {
                        scannerTab = false
                        scanEnabled = false
                        torchOn = false
                        torchAvailable = false
                        scanningError = null
                    },
                    { Text("手动配对") },
                    enabled = !pairing,
                )
            }
            OutlinedTextField(
                value = deviceName,
                onValueChange = { deviceName = it.take(64) },
                modifier = Modifier.fillMaxWidth(),
                label = { Text("设备名称") },
                singleLine = true,
                enabled = !pairing,
            )
            if (pairing) {
                LinearProgressIndicator(Modifier.fillMaxWidth())
                Text("正在配对…", style = MaterialTheme.typography.bodyMedium)
            }
            error?.let { InlineError(it) }
            if (scannerTab) {
                val active = scanEnabled && permissionGranted && !pairing && deviceName.isNotBlank()
                when {
                    !hasCamera -> InlineError("此设备没有可用相机，请手动配对。")
                    active -> {
                        Box(Modifier.fillMaxWidth().aspectRatio(1.22f).clip(RoundedCornerShape(22.dp))) {
                            CameraQrPreview(
                                modifier = Modifier.fillMaxSize(),
                                torchOn = torchOn,
                                onTorchAvailable = { torchAvailable = it },
                                onError = { message ->
                                    scanningError = message
                                    scanEnabled = false
                                    torchOn = false
                                    torchAvailable = false
                                },
                                onQr = { raw ->
                                    val qr = runCatching { PairQrParser.parse(raw) }.getOrNull()
                                    if (qr == null) {
                                        scanningError = "无法识别此配对码。请扫描主机上仍有效的 AndroidAgy 二维码。"
                                    } else {
                                        scanningError = null
                                        scanEnabled = false
                                        torchOn = false
                                        torchAvailable = false
                                        onClaim(PairClaimInput(qr.relayUrl, pairToken = qr.pairToken, deviceName = deviceName.trim(), rawQr = raw))
                                    }
                                },
                            )
                            ScanFrame(Modifier.fillMaxSize())
                        }
                        if (torchAvailable) {
                            OutlinedButton(onClick = { torchOn = !torchOn }, modifier = Modifier.align(Alignment.End)) {
                                Text(if (torchOn) "关闭手电筒" else "开启手电筒")
                            }
                        }
                    }
                    !pairing -> {
                        Surface(shape = RoundedCornerShape(18.dp), color = MaterialTheme.colorScheme.primaryContainer) {
                            Column(Modifier.fillMaxWidth().padding(18.dp), verticalArrangement = Arrangement.spacedBy(10.dp)) {
                                Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                                    Icon(Icons.Rounded.QrCodeScanner, contentDescription = null)
                                    Text("扫码加密配对", style = MaterialTheme.typography.titleLarge, fontWeight = FontWeight.SemiBold)
                                }
                                Text("在电脑 Antigravity 侧边栏打开「手机远程」面板（或访问本地配对页），扫描二维码即可自动导入 TLS 1.3 证书指纹并完成配对。", style = MaterialTheme.typography.bodyMedium)
                                Button(
                                    onClick = {
                                        scanningError = null
                                        if (permissionGranted) scanEnabled = true else permissionLauncher.launch(Manifest.permission.CAMERA)
                                    },
                                    enabled = deviceName.isNotBlank(),
                                    shape = RoundedCornerShape(12.dp),
                                ) { Text("开启扫码") }
                                if (permissionRequested && !permissionGranted) {
                                    TextButton(onClick = {
                                        val uri = Uri.fromParts("package", context.packageName, null)
                                        context.startActivity(Intent(Settings.ACTION_APPLICATION_DETAILS_SETTINGS, uri))
                                    }) { Text("打开系统权限设置") }
                                }
                            }
                        }
                    }
                }
                scanningError?.let { InlineError(it) }
            } else {
                ManualPairForm(
                    url = url,
                    code = code,
                    tlsPin = tlsPin,
                    e2eeKey = e2eeKey,
                    deviceName = deviceName,
                    pairing = pairing,
                    onUrl = { url = it },
                    onCode = { code = it },
                    onTlsPin = { tlsPin = it },
                    onE2EEKey = { e2eeKey = it },
                    onClaim = onClaim,
                )
            }
        }
    }
}

@Composable
private fun ManualPairForm(
    url: String,
    code: String,
    tlsPin: String,
    e2eeKey: String,
    deviceName: String,
    pairing: Boolean,
    onUrl: (String) -> Unit,
    onCode: (String) -> Unit,
    onTlsPin: (String) -> Unit,
    onE2EEKey: (String) -> Unit,
    onClaim: (PairClaimInput) -> Unit,
) {
    val pin = tlsPin.takeIf(String::isNotBlank)?.trim()
    val key = e2eeKey.takeIf(String::isNotBlank)?.trim()
    val validKey = key == null || runCatching { E2EECrypto.validateKey(key) }.isSuccess
    val isPairingLink = url.trimStart().startsWith("agy-pair://")
    val pairingLink = remember(url, isPairingLink) {
        if (isPairingLink) runCatching { PairQrParser.parse(url) } else null
    }
    val origin = remember(url, pin) { runCatching { RelayAddresses.origin(url, pin) } }
    val cleanOrigin = origin.getOrNull()?.toString()?.removeSuffix("/")
    val invalidOrigin = if (isPairingLink) pairingLink?.isFailure == true else url.isNotBlank() && origin.isFailure
    OutlinedTextField(
        value = url,
        onValueChange = onUrl,
        label = { Text("Relay / LAN 地址或配对链接") },
        placeholder = { Text("http://192.168.1.10:8787") },
        supportingText = {
            Text(if (isPairingLink) {
                if (invalidOrigin) "配对链接无效" else "已读取私密配对链接"
            } else origin.exceptionOrNull()?.message?.takeIf { invalidOrigin } ?: "输入主机地址，或粘贴 agy-pair 配对链接。")
        },
        visualTransformation = if (isPairingLink) PasswordVisualTransformation() else VisualTransformation.None,
        keyboardOptions = KeyboardOptions(keyboardType = KeyboardType.Uri, imeAction = ImeAction.Next),
        modifier = Modifier.fillMaxWidth(),
        singleLine = true,
        enabled = !pairing,
        isError = invalidOrigin,
    )
    if (!isPairingLink) {
        OutlinedTextField(
            value = code,
            onValueChange = { value -> onCode(value.filter { it in '0'..'9' }.take(6)) },
            label = { Text("六位配对码") },
            keyboardOptions = KeyboardOptions(keyboardType = KeyboardType.Number, imeAction = ImeAction.Next),
            modifier = Modifier.fillMaxWidth(),
            singleLine = true,
            enabled = !pairing,
        )
        OutlinedTextField(
            value = tlsPin,
            onValueChange = onTlsPin,
            label = { Text("TLS 公钥指纹（可选）") },
            placeholder = { Text("sha256/…") },
            keyboardOptions = KeyboardOptions(keyboardType = KeyboardType.Ascii, imeAction = ImeAction.Next),
            modifier = Modifier.fillMaxWidth(),
            singleLine = true,
            enabled = !pairing,
        )
        OutlinedTextField(
            value = e2eeKey,
            onValueChange = onE2EEKey,
            label = { Text("端到端加密密钥（可选）") },
            supportingText = { if (!validKey) Text("请输入 43 位 Base64URL 密钥") },
            isError = !validKey,
            visualTransformation = PasswordVisualTransformation(),
            keyboardOptions = KeyboardOptions(keyboardType = KeyboardType.Password, imeAction = ImeAction.Done),
            modifier = Modifier.fillMaxWidth(),
            singleLine = true,
            enabled = !pairing,
        )
    }
    Button(
        onClick = {
            if (isPairingLink) {
                pairingLink?.getOrNull()?.let { onClaim(PairClaimInput(it.relayUrl, deviceName = deviceName.trim(), rawQr = url)) }
            } else {
                cleanOrigin?.let { onClaim(PairClaimInput(it, pairCode = code, deviceName = deviceName.trim(), tlsPin = pin, e2eeKey = key)) }
            }
        },
        enabled = !pairing && deviceName.isNotBlank() && if (isPairingLink) pairingLink?.isSuccess == true
            else cleanOrigin != null && code.length == 6 && validKey,
        modifier = Modifier.fillMaxWidth(),
    ) { Text(if (pairing) "正在配对…" else "配对并切换到主机") }
}

@Composable
private fun ScanFrame(modifier: Modifier) {
    Canvas(modifier) {
        val edge = size.minDimension * .68f
        val left = (size.width - edge) / 2
        val top = (size.height - edge) / 2
        val right = left + edge
        val bottom = top + edge
        val length = edge * .12f
        val stroke = 3.dp.toPx()
        for ((corner, horizontal, vertical) in listOf(
            Triple(Offset(left, top), 1, 1),
            Triple(Offset(right, top), -1, 1),
            Triple(Offset(left, bottom), 1, -1),
            Triple(Offset(right, bottom), -1, -1),
        )) {
            drawLine(Color.White, corner, corner + Offset(length * horizontal, 0f), stroke, StrokeCap.Round)
            drawLine(Color.White, corner, corner + Offset(0f, length * vertical), stroke, StrokeCap.Round)
        }
    }
}
