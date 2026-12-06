package com.androidagy.app.ui.dashboard

import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.imePadding
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.automirrored.rounded.ArrowBack
import androidx.compose.material.icons.rounded.KeyboardArrowDown
import androidx.compose.material3.Button
import androidx.compose.material3.DropdownMenu
import androidx.compose.material3.DropdownMenuItem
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
import androidx.compose.material3.TopAppBar
import androidx.compose.material3.TopAppBarDefaults
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import com.androidagy.app.data.protocol.ModelInfo
import com.androidagy.app.data.protocol.AttachmentRef
import com.androidagy.app.data.protocol.CommandInfo
import com.androidagy.app.data.protocol.ProjectInfo
import com.androidagy.app.data.protocol.SessionCreate
import com.androidagy.app.data.protocol.WorkspaceInfo
import com.androidagy.app.data.protocol.Wire
import com.androidagy.app.data.repository.SessionProjects
import com.androidagy.app.ui.attachments.AttachmentPicker
import com.androidagy.app.ui.attachments.AttachmentPreviews
import com.androidagy.app.ui.attachments.AttachmentUploader
import com.androidagy.app.ui.attachments.rememberAttachmentDraft
import com.androidagy.app.ui.session.CommandPaletteButton
import com.androidagy.app.ui.session.CommandPaletteSheet
import com.androidagy.app.ui.session.CommandSuggestions
import com.androidagy.app.ui.session.commandCatalog
import com.androidagy.app.ui.session.modeLabel
import com.androidagy.app.ui.session.slashPrefix
import kotlinx.coroutines.launch

private const val CustomWorkspace = "custom"
private const val HostWorkspace = "host"

private data class TaskOption(
    val id: String,
    val label: String,
    val detail: String? = null,
    val cwd: String? = null,
    val projectId: String? = null,
)

private val modeOptions = listOf(
    TaskOption("", "随桌面默认"),
    TaskOption("request-review", modeLabel("request-review"), "每次命令均需审批"),
    TaskOption("default", modeLabel("default"), "敏感操作前询问"),
    TaskOption("auto", modeLabel("auto"), "自动判断命令是否执行"),
    TaskOption("turbo", modeLabel("turbo"), "无限制自动执行所有命令"),
)

private val effortOptions = listOf(
    TaskOption("", "随模型默认"),
    TaskOption("low", "低"),
    TaskOption("medium", "中"),
    TaskOption("high", "高"),
    TaskOption("xhigh", "极高"),
)

