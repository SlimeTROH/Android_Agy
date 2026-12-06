package com.androidagy.app.ui.session

import androidx.compose.animation.core.RepeatMode
import androidx.compose.animation.core.animateFloat
import androidx.compose.animation.core.infiniteRepeatable
import androidx.compose.animation.core.rememberInfiniteTransition
import androidx.compose.animation.core.tween
import androidx.compose.foundation.BorderStroke
import androidx.compose.foundation.ScrollState
import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.consumeWindowInsets
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.imePadding
import androidx.compose.foundation.layout.navigationBarsPadding
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.itemsIndexed
import androidx.compose.foundation.lazy.rememberLazyListState
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.BasicTextField
import androidx.compose.foundation.verticalScroll
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.automirrored.rounded.ArrowBack
import androidx.compose.material.icons.automirrored.rounded.Send
import androidx.compose.material.icons.rounded.ArrowDownward
import androidx.compose.material.icons.rounded.AutoAwesome
import androidx.compose.material.icons.rounded.FolderOpen
import androidx.compose.material.icons.rounded.KeyboardArrowDown
import androidx.compose.material.icons.rounded.Refresh
import androidx.compose.material.icons.rounded.ScreenshotMonitor
import androidx.compose.material.icons.rounded.Speed
import androidx.compose.material.icons.rounded.StopCircle
import androidx.compose.material3.Button
import androidx.compose.material3.CircularProgressIndicator
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.FilledIconButton
import androidx.compose.material3.FilledTonalButton
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.IconButtonDefaults
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.ModalBottomSheet
import androidx.compose.material3.OutlinedButton
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.Scaffold
import androidx.compose.material3.SmallFloatingActionButton
import androidx.compose.material3.SnackbarHost
import androidx.compose.material3.SnackbarHostState
import androidx.compose.material3.Surface
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.material3.TopAppBar
import androidx.compose.material3.TopAppBarDefaults
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.derivedStateOf
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableFloatStateOf
import androidx.compose.runtime.mutableStateMapOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.rememberUpdatedState
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.runtime.snapshotFlow
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.alpha
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.SolidColor
import androidx.compose.ui.layout.onGloballyPositioned
import androidx.compose.ui.layout.positionInRoot
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.semantics.clearAndSetSemantics
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.zIndex
import com.androidagy.app.data.files.FileDownloadManager
import com.androidagy.app.data.protocol.AskQuestionAnswer
import com.androidagy.app.data.protocol.AttachmentRef
import com.androidagy.app.data.protocol.CommandInfo
import com.androidagy.app.data.protocol.FilesListResponse
import com.androidagy.app.data.protocol.HostScreenshotResponse
import com.androidagy.app.data.protocol.ModelInfo
import com.androidagy.app.data.protocol.QuotaSummary
import com.androidagy.app.data.protocol.SessionSummary
import com.androidagy.app.data.protocol.SessionUpdate
import com.androidagy.app.data.protocol.TimelineEvent
import com.androidagy.app.data.protocol.Wire
import com.androidagy.app.data.repository.approvalConversationName
import com.androidagy.app.data.repository.approvalDetails
import com.androidagy.app.ui.attachments.AttachmentPicker
import com.androidagy.app.ui.attachments.AttachmentPreviews
import com.androidagy.app.ui.attachments.AttachmentUploader
import com.androidagy.app.ui.attachments.rememberAttachmentDraft
import com.androidagy.app.ui.downloads.DownloadsButton
import com.androidagy.app.ui.preview.HostScreenshotDialog
import java.io.File
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.delay
import kotlinx.coroutines.flow.collect
import kotlinx.coroutines.launch
import kotlinx.serialization.json.JsonArray
import kotlinx.serialization.json.JsonNull
import kotlinx.serialization.json.JsonObject

private enum class SessionSheet { CONTROLS, MODEL, USAGE, FILES, TRANSFER }

