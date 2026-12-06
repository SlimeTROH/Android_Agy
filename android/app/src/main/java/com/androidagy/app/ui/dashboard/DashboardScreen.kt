package com.androidagy.app.ui.dashboard

import androidx.compose.animation.AnimatedVisibility
import androidx.compose.foundation.Canvas
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.LazyRow
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.rounded.Add
import androidx.compose.material.icons.rounded.ChatBubble
import androidx.compose.material.icons.rounded.ChatBubbleOutline
import androidx.compose.material.icons.rounded.CheckCircle
import androidx.compose.material.icons.rounded.ChevronRight
import androidx.compose.material.icons.rounded.Close
import androidx.compose.material.icons.rounded.Computer
import androidx.compose.material.icons.rounded.Dns
import androidx.compose.material.icons.rounded.Edit
import androidx.compose.material.icons.rounded.Folder
import androidx.compose.material.icons.rounded.FolderOpen
import androidx.compose.material.icons.rounded.KeyboardArrowDown
import androidx.compose.material.icons.rounded.Lock
import androidx.compose.material.icons.rounded.MoreVert
import androidx.compose.material.icons.rounded.NotificationsActive
import androidx.compose.material.icons.rounded.PlayArrow
import androidx.compose.material.icons.rounded.QrCodeScanner
import androidx.compose.material.icons.rounded.Search
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.DropdownMenu
import androidx.compose.material3.DropdownMenuItem
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.FilterChip
import androidx.compose.material3.FilterChipDefaults
import androidx.compose.material3.FloatingActionButton
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.ModalBottomSheet
import androidx.compose.material3.NavigationBar
import androidx.compose.material3.NavigationBarItem
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.OutlinedTextFieldDefaults
import androidx.compose.material3.Scaffold
import androidx.compose.material3.Surface
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.material3.TopAppBar
import androidx.compose.material3.TopAppBarDefaults
import androidx.compose.material3.pulltorefresh.PullToRefreshBox
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.vector.ImageVector
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import com.androidagy.app.data.protocol.HostStatus
import com.androidagy.app.data.protocol.ProjectInfo
import com.androidagy.app.data.protocol.QuotaSummary
import com.androidagy.app.data.protocol.SessionSummary
import com.androidagy.app.data.protocol.UsageDisplay
import com.androidagy.app.data.repository.HostChoice
import com.androidagy.app.data.repository.ProjectGroup
import com.androidagy.app.data.repository.ProjectKey
import com.androidagy.app.data.repository.SessionProjects
import com.androidagy.app.ui.downloads.DownloadsButton
import com.androidagy.app.ui.settings.HostSettingsBody
import com.androidagy.app.ui.settings.ThemeChoice
import java.time.Duration
import java.time.Instant
import java.time.ZoneId
import java.time.format.DateTimeFormatter

private enum class HomeTab(val label: String, val selectedIcon: ImageVector, val unselectedIcon: ImageVector) {
    Chats("对话", Icons.Rounded.ChatBubble, Icons.Rounded.ChatBubbleOutline),
    Projects("项目", Icons.Rounded.Folder, Icons.Rounded.FolderOpen),
    Host("主机", Icons.Rounded.Dns, Icons.Rounded.Dns),
}