@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun NewTaskScreen(
    workspaces: List<WorkspaceInfo>,
    models: List<ModelInfo>,
    projects: List<ProjectInfo>,
    initialWorkspace: String?,
    initialProjectName: String?,
    initialCwd: String?,
    initialProjectId: String?,
    defaultApprovalPolicy: String,
    loading: Boolean,
    error: String?,
    onBack: () -> Unit,
    onCreate: suspend (SessionCreate, String?, List<AttachmentRef>) -> Boolean,
    uploadAttachment: AttachmentUploader,
    loadCommands: suspend (String?) -> List<CommandInfo>,
    online: Boolean = true,
) {
    var title by rememberSaveable { mutableStateOf("") }
    var workspace by rememberSaveable(initialWorkspace) {
        mutableStateOf(initialWorkspace ?: HostWorkspace)
    }
    var customCwd by rememberSaveable { mutableStateOf("") }
    var model by rememberSaveable { mutableStateOf("") }
    var mode by rememberSaveable { mutableStateOf("") }
    var effort by rememberSaveable { mutableStateOf("") }
    var approval by rememberSaveable(defaultApprovalPolicy) {
        mutableStateOf(if (defaultApprovalPolicy == "auto") "auto" else "ask")
    }
    var prompt by rememberSaveable { mutableStateOf("") }
    var paletteOpen by rememberSaveable { mutableStateOf(false) }
    var submitting by remember { mutableStateOf(false) }
    val attachments = rememberAttachmentDraft()
    val context = LocalContext.current
    val scope = rememberCoroutineScope()

    val workspaceOptions = remember(workspaces, projects, initialWorkspace, initialProjectName, initialCwd, initialProjectId) {
        buildList {
            add(TaskOption(HostWorkspace, "无工作区（独立对话）"))
            val paths = workspaces.map { ProjectInfo(it.path, it.name, it.path, Wire.ACP) }
            SessionProjects.groups(paths + projects, emptyList()).forEach { group ->
                val path = group.workspacePath
                add(TaskOption(group.key, requireNotNull(group.project).name, path, path, group.projectIdForCreate))
            }
            if (initialWorkspace != null && none { it.id == initialWorkspace }) {
                add(TaskOption(initialWorkspace, initialProjectName ?: initialCwd ?: "所选项目",
                    initialCwd, initialCwd, initialProjectId))
            }
            add(TaskOption(CustomWorkspace, "自定义绝对路径"))
        }
    }
    val modelOptions = buildList {
        add(TaskOption("", "主机默认模型"))
        models.distinctBy(ModelInfo::id).forEach { model ->
            add(TaskOption(model.id, model.name, model.id.takeIf { it != model.name }))
        }
    }
    val selected = workspaceOptions.firstOrNull { it.id == workspace }
    val cwd = if (workspace == CustomWorkspace) customCwd.optional() else selected?.cwd
    val prefix = slashPrefix(prompt)
    val commands = commandCatalog(cwd.orEmpty(), online && (paletteOpen || prefix != null)) {
        loadCommands(cwd)
    }
    val canCreate = online && !submitting && !attachments.loading &&
        selected != null && (workspace != CustomWorkspace || cwd != null)

    fun submit(text: String) {
        if (!canCreate || submitting) return
        val request = SessionCreate(
            engine = null, title = title.optional(), cwd = cwd, model = model.optional(),
            projectId = selected?.projectId, mode = mode.optional(), effort = effort.optional(), approvalPolicy = approval,
        )
        submitting = true
        scope.launch {
            try {
                val uploaded = attachments.upload(context, uploadAttachment) ?: return@launch
                if (onCreate(request, text.takeIf(String::isNotBlank), uploaded)) attachments.clear(context)
            } finally {
                submitting = false
            }
        }
    }

    Scaffold(
        containerColor = MaterialTheme.colorScheme.background,
        topBar = {
            TopAppBar(
                title = { Text("新建对话") },
                navigationIcon = {
                    IconButton(onClick = onBack, enabled = !submitting) {
                        Icon(Icons.AutoMirrored.Rounded.ArrowBack, contentDescription = "返回")
                    }
                },
                colors = TopAppBarDefaults.topAppBarColors(containerColor = MaterialTheme.colorScheme.background),
            )
        },
    ) { insets ->
        Column(
            modifier = Modifier.fillMaxSize().padding(insets).imePadding()
                .verticalScroll(rememberScrollState()).padding(horizontal = 16.dp, vertical = 8.dp),
            verticalArrangement = Arrangement.spacedBy(12.dp),
        ) {
            if (loading) LinearProgressIndicator(Modifier.fillMaxWidth())
            error?.let { InlineError(it) }
            Surface(shape = RoundedCornerShape(16.dp), color = MaterialTheme.colorScheme.surfaceContainerLow) {
                Column(Modifier.fillMaxWidth().padding(14.dp), verticalArrangement = Arrangement.spacedBy(12.dp)) {
                    TaskPicker("项目 / 工作区", workspace, workspaceOptions, !submitting) { workspace = it }
                    if (workspace == CustomWorkspace) {
                        OutlinedTextField(
                            value = customCwd,
                            onValueChange = { customCwd = it },
                            label = { Text("主机工作目录") },
                            supportingText = { Text("输入主机上已有目录的绝对路径") },
                            modifier = Modifier.fillMaxWidth(),
                            singleLine = true,
                            shape = RoundedCornerShape(12.dp),
                            enabled = !submitting,
                        )
                    }
                    OutlinedTextField(
                        value = title,
                        onValueChange = { title = it },
                        label = { Text("对话标题（可选）") },
                        modifier = Modifier.fillMaxWidth(),
                        singleLine = true,
                        shape = RoundedCornerShape(12.dp),
                        enabled = !submitting,
                    )
                }
            }
            Surface(shape = RoundedCornerShape(16.dp), color = MaterialTheme.colorScheme.surfaceContainerLow) {
                Column(Modifier.fillMaxWidth().padding(14.dp), verticalArrangement = Arrangement.spacedBy(12.dp)) {
                    TaskPicker("模型", model, modelOptions, !submitting) { model = it }
                    TaskPicker("思考强度", effort, effortOptions, !submitting) { effort = it }
                    TaskPicker("执行模式", mode, modeOptions, !submitting) { mode = it }
                    Column(verticalArrangement = Arrangement.spacedBy(4.dp)) {
                        Text("工具审批策略", style = MaterialTheme.typography.labelMedium, color = MaterialTheme.colorScheme.onSurfaceVariant)
                        Row(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                            FilterChip(approval == "ask", { approval = "ask" }, { Text("弹窗审批") }, enabled = !submitting)
                            FilterChip(approval == "auto", { approval = "auto" }, { Text("自动放行") }, enabled = !submitting)
                        }
                    }
                }
            }
            Surface(shape = RoundedCornerShape(16.dp), color = MaterialTheme.colorScheme.surfaceContainerLow) {
                Column(Modifier.fillMaxWidth().padding(14.dp), verticalArrangement = Arrangement.spacedBy(8.dp)) {
                    OutlinedTextField(
                        value = prompt,
                        onValueChange = { prompt = it },
                        label = { Text("首条消息（可选）") },
                        placeholder = { Text("输入任务内容，或输入 / 选择指令") },
                        modifier = Modifier.fillMaxWidth(),
                        minLines = 3,
                        maxLines = 8,
                        shape = RoundedCornerShape(12.dp),
                        enabled = !submitting,
                    )
                    AttachmentPreviews(attachments, enabled = !submitting)
                    CommandSuggestions(commands, prefix, !submitting) { prompt = it }
                    Row(horizontalArrangement = Arrangement.spacedBy(4.dp), verticalAlignment = Alignment.CenterVertically) {
                        AttachmentPicker(attachments, enabled = !submitting)
                        CommandPaletteButton(online && !submitting) { paletteOpen = true }
                    }
                }
            }
            Button(
                onClick = { submit(prompt) },
                enabled = canCreate,
                shape = RoundedCornerShape(14.dp),
                modifier = Modifier.fillMaxWidth().heightIn(min = 48.dp),
            ) {
                Text(if (attachments.uploading) "正在上传附件…" else if (submitting) "正在创建…" else "开始对话")
            }
        }
    }
    if (paletteOpen) CommandPaletteSheet(
        catalog = commands,
        prefix = prefix,
        canSend = canCreate,
        onFill = { prompt = it; paletteOpen = false },
        onSend = { command -> paletteOpen = false; submit(command) },
        onDismiss = { paletteOpen = false },
    )
}