@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun SessionScreen(
    hostId: String,
    session: SessionSummary?,
    timeline: List<TimelineEvent>,
    pendingPermissions: List<TimelineEvent>,
    requestedPermissionId: String?,
    connected: Boolean,
    silentReconnect: Boolean,
    busy: Boolean,
    loadingConfiguration: Boolean,
    loadingHistory: Boolean,
    historyVersion: Long,
    historyTruncated: Boolean,
    hasMoreHistory: Boolean,
    loadingOlderHistory: Boolean,
    onLoadOlderHistory: suspend () -> Boolean,
    error: String?,
    onBack: () -> Unit,
    onRetry: () -> Unit,
    onSend: suspend (String, List<AttachmentRef>) -> Boolean,
    uploadAttachment: AttachmentUploader,
    onCancel: () -> Unit,
    onPermissionDecision: (String, String, List<AskQuestionAnswer>?, String?) -> Unit,
    loadModels: suspend () -> List<ModelInfo>,
    loadDesktopQuota: suspend () -> QuotaSummary,
    onUpdateConfig: suspend (SessionUpdate) -> Unit,
    loadCommands: suspend () -> List<CommandInfo>,
    listFiles: suspend (String?) -> FilesListResponse,
    downloadManager: FileDownloadManager,
    onDownloads: () -> Unit,
    onCaptureScreenshot: suspend (Int) -> HostScreenshotResponse,
    stageFile: suspend (String) -> AttachmentRef,
    downloadFile: suspend (AttachmentRef, File, (Long, Long?) -> Unit) -> Unit,
    modifier: Modifier = Modifier,
) {
    var sheet by rememberSaveable(session?.id) { mutableStateOf<SessionSheet?>(null) }
    var screenshotOpen by rememberSaveable(hostId) { mutableStateOf(false) }
    var browserPath by rememberSaveable(session?.id) { mutableStateOf<String?>(null) }
    var filePath by rememberSaveable(session?.id) { mutableStateOf<String?>(null) }
    var fromBrowser by rememberSaveable(session?.id) { mutableStateOf(false) }
    var configuring by remember(session?.id) { mutableStateOf(false) }
    val scope = rememberCoroutineScope()
    val snackbar = remember { SnackbarHostState() }
    val canAct = connected && !busy && !configuring && session != null && session.status != Wire.DELETED
    val running = session?.status == Wire.RUNNING
    val canConfigure = canAct && !loadingConfiguration
    val canChangeMode = canConfigure && (!running || session?.engine == Wire.DESKTOP)
    val visibleTimeline = remember(timeline) { timeline.filter { it.isVisibleInTimeline() } }
    val pendingById = remember(pendingPermissions) {
        pendingPermissions.mapNotNull { event -> event.permissionId?.takeIf(String::isNotBlank)?.let { it to event } }.toMap()
    }
    val firstPending = pendingById.values.firstOrNull()
    var selectedPermissionId by rememberSaveable(session?.id, requestedPermissionId) { mutableStateOf(requestedPermissionId) }
    var dismissedPermission by rememberSaveable(session?.id) { mutableStateOf<String?>(null) }
    val pending = selectedPermissionId?.let(pendingById::get)
        ?: firstPending?.takeUnless { it.permissionId == dismissedPermission }
    val approvalVisible = pending != null
    val colors = MaterialTheme.colorScheme

    fun openPermission(id: String) {
        if (id in pendingById) selectedPermissionId = id
    }

    fun dismissApproval() {
        dismissedPermission = firstPending?.permissionId
        selectedPermissionId = null
    }

    fun openFile(path: String, browse: Boolean) {
        filePath = path
        fromBrowser = browse
        sheet = SessionSheet.TRANSFER
    }

    fun changeConfig(update: SessionUpdate, closeSheet: Boolean = false) {
        val allowed = if (update.mode != null) canChangeMode else canConfigure && !running
        if (!allowed || configuring) return
        configuring = true
        scope.launch {
            val failure = try {
                onUpdateConfig(update)
                if (closeSheet) sheet = null
                null
            } catch (cancelled: CancellationException) {
                throw cancelled
            } catch (error: Exception) {
                error.message?.takeIf(String::isNotBlank)?.let { "切换失败 · $it" } ?: "切换失败"
            } finally {
                configuring = false
            }
            if (failure != null) snackbar.showSnackbar(failure)
        }
    }

    val modelLabel = remember(session?.model, session?.modelName, session?.availableModels) {
        session?.modelName
            ?: session?.availableModels.orEmpty().firstOrNull { it.id == session?.model }?.name
            ?: session?.model?.takeIf(String::isNotBlank)
            ?: if (loadingConfiguration) "读取模型…" else "选择模型"
    }
    val effortText = session?.effort?.takeIf(String::isNotBlank)?.let { effortLabel(it) }
    val subtitleText = buildList {
        add(modelLabel)
        if (effortText != null) add("思考 $effortText")
        if (running) add("运行中")
    }.joinToString(" · ")

    Scaffold(
        modifier = modifier,
        containerColor = colors.background,
        snackbarHost = { SnackbarHost(snackbar) },
        topBar = {
            Column {
                TopAppBar(
                    colors = TopAppBarDefaults.topAppBarColors(containerColor = colors.background),
                    navigationIcon = {
                        IconButton(onClick = onBack) {
                            Icon(Icons.AutoMirrored.Rounded.ArrowBack, contentDescription = "返回")
                        }
                    },
                    title = {
                        Column(
                            modifier = Modifier
                                .fillMaxWidth()
                                .clickable(enabled = session != null && connected && session.status != Wire.DELETED) {
                                    sheet = SessionSheet.CONTROLS
                                },
                        ) {
                            Text(
                                session?.title?.takeIf(String::isNotBlank) ?: "对话",
                                style = MaterialTheme.typography.titleMedium,
                                maxLines = 1,
                                overflow = TextOverflow.Ellipsis,
                            )
                            if (session != null) {
                                Row(
                                    verticalAlignment = Alignment.CenterVertically,
                                    horizontalArrangement = Arrangement.spacedBy(3.dp),
                                ) {
                                    Icon(
                                        Icons.Rounded.AutoAwesome,
                                        contentDescription = null,
                                        tint = if (running) colors.tertiary else colors.primary,
                                        modifier = Modifier.size(12.dp),
                                    )
                                    Text(
                                        subtitleText,
                                        style = MaterialTheme.typography.labelSmall,
                                        color = if (running) colors.tertiary else colors.onSurfaceVariant,
                                        maxLines = 1,
                                        overflow = TextOverflow.Ellipsis,
                                    )
                                    Icon(
                                        Icons.Rounded.KeyboardArrowDown,
                                        contentDescription = "切换模型与思考强度",
                                        tint = colors.onSurfaceVariant,
                                        modifier = Modifier.size(14.dp),
                                    )
                                }
                            }
                        }
                    },
                    actions = {
                        DownloadsButton(onDownloads)
                        IconButton(enabled = connected, onClick = { screenshotOpen = true }) {
                            Icon(Icons.Rounded.ScreenshotMonitor, contentDescription = "PC 实时截图", tint = colors.onSurfaceVariant)
                        }
                        if (session != null) {
                            IconButton(
                                enabled = connected && !busy,
                                onClick = onRetry,
                            ) {
                                Icon(Icons.Rounded.Refresh, contentDescription = "刷新同步", tint = colors.onSurfaceVariant)
                            }
                            IconButton(
                                enabled = connected && session.status != Wire.DELETED,
                                onClick = { sheet = SessionSheet.FILES },
                            ) {
                                Icon(Icons.Rounded.FolderOpen, contentDescription = "工作区文件", tint = colors.onSurfaceVariant)
                            }
                            IconButton(onClick = { sheet = SessionSheet.USAGE }) {
                                Icon(Icons.Rounded.Speed, contentDescription = "性能与配额", tint = colors.onSurfaceVariant)
                            }
                        }
                        if (running) {
                            IconButton(enabled = canAct, onClick = onCancel) {
                                Icon(Icons.Rounded.StopCircle, contentDescription = "停止任务", tint = colors.error)
                            }
                        }
                    },
                )
                if (session != null) {
                    SessionUsageBar(session.usage) { sheet = SessionSheet.USAGE }
                } else {
                    HorizontalDivider(color = colors.outlineVariant, thickness = 0.5.dp)
                }
            }
        },
        bottomBar = {
            if (session != null) {
                PromptComposer(
                    sessionId = session.id,
                    canSend = canAct && (!running || session.engine == Wire.DESKTOP),
                    placeholderText = when {
                        !connected && !silentReconnect -> "主机离线，恢复后可发送"
                        session.status == Wire.DELETED -> "会话已删除"
                        running && session.engine == Wire.DESKTOP -> "任务运行中，可随时插队发消息…"
                        running -> "任务运行中…"
                        else -> "发消息，输入 / 查看指令"
                    },
                    onSend = onSend,
                    uploadAttachment = uploadAttachment,
                    loadCommands = loadCommands,
                    commandsEnabled = connected && !approvalVisible && sheet == null && session.status != Wire.DELETED,
                )
            }
        },
    ) { insets ->
        Column(Modifier.fillMaxSize().padding(insets).consumeWindowInsets(insets)) {
            if (!connected && !silentReconnect && session != null) {
                SessionNotice(text = "正在等待主机重新上线…")
            }
            if (error != null) {
                SessionNotice(text = error, isError = true, action = onRetry)
            }
            if (firstPending != null) {
                Surface(color = colors.tertiaryContainer, contentColor = colors.onTertiaryContainer) {
                    Row(
                        Modifier.fillMaxWidth().padding(start = 16.dp, end = 8.dp, top = 4.dp, bottom = 4.dp),
                        verticalAlignment = Alignment.CenterVertically,
                    ) {
                        val pendingLabel = if (firstPending.approvalDetails().isQuestion && pendingById.size == 1) {
                            "AI 正在等待你选择回复"
                        } else {
                            "${pendingById.size} 项工具调用待审批"
                        }
                        Text(pendingLabel, Modifier.weight(1f), style = MaterialTheme.typography.labelLarge)
                        TextButton(onClick = { firstPending.permissionId?.let(::openPermission) }) { Text("处理") }
                    }
                }
            }
            when {
                visibleTimeline.isNotEmpty() -> TimelineList(
                    sessionId = session?.id.orEmpty(),
                    sourceTimeline = visibleTimeline,
                    running = running,
                    connected = connected,
                    pendingPermissions = pendingById,
                    canAct = canAct,
                    onOpenPermission = ::openPermission,
                    onQuickPermissionDecision = { id, decision ->
                        if (canAct && id in pendingById) onPermissionDecision(id, decision, null, null)
                    },
                    historyVersion = historyVersion,
                    historyTruncated = historyTruncated,
                    hasMoreHistory = hasMoreHistory,
                    loadingOlderHistory = loadingOlderHistory,
                    onLoadOlderHistory = onLoadOlderHistory,
                    modifier = Modifier.weight(1f),
                ) { openFile(it, false) }
                loadingHistory && error == null -> Box(Modifier.weight(1f).fillMaxWidth(), Alignment.Center) {
                    Column(horizontalAlignment = Alignment.CenterHorizontally, verticalArrangement = Arrangement.spacedBy(12.dp)) {
                        CircularProgressIndicator()
                        Text("正在加载历史记录…", style = MaterialTheme.typography.bodyMedium)
                    }
                }
                else -> Box(Modifier.weight(1f).fillMaxWidth().padding(28.dp), Alignment.Center) {
                    Text(
                        when {
                            session == null && error != null -> "无法加载对话"
                            session == null -> "等待主机上线"
                            running -> "正在思考与执行…"
                            else -> "发送消息开始对话，点击顶部模型可随时切换模型与思考强度"
                        },
                        color = colors.onSurfaceVariant,
                        style = MaterialTheme.typography.bodyMedium,
                    )
                }
            }
        }
    }

    if (screenshotOpen) {
        HostScreenshotDialog(onCaptureScreenshot = onCaptureScreenshot, onDismiss = { screenshotOpen = false })
    } else if (pending != null) {
        val permissionId = requireNotNull(pending.permissionId)
        val conversation = approvalConversationName(session)
        if (pending.approvalDetails().isQuestion) {
            AskQuestionSheet(
                event = pending,
                conversation = conversation,
                enabled = canAct,
                error = error,
                onDismiss = ::dismissApproval,
                onSubmit = { answers -> onPermissionDecision(permissionId, Wire.ALLOW_ONCE, answers, null) },
                onCancel = { onPermissionDecision(permissionId, Wire.DENY, null, null) },
            )
        } else {
            PermissionSheet(
                event = pending,
                conversation = conversation,
                enabled = canAct,
                error = error,
                onDismiss = ::dismissApproval,
                onDecision = { decision, reason -> onPermissionDecision(permissionId, decision, null, reason) },
            )
        }
    } else if (session != null) {
        when (sheet) {
            SessionSheet.CONTROLS -> SessionControlsSheet(
                session = session,
                canConfigure = canConfigure && !running,
                canChangeMode = canChangeMode,
                busy = configuring || loadingConfiguration,
                onOpenModelPicker = { sheet = SessionSheet.MODEL },
                onSelectEffort = { changeConfig(SessionUpdate(effort = it)) },
                onSelectMode = { changeConfig(SessionUpdate(mode = it)) },
                onDismiss = { sheet = null },
            )
            SessionSheet.MODEL -> ModelPickerSheet(
                session = session,
                busy = configuring,
                loadModels = loadModels,
                onDismiss = { sheet = SessionSheet.CONTROLS },
                onSelect = { changeConfig(SessionUpdate(model = it), closeSheet = true) },
            )
            SessionSheet.USAGE -> UsageDetailsSheet(
                usage = session.usage,
                loadQuota = loadDesktopQuota.takeIf { connected },
                onDismiss = { sheet = null },
            )
            SessionSheet.FILES -> FileBrowserSheet(
                listFiles = listFiles,
                initialPath = browserPath,
                onPathChanged = { browserPath = it },
                onSelect = { openFile(it, true) },
                onDismiss = { sheet = null },
            )
            SessionSheet.TRANSFER -> filePath?.let { path ->
                FileTransferSheet(
                    hostId, session.id, path, downloadManager, stageFile, downloadFile,
                    onDownloads = {
                        sheet = null
                        filePath = null
                        onDownloads()
                    },
                ) {
                    sheet = if (fromBrowser) SessionSheet.FILES else null
                    filePath = null
                }
            }
            null -> Unit
        }
    }
}