@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun DashboardScreen(
    hosts: List<HostChoice>,
    selectedHostId: String?,
    online: Boolean,
    silentReconnect: Boolean,
    host: HostStatus?,
    sessions: List<SessionSummary>,
    projects: List<ProjectInfo>,
    pendingCount: Int,
    downloadCount: Int,
    firstPendingSessionId: String?,
    refreshing: Boolean,
    error: String?,
    backgroundEnabled: Boolean,
    theme: ThemeChoice,
    notificationAllowed: Boolean,
    diagnosticMessage: String?,
    onHostSelected: (String) -> Unit,
    onRemoveHost: (String) -> Unit,
    onPair: () -> Unit,
    onDownloads: () -> Unit,
    onRefresh: () -> Unit,
    onSession: (String) -> Unit,
    onNewTask: (ProjectGroup?) -> Unit,
    onRename: (String, String) -> Unit,
    onArchive: (String, Boolean) -> Unit,
    onDelete: (String) -> Unit,
    onBackground: (Boolean) -> Unit,
    onTheme: (ThemeChoice) -> Unit,
    onRequestNotifications: () -> Unit,
    onTestAlert: () -> Unit,
    onRefreshDiagnostics: (() -> Unit)? = null,
    loadQuota: (suspend () -> QuotaSummary)? = null,
    onOpenPending: (() -> Unit)? = null,
) {
    var tab by rememberSaveable { mutableStateOf(HomeTab.Chats) }
    var runningOnly by rememberSaveable { mutableStateOf(false) }
    var searchOpen by rememberSaveable { mutableStateOf(false) }
    var search by rememberSaveable(selectedHostId) { mutableStateOf("") }
    var projectKey by rememberSaveable(selectedHostId) { mutableStateOf<String?>(null) }
    var hostSheetOpen by remember { mutableStateOf(false) }
    var rename by remember(selectedHostId) { mutableStateOf<SessionSummary?>(null) }
    var delete by remember(selectedHostId) { mutableStateOf<SessionSummary?>(null) }

    val selected = hosts.firstOrNull { it.id == selectedHostId }
    val indicatedOnline = online || silentReconnect && host?.host?.online == true
    val activeSessions = remember(sessions) { sessions.filterNot { it.status == "deleted" } }
    val projectGroups = remember(projects, activeSessions) { SessionProjects.groups(projects, activeSessions) }
    val namedProjects = remember(projectGroups) { projectGroups.filter { it.project != null } }
    val ungroupedGroup = remember(projectGroups) { projectGroups.firstOrNull { it.key == SessionProjects.UNGROUPED_KEY } }
    val selectedProject = projectGroups.firstOrNull { it.key == projectKey && it.project != null }
    val ungrouped = projectKey == SessionProjects.UNGROUPED_KEY
    val allProjects = selectedProject == null && !ungrouped

    val projectNames = remember(projectGroups) {
        buildMap {
            for (group in projectGroups) {
                val name = group.project?.name ?: continue
                for (project in group.projects) put(ProjectKey(project.engine, project.id), name)
            }
        }
    }

    val scopedSessions = when {
        ungrouped -> ungroupedGroup?.sessions.orEmpty()
        selectedProject != null -> selectedProject.sessions
        else -> activeSessions
    }
    val query = search.trim()
    val filteredSessions = remember(scopedSessions, runningOnly, query, projectNames) {
        scopedSessions.filter { s ->
            (!runningOnly || s.status == "running") &&
                (query.isEmpty() || listOf(
                    s.displayTitle(),
                    s.projectName,
                    s.modelName,
                    s.model,
                    s.cwd,
                    projectNames[SessionProjects.projectKey(s)],
                ).any { it?.contains(query, ignoreCase = true) == true })
        }
    }

    val colors = MaterialTheme.colorScheme
    val openPending = onOpenPending ?: firstPendingSessionId?.let { id -> { onSession(id) } }

    Scaffold(
        containerColor = colors.background,
        topBar = {
            when (tab) {
                HomeTab.Chats -> TopAppBar(
                    colors = TopAppBarDefaults.topAppBarColors(containerColor = colors.background),
                    title = {
                        Row(
                            verticalAlignment = Alignment.CenterVertically,
                            horizontalArrangement = Arrangement.spacedBy(8.dp),
                        ) {
                            Text(
                                selectedProject?.project?.name ?: if (ungrouped) "未分组" else "对话",
                                style = MaterialTheme.typography.titleLarge,
                                maxLines = 1,
                                overflow = TextOverflow.Ellipsis,
                            )
                            HostStatusPill(
                                host = selected,
                                online = indicatedOnline,
                                onClick = { hostSheetOpen = true },
                            )
                        }
                    },
                    actions = {
                        DownloadsButton(onDownloads, downloadCount)
                        IconButton(onClick = {
                            searchOpen = !searchOpen
                            if (!searchOpen) search = ""
                        }) {
                            Icon(
                                if (searchOpen) Icons.Rounded.Close else Icons.Rounded.Search,
                                contentDescription = "搜索",
                                tint = if (searchOpen) colors.primary else colors.onSurfaceVariant,
                            )
                        }
                        IconButton(onClick = { runningOnly = !runningOnly }) {
                            Icon(
                                Icons.Rounded.PlayArrow,
                                contentDescription = "仅看运行中",
                                tint = if (runningOnly) colors.tertiary else colors.onSurfaceVariant,
                            )
                        }
                    },
                )
                HomeTab.Projects -> TopAppBar(
                    colors = TopAppBarDefaults.topAppBarColors(containerColor = colors.background),
                    title = {
                        Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                            Text("项目", style = MaterialTheme.typography.titleLarge)
                            Text(
                                "${namedProjects.size}",
                                style = MaterialTheme.typography.labelMedium,
                                color = colors.onSurfaceVariant,
                            )
                        }
                    },
                    actions = {
                        DownloadsButton(onDownloads, downloadCount)
                        if (selected != null && online) {
                            IconButton(onClick = { onNewTask(null) }) {
                                Icon(Icons.Rounded.Add, contentDescription = "新建对话")
                            }
                        }
                    },
                )
                HomeTab.Host -> TopAppBar(
                    colors = TopAppBarDefaults.topAppBarColors(containerColor = colors.background),
                    title = { Text("主机与设置", style = MaterialTheme.typography.titleLarge) },
                    actions = {
                        DownloadsButton(onDownloads, downloadCount)
                        IconButton(onClick = onPair) {
                            Icon(Icons.Rounded.QrCodeScanner, contentDescription = "扫码配对", tint = colors.primary)
                        }
                    },
                )
            }
        },
        floatingActionButton = {
            if (tab == HomeTab.Chats && selected != null && online) {
                FloatingActionButton(
                    onClick = { onNewTask(selectedProject) },
                    shape = RoundedCornerShape(16.dp),
                    containerColor = colors.primary,
                    contentColor = colors.onPrimary,
                ) {
                    Icon(Icons.Rounded.Edit, contentDescription = "新建对话")
                }
            }
        },
        bottomBar = {
            Column {
                HorizontalDivider(color = colors.outlineVariant, thickness = 0.5.dp)
                NavigationBar(
                    containerColor = colors.surfaceContainerLow,
                    tonalElevation = 0.dp,
                ) {
                    HomeTab.entries.forEach { item ->
                        val isSelected = tab == item
                        NavigationBarItem(
                            selected = isSelected,
                            onClick = { tab = item },
                            icon = {
                                Icon(
                                    if (isSelected) item.selectedIcon else item.unselectedIcon,
                                    contentDescription = item.label,
                                )
                            },
                            label = { Text(item.label, style = MaterialTheme.typography.labelSmall) },
                        )
                    }
                }
            }
        },
    ) { insets ->
        when (tab) {
            HomeTab.Chats -> PullToRefreshBox(
                isRefreshing = refreshing,
                onRefresh = onRefresh,
                modifier = Modifier.fillMaxSize().padding(insets),
            ) {
                LazyColumn(
                    modifier = Modifier.fillMaxSize(),
                    contentPadding = PaddingValues(start = 14.dp, end = 14.dp, top = 2.dp, bottom = 92.dp),
                    verticalArrangement = Arrangement.spacedBy(8.dp),
                ) {
                    item("search-bar") {
                        AnimatedVisibility(visible = searchOpen) {
                            OutlinedTextField(
                                value = search,
                                onValueChange = { search = it },
                                placeholder = { Text("搜索对话标题、项目或模型", style = MaterialTheme.typography.bodyMedium) },
                                leadingIcon = { Icon(Icons.Rounded.Search, contentDescription = null, modifier = Modifier.size(18.dp)) },
                                trailingIcon = if (search.isNotEmpty()) {
                                    { IconButton(onClick = { search = "" }) { Icon(Icons.Rounded.Close, contentDescription = "清除", modifier = Modifier.size(18.dp)) } }
                                } else null,
                                singleLine = true,
                                shape = RoundedCornerShape(14.dp),
                                colors = OutlinedTextFieldDefaults.colors(
                                    unfocusedContainerColor = colors.surfaceContainerLow,
                                    focusedContainerColor = colors.surfaceContainerLow,
                                    unfocusedBorderColor = colors.outlineVariant,
                                ),
                                modifier = Modifier.fillMaxWidth().padding(bottom = 4.dp),
                            )
                        }
                    }

                    if (pendingCount > 0) {
                        item("pending") {
                            PendingBanner(pendingCount, openPending)
                        }
                    }

                    error?.let { message ->
                        item("error") { InlineError(message) }
                    }

                    // Slim single-line horizontal project filter strip
                    if (selected != null && (namedProjects.isNotEmpty() || ungroupedGroup != null)) {
                        item("project-strip") {
                            LazyRow(
                                horizontalArrangement = Arrangement.spacedBy(6.dp),
                                contentPadding = PaddingValues(vertical = 2.dp),
                            ) {
                                item("all") {
                                    CompactProjectChip("全部", activeSessions.size, allProjects) { projectKey = null }
                                }
                                items(namedProjects, key = { it.key }) { group ->
                                    CompactProjectChip(
                                        name = requireNotNull(group.project).name,
                                        count = group.sessions.size,
                                        selected = selectedProject?.key == group.key,
                                    ) { projectKey = group.key }
                                }
                                if (ungroupedGroup != null && ungroupedGroup.sessions.isNotEmpty()) {
                                    item("ungrouped") {
                                        CompactProjectChip("未分组", ungroupedGroup.sessions.size, ungrouped) {
                                            projectKey = SessionProjects.UNGROUPED_KEY
                                        }
                                    }
                                }
                            }
                        }
                    }

                    if (filteredSessions.isEmpty()) {
                        item("empty") {
                            EmptyStateCard(
                                title = when {
                                    refreshing -> "正在同步对话…"
                                    selected == null -> "尚未连接电脑主机"
                                    silentReconnect -> "正在获取对话…"
                                    !online -> "电脑主机当前离线"
                                    runningOnly -> "当前没有运行中的任务"
                                    query.isNotEmpty() -> "未找到匹配的对话"
                                    else -> "还没有对话"
                                },
                                subtitle = when {
                                    selected == null -> "前往「主机」页扫码配对电脑端 Antigravity"
                                    silentReconnect -> "已保存的对话会自动同步"
                                    !online -> "确认电脑已打开 Antigravity（插件会自动连线）"
                                    else -> "点击右下角按钮立即发起新对话"
                                },
                            )
                        }
                    } else {
                        // Ultra-slim grouped list container (2-line rows ~56dp each!)
                        item("session-list-card") {
                            Surface(
                                shape = RoundedCornerShape(16.dp),
                                color = colors.surfaceContainerLow,
                                modifier = Modifier.fillMaxWidth(),
                            ) {
                                Column(Modifier.fillMaxWidth()) {
                                    filteredSessions.forEachIndexed { index, session ->
                                        if (index > 0) {
                                            HorizontalDivider(
                                                color = colors.outlineVariant,
                                                thickness = 0.5.dp,
                                                modifier = Modifier.padding(start = 30.dp),
                                            )
                                        }
                                        val pName = if (allProjects) {
                                            projectNames[SessionProjects.projectKey(session)] ?: session.projectName
                                        } else null
                                        CompactSessionRow(
                                            session = session,
                                            online = online,
                                            projectLabel = pName,
                                            onOpen = { onSession(session.id) },
                                            onRename = { rename = session },
                                            onArchive = { onArchive(session.id, !session.archived) },
                                            onDelete = { delete = session },
                                        )
                                    }
                                }
                            }
                        }
                    }
                }
            }

            HomeTab.Projects -> PullToRefreshBox(
                isRefreshing = refreshing,
                onRefresh = onRefresh,
                modifier = Modifier.fillMaxSize().padding(insets),
            ) {
                LazyColumn(
                    modifier = Modifier.fillMaxSize(),
                    contentPadding = PaddingValues(start = 14.dp, end = 14.dp, top = 4.dp, bottom = 32.dp),
                    verticalArrangement = Arrangement.spacedBy(10.dp),
                ) {
                    if (namedProjects.isEmpty() && (ungroupedGroup == null || ungroupedGroup.sessions.isEmpty())) {
                        item("empty-projects") {
                            EmptyStateCard(
                                title = when {
                                    silentReconnect -> "正在获取工作区项目…"
                                    online -> "暂无工作区项目"
                                    else -> "等待主机上线"
                                },
                                subtitle = "电脑上打开过的 Antigravity 项目会自动出现在这里",
                            )
                        }
                    } else {
                        item("projects-card") {
                            Surface(
                                shape = RoundedCornerShape(16.dp),
                                color = colors.surfaceContainerLow,
                                modifier = Modifier.fillMaxWidth(),
                            ) {
                                Column(Modifier.fillMaxWidth()) {
                                    namedProjects.forEachIndexed { index, group ->
                                        if (index > 0) {
                                            HorizontalDivider(
                                                color = colors.outlineVariant,
                                                thickness = 0.5.dp,
                                                modifier = Modifier.padding(start = 58.dp),
                                            )
                                        }
                                        val proj = requireNotNull(group.project)
                                        val hasRunning = group.sessions.any { it.status == "running" }
                                        ProjectListRow(
                                            name = proj.name,
                                            path = proj.path,
                                            count = group.sessions.size,
                                            hasRunning = hasRunning,
                                            online = online,
                                            onClick = {
                                                projectKey = group.key
                                                tab = HomeTab.Chats
                                            },
                                            onNewTask = { onNewTask(group) },
                                        )
                                    }
                                    if (ungroupedGroup != null && ungroupedGroup.sessions.isNotEmpty()) {
                                        if (namedProjects.isNotEmpty()) {
                                            HorizontalDivider(
                                                color = colors.outlineVariant,
                                                thickness = 0.5.dp,
                                                modifier = Modifier.padding(start = 58.dp),
                                            )
                                        }
                                        ProjectListRow(
                                            name = "未分组对话",
                                            path = "不属于特定工作区的历史会话",
                                            count = ungroupedGroup.sessions.size,
                                            hasRunning = ungroupedGroup.sessions.any { it.status == "running" },
                                            online = online,
                                            onClick = {
                                                projectKey = SessionProjects.UNGROUPED_KEY
                                                tab = HomeTab.Chats
                                            },
                                            onNewTask = null,
                                        )
                                    }
                                }
                            }
                        }
                    }
                }
            }

            HomeTab.Host -> HostSettingsBody(
                hosts = hosts,
                selectedHostId = selectedHostId,
                host = host,
                online = indicatedOnline,
                backgroundEnabled = backgroundEnabled,
                theme = theme,
                notificationAllowed = notificationAllowed,
                onSwitch = onHostSelected,
                onRemove = onRemoveHost,
                onPair = onPair,
                onBackground = onBackground,
                onTheme = onTheme,
                onRequestNotifications = onRequestNotifications,
                onTestAlert = onTestAlert,
                onRefreshDiagnostics = onRefreshDiagnostics,
                diagnosticMessage = diagnosticMessage,
                loadQuota = loadQuota,
                modifier = Modifier.fillMaxSize().padding(insets),
            )
        }
    }

    if (hostSheetOpen) {
        HostQuickSwitcherSheet(
            hosts = hosts,
            selectedHostId = selectedHostId,
            online = indicatedOnline,
            onSelect = { id ->
                hostSheetOpen = false
                onHostSelected(id)
            },
            onPair = {
                hostSheetOpen = false
                onPair()
            },
            onDismiss = { hostSheetOpen = false },
        )
    }

    rename?.let { session ->
        RenameDialog(session.displayTitle(), { rename = null }) { title ->
            rename = null
            onRename(session.id, title)
        }
    }
    delete?.let { session ->
        AlertDialog(
            onDismissRequest = { delete = null },
            title = { Text("删除对话") },
            text = { Text("确定永久删除「${session.displayTitle()}」？电脑端也会同步删除。") },
            confirmButton = {
                TextButton(onClick = { delete = null; onDelete(session.id) }) {
                    Text("删除", color = colors.error)
                }
            },
            dismissButton = { TextButton(onClick = { delete = null }) { Text("取消") } },
        )
    }
}

