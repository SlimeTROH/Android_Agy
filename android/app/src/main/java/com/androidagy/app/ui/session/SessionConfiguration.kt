package com.androidagy.app.ui.session

import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ExperimentalLayoutApi
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.rounded.AutoAwesome
import androidx.compose.material.icons.rounded.Check
import androidx.compose.material.icons.rounded.ChevronRight
import androidx.compose.material.icons.rounded.Search
import androidx.compose.material3.CircularProgressIndicator
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.FilterChip
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.Icon
import androidx.compose.material3.LinearProgressIndicator
import androidx.compose.material3.ListItem
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.ModalBottomSheet
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.Surface
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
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
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import com.androidagy.app.data.protocol.ModelInfo
import com.androidagy.app.data.protocol.SessionSummary
import com.androidagy.app.data.protocol.Wire
import kotlinx.coroutines.CancellationException

internal fun effortLabel(effort: String): String = when (effort.lowercase()) {
    "low" -> "低"
    "medium" -> "中"
    "high" -> "高"
    "xhigh" -> "极高"
    "max" -> "最高"
    else -> effort
}

internal fun modeLabel(mode: String): String = when (mode) {
    "request-review" -> "Request Review"
    "default" -> "Default"
    "auto" -> "Auto"
    "turbo" -> "Turbo"
    "accept-edits" -> "自动接受编辑"
    "plan" -> "规划 (Plan)"
    else -> mode
}

@OptIn(ExperimentalMaterial3Api::class, ExperimentalLayoutApi::class)
@Composable
internal fun SessionControlsSheet(
    session: SessionSummary,
    canConfigure: Boolean,
    busy: Boolean,
    onOpenModelPicker: () -> Unit,
    onSelectEffort: (String) -> Unit,
    onSelectMode: (String) -> Unit,
    onSelectApproval: (String) -> Unit,
    onDismiss: () -> Unit,
) {
    val colors = MaterialTheme.colorScheme
    val modelName = session.modelName
        ?: session.availableModels.orEmpty().firstOrNull { it.id == session.model }?.name
        ?: session.model?.takeIf(String::isNotBlank)
        ?: "默认模型"
    val efforts = session.availableEfforts.orEmpty().distinct()
    val modes = (session.availableModes ?: listOf("request-review", "default", "auto", "turbo")).distinct()
    val isAutoApproval = session.approvalPolicy == Wire.AUTO

    ModalBottomSheet(onDismissRequest = { if (!busy) onDismiss() }) {
        Column(
            Modifier
                .fillMaxWidth()
                .padding(start = 20.dp, end = 20.dp, bottom = 28.dp),
            verticalArrangement = Arrangement.spacedBy(16.dp),
        ) {
            Row(Modifier.fillMaxWidth(), verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.SpaceBetween) {
                Text("对话控制", style = MaterialTheme.typography.titleLarge)
                if (busy) CircularProgressIndicator(Modifier.size(18.dp), strokeWidth = 2.dp)
            }
            if (!canConfigure && session.status == Wire.RUNNING) {
                Text("任务运行中，等待本轮结束后可切换模型与参数。", style = MaterialTheme.typography.bodySmall, color = colors.tertiary)
            }

            // Model row
            Surface(
                onClick = onOpenModelPicker,
                enabled = canConfigure && !busy,
                shape = RoundedCornerShape(14.dp),
                color = colors.surfaceContainerLow,
                modifier = Modifier.fillMaxWidth(),
            ) {
                Row(
                    Modifier.fillMaxWidth().padding(horizontal = 14.dp, vertical = 13.dp),
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(10.dp),
                ) {
                    Icon(Icons.Rounded.AutoAwesome, contentDescription = null, tint = colors.primary, modifier = Modifier.size(20.dp))
                    Column(Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(2.dp)) {
                        Text("模型", style = MaterialTheme.typography.labelSmall, color = colors.onSurfaceVariant)
                        Text(modelName, style = MaterialTheme.typography.titleSmall, maxLines = 1, overflow = TextOverflow.Ellipsis)
                    }
                    Icon(Icons.Rounded.ChevronRight, contentDescription = null, tint = colors.onSurfaceVariant)
                }
            }

            // Thinking effort
            if (efforts.isNotEmpty()) {
                Column(verticalArrangement = Arrangement.spacedBy(6.dp)) {
                    Text("思考强度", style = MaterialTheme.typography.labelMedium, color = colors.onSurfaceVariant)
                    FlowRow(horizontalArrangement = Arrangement.spacedBy(8.dp), verticalArrangement = Arrangement.spacedBy(6.dp)) {
                        efforts.forEach { effort ->
                            val selected = effort == session.effort
                            FilterChip(
                                selected = selected,
                                enabled = canConfigure && !busy,
                                onClick = { if (!selected) onSelectEffort(effort) },
                                label = { Text(effortLabel(effort)) },
                            )
                        }
                    }
                }
            }

            // Execution mode
            if (modes.isNotEmpty()) {
                Column(verticalArrangement = Arrangement.spacedBy(6.dp)) {
                    Text("执行模式", style = MaterialTheme.typography.labelMedium, color = colors.onSurfaceVariant)
                    FlowRow(horizontalArrangement = Arrangement.spacedBy(8.dp), verticalArrangement = Arrangement.spacedBy(6.dp)) {
                        modes.forEach { mode ->
                            val selected = mode == session.mode
                            FilterChip(
                                selected = selected,
                                enabled = canConfigure && !busy,
                                onClick = { if (!selected) onSelectMode(mode) },
                                label = { Text(modeLabel(mode)) },
                            )
                        }
                    }
                }
            }

            HorizontalDivider(color = colors.outlineVariant, thickness = 0.5.dp)

            // Tool approval policy
            Column(verticalArrangement = Arrangement.spacedBy(6.dp)) {
                Text("工具审批策略", style = MaterialTheme.typography.labelMedium, color = colors.onSurfaceVariant)
                Row(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                    FilterChip(
                        selected = !isAutoApproval,
                        enabled = !busy,
                        onClick = { if (isAutoApproval) onSelectApproval(Wire.ASK) },
                        label = { Text("弹窗审批") },
                    )
                    FilterChip(
                        selected = isAutoApproval,
                        enabled = !busy,
                        onClick = { if (!isAutoApproval) onSelectApproval(Wire.AUTO) },
                        label = { Text("自动放行") },
                    )
                }
            }
        }
    }
}