@Composable
private fun TaskPicker(label: String, selected: String, options: List<TaskOption>, enabled: Boolean, onPick: (String) -> Unit) {
    var expanded by remember { mutableStateOf(false) }
    val selectedLabel = options.firstOrNull { it.id == selected }?.label ?: selected
    Column(verticalArrangement = Arrangement.spacedBy(2.dp)) {
        Text(label, style = MaterialTheme.typography.labelLarge)
        Box(Modifier.fillMaxWidth()) {
            OutlinedButton(
                onClick = { expanded = true },
                enabled = enabled,
                modifier = Modifier.fillMaxWidth(),
                shape = RoundedCornerShape(12.dp),
            ) {
                Text(selectedLabel, modifier = Modifier.weight(1f), maxLines = 1, overflow = TextOverflow.Ellipsis)
                Icon(Icons.Rounded.KeyboardArrowDown, contentDescription = null)
            }
            DropdownMenu(expanded, { expanded = false }, modifier = Modifier.heightIn(max = 320.dp)) {
                options.forEach { option ->
                    DropdownMenuItem(
                        text = {
                            Column {
                                Text(option.label, maxLines = 1, overflow = TextOverflow.Ellipsis)
                                option.detail?.let {
                                    Text(it, style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant, maxLines = 2, overflow = TextOverflow.Ellipsis)
                                }
                            }
                        },
                        onClick = { expanded = false; onPick(option.id) },
                    )
                }
            }
        }
    }
}

private fun String.optional(): String? = trim().takeIf { it.isNotEmpty() }