@Composable
private fun HostStatusPill(host: HostChoice?, online: Boolean, onClick: () -> Unit) {
    val colors = MaterialTheme.colorScheme
    val dotColor = when {
        host == null -> colors.outline
        online -> colors.secondary
        else -> colors.tertiary
    }
    Surface(
        onClick = onClick,
        shape = RoundedCornerShape(999.dp),
        color = colors.surfaceContainerHigh,
    ) {
        Row(
            modifier = Modifier.padding(horizontal = 9.dp, vertical = 4.dp),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(5.dp),
        ) {
            Canvas(Modifier.size(7.dp)) { drawCircle(dotColor) }
            if (host?.e2eeEnabled == true) {
                Icon(Icons.Rounded.Lock, contentDescription = "端到端加密", tint = colors.primary, modifier = Modifier.size(11.dp))
                Text("E2EE", style = MaterialTheme.typography.labelSmall, color = colors.primary)
            } else if (host?.tlsPinned == true) {
                Icon(Icons.Rounded.Lock, contentDescription = "TLS 加密", tint = colors.primary, modifier = Modifier.size(11.dp))
            }
            Text(
                host?.name ?: "未配对",
                style = MaterialTheme.typography.labelSmall,
                color = colors.onSurface,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
                modifier = Modifier.widthIn(max = 110.dp),
            )
            Icon(Icons.Rounded.KeyboardArrowDown, contentDescription = null, tint = colors.onSurfaceVariant, modifier = Modifier.size(14.dp))
        }
    }
}

