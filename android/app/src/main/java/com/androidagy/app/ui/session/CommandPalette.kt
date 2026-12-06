package com.androidagy.app.ui.session

import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.imePadding
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.LazyRow
import androidx.compose.foundation.lazy.items
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.FilterChip
import androidx.compose.material3.IconButton
import androidx.compose.material3.LinearProgressIndicator
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.ModalBottomSheet
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.SuggestionChip
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberUpdatedState
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import com.androidagy.app.data.protocol.CommandInfo
import com.androidagy.app.data.protocol.filterCommands
import kotlinx.coroutines.CancellationException

private val categories = listOf(null to "全部", "builtin" to "内置", "plugin" to "插件", "skill" to "技能")

internal data class CommandCatalog(
    val commands: List<CommandInfo> = emptyList(),
    val loading: Boolean = false,
    val error: String? = null,
    val retry: () -> Unit = {},
)

@Composable
internal fun commandCatalog(key: String, active: Boolean, load: suspend () -> List<CommandInfo>): CommandCatalog {
    var commands by remember(key) { mutableStateOf(emptyList<CommandInfo>()) }
    var loading by remember(key) { mutableStateOf(false) }
    var error by remember(key) { mutableStateOf<String?>(null) }
    var retry by remember(key) { mutableIntStateOf(0) }
    val currentLoad by rememberUpdatedState(load)
    LaunchedEffect(key, retry, active) {
        if (!active) return@LaunchedEffect
        loading = true
        error = null
        try {
            commands = currentLoad()
        } catch (cancelled: CancellationException) {
            throw cancelled
        } catch (failure: Exception) {
            error = failure.message?.take(180)?.let { "读取指令失败 · $it" } ?: "读取指令失败"
        } finally {
            loading = false
        }
    }
    return CommandCatalog(commands, loading, error) { retry++ }
}

internal fun slashPrefix(text: String): String? = text.takeIf { it.startsWith('/') && it.none(Char::isWhitespace) }

@Composable
internal fun CommandPaletteButton(enabled: Boolean, onOpen: () -> Unit) {
    IconButton(
        enabled = enabled,
        onClick = onOpen,
        modifier = Modifier.semantics { contentDescription = "打开指令面板" },
    ) {
        Text("/", fontFamily = FontFamily.Monospace, fontWeight = FontWeight.Bold, style = MaterialTheme.typography.titleLarge)
    }
}

@Composable
internal fun CommandSuggestions(catalog: CommandCatalog, prefix: String?, enabled: Boolean, onFill: (String) -> Unit) {
    if (prefix == null || !enabled) return
    val matches = catalog.commands.filter { it.name.startsWith(prefix, ignoreCase = true) }.take(6)
    if (matches.isEmpty()) return
    LazyRow(
        Modifier.fillMaxWidth().padding(horizontal = 16.dp),
        horizontalArrangement = Arrangement.spacedBy(6.dp),
    ) {
        items(matches, key = { it.name }) { command ->
            SuggestionChip(onClick = { onFill("${command.name} ") }, label = { Text(command.name, maxLines = 1) })
        }
    }
}

@OptIn(ExperimentalMaterial3Api::class)
@Composable
internal fun CommandPaletteSheet(
    catalog: CommandCatalog,
    prefix: String?,
    canSend: Boolean,
    onFill: (String) -> Unit,
    onSend: (String) -> Unit,
    onDismiss: () -> Unit,
) {
    var query by rememberSaveable { mutableStateOf(prefix.orEmpty()) }
    var category by rememberSaveable { mutableStateOf<String?>(null) }
    val visible = remember(catalog.commands, query, category) { filterCommands(catalog.commands, query, category) }
    ModalBottomSheet(onDismissRequest = onDismiss, modifier = Modifier.imePadding()) {
        Column(
            Modifier.fillMaxWidth().padding(horizontal = 20.dp),
            verticalArrangement = Arrangement.spacedBy(8.dp),
        ) {
            Text("指令", style = MaterialTheme.typography.titleLarge)
            OutlinedTextField(query, { query = it }, Modifier.fillMaxWidth(), label = { Text("搜索指令或说明") }, singleLine = true)
            LazyRow(horizontalArrangement = Arrangement.spacedBy(7.dp)) {
                items(categories, key = { it.first ?: "all" }) { (id, label) ->
                    FilterChip(selected = id == category, onClick = { category = id }, label = { Text(label) })
                }
            }
            if (catalog.loading) LinearProgressIndicator(Modifier.fillMaxWidth())
            val error = catalog.error
            if (error != null) {
                Text(error, color = MaterialTheme.colorScheme.error, style = MaterialTheme.typography.bodySmall)
                TextButton(onClick = catalog.retry) { Text("重试") }
            } else if (!catalog.loading && visible.isEmpty()) {
                Text("没有匹配的指令", style = MaterialTheme.typography.bodySmall)
            }
        }
        LazyColumn(Modifier.fillMaxWidth().heightIn(max = 420.dp).padding(top = 4.dp, bottom = 14.dp)) {
            items(visible, key = { it.name }) { command ->
                Row(Modifier.fillMaxWidth().padding(end = 14.dp), verticalAlignment = Alignment.CenterVertically) {
                    Column(
                        Modifier.weight(1f).clickable(role = Role.Button, onClickLabel = "填入输入框") {
                            onFill("${command.name} ")
                        }.padding(horizontal = 20.dp, vertical = 9.dp),
                        verticalArrangement = Arrangement.spacedBy(4.dp),
                    ) {
                        Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(7.dp)) {
                            Text(command.name, Modifier.weight(1f, fill = false), style = MaterialTheme.typography.titleSmall,
                                fontFamily = FontFamily.Monospace, maxLines = 1, overflow = TextOverflow.Ellipsis)
                            SessionTag(command.source)
                        }
                        Text(command.description.ifBlank { "此指令未提供说明" }, style = MaterialTheme.typography.bodySmall,
                            color = MaterialTheme.colorScheme.onSurfaceVariant)
                        command.argumentHint?.takeIf(String::isNotBlank)?.let { hint ->
                            Text(hint, style = MaterialTheme.typography.labelSmall, color = MaterialTheme.colorScheme.onSurfaceVariant)
                        }
                    }
                    TextButton(enabled = canSend, onClick = { onSend(command.name) }) { Text("发送") }
                }
            }
        }
    }
}
