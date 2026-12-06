package com.androidagy.app.ui.preview

import android.content.Context
import android.graphics.Bitmap
import android.graphics.BitmapFactory
import android.os.Build
import android.util.Base64
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ExperimentalLayoutApi
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.systemBarsPadding
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.outlined.Close
import androidx.compose.material3.Button
import androidx.compose.material3.CircularProgressIndicator
import androidx.compose.material3.FilterChip
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.SnackbarHost
import androidx.compose.material3.SnackbarHostState
import androidx.compose.material3.Surface
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.rememberUpdatedState
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.unit.dp
import androidx.compose.ui.window.Dialog
import androidx.compose.ui.window.DialogProperties
import com.androidagy.app.data.files.FileDownloadHelper
import com.androidagy.app.data.protocol.AttachmentRef
import com.androidagy.app.data.protocol.HostScreenshotResponse
import java.io.File
import java.time.Instant
import java.time.ZoneId
import java.time.format.DateTimeFormatter
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.TimeoutCancellationException
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext

private const val SCREENSHOT_MAX_EDGE = 2560
private const val SCREENSHOT_JPEG_LIMIT = 1_200_000

private data class ScreenshotImage(
    val bitmap: Bitmap,
    val jpeg: ByteArray,
    val width: Int,
    val height: Int,
    val display: Int,
    val capturedAt: Instant?,
)

@OptIn(ExperimentalLayoutApi::class)
@Composable
internal fun HostScreenshotDialog(
    onCaptureScreenshot: suspend (Int) -> HostScreenshotResponse,
    onDismiss: () -> Unit,
) {
    val context = LocalContext.current
    val capture by rememberUpdatedState(onCaptureScreenshot)
    val scope = rememberCoroutineScope()
    val snackbar = remember { SnackbarHostState() }
    var display by remember { mutableIntStateOf(0) }
    var displayCount by remember { mutableIntStateOf(1) }
    var refresh by remember { mutableIntStateOf(0) }
    var screenshot by remember { mutableStateOf<ScreenshotImage?>(null) }
    var loading by remember { mutableStateOf(true) }
    var saving by remember { mutableStateOf(false) }
    var error by remember { mutableStateOf<String?>(null) }

    fun requestCapture(monitor: Int = display) {
        loading = true
        screenshot = null
        error = null
        display = monitor
        refresh++
    }

    LaunchedEffect(display, refresh) {
        try {
            val response = capture(display)
            val image = withContext(Dispatchers.IO) { decodeScreenshot(response) }
            displayCount = response.displayCount
            screenshot = image
        } catch (_: TimeoutCancellationException) {
            error = "截屏请求超时，请检查 PC 是否在线后重试"
        } catch (canceled: CancellationException) {
            throw canceled
        } catch (failure: Exception) {
            error = failure.message?.takeIf(String::isNotBlank) ?: "无法截取 PC 屏幕"
        } finally {
            loading = false
        }
    }

    Dialog(
        onDismissRequest = onDismiss,
        properties = DialogProperties(usePlatformDefaultWidth = false, decorFitsSystemWindows = false),
    ) {
        Surface(Modifier.fillMaxSize(), color = MaterialTheme.colorScheme.surface) {
            Box(Modifier.fillMaxSize().systemBarsPadding()) {
                Column(Modifier.fillMaxSize()) {
                    Row(
                        Modifier.fillMaxWidth().padding(start = 16.dp, end = 4.dp),
                        verticalAlignment = Alignment.CenterVertically,
                    ) {
                        Column(Modifier.weight(1f)) {
                            Text("PC 实时截图", style = MaterialTheme.typography.titleMedium)
                            screenshot?.let { image ->
                                val time = image.capturedAt?.let { captureTimeFormat.format(it) }
                                val resolution = "${image.width}×${image.height}"
                                Text(
                                    if (time != null) "$resolution · $time" else resolution,
                                    style = MaterialTheme.typography.bodySmall,
                                    color = MaterialTheme.colorScheme.onSurfaceVariant,
                                )
                            }
                        }
                        IconButton(onClick = onDismiss) {
                            Icon(Icons.Outlined.Close, contentDescription = "关闭截图")
                        }
                    }
                    FlowRow(
                        Modifier.fillMaxWidth().padding(horizontal = 8.dp),
                        horizontalArrangement = Arrangement.spacedBy(4.dp),
                    ) {
                        TextButton(onClick = { requestCapture() }, enabled = !loading) { Text("刷新") }
                        TextButton(
                            enabled = screenshot != null && !saving && !loading,
                            onClick = {
                                val image = screenshot ?: return@TextButton
                                saving = true
                                scope.launch {
                                    try {
                                        saveScreenshot(context, image)
                                        snackbar.showSnackbar(
                                            if (Build.VERSION.SDK_INT >= 29) "已保存到下载 / AndroidAgy"
                                            else "已保存到应用下载目录",
                                        )
                                    } catch (canceled: CancellationException) {
                                        throw canceled
                                    } catch (failure: Exception) {
                                        snackbar.showSnackbar(failure.message ?: "无法保存截图")
                                    } finally {
                                        saving = false
                                    }
                                }
                            },
                        ) { Text(if (saving) "正在保存…" else "保存") }
                    }
                    if (displayCount > 1) {
                        FlowRow(
                            Modifier.fillMaxWidth().padding(horizontal = 12.dp),
                            horizontalArrangement = Arrangement.spacedBy(8.dp),
                        ) {
                            repeat(displayCount) { index ->
                                FilterChip(
                                    selected = index == display,
                                    onClick = { if (index != display) requestCapture(index) },
                                    enabled = !loading,
                                    label = { Text(if (index == 0) "主屏" else "屏幕 ${index + 1}") },
                                )
                            }
                        }
                    }
                    HorizontalDivider()
                    Box(Modifier.weight(1f).fillMaxWidth(), contentAlignment = Alignment.Center) {
                        val image = screenshot
                        if (image != null) {
                            ZoomableImage(image.bitmap, "PC 实时截图")
                        } else {
                            Column(
                                Modifier.padding(24.dp),
                                horizontalAlignment = Alignment.CenterHorizontally,
                                verticalArrangement = Arrangement.spacedBy(12.dp),
                            ) {
                                if (loading) {
                                    CircularProgressIndicator()
                                    Text("正在截取 PC 屏幕…")
                                } else {
                                    Text(error ?: "无法截取 PC 屏幕", color = MaterialTheme.colorScheme.error)
                                    Button(onClick = { requestCapture() }) { Text("重试") }
                                }
                            }
                        }
                    }
                }
                SnackbarHost(snackbar, Modifier.align(Alignment.BottomCenter))
            }
        }
    }
}