@OptIn(ExperimentalMaterial3Api::class)
@Composable
private fun HostQuickSwitcherSheet(
    hosts: List<HostChoice>,
    selectedHostId: String?,
    online: Boolean,
    onSelect: (String) -> Unit,
    onPair: () -> Unit,
    onDismiss: () -> Unit,
) {
    val colors = MaterialTheme.colorScheme
    ModalBottomSheet(onDismissRequest = onDismiss) {
        Column(
            Modifier.fillMaxWidth().padding(start = 18.dp, end = 18.dp, bottom = 26.dp),
            verticalArrangement = Arrangement.spacedBy(10.dp),
        ) {
            Text("切换主机", style = MaterialTheme.typography.titleMedium)
            if (hosts.isEmpty()) {
                Text("还没有配对的主机", style = MaterialTheme.typography.bodySmall, color = colors.onSurfaceVariant)
            } else {
                Surface(shape = RoundedCornerShape(14.dp), color = colors.surfaceContainerLow) {
                    Column(Modifier.fillMaxWidth()) {
                        hosts.forEachIndexed { idx, item ->
                            if (idx > 0) HorizontalDivider(color = colors.outlineVariant, thickness = 0.5.dp, modifier = Modifier.padding(start = 14.dp))
                            val current = item.id == selectedHostId
                            Row(
                                Modifier
                                    .fillMaxWidth()
                                    .clickable { onSelect(item.id) }
                                    .padding(horizontal = 14.dp, vertical = 12.dp),
                                verticalAlignment = Alignment.CenterVertically,
                                horizontalArrangement = Arrangement.spacedBy(10.dp),
                            ) {
                                Icon(Icons.Rounded.Computer, contentDescription = null, tint = if (current && online) colors.secondary else colors.onSurfaceVariant, modifier = Modifier.size(20.dp))
                                Column(Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(2.dp)) {
                                    Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(5.dp)) {
                                        Text(item.name, style = MaterialTheme.typography.titleSmall, maxLines = 1, overflow = TextOverflow.Ellipsis)
                                        if (item.e2eeEnabled) {
                                            Text("端到端加密", style = MaterialTheme.typography.labelSmall, color = colors.primary)
                                        } else if (item.tlsPinned) {
                                            Icon(Icons.Rounded.Lock, contentDescription = "TLS 加密", tint = colors.primary, modifier = Modifier.size(12.dp))
                                        }
                                    }
                                    Text(item.origin, style = MaterialTheme.typography.bodySmall, color = colors.onSurfaceVariant, maxLines = 1, overflow = TextOverflow.Ellipsis)
                                }
                                if (current) Icon(Icons.Rounded.CheckCircle, contentDescription = "当前", tint = colors.primary, modifier = Modifier.size(18.dp))
                            }
                        }
                    }
                }
            }
            Surface(
                onClick = onPair,
                shape = RoundedCornerShape(12.dp),
                color = colors.primaryContainer,
                modifier = Modifier.fillMaxWidth(),
            ) {
                Row(
                    Modifier.fillMaxWidth().padding(horizontal = 14.dp, vertical = 12.dp),
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.Center,
                ) {
                    Icon(Icons.Rounded.QrCodeScanner, contentDescription = null, tint = colors.onPrimaryContainer, modifier = Modifier.size(18.dp))
                    Spacer(Modifier.width(8.dp))
                    Text("扫码配对新主机", style = MaterialTheme.typography.labelLarge, color = colors.onPrimaryContainer)
                }
            }
        }
    }
}

