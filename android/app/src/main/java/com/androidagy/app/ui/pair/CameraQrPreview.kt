package com.androidagy.app.ui.pair

import android.os.SystemClock
import androidx.camera.core.Camera
import androidx.camera.core.CameraSelector
import androidx.camera.core.ImageAnalysis
import androidx.camera.core.ImageProxy
import androidx.camera.core.Preview
import androidx.camera.lifecycle.ProcessCameraProvider
import androidx.camera.view.PreviewView
import androidx.compose.runtime.Composable
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberUpdatedState
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.viewinterop.AndroidView
import androidx.core.content.ContextCompat
import androidx.lifecycle.compose.LocalLifecycleOwner
import com.google.zxing.BarcodeFormat
import com.google.zxing.BinaryBitmap
import com.google.zxing.DecodeHintType
import com.google.zxing.MultiFormatReader
import com.google.zxing.PlanarYUVLuminanceSource
import com.google.zxing.ReaderException
import com.google.zxing.common.HybridBinarizer
import java.util.concurrent.Executors
import java.util.concurrent.atomic.AtomicBoolean

@Composable
internal fun CameraQrPreview(
    modifier: Modifier,
    torchOn: Boolean,
    onTorchAvailable: (Boolean) -> Unit,
    onError: (String) -> Unit,
    onQr: (String) -> Unit,
) {
    val context = LocalContext.current
    val owner = LocalLifecycleOwner.current
    val currentQr by rememberUpdatedState(onQr)
    val currentError by rememberUpdatedState(onError)
    val currentTorchAvailable by rememberUpdatedState(onTorchAvailable)
    val previewView = remember(context) {
        PreviewView(context).apply {
            implementationMode = PreviewView.ImplementationMode.COMPATIBLE
            scaleType = PreviewView.ScaleType.FILL_CENTER
            contentDescription = "二维码取景框"
        }
    }
    var camera by remember { mutableStateOf<Camera?>(null) }
    AndroidView(factory = { previewView }, modifier = modifier)

    LaunchedEffect(camera, torchOn) {
        camera?.takeIf { it.cameraInfo.hasFlashUnit() }?.cameraControl?.enableTorch(torchOn)
    }
    DisposableEffect(owner, previewView) {
        val main = ContextCompat.getMainExecutor(context)
        val analysisThread = Executors.newSingleThreadExecutor { task -> Thread(task, "androidagy-qr") }
        val disposed = AtomicBoolean(false)
        val deliveryPending = AtomicBoolean(false)
        val reader = MultiFormatReader().apply {
            setHints(mapOf(DecodeHintType.POSSIBLE_FORMATS to listOf(BarcodeFormat.QR_CODE), DecodeHintType.TRY_HARDER to true))
        }
        val preview = Preview.Builder().build().apply { setSurfaceProvider(previewView.surfaceProvider) }
        val analysis = ImageAnalysis.Builder().setBackpressureStrategy(ImageAnalysis.STRATEGY_KEEP_ONLY_LATEST).build()
        var lastFrameAt = 0L
        analysis.setAnalyzer(analysisThread) { frame ->
            try {
                val now = SystemClock.elapsedRealtime()
                if (!disposed.get() && now - lastFrameAt >= 140 && !deliveryPending.get()) {
                    lastFrameAt = now
                    val result = decodeQr(reader, frame)
                    if (result != null && deliveryPending.compareAndSet(false, true)) {
                        main.execute {
                            try {
                                if (!disposed.get()) currentQr(result)
                            } finally {
                                deliveryPending.set(false)
                            }
                        }
                    }
                }
            } finally {
                frame.close()
            }
        }
        var boundProvider: ProcessCameraProvider? = null
        val provider = ProcessCameraProvider.getInstance(context)
        provider.addListener({
            if (!disposed.get()) {
                try {
                    val cameraProvider = provider.get()
                    boundProvider = cameraProvider
                    val selected = if (cameraProvider.hasCamera(CameraSelector.DEFAULT_BACK_CAMERA)) {
                        CameraSelector.DEFAULT_BACK_CAMERA
                    } else {
                        CameraSelector.DEFAULT_FRONT_CAMERA
                    }
                    val boundCamera = cameraProvider.bindToLifecycle(owner, selected, preview, analysis)
                    camera = boundCamera
                    currentTorchAvailable(boundCamera.cameraInfo.hasFlashUnit())
                } catch (_: Exception) {
                    currentError("无法启动相机。请检查相机权限或使用手动配对。")
                }
            }
        }, main)

        onDispose {
            disposed.set(true)
            analysis.clearAnalyzer()
            camera?.takeIf { it.cameraInfo.hasFlashUnit() }?.cameraControl?.enableTorch(false)
            boundProvider?.unbind(preview, analysis)
            analysisThread.shutdown()
            camera = null
        }
    }
}

private fun decodeQr(reader: MultiFormatReader, frame: ImageProxy): String? {
    val yPlane = frame.planes.firstOrNull() ?: return null
    val crop = frame.cropRect
    val width = crop.width()
    val height = crop.height()
    if (width <= 0 || height <= 0) return null

    val input = yPlane.buffer.duplicate()
    val inputStart = input.position()
    val pixels = ByteArray(width * height)
    val pixelStride = yPlane.pixelStride
    for (row in 0 until height) {
        val rowStart = inputStart + (crop.top + row) * yPlane.rowStride + crop.left * pixelStride
        if (rowStart + (width - 1) * pixelStride >= input.limit()) return null
        val outputStart = row * width
        if (pixelStride == 1) {
            input.position(rowStart)
            input.get(pixels, outputStart, width)
        } else {
            for (column in 0 until width) pixels[outputStart + column] = input.get(rowStart + column * pixelStride)
        }
    }
    val source = PlanarYUVLuminanceSource(pixels, width, height, 0, 0, width, height, false)
    return try {
        reader.decodeWithState(BinaryBitmap(HybridBinarizer(source))).text
    } catch (_: ReaderException) {
        try {
            reader.decodeWithState(BinaryBitmap(HybridBinarizer(source.invert()))).text
        } catch (_: ReaderException) {
            null
        }
    } finally {
        reader.reset()
    }
}
