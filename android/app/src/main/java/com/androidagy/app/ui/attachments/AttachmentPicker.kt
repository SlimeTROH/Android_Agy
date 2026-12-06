package com.androidagy.app.ui.attachments

import android.Manifest
import android.content.ActivityNotFoundException
import android.content.ClipData
import android.content.Context
import android.content.Intent
import android.content.pm.PackageManager
import android.graphics.Bitmap
import android.graphics.BitmapFactory
import android.net.Uri
import androidx.activity.compose.rememberLauncherForActivityResult
import androidx.activity.result.PickVisualMediaRequest
import androidx.activity.result.contract.ActivityResultContracts
import androidx.compose.foundation.Image
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.lazy.LazyRow
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.automirrored.outlined.InsertDriveFile
import androidx.compose.material.icons.outlined.AddAPhoto
import androidx.compose.material.icons.outlined.AttachFile
import androidx.compose.material.icons.outlined.Close
import androidx.compose.material.icons.outlined.Image
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.LinearProgressIndicator
import androidx.compose.material3.ListItem
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.ModalBottomSheet
import androidx.compose.material3.Surface
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.produceState
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.asImageBitmap
import androidx.compose.ui.layout.ContentScale
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.core.content.ContextCompat
import androidx.core.content.FileProvider
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import com.androidagy.app.data.protocol.AttachmentRef
import java.io.File
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext

@OptIn(ExperimentalMaterial3Api::class)
@Composable
internal fun AttachmentPicker(draft: AttachmentDraft, enabled: Boolean, modifier: Modifier = Modifier) {
    val context = LocalContext.current
    val scope = rememberCoroutineScope()
    var chooser by remember { mutableStateOf(false) }
    var captureName by rememberSaveable { mutableStateOf<String?>(null) }
    val images = rememberLauncherForActivityResult(ActivityResultContracts.PickMultipleVisualMedia(5)) { result ->
        scope.launch { draft.add(context, result.take(5), truncatedPhotos = result.size > 5) }
    }
    val files = rememberLauncherForActivityResult(ActivityResultContracts.OpenMultipleDocuments()) { result ->
        scope.launch { draft.add(context, result) }
    }
    val photoContract = remember {
        object : ActivityResultContracts.TakePicture() {
            override fun createIntent(context: Context, input: Uri): Intent = super.createIntent(context, input)
                .addFlags(Intent.FLAG_GRANT_READ_URI_PERMISSION or Intent.FLAG_GRANT_WRITE_URI_PERMISSION)
                .apply { clipData = ClipData.newRawUri("AndroidAgy photo", input) }
        }
    }
    val photo = rememberLauncherForActivityResult(photoContract) { saved ->
        val name = captureName
        captureName = null
        if (name != null) {
            val cache = capturedPhoto(context, name)
            if (saved && cache.length() > 0L) {
                val uri = FileProvider.getUriForFile(context, "${context.packageName}.attachments", cache)
                scope.launch { draft.add(context, listOf(uri), captureName = name) }
            } else {
                cache.delete()
                if (saved) draft.issue = "照片保存失败，请重拍"
            }
        }
    }

    fun launchCamera() {
        try {
            val directory = File(context.cacheDir, photoDirectory).apply { mkdirs() }
            val cache = File.createTempFile("photo-", ".jpg", directory)
            captureName = cache.name
            val uri = FileProvider.getUriForFile(context, "${context.packageName}.attachments", cache)
            photo.launch(uri)
        } catch (error: Exception) {
            captureName?.let { capturedPhoto(context, it).delete() }
            captureName = null
            draft.issue = if (error is ActivityNotFoundException) "此设备没有可用的相机应用" else "无法启动拍照，请重试"
        }
    }

    val cameraPermission = rememberLauncherForActivityResult(ActivityResultContracts.RequestPermission()) { granted ->
        if (granted) launchCamera() else draft.issue = "请允许相机权限，或从相册选择照片"
    }

    IconButton(onClick = { chooser = true }, modifier = modifier, enabled = enabled && !draft.loading && !draft.uploading) {
        Icon(Icons.Outlined.AttachFile, contentDescription = "添加附件")
    }
    if (chooser) {
        ModalBottomSheet(onDismissRequest = { chooser = false }) {
            Column(Modifier.padding(bottom = 18.dp)) {
                ListItem(
                    headlineContent = { Text("选择图片") },
                    supportingContent = { Text("每次最多 5 张") },
                    leadingContent = { Icon(Icons.Outlined.Image, contentDescription = null) },
                    modifier = Modifier.clickable {
                        chooser = false
                        try {
                            images.launch(PickVisualMediaRequest(ActivityResultContracts.PickVisualMedia.ImageOnly))
                        } catch (_: ActivityNotFoundException) {
                            draft.issue = "未找到图片选择器，请使用上传文件"
                        }
                    },
                )
                ListItem(
                    headlineContent = { Text("拍照上传") },
                    leadingContent = { Icon(Icons.Outlined.AddAPhoto, contentDescription = null) },
                    modifier = Modifier.clickable {
                        chooser = false
                        if (ContextCompat.checkSelfPermission(context, Manifest.permission.CAMERA) == PackageManager.PERMISSION_GRANTED) {
                            launchCamera()
                        } else {
                            cameraPermission.launch(Manifest.permission.CAMERA)
                        }
                    },
                )
                ListItem(
                    headlineContent = { Text("上传文件") },
                    supportingContent = { Text("单个文件最大 20 MiB") },
                    leadingContent = { Icon(Icons.AutoMirrored.Outlined.InsertDriveFile, contentDescription = null) },
                    modifier = Modifier.clickable {
                        chooser = false
                        try {
                            files.launch(arrayOf("*/*"))
                        } catch (_: ActivityNotFoundException) {
                            draft.issue = "未找到文件选择器"
                        }
                    },
                )
            }
        }
    }
}