@Composable
internal fun SessionTag(
    label: String,
    container: Color = MaterialTheme.colorScheme.surfaceContainerHigh,
    foreground: Color = MaterialTheme.colorScheme.onSurfaceVariant,
) {
    Surface(color = container, contentColor = foreground, shape = RoundedCornerShape(6.dp)) {
        Text(
            label,
            modifier = Modifier.padding(horizontal = 7.dp, vertical = 2.dp),
            maxLines = 1,
            overflow = TextOverflow.Ellipsis,
            style = MaterialTheme.typography.labelSmall,
        )
    }
}

internal fun timelineItemKeys(events: List<TimelineEvent>): List<String> {
    val occurrences = mutableMapOf<String, Int>()
    return events.asReversed().map { event ->
        val identity = when {
            event.localSendId != null -> "local:${event.localSendId}"
            event.toolCallId != null && (event.type == Wire.TOOL_CALL || event.type == Wire.TOOL_UPDATE) -> "tool:${event.toolCallId}"
            event.permissionId != null -> "permission:${event.type}:${event.permissionId}"
            event.stepIndex != null -> "step:${event.type}:${event.stepIndex}"
            else -> "time:${event.type}:${event.timestamp.orEmpty()}:${event.toolCallId.orEmpty()}"
        }
        val base = if (event.localSendId != null) identity else "${event.engine}:$identity"
        val occurrence = occurrences.getOrDefault(base, 0)
        occurrences[base] = occurrence + 1
        "$base:$occurrence"
    }.asReversed()
}