@OptIn(ExperimentalMaterial3Api::class)
@Composable
internal fun ModelPickerSheet(
    session: SessionSummary,
    busy: Boolean,
    loadModels: suspend () -> List<ModelInfo>,
    onDismiss: () -> Unit,
    onSelect: (String) -> Unit,
) {
    var search by rememberSaveable { mutableStateOf("") }
    var catalog by remember { mutableStateOf(emptyList<ModelInfo>()) }
    var loading by remember { mutableStateOf(true) }
    var loadError by remember { mutableStateOf<String?>(null) }
    var retry by remember { mutableIntStateOf(0) }
    val colors = MaterialTheme.colorScheme

    LaunchedEffect(session.id, retry) {
        loading = true
        loadError = null
        try {
            catalog = loadModels()
        } catch (cancelled: CancellationException) {
            throw cancelled
        } catch (error: Exception) {
            loadError = error.message?.takeIf(String::isNotBlank) ?: "无法读取模型列表"
        } finally {
            loading = false
        }
    }
    val labels = remember(catalog) { catalog.associateBy { it.id } }
    val options = (session.availableModels?.map { labels[it.id] ?: it } ?: catalog).distinctBy { it.id }
    val term = search.trim()
    val visible = options.filter { it.name.contains(term, ignoreCase = true) || it.id.contains(term, ignoreCase = true) }

    ModalBottomSheet(onDismissRequest = { if (!busy) onDismiss() }) {
        Column(Modifier.fillMaxWidth().padding(horizontal = 20.dp), verticalArrangement = Arrangement.spacedBy(10.dp)) {
            Text("选择模型", style = MaterialTheme.typography.titleLarge)
            OutlinedTextField(
                value = search,
                onValueChange = { search = it },
                modifier = Modifier.fillMaxWidth(),
                placeholder = { Text("搜索模型名称或 ID") },
                leadingIcon = { Icon(Icons.Rounded.Search, contentDescription = null, modifier = Modifier.size(18.dp)) },
                singleLine = true,
                shape = RoundedCornerShape(14.dp),
            )
            if (loading || busy) LinearProgressIndicator(Modifier.fillMaxWidth())
            if (options.isEmpty() && !loading) {
                Text(loadError ?: "此会话未报告可选模型", style = MaterialTheme.typography.bodyMedium, color = colors.onSurfaceVariant)
                if (loadError != null) TextButton(onClick = { retry++ }) { Text("重试") }
            } else if (visible.isEmpty()) {
                Text("没有匹配的模型", style = MaterialTheme.typography.bodyMedium, color = colors.onSurfaceVariant)
            }
        }
        LazyColumn(Modifier.fillMaxWidth().heightIn(max = 420.dp).padding(vertical = 8.dp)) {
            items(visible, key = { it.id }) { model ->
                val selected = model.id == session.model
                ListItem(
                    headlineContent = {
                        Text(
                            model.name,
                            fontWeight = if (selected) FontWeight.SemiBold else FontWeight.Normal,
                            color = if (selected) colors.primary else colors.onSurface,
                        )
                    },
                    supportingContent = if (model.name == model.id) null else ({
                        Text(model.id, style = MaterialTheme.typography.bodySmall, color = colors.onSurfaceVariant)
                    }),
                    trailingContent = if (selected) ({
                        Icon(Icons.Rounded.Check, contentDescription = "当前", tint = colors.primary, modifier = Modifier.size(18.dp))
                    }) else null,
                    modifier = Modifier.clickable(enabled = !busy && !selected, role = Role.Button) { onSelect(model.id) },
                )
            }
        }
        Spacer(Modifier.height(12.dp))
    }
}