@Composable
internal fun AttachmentPreviews(draft: AttachmentDraft, enabled: Boolean, modifier: Modifier = Modifier) {
    val context = LocalContext.current
    val progress by draft.progress.collectAsStateWithLifecycle()
    if (draft.files.isEmpty() && draft.issue == null && !draft.loading) return

    Column(modifier, verticalArrangement = Arrangement.spacedBy(6.dp)) {
        if (draft.loading) LinearProgressIndicator(Modifier.fillMaxWidth())
        draft.issue?.let { Text(it, style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.error) }
        if (draft.files.isNotEmpty()) {
            LazyRow(horizontalArrangement = Arrangement.spacedBy(8.dp), modifier = Modifier.fillMaxWidth()) {
                items(draft.files, key = { it.uri.toString() }) { file ->
                    val upload = progress[file.uri]
                    Surface(shape = RoundedCornerShape(13.dp), color = MaterialTheme.colorScheme.surfaceContainerHigh) {
                        Column {
                            Row(
                                Modifier.padding(start = 8.dp),
                                horizontalArrangement = Arrangement.spacedBy(8.dp),
                                verticalAlignment = Alignment.CenterVertically,
                            ) {
                                if (file.isImage) Thumbnail(file.uri)
                                else Icon(Icons.AutoMirrored.Outlined.InsertDriveFile, contentDescription = null, modifier = Modifier.size(30.dp))
                                Column(Modifier.widthIn(max = 156.dp)) {
                                    Text(file.name, style = MaterialTheme.typography.labelLarge, maxLines = 1, overflow = TextOverflow.Ellipsis)
                                    val caption = when {
                                        upload?.error != null -> "上传失败"
                                        draft.uploading && upload?.staged == true -> "已上传"
                                        draft.uploading && upload != null -> "上传中 · ${attachmentSize(upload.sent)}"
                                        else -> attachmentSize(file.bytes)
                                    }
                                    Text(caption, style = MaterialTheme.typography.labelSmall,
                                        color = if (upload?.error == null) MaterialTheme.colorScheme.onSurfaceVariant else MaterialTheme.colorScheme.error)
                                }
                                IconButton(onClick = { draft.remove(context, file) }, enabled = enabled && !draft.uploading) {
                                    Icon(Icons.Outlined.Close, contentDescription = "移除 ${file.name}")
                                }
                            }
                            if (draft.uploading && upload != null && !upload.staged && upload.error == null) {
                                val total = upload.total
                                if (total != null && total > 0L) {
                                    LinearProgressIndicator(progress = { (upload.sent.toFloat() / total).coerceIn(0f, 1f) })
                                } else {
                                    LinearProgressIndicator()
                                }
                            }
                        }
                    }
                }
            }
        }
    }
}

@Composable
private fun Thumbnail(uri: Uri) {
    val context = LocalContext.current
    val bitmap by produceState<Bitmap?>(null, uri) {
        value = withContext(Dispatchers.IO) {
            runCatching {
                val bounds = BitmapFactory.Options().apply { inJustDecodeBounds = true }
                context.contentResolver.openInputStream(uri)?.use { BitmapFactory.decodeStream(it, null, bounds) }
                val dimension = maxOf(bounds.outWidth, bounds.outHeight)
                if (dimension <= 0) return@runCatching null
                var sample = 1
                while (dimension / sample > 256) sample *= 2
                val options = BitmapFactory.Options().apply { inSampleSize = sample }
                context.contentResolver.openInputStream(uri)?.use { BitmapFactory.decodeStream(it, null, options) }
            }.getOrNull()
        }
    }
    val thumbnail = bitmap
    if (thumbnail == null) Icon(Icons.Outlined.Image, contentDescription = null, modifier = Modifier.size(30.dp))
    else Image(thumbnail.asImageBitmap(), contentDescription = null,
        modifier = Modifier.size(38.dp).clip(RoundedCornerShape(7.dp)), contentScale = ContentScale.Crop)
}

@Composable
internal fun SentAttachment(attachment: AttachmentRef, onFile: (String) -> Unit) {
    val image = attachment.kind == "image"
    val path = attachment.localPath?.takeIf(String::isNotBlank)
    val modifier = if (path != null) Modifier.clickable(onClickLabel = "下载或预览附件") { onFile(path) } else Modifier
    Surface(modifier = modifier, shape = RoundedCornerShape(9.dp), color = MaterialTheme.colorScheme.surfaceContainerLow) {
        Row(
            modifier = Modifier.padding(horizontal = 10.dp, vertical = 7.dp),
            horizontalArrangement = Arrangement.spacedBy(8.dp),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            Icon(if (image) Icons.Outlined.Image else Icons.AutoMirrored.Outlined.InsertDriveFile, contentDescription = null, modifier = Modifier.size(20.dp))
            Column {
                Text(attachment.name, style = MaterialTheme.typography.labelLarge, maxLines = 2, overflow = TextOverflow.Ellipsis)
                Text("${if (image) "图片" else "文件"} · ${attachmentSize(attachment.size)}",
                    style = MaterialTheme.typography.labelSmall, color = MaterialTheme.colorScheme.onSurfaceVariant)
                if (path != null) Text("下载 / 预览", style = MaterialTheme.typography.labelSmall, color = MaterialTheme.colorScheme.primary)
            }
        }
    }
}