@Composable
private fun TimelineList(
    sessionId: String,
    sourceTimeline: List<TimelineEvent>,
    running: Boolean,
    connected: Boolean,
    pendingPermissions: Map<String, TimelineEvent>,
    canAct: Boolean,
    onOpenPermission: (String) -> Unit,
    onQuickPermissionDecision: (String, String) -> Unit,
    historyVersion: Long,
    historyTruncated: Boolean,
    hasMoreHistory: Boolean,
    loadingOlderHistory: Boolean,
    onLoadOlderHistory: suspend () -> Boolean,
    modifier: Modifier = Modifier,
    onFile: (String) -> Unit,
) {
    val listState = rememberLazyListState()
    val scope = rememberCoroutineScope()
    val timeline = remember(sourceTimeline, running) {
        consolidateTaskChecklists(reconcileToolCallStatuses(sourceTimeline, running))
    }
    var followsLatest by remember(sessionId) { mutableStateOf(true) }
    val nearLatest by remember {
        derivedStateOf { listState.firstVisibleItemIndex == 0 && listState.firstVisibleItemScrollOffset < 56 }
    }

    val itemKeys = remember(timeline) { timelineItemKeys(timeline) }
    val pendingStreamTargets = remember(timeline) {
        timeline.mapIndexedNotNull { idx, item ->
            if (item.type == Wire.TEXT_DELTA || item.type == Wire.THOUGHT_DELTA) {
                val body = item.bodyText()
                if (body.isNotEmpty()) itemKeys[idx] to body else null
            } else null
        }
    }
    // Rebuilt history is ready to read. Live events keep the same keys and grow
    // the revealed lengths until the next snapshot or history page replaces them.
    val revealedLengths = remember(sessionId, historyVersion) {
        mutableStateMapOf<String, Int>().apply {
            for ((key, body) in pendingStreamTargets) put(key, body.length)
        }
    }

    val hasUnrevealed = pendingStreamTargets.any { (key, body) ->
        (revealedLengths[key] ?: 0) < body.length
    }
    val showStreamingIndicator = running || hasUnrevealed
    val activeIndex = remember(timeline, running) { activeTaskChecklistIndex(timeline, running) }
    val activeKey = activeIndex?.let(itemKeys::get)
    val activeChecklist = remember(timeline, activeIndex) { activeIndex?.let { timeline[it].taskChecklist() } }
    val activeLazyIndex = activeIndex?.let { timeline.lastIndex - it + if (showStreamingIndicator) 1 else 0 }
    val expandedChecklists = remember(sessionId) { mutableStateMapOf<String, Boolean>() }
    val checklistScrollStates = remember(sessionId) { mutableMapOf<String, ScrollState>() }
    var viewportTopY by remember(sessionId) { mutableFloatStateOf(Float.NaN) }
    var inlineTopInRoot by remember(sessionId, activeKey) { mutableFloatStateOf(Float.NaN) }
    val pinned by remember(listState, activeKey, activeLazyIndex) {
        derivedStateOf {
            val visibleItems = listState.layoutInfo.visibleItemsInfo
            // The measured index stays valid while the streaming indicator is inserted or removed.
            val measuredIndex = visibleItems.firstOrNull { it.key == activeKey }?.index
            shouldPinTaskChecklist(
                activeLazyIndex = measuredIndex ?: activeLazyIndex,
                minVisibleIndex = visibleItems.minOfOrNull { it.index },
                maxVisibleIndex = visibleItems.maxOfOrNull { it.index },
                inlineTopY = (inlineTopInRoot - viewportTopY).takeIf(Float::isFinite),
            )
        }
    }

    fun toggleChecklist(key: String) {
        expandedChecklists[key] = !(expandedChecklists[key] ?: true)
    }

    LaunchedEffect(sessionId, historyVersion, pendingStreamTargets) {
        var keepGoing = true
        while (keepGoing) {
            keepGoing = false
            val unfinished = pendingStreamTargets.filter { (key, body) ->
                (revealedLengths[key] ?: 0) < body.length
            }
            if (unfinished.isEmpty()) break
            // Fast-complete any non-final backlog item if a newer live item has already arrived.
            for (i in 0 until unfinished.lastIndex) {
                val (oldKey, oldBody) = unfinished[i]
                revealedLengths[oldKey] = oldBody.length
            }
            val (activeKey, activeBody) = unfinished.last()
            val shown = revealedLengths[activeKey] ?: 0
            val target = activeBody.length
            if (shown < target) {
                val remaining = target - shown
                val step = when {
                    remaining > 360 -> (remaining / 10).coerceAtLeast(18)
                    remaining > 140 -> (remaining / 14).coerceAtLeast(7)
                    remaining > 45 -> (remaining / 16).coerceAtLeast(3)
                    remaining > 12 -> 2
                    else -> 1
                }
                var next = (shown + step).coerceAtMost(target)
                if (next < target && Character.isHighSurrogate(activeBody[next - 1])) {
                    next = (next + 1).coerceAtMost(target)
                }
                revealedLengths[activeKey] = next
                if (next < target) {
                    keepGoing = true
                    delay(16L)
                }
            }
        }
    }

    val latestTailLength = pendingStreamTargets.lastOrNull()?.let { (key, _) -> revealedLengths[key] ?: 0 } ?: 0
    val canLoadOlder = connected && hasMoreHistory && !loadingOlderHistory
    val loadOlderAvailable by rememberUpdatedState(canLoadOlder)
    val loadOlder by rememberUpdatedState(onLoadOlderHistory)
    LaunchedEffect(listState, sessionId) {
        snapshotFlow {
            val layout = listState.layoutInfo
            val lastVisible = layout.visibleItemsInfo.maxOfOrNull { it.index } ?: -1
            loadOlderAvailable && !nearLatest && lastVisible >= 0 && lastVisible >= layout.totalItemsCount - 3
        }.collect { nearOldest ->
            if (nearOldest) {
                followsLatest = false
                loadOlder()
            }
        }
    }

    LaunchedEffect(listState) {
        snapshotFlow { listState.isScrollInProgress }.collect { scrolling ->
            if (!scrolling) followsLatest = nearLatest
        }
    }
    LaunchedEffect(timeline.size, latestTailLength, running) {
        if (followsLatest && !listState.isScrollInProgress) listState.scrollToItem(0)
    }

    Box(modifier.fillMaxWidth().onGloballyPositioned { viewportTopY = it.positionInRoot().y }) {
        LazyColumn(
            modifier = Modifier.fillMaxSize(),
            state = listState,
            reverseLayout = true,
            contentPadding = PaddingValues(horizontal = 16.dp, vertical = 14.dp),
            verticalArrangement = Arrangement.spacedBy(12.dp),
        ) {
            if (showStreamingIndicator) {
                item(key = "live-streaming-indicator") {
                    LiveStreamingPill(isStreamingText = hasUnrevealed)
                }
            }
            itemsIndexed(
                timeline.asReversed(),
                key = { reversedIndex, _ -> itemKeys[timeline.lastIndex - reversedIndex] },
            ) { reversedIndex, event ->
                val key = itemKeys[timeline.lastIndex - reversedIndex]
                val checklist = remember(event) { event.taskChecklist() }
                if (checklist != null) {
                    val isActive = key == activeKey
                    val positionModifier = if (isActive) {
                        Modifier.onGloballyPositioned { inlineTopInRoot = it.positionInRoot().y }
                    } else Modifier
                    val visibility = if (isActive && pinned) {
                        Modifier.alpha(0f).clearAndSetSemantics { }
                    } else Modifier
                    TaskChecklistCard(
                        checklist = checklist,
                        expanded = expandedChecklists[key] ?: true,
                        onToggle = { toggleChecklist(key) },
                        modifier = positionModifier.then(visibility),
                        running = isActive && running,
                        scrollState = checklistScrollStates.getOrPut(key) { ScrollState(0) },
                    )
                } else {
                    val streamable = event.type == Wire.TEXT_DELTA || event.type == Wire.THOUGHT_DELTA
                    val shown = if (streamable) (revealedLengths[key] ?: 0) else null
                    val isActivelyRevealing = shown != null && shown < event.bodyText().length
                    TimelineEntry(
                        event, onFile, shown, isActivelyRevealing, event.permissionId?.let(pendingPermissions::get),
                        canAct, onOpenPermission, onQuickPermissionDecision,
                    )
                }
            }
            item(key = "history-pagination-header") {
                Box(Modifier.fillMaxWidth(), contentAlignment = Alignment.Center) {
                    when {
                        loadingOlderHistory -> Row(
                            Modifier.padding(vertical = 8.dp),
                            horizontalArrangement = Arrangement.spacedBy(8.dp),
                            verticalAlignment = Alignment.CenterVertically,
                        ) {
                            CircularProgressIndicator(Modifier.size(16.dp), strokeWidth = 2.dp)
                            Text("正在加载更早记录…", style = MaterialTheme.typography.bodySmall)
                        }
                        hasMoreHistory -> TextButton(enabled = canLoadOlder, onClick = {
                            followsLatest = false
                            scope.launch { loadOlder() }
                        }) { Text("向上滚动或点击加载更早记录") }
                        else -> Text(
                            if (historyTruncated) "主机未提供更早记录" else "— 已加载全部历史记录 —",
                            color = MaterialTheme.colorScheme.onSurfaceVariant,
                            style = MaterialTheme.typography.bodySmall,
                        )
                    }
                }
            }
        }
        if (pinned && activeChecklist != null && activeKey != null) {
            TaskChecklistCard(
                checklist = activeChecklist,
                expanded = expandedChecklists[activeKey] ?: true,
                onToggle = { toggleChecklist(activeKey) },
                modifier = Modifier.align(Alignment.TopCenter).zIndex(1f).padding(horizontal = 16.dp),
                running = running,
                scrollState = checklistScrollStates.getOrPut(activeKey) { ScrollState(0) },
            )
        }
        if (!nearLatest) {
            SmallFloatingActionButton(
                onClick = {
                    followsLatest = true
                    scope.launch { listState.scrollToItem(0) }
                },
                shape = CircleShape,
                containerColor = MaterialTheme.colorScheme.surfaceContainerHigh,
                contentColor = MaterialTheme.colorScheme.onSurface,
                modifier = Modifier.align(Alignment.BottomEnd).padding(14.dp),
            ) {
                Icon(Icons.Rounded.ArrowDownward, contentDescription = "回到最新", modifier = Modifier.size(18.dp))
            }
        }
    }
}