private val captureTimeFormat = DateTimeFormatter.ofPattern("HH:mm:ss").withZone(ZoneId.systemDefault())
private val screenshotNameFormat = DateTimeFormatter.ofPattern("yyyyMMdd-HHmmss").withZone(ZoneId.systemDefault())

private fun decodeScreenshot(response: HostScreenshotResponse): ScreenshotImage {
    require(response.mimeType.equals("image/jpeg", ignoreCase = true)) { "PC 返回了不支持的截图格式" }
    require(response.displayCount > 0 && response.display in 0 until response.displayCount) { "PC 返回了无效的屏幕编号" }
    require(response.sizeBytes in 1..SCREENSHOT_JPEG_LIMIT) { "PC 返回的截图大小无效" }
    val bytes = try {
        Base64.decode(response.dataBase64, Base64.NO_WRAP)
    } catch (_: IllegalArgumentException) {
        throw IllegalArgumentException("PC 返回了无效的截图数据")
    }
    require(bytes.size == response.sizeBytes) { "PC 返回的截图数据不完整" }
    val bounds = BitmapFactory.Options().apply { inJustDecodeBounds = true }
    BitmapFactory.decodeByteArray(bytes, 0, bytes.size, bounds)
    require(bounds.outWidth > 0 && bounds.outHeight > 0) { "无法读取 PC 截图" }
    var sampleSize = 1
    val edge = maxOf(bounds.outWidth, bounds.outHeight)
    while (edge > SCREENSHOT_MAX_EDGE.toLong() * sampleSize) sampleSize *= 2
    val options = BitmapFactory.Options().apply { inSampleSize = sampleSize }
    val bitmap = BitmapFactory.decodeByteArray(bytes, 0, bytes.size, options) ?: error("无法读取 PC 截图")
    val capturedAt = runCatching { Instant.parse(response.capturedAt) }.getOrNull()
    return ScreenshotImage(bitmap, bytes, bounds.outWidth, bounds.outHeight, response.display, capturedAt)
}

private suspend fun saveScreenshot(context: Context, image: ScreenshotImage) = withContext(Dispatchers.IO) {
    val name = "PC-${screenshotNameFormat.format(image.capturedAt ?: Instant.now())}-${image.display + 1}.jpg"
    val attachment = AttachmentRef("pc-screenshot", name, "image/jpeg", image.jpeg.size.toLong(), "image")
    val temporary = File.createTempFile("pc-screenshot-", ".jpg", context.cacheDir)
    try {
        temporary.writeBytes(image.jpeg)
        FileDownloadHelper.save(context, temporary, attachment)
    } finally {
        temporary.delete()
    }
}