@Composable
private fun CompactProjectChip(name: String, count: Int, selected: Boolean, onClick: () -> Unit) {
    val colors = MaterialTheme.colorScheme
    FilterChip(
        selected = selected,
        onClick = onClick,
        shape = RoundedCornerShape(999.dp),
        border = FilterChipDefaults.filterChipBorder(
            enabled = true,
            selected = selected,
            borderColor = colors.outlineVariant,
        ),
        colors = FilterChipDefaults.filterChipColors(
            containerColor = colors.surfaceContainerLow,
            selectedContainerColor = colors.primaryContainer,
            selectedLabelColor = colors.onPrimaryContainer,
        ),
        label = {
            Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(4.dp)) {
                Text(name, maxLines = 1, overflow = TextOverflow.Ellipsis, style = MaterialTheme.typography.labelMedium, modifier = Modifier.widthIn(max = 130.dp))
                Text(
                    count.toString(),
                    style = MaterialTheme.typography.labelSmall,
                    color = if (selected) colors.onPrimaryContainer.copy(alpha = 0.78f) else colors.onSurfaceVariant,
                )
            }
        },
        modifier = Modifier.height(30.dp),
    )
}

@Composable
private fun PendingBanner(count: Int, onOpen: (() -> Unit)?) {
    val colors = MaterialTheme.colorScheme
    Surface(
        onClick = { onOpen?.invoke() },
        enabled = onOpen != null,
        shape = RoundedCornerShape(12.dp),
        color = colors.tertiaryContainer,
        contentColor = colors.onTertiaryContainer,
        modifier = Modifier.fillMaxWidth(),
    ) {
        Row(
            Modifier.fillMaxWidth().padding(horizontal = 12.dp, vertical = 9.dp),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(8.dp),
        ) {
            Icon(Icons.Rounded.NotificationsActive, contentDescription = null, modifier = Modifier.size(16.dp))
            Text("$count 项审批或选择待处理", style = MaterialTheme.typography.labelLarge, modifier = Modifier.weight(1f))
            Icon(Icons.Rounded.ChevronRight, contentDescription = null, modifier = Modifier.size(18.dp))
        }
    }
}