@Composable
private fun LiveStreamingPill(isStreamingText: Boolean) {
    val colors = MaterialTheme.colorScheme
    val transition = rememberInfiniteTransition(label = "live-pulse")
    val pulseAlpha by transition.animateFloat(
        initialValue = 0.35f,
        targetValue = 1.0f,
        animationSpec = infiniteRepeatable(
            animation = tween(durationMillis = 750),
            repeatMode = RepeatMode.Reverse,
        ),
        label = "pulse-alpha",
    )
    Row(
        modifier = Modifier.padding(top = 2.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(7.dp),
    ) {
        Box(
            modifier = Modifier
                .size(7.dp)
                .alpha(pulseAlpha)
                .clip(CircleShape)
                .background(if (isStreamingText) colors.primary else colors.tertiary),
        )
        Text(
            text = if (isStreamingText) "实时输出中…" else "实时同步中 · 思考或调用工具…",
            style = MaterialTheme.typography.labelSmall,
            color = colors.onSurfaceVariant,
        )
    }
}

@Composable
private fun SessionNotice(text: String, isError: Boolean = false, action: (() -> Unit)? = null) {
    val colors = MaterialTheme.colorScheme
    Surface(
        color = if (isError) colors.errorContainer else colors.surfaceContainer,
        contentColor = if (isError) colors.onErrorContainer else colors.onSurfaceVariant,
    ) {
        Row(
            Modifier.fillMaxWidth().padding(horizontal = 16.dp, vertical = 7.dp),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            Text(text, Modifier.weight(1f), style = MaterialTheme.typography.bodySmall)
            if (action != null) TextButton(onClick = action) { Text("重试") }
        }
    }
}

@Composable
private fun PromptComposer(
    sessionId: String,
    canSend: Boolean,
    placeholderText: String,
    onSend: suspend (String, List<AttachmentRef>) -> Boolean,
    uploadAttachment: AttachmentUploader,
    loadCommands: suspend () -> List<CommandInfo>,
    commandsEnabled: Boolean,
) {
    var draft by rememberSaveable(sessionId) { mutableStateOf("") }
    var paletteOpen by rememberSaveable(sessionId) { mutableStateOf(false) }
    var submitting by remember(sessionId) { mutableStateOf(false) }
    val attachments = rememberAttachmentDraft(sessionId)
    val context = LocalContext.current
    val scope = rememberCoroutineScope()
    val prefix = slashPrefix(draft)
    val commands = commandCatalog(sessionId, commandsEnabled && (paletteOpen || prefix != null), loadCommands)
    val colors = MaterialTheme.colorScheme
    val readyToSend = canSend && !submitting && !attachments.loading && (draft.isNotBlank() || attachments.files.isNotEmpty())

    fun send(text: String, includeDraft: Boolean) {
        if (!canSend || submitting) return
        submitting = true
        scope.launch {
            try {
                val uploaded = if (includeDraft) attachments.upload(context, uploadAttachment) ?: return@launch else emptyList()
                if (onSend(text, uploaded) && includeDraft) {
                    if (draft == text) draft = ""
                    attachments.clear(context)
                }
            } finally {
                submitting = false
            }
        }
    }

    Surface(color = colors.background) {
        Column(
            Modifier
                .fillMaxWidth()
                .navigationBarsPadding()
                .imePadding()
                .padding(horizontal = 12.dp, vertical = 8.dp),
            verticalArrangement = Arrangement.spacedBy(6.dp),
        ) {
            AttachmentPreviews(attachments, enabled = !submitting, modifier = Modifier.padding(horizontal = 4.dp))
            CommandSuggestions(commands, prefix, commandsEnabled && !submitting) { draft = it }

            Surface(
                shape = RoundedCornerShape(24.dp),
                color = colors.surfaceContainerLow,
                border = BorderStroke(0.8.dp, colors.outlineVariant),
                modifier = Modifier.fillMaxWidth(),
            ) {
                Row(
                    Modifier
                        .fillMaxWidth()
                        .padding(start = 4.dp, end = 6.dp, top = 4.dp, bottom = 4.dp),
                    verticalAlignment = Alignment.Bottom,
                ) {
                    AttachmentPicker(attachments, enabled = !submitting)
                    CommandPaletteButton(commandsEnabled && !submitting) { paletteOpen = true }
                    Box(
                        Modifier
                            .weight(1f)
                            .heightIn(min = 48.dp, max = 132.dp)
                            .padding(horizontal = 4.dp, vertical = 12.dp),
                        contentAlignment = Alignment.CenterStart,
                    ) {
                        if (draft.isEmpty()) {
                            Text(
                                placeholderText,
                                style = MaterialTheme.typography.bodyMedium,
                                color = colors.onSurfaceVariant,
                                maxLines = 1,
                                overflow = TextOverflow.Ellipsis,
                            )
                        }
                        BasicTextField(
                            value = draft,
                            onValueChange = { draft = it },
                            enabled = !submitting,
                            textStyle = MaterialTheme.typography.bodyMedium.copy(color = colors.onSurface),
                            cursorBrush = SolidColor(colors.primary),
                            maxLines = 5,
                            modifier = Modifier.fillMaxWidth(),
                        )
                    }
                    FilledIconButton(
                        onClick = { send(draft, includeDraft = true) },
                        enabled = readyToSend,
                        shape = CircleShape,
                        colors = IconButtonDefaults.filledIconButtonColors(
                            containerColor = colors.primary,
                            contentColor = colors.onPrimary,
                            disabledContainerColor = colors.surfaceContainerHigh,
                            disabledContentColor = colors.onSurfaceVariant.copy(alpha = 0.5f),
                        ),
                        modifier = Modifier.padding(bottom = 6.dp).size(36.dp),
                    ) {
                        if (submitting || attachments.uploading) {
                            CircularProgressIndicator(Modifier.size(16.dp), strokeWidth = 2.dp, color = colors.onPrimary)
                        } else {
                            Icon(Icons.AutoMirrored.Rounded.Send, contentDescription = "发送", modifier = Modifier.size(18.dp))
                        }
                    }
                }
            }
        }
    }

    if (paletteOpen && commandsEnabled) CommandPaletteSheet(
        catalog = commands,
        prefix = prefix,
        canSend = canSend && !submitting,
        onFill = { draft = it; paletteOpen = false },
        onSend = { command -> paletteOpen = false; send(command, includeDraft = false) },
        onDismiss = { paletteOpen = false },
    )
}

@OptIn(ExperimentalMaterial3Api::class)
@Composable
private fun PermissionSheet(
    event: TimelineEvent,
    conversation: String,
    enabled: Boolean,
    error: String?,
    onDismiss: () -> Unit,
    onDecision: (String, String?) -> Unit,
) {
    val request = event.data as? JsonObject
    val interactionKind = request.string("interactionKind")
    val desktop = event.engine == Wire.DESKTOP
    val details = remember(event) { event.approvalDetails() }
    var denyReason by rememberSaveable(event.permissionId) { mutableStateOf("") }
    val tool = request?.get("toolCall") as? JsonObject
    val options = request?.get("options") as? JsonArray
    val rawInput = tool?.get("rawInput")?.takeUnless { it == JsonNull }
    val diffBlocks = (tool?.get("content") as? JsonArray).orEmpty().mapNotNull { part ->
        val block = part as? JsonObject
        if (block.string("type") == "diff") readDiff(null, block) else null
    }
    val supportsAllow = details.canAllowOnce
    val supportsSession = if (desktop) {
        options == null || options.any { (it as? JsonObject).string("kind") == Wire.ALLOW_SESSION }
    } else {
        rawInput != null && (tool.string("name") != null || tool.string("kind") != null)
    }

    ModalBottomSheet(onDismissRequest = onDismiss) {
        Column(
            Modifier.fillMaxWidth().imePadding().verticalScroll(rememberScrollState())
                .padding(start = 20.dp, end = 20.dp, bottom = 20.dp),
            verticalArrangement = Arrangement.spacedBy(12.dp),
        ) {
            Text(details.heading, style = MaterialTheme.typography.headlineSmall)
            Text("对话：$conversation", style = MaterialTheme.typography.labelLarge)
            details.description?.let { Text(it, style = MaterialTheme.typography.titleMedium) }
            details.action?.let { Text("操作：$it", style = MaterialTheme.typography.bodyMedium) }
            details.command?.let { CodePanel("命令", it) }
            details.cwd?.let { CodePanel("工作目录", it) }
            if (details.bypassSandbox == true) {
                Text("此命令请求绕过沙箱", color = MaterialTheme.colorScheme.error)
            }
            details.path?.let { CodePanel("文件路径", it) }
            details.target?.takeUnless { it == details.command || it == details.path }?.let { CodePanel("访问目标", it) }
            if (details.command == null && details.path == null && details.target == null) {
                if (details.summary != details.description) Text(details.summary, style = MaterialTheme.typography.bodyMedium)
                details.arguments?.let { CodePanel("参数", it.displayText()) }
            }
            diffBlocks.forEach { DiffPanel(it) }
            if (error != null) Text(error, color = MaterialTheme.colorScheme.error, style = MaterialTheme.typography.bodySmall)
            if (!desktop && supportsSession) {
                Text(
                    "本会话自动放行适用于参数完全相同的工具操作。",
                    style = MaterialTheme.typography.bodySmall,
                    color = MaterialTheme.colorScheme.onSurfaceVariant,
                )
            }
            Button(
                onClick = { onDecision(Wire.ALLOW_ONCE, null) },
                enabled = enabled && supportsAllow,
                modifier = Modifier.fillMaxWidth(),
            ) { Text("允许一次") }
            FilledTonalButton(
                onClick = { onDecision(Wire.ALLOW_SESSION, null) },
                enabled = enabled && supportsAllow && supportsSession,
                modifier = Modifier.fillMaxWidth(),
            ) { Text(if (desktop) "本会话允许" else "本会话自动放行") }
            if (interactionKind == "permission") {
                OutlinedTextField(
                    value = denyReason,
                    onValueChange = { denyReason = it },
                    label = { Text("拒绝原因（可选）") },
                    enabled = enabled,
                    modifier = Modifier.fillMaxWidth(),
                )
            }
            OutlinedButton(
                onClick = { onDecision(Wire.DENY, denyReason.takeIf(String::isNotBlank)) },
                enabled = enabled && details.canDeny,
                modifier = Modifier.fillMaxWidth(),
            ) { Text("拒绝", color = if (enabled) MaterialTheme.colorScheme.error else Color.Unspecified) }
        }
    }
}

internal fun String?.statusLabel() = when (this) {
    null, "" -> "已更新"
    Wire.RUNNING, "in_progress" -> "运行中"
    Wire.IDLE -> "空闲"
    "pending" -> "待执行"
    "done", "completed", "success" -> "完成"
    Wire.DELETED -> "已删除"
    Wire.FAILED, "failed" -> "失败"
    "canceled", "cancelled" -> "已停止"
    else -> this
}
