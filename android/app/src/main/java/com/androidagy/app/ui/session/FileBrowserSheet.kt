package com.androidagy.app.ui.session

import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.automirrored.outlined.InsertDriveFile
import androidx.compose.material.icons.outlined.ArrowUpward
import androidx.compose.material.icons.outlined.Close
import androidx.compose.material.icons.outlined.Folder
import androidx.compose.material.icons.outlined.Image
import androidx.compose.material.icons.outlined.Refresh
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.LinearProgressIndicator
import androidx.compose.material3.ListItem
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.ModalBottomSheet
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import com.androidagy.app.data.protocol.FilesListResponse
import com.androidagy.app.ui.attachments.attachmentSize
import kotlinx.coroutines.CancellationException

@OptIn(ExperimentalMaterial3Api::class)
@Composable
internal fun FileBrowserSheet(
    listFiles: suspend (String?) -> FilesListResponse,
    onSelect: (String) -> Unit,
    onDismiss: () -> Unit,
    initialPath: String? = null,
    onPathChanged: (String) -> Unit = {},
) {
    var path by rememberSaveable { mutableStateOf(initialPath?.takeUnless { it.isBlank() || it == "." }) }
    var listing by remember(path) { mutableStateOf<FilesListResponse?>(null) }
    var loading by remember(path) { mutableStateOf(true) }
    var error by remember(path) { mutableStateOf<String?>(null) }
    var refresh by remember { mutableIntStateOf(0) }
    LaunchedEffect(path, refresh) {
        loading = true
        error = null
        try {
            val result = listFiles(path)
            listing = result
            onPathChanged(result.currentPath)
        } catch (cancelled: CancellationException) {
            throw cancelled
        } catch (failure: Exception) {
            error = failure.message?.takeIf(String::isNotBlank) ?: "无法读取此文件夹"
        } finally {
            loading = false
        }
    }

    ModalBottomSheet(onDismissRequest = onDismiss) {
        Column(Modifier.fillMaxWidth().padding(start = 20.dp, end = 12.dp)) {
            Row(verticalAlignment = Alignment.CenterVertically) {
                Text("工作区文件", Modifier.weight(1f), style = MaterialTheme.typography.titleLarge)
                IconButton(onClick = { path = path?.substringBeforeLast('/', "")?.takeIf(String::isNotEmpty) }, enabled = path != null) {
                    Icon(Icons.Outlined.ArrowUpward, contentDescription = "上一级")
                }
                IconButton(onClick = { refresh++ }, enabled = !loading) {
                    Icon(Icons.Outlined.Refresh, contentDescription = "刷新")
                }
                IconButton(onClick = onDismiss) {
                    Icon(Icons.Outlined.Close, contentDescription = "关闭")
                }
            }
            listing?.root?.takeIf(String::isNotBlank)?.let {
                Text(it, color = MaterialTheme.colorScheme.onSurfaceVariant, style = MaterialTheme.typography.bodySmall)
            }
            val displayedPath = listing?.currentPath ?: path.orEmpty()
            if (displayedPath.isNotBlank() && displayedPath != ".") {
                Text(displayedPath, Modifier.padding(top = 4.dp), color = MaterialTheme.colorScheme.primary,
                    style = MaterialTheme.typography.labelMedium)
            }
            error?.let {
                Text(it, Modifier.padding(vertical = 12.dp), color = MaterialTheme.colorScheme.error,
                    style = MaterialTheme.typography.bodyMedium)
            }
        }
        if (loading) LinearProgressIndicator(Modifier.fillMaxWidth().padding(top = 8.dp))
        val entries = listing?.entries.orEmpty()
        if (!loading && error == null && entries.isEmpty()) {
            Text("这个文件夹是空的", Modifier.padding(20.dp), color = MaterialTheme.colorScheme.onSurfaceVariant)
        }
        LazyColumn(Modifier.fillMaxWidth().heightIn(max = 432.dp).padding(bottom = 12.dp)) {
            items(entries, key = { it.path }) { entry ->
                ListItem(
                    headlineContent = { Text(entry.name, maxLines = 2, overflow = TextOverflow.Ellipsis) },
                    leadingContent = {
                        val icon = when {
                            entry.isDir -> Icons.Outlined.Folder
                            entry.kind == "image" -> Icons.Outlined.Image
                            else -> Icons.AutoMirrored.Outlined.InsertDriveFile
                        }
                        Icon(icon, contentDescription = null, tint = MaterialTheme.colorScheme.primary)
                    },
                    supportingContent = if (entry.isDir) ({ Text("文件夹") }) else ({ Text(attachmentSize(entry.size)) }),
                    modifier = Modifier.clickable(enabled = !loading, role = Role.Button) {
                        if (entry.isDir) path = entry.path else onSelect(entry.path)
                    },
                )
                HorizontalDivider(Modifier.padding(start = 56.dp, end = 20.dp))
            }
        }
    }
}