/**
 * Ultra-slim 2-line conversation row (~56dp height).
 * Line 1: status dot + single-line title + relative time + overflow menu button
 * Line 2: compact dot-separated metadata (project · model · context/rate)
 */
@Composable
private fun CompactSessionRow(
    session: SessionSummary,
    online: Boolean,
    projectLabel: String?,
    onOpen: () -> Unit,
    onRename: () -> Unit,
    onArchive: () -> Unit,
    onDelete: () -> Unit,
) {
    var menu by remember { mutableStateOf(false) }
    val colors = MaterialTheme.colorScheme
    val isRunning = session.status == "running"
    val isError = session.status == "error" || session.status == "failed"

    val dotColor = when {
        isRunning -> colors.tertiary
        isError -> colors.error
        else -> colors.outline.copy(alpha = 0.45f)
    }

    val latest = session.usage?.latest
    val shortModel = (session.modelName ?: session.model)
        ?.takeIf(String::isNotBlank)
        ?.replace("Gemini ", "G")
        ?.replace("Claude ", "")
    val ctxShort = UsageDisplay.contextRatio(latest)?.let { "${(it * 100).toInt()}%" }
    val rateShort = UsageDisplay.rate(latest?.tokensPerSecond)
    val metaParts = buildList {
        if (isRunning) add("运行中")
        if (isError) add("异常")
        projectLabel?.takeIf(String::isNotBlank)?.let { add(it) }
        shortModel?.let { add(it) }
        rateShort?.let { add(it) } ?: ctxShort?.let { add("上下文 $it") }
    }
    val timeLabel = remember(session.updatedAt) { relativeTime(session.updatedAt) }

    Row(
        modifier = Modifier
            .fillMaxWidth()
            .clickable(onClick = onOpen)
            .padding(start = 13.dp, end = 2.dp, top = 9.dp, bottom = 9.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        Canvas(Modifier.size(7.dp)) { drawCircle(dotColor) }
        Spacer(Modifier.width(10.dp))
        Column(
            modifier = Modifier.weight(1f),
            verticalArrangement = Arrangement.spacedBy(2.dp),
        ) {
            Row(
                Modifier.fillMaxWidth(),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(8.dp),
            ) {
                Text(
                    session.displayTitle(),
                    style = MaterialTheme.typography.titleSmall,
                    color = colors.onSurface,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                    modifier = Modifier.weight(1f),
                )
                if (timeLabel != null) {
                    Text(
                        timeLabel,
                        style = MaterialTheme.typography.labelSmall,
                        color = colors.onSurfaceVariant,
                    )
                }
            }
            if (metaParts.isNotEmpty()) {
                Text(
                    metaParts.joinToString(" · "),
                    style = MaterialTheme.typography.bodySmall,
                    color = if (isRunning) colors.tertiary else colors.onSurfaceVariant,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                )
            }
        }
        Box {
            IconButton(
                onClick = { menu = true },
                enabled = online,
                modifier = Modifier.size(34.dp),
            ) {
                Icon(
                    Icons.Rounded.MoreVert,
                    contentDescription = "更多操作",
                    tint = colors.onSurfaceVariant.copy(alpha = 0.75f),
                    modifier = Modifier.size(17.dp),
                )
            }
            DropdownMenu(expanded = menu, onDismissRequest = { menu = false }) {
                DropdownMenuItem(text = { Text("重命名") }, onClick = { menu = false; onRename() })
                DropdownMenuItem(
                    text = { Text(if (session.archived) "取消归档" else "归档") },
                    onClick = { menu = false; onArchive() },
                )
                DropdownMenuItem(
                    text = { Text("删除", color = colors.error) },
                    enabled = !isRunning,
                    onClick = { menu = false; onDelete() },
                )
            }
        }
    }
}

@Composable
private fun ProjectListRow(
    name: String,
    path: String?,
    count: Int,
    hasRunning: Boolean,
    online: Boolean,
    onClick: () -> Unit,
    onNewTask: (() -> Unit)?,
) {
    val colors = MaterialTheme.colorScheme
    Row(
        modifier = Modifier
            .fillMaxWidth()
            .clickable(onClick = onClick)
            .padding(start = 14.dp, end = 6.dp, top = 11.dp, bottom = 11.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(12.dp),
    ) {
        Surface(
            shape = RoundedCornerShape(10.dp),
            color = if (hasRunning) colors.tertiaryContainer else colors.primaryContainer.copy(alpha = 0.7f),
            modifier = Modifier.size(36.dp),
        ) {
            Box(contentAlignment = Alignment.Center) {
                Icon(
                    Icons.Rounded.Folder,
                    contentDescription = null,
                    tint = if (hasRunning) colors.onTertiaryContainer else colors.onPrimaryContainer,
                    modifier = Modifier.size(19.dp),
                )
            }
        }
        Column(Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(2.dp)) {
            Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(6.dp)) {
                Text(name, style = MaterialTheme.typography.titleSmall, maxLines = 1, overflow = TextOverflow.Ellipsis)
                if (hasRunning) {
                    Canvas(Modifier.size(6.dp)) { drawCircle(colors.tertiary) }
                }
            }
            path?.takeIf(String::isNotBlank)?.let {
                Text(it, style = MaterialTheme.typography.bodySmall, color = colors.onSurfaceVariant, maxLines = 1, overflow = TextOverflow.Ellipsis)
            }
        }
        Surface(shape = CircleShape, color = colors.surfaceContainerHigh) {
            Text(
                count.toString(),
                modifier = Modifier.padding(horizontal = 8.dp, vertical = 2.dp),
                style = MaterialTheme.typography.labelSmall,
                color = colors.onSurfaceVariant,
            )
        }
        if (onNewTask != null) {
            IconButton(onClick = onNewTask, enabled = online, modifier = Modifier.size(36.dp)) {
                Icon(Icons.Rounded.Add, contentDescription = "在 $name 新建对话", tint = colors.primary, modifier = Modifier.size(20.dp))
            }
        } else {
            Icon(Icons.Rounded.ChevronRight, contentDescription = null, tint = colors.onSurfaceVariant, modifier = Modifier.padding(end = 6.dp).size(18.dp))
        }
    }
}

@Composable
private fun EmptyStateCard(title: String, subtitle: String) {
    val colors = MaterialTheme.colorScheme
    Surface(
        shape = RoundedCornerShape(16.dp),
        color = colors.surfaceContainerLow,
        modifier = Modifier.fillMaxWidth().padding(top = 8.dp),
    ) {
        Column(
            Modifier.fillMaxWidth().padding(horizontal = 20.dp, vertical = 28.dp),
            horizontalAlignment = Alignment.CenterHorizontally,
            verticalArrangement = Arrangement.spacedBy(6.dp),
        ) {
            Text(title, style = MaterialTheme.typography.titleSmall, color = colors.onSurface)
            Text(subtitle, style = MaterialTheme.typography.bodySmall, color = colors.onSurfaceVariant)
        }
    }
}

@Composable
private fun RenameDialog(oldTitle: String, onDismiss: () -> Unit, onConfirm: (String) -> Unit) {
    var title by rememberSaveable(oldTitle) { mutableStateOf(oldTitle) }
    AlertDialog(
        onDismissRequest = onDismiss,
        title = { Text("重命名对话") },
        text = {
            OutlinedTextField(
                value = title,
                onValueChange = { title = it },
                label = { Text("对话标题") },
                singleLine = true,
            )
        },
        confirmButton = {
            TextButton(onClick = { onConfirm(title.trim()) }, enabled = title.isNotBlank() && title.trim() != oldTitle) { Text("保存") }
        },
        dismissButton = { TextButton(onClick = onDismiss) { Text("取消") } },
    )
}

@Composable
internal fun InlineError(message: String) {
    val colors = MaterialTheme.colorScheme
    Surface(shape = RoundedCornerShape(12.dp), color = colors.errorContainer, contentColor = colors.onErrorContainer) {
        Text(message, modifier = Modifier.fillMaxWidth().padding(horizontal = 14.dp, vertical = 10.dp), style = MaterialTheme.typography.bodySmall)
    }
}

internal fun SessionSummary.displayTitle(): String =
    title?.takeIf { it.isNotBlank() } ?: "对话 ${id.take(8)}"

internal fun String.transportLabel(): String? = when (this) {
    "relay" -> "公网中转"
    "direct" -> "局域网直连"
    else -> null
}

private val mdFormatter: DateTimeFormatter = DateTimeFormatter.ofPattern("MM/dd")

private fun relativeTime(iso: String?): String? {
    if (iso.isNullOrBlank()) return null
    val instant = runCatching { Instant.parse(iso) }.getOrNull() ?: return null
    val diff = Duration.between(instant, Instant.now())
    if (diff.isNegative) return "刚刚"
    val mins = diff.toMinutes()
    val hours = diff.toHours()
    val days = diff.toDays()
    return when {
        mins < 1 -> "刚刚"
        mins < 60 -> "${mins}m"
        hours < 24 -> "${hours}h"
        days == 1L -> "昨天"
        days < 7 -> "${days}天前"
        else -> instant.atZone(ZoneId.systemDefault()).format(mdFormatter)
    }
}
