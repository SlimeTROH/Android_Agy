package com.androidagy.app.ui

import android.net.Uri
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.material3.CircularProgressIndicator
import androidx.compose.material3.MaterialTheme
import androidx.compose.runtime.Composable
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableStateMapOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.lifecycle.Lifecycle
import androidx.lifecycle.LifecycleEventObserver
import androidx.lifecycle.compose.LocalLifecycleOwner
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import androidx.navigation.NavController
import androidx.navigation.NavType
import androidx.navigation.compose.NavHost
import androidx.navigation.compose.composable
import androidx.navigation.compose.currentBackStackEntryAsState
import androidx.navigation.compose.rememberNavController
import androidx.navigation.navArgument
import com.androidagy.app.AppSettings
import com.androidagy.app.SessionLink
import com.androidagy.app.data.files.FileDownloadManager
import com.androidagy.app.data.network.SocketState
import com.androidagy.app.data.protocol.HostStatus
import com.androidagy.app.data.protocol.ModelInfo
import com.androidagy.app.data.protocol.SessionUpdate
import com.androidagy.app.data.protocol.Wire
import com.androidagy.app.data.protocol.WorkspaceInfo
import com.androidagy.app.data.repository.HostRepository
import com.androidagy.app.data.repository.ProjectGroup
import com.androidagy.app.data.repository.SessionProjects
import com.androidagy.app.data.repository.toHostChoice
import com.androidagy.app.ui.dashboard.DashboardScreen
import com.androidagy.app.ui.dashboard.NewTaskScreen
import com.androidagy.app.ui.downloads.DownloadsScreen
import com.androidagy.app.ui.downloads.isInProgress
import com.androidagy.app.ui.pair.PairScreen
import com.androidagy.app.ui.session.SessionScreen
import com.androidagy.app.ui.settings.SettingsScreen
import com.androidagy.app.ui.settings.ThemeChoice
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.launch

private const val DASHBOARD = "dashboard"
private const val PAIR = "pair"
private const val NEW_TASK = "new"
private const val NEW_TASK_ROUTE = "new/{hostId}?workspace={workspace}&projectId={projectId}&name={name}&cwd={cwd}"
private const val SETTINGS = "settings"
private const val DOWNLOADS = "downloads"
private const val SESSION = "session/{hostId}/{sessionId}?permissionId={permissionId}"

@Composable
fun AgyNavigation(
    repository: HostRepository,
    downloadManager: FileDownloadManager,
    settings: AppSettings,
    sessionLink: SessionLink?,
    consumeSessionLink: () -> Unit,
    notificationAllowed: Boolean,
    onRequestNotifications: () -> Unit,
    onBackground: (Boolean) -> Unit,
    onTheme: (ThemeChoice) -> Unit,
) {
    val state by repository.state.collectAsStateWithLifecycle()
    val downloads by downloadManager.tasks.collectAsStateWithLifecycle()
    val nav = rememberNavController()
    val entry by nav.currentBackStackEntryAsState()
    val lifecycle = LocalLifecycleOwner.current.lifecycle
    val scope = rememberCoroutineScope()
    val errors = remember { mutableStateMapOf<String, String>() }
    val actions = remember { mutableStateMapOf<String, Boolean>() }
    var ready by remember { mutableStateOf(false) }
    var testAlertTrigger by remember { mutableIntStateOf(0) }
    var diagnosticMessage by remember { mutableStateOf<String?>(null) }

    DisposableEffect(nav, lifecycle, repository) {
        fun updateForegroundSession() {
            val session = nav.currentBackStackEntry?.takeIf {
                lifecycle.currentState.isAtLeast(Lifecycle.State.STARTED) && it.destination.route == SESSION
            }
            repository.setForegroundSession(session?.arguments?.getString("hostId"), session?.arguments?.getString("sessionId"))
        }

        val routeObserver = NavController.OnDestinationChangedListener { _, _, _ -> updateForegroundSession() }
        val lifecycleObserver = LifecycleEventObserver { _, _ -> updateForegroundSession() }
        nav.addOnDestinationChangedListener(routeObserver)
        lifecycle.addObserver(lifecycleObserver)
        updateForegroundSession()
        onDispose {
            lifecycle.removeObserver(lifecycleObserver)
            nav.removeOnDestinationChangedListener(routeObserver)
            repository.setForegroundSession(null, null)
        }
    }

    suspend fun attempt(key: String, failure: String, work: suspend () -> Unit): Boolean {
        if (actions[key] == true) return false
        actions[key] = true
        errors.remove(key)
        return try {
            work()
            true
        } catch (cancelled: CancellationException) {
            throw cancelled
        } catch (exception: Exception) {
            errors[key] = describe(failure, exception)
            false
        } finally {
            actions.remove(key)
        }
    }

    fun operation(key: String, failure: String, work: suspend () -> Unit) {
        scope.launch { attempt(key, failure, work) }
    }

    fun openSession(hostId: String, sessionId: String, permissionId: String? = null) {
        val query = permissionId?.let { "?permissionId=${Uri.encode(it)}" }.orEmpty()
        nav.navigate("session/${Uri.encode(hostId)}/${Uri.encode(sessionId)}$query") { launchSingleTop = true }
    }

    fun openDownloads() {
        nav.navigate(DOWNLOADS) { launchSingleTop = true }
    }

    fun openNewTask(hostId: String, group: ProjectGroup?) {
        val route = "new/${Uri.encode(hostId)}"
        val context = group?.let { selected ->
            mapOf("workspace" to selected.key, "projectId" to selected.projectIdForCreate,
                "name" to selected.project?.name, "cwd" to selected.workspacePath)
                .mapNotNull { (key, value) -> value?.let { "$key=${Uri.encode(it)}" } }
                .joinToString("&", prefix = "?")
        }.orEmpty()
        nav.navigate(route + context)
    }

    LaunchedEffect(repository) {
        try {
            repository.initialized.await()
        } catch (cancelled: CancellationException) {
            throw cancelled
        } catch (error: Exception) {
            errors[PAIR] = describe("读取配对信息失败", error)
        }
        ready = true
    }
    LaunchedEffect(ready, state.hosts.isEmpty(), entry?.destination?.route) {
        if (ready && repository.state.value.hosts.isEmpty() && entry?.destination?.route == DASHBOARD) {
            nav.navigate(PAIR) {
                popUpTo(DASHBOARD) { inclusive = true }
                launchSingleTop = true
            }
        }
    }
    LaunchedEffect(ready, sessionLink) {
        if (!ready || sessionLink == null) return@LaunchedEffect
        if (repository.state.value.hosts.any { it.hostId == sessionLink.hostId }) {
            openSession(sessionLink.hostId, sessionLink.sessionId)
            operation(sessionKey(sessionLink.hostId, sessionLink.sessionId), "切换主机失败") {
                repository.selectHost(sessionLink.hostId)
            }
        }
        consumeSessionLink()
    }

    val activeId = state.activeHostId
    val active = state.activeHost
    val hosts = state.hosts.map { it.toHostChoice() }
    val hostStatus = active?.info?.let { HostStatus(it, active.engines) }
    val online = active?.socketState == SocketState.CONNECTED && active.info?.online == true

    Box(Modifier.fillMaxSize().background(MaterialTheme.colorScheme.background)) {
        if (!ready) {
            Box(Modifier.fillMaxSize(), contentAlignment = Alignment.Center) { CircularProgressIndicator() }
        } else NavHost(navController = nav, startDestination = DASHBOARD) {
            composable(DASHBOARD) {
                val sessions = active?.sessions?.values.orEmpty().mapNotNull { it.summary }
                    .filter { it.status != "deleted" && !it.archived }
                    .sortedByDescending { it.updatedAt.orEmpty() }
                val pendingApprovals = state.activePendingApprovals
                val firstPending = pendingApprovals.firstOrNull()
                DashboardScreen(
                    hosts = hosts,
                    selectedHostId = activeId,
                    online = online,
                    silentReconnect = active?.silentReconnect == true,
                    host = hostStatus,
                    sessions = sessions,
                    projects = active?.projects.orEmpty(),
                    pendingCount = pendingApprovals.size,
                    downloadCount = downloads.count { it.isInProgress },
                    firstPendingSessionId = firstPending?.event?.sessionId,
                    refreshing = actions[DASHBOARD] == true,
                    error = (errors[DASHBOARD] ?: active?.error).takeUnless { active?.silentReconnect == true },
                    backgroundEnabled = settings.backgroundEnabled,
                    theme = settings.theme,
                    notificationAllowed = notificationAllowed,
                    diagnosticMessage = errors[SETTINGS] ?: diagnosticMessage ?: active?.error?.takeUnless { active.silentReconnect },
                    onHostSelected = { id -> operation(DASHBOARD, "切换主机失败") {
                        repository.selectHost(id)
                        diagnosticMessage = null
                    } },
                    onRemoveHost = { id -> operation(SETTINGS, "移除主机失败") {
                        repository.removeHost(id)
                        diagnosticMessage = null
                    } },
                    onPair = { nav.navigate(PAIR) },
                    onDownloads = ::openDownloads,
                    onRefresh = { activeId?.let { id -> operation(DASHBOARD, "刷新会话失败") { repository.refresh(id) } } },
                    onSession = { id -> activeId?.let { openSession(it, id) } },
                    onOpenPending = firstPending?.let { pending ->
                        {
                            operation(DASHBOARD, "打开审批会话失败") {
                                repository.selectHost(pending.hostId)
                                openSession(pending.hostId, pending.event.sessionId, pending.event.permissionId)
                            }
                        }
                    },
                    onNewTask = { project -> activeId?.let { openNewTask(it, project) } },
                    onRename = { sessionId, title ->
                        activeId?.let { id -> operation(DASHBOARD, "重命名失败") {
                            repository.updateSession(id, sessionId, SessionUpdate(title = title))
                        } }
                    },
                    onArchive = { sessionId, archived ->
                        activeId?.let { id -> operation(DASHBOARD, "归档失败") {
                            repository.updateSession(id, sessionId, SessionUpdate(archived = archived))
                        } }
                    },
                    onDelete = { sessionId ->
                        activeId?.let { id -> operation(DASHBOARD, "删除会话失败") { repository.deleteSession(id, sessionId) } }
                    },
                    onBackground = onBackground,
                    onTheme = onTheme,
                    onRequestNotifications = onRequestNotifications,
                    onTestAlert = { testAlertTrigger++ },
                    onRefreshDiagnostics = activeId?.let { id ->
                        {
                            operation(SETTINGS, "诊断连接失败") {
                                val diagnostic = repository.diagnostics(id)
                                val auth = if (diagnostic.hosts.any { it.id == id }) "已验证" else "主机不可见"
                                diagnosticMessage = "REST ${diagnostic.health.status} · Token $auth · WebSocket ${diagnostic.socketState.name}"
                            }
                        }
                    },
                    loadQuota = activeId?.let { id -> { repository.desktopQuota(id) } },
                )
            }
            composable(DOWNLOADS) {
                DownloadsScreen(downloadManager, onBack = { nav.popBackStack() }) { task ->
                    downloadManager.retry(
                        task.id,
                        stageFile = { path -> repository.stageFile(task.hostId, task.sessionId, path) },
                        downloadFile = { attachment, file, progress ->
                            repository.downloadClientAttachment(task.hostId, attachment, file, progress)
                        },
                    )
                }
            }
            composable(PAIR) {
                PairScreen(
                    pairing = actions[PAIR] == true,
                    error = errors[PAIR] ?: state.storageError,
                    onBack = if (hosts.isEmpty()) null else ({ nav.popBackStack() }),
                    onClaim = { request ->
                        operation(PAIR, "配对失败") {
                            val qr = request.rawQr
                            if (qr != null) repository.pairQr(qr, request.deviceName)
                            else repository.pair(request.origin, requireNotNull(request.pairCode), request.deviceName, request.tlsPin, request.e2eeKey)
                            val firstPairing = nav.previousBackStackEntry == null
                            nav.navigate(DASHBOARD) {
                                if (firstPairing) popUpTo(PAIR) { inclusive = true } else popUpTo(DASHBOARD)
                                launchSingleTop = true
                            }
                        }
                    },
                )
            }
            composable(
                NEW_TASK_ROUTE,
                arguments = listOf(navArgument("hostId") { type = NavType.StringType }) +
                    listOf("workspace", "projectId", "name", "cwd").map { key ->
                        navArgument(key) { type = NavType.StringType; nullable = true; defaultValue = null }
                    },
            ) { taskEntry ->
                val arguments = requireNotNull(taskEntry.arguments)
                val hostId = requireNotNull(arguments.getString("hostId"))
                val target = state.hostStates[hostId]
                val targetOnline = target?.socketState == SocketState.CONNECTED && target.info?.online == true
                val targetSessions = target?.sessions?.values.orEmpty().mapNotNull { it.summary }
                val projects = SessionProjects.catalog(target?.projects.orEmpty(), targetSessions)
                var workspaces by remember(hostId) { mutableStateOf(emptyList<WorkspaceInfo>()) }
                var models by remember(hostId) { mutableStateOf(emptyList<ModelInfo>()) }
                var loading by remember(hostId) { mutableStateOf(false) }
                var loadError by remember(hostId) { mutableStateOf<String?>(null) }
                LaunchedEffect(hostId) {
                    errors.remove(NEW_TASK)
                }
                LaunchedEffect(hostId, targetOnline) {
                    if (!targetOnline) return@LaunchedEffect
                    loading = true
                    loadError = null
                    launch {
                        try {
                            workspaces = repository.listWorkspaces(hostId)
                        } catch (cancelled: CancellationException) {
                            throw cancelled
                        } catch (error: Exception) {
                            loadError = describe("读取工作区失败", error)
                        }
                    }
                    try {
                        models = repository.listModels(hostId)
                    } catch (cancelled: CancellationException) {
                        throw cancelled
                    } catch (error: Exception) {
                        loadError = describe("读取模型列表失败", error)
                    } finally {
                        loading = false
                    }
                }
                NewTaskScreen(
                    workspaces = workspaces,
                    models = models,
                    projects = projects,
                    initialWorkspace = arguments.getString("workspace"),
                    initialProjectName = arguments.getString("name"),
                    initialCwd = arguments.getString("cwd"),
                    initialProjectId = arguments.getString("projectId"),
                    loading = loading,
                    online = targetOnline,
                    error = errors[NEW_TASK] ?: loadError ?: if (!targetOnline) "主机离线，连接后可创建任务" else null,
                    onBack = { nav.popBackStack() },
                    uploadAttachment = { source, progress -> repository.uploadAttachment(hostId, source, progress) },
                    loadCommands = { cwd -> repository.listCommands(hostId, cwd = cwd) },
                    onCreate = { input, prompt, attachments ->
                        attempt(NEW_TASK, "创建任务失败") {
                            val request = if (attachments.isEmpty()) input else input.copy(prompt = prompt, attachments = attachments)
                            val session = repository.createSession(hostId, request)
                            val key = sessionKey(hostId, session.id)
                            if (attachments.isEmpty() && !prompt.isNullOrBlank()) {
                                attempt(key, "发送首条消息失败") {
                                    repository.sendPrompt(hostId, session.id, prompt)
                                }
                            }
                            session.initialPromptError?.takeIf(String::isNotBlank)?.let {
                                errors[key] = "任务已创建，首条消息发送失败 · $it"
                            }
                            nav.popBackStack()
                            openSession(hostId, session.id)
                        }
                    },
                )
            }
            composable(SETTINGS) {
                SettingsScreen(
                    hosts = hosts,
                    selectedHostId = activeId,
                    host = hostStatus,
                    online = online,
                    backgroundEnabled = settings.backgroundEnabled,
                    theme = settings.theme,
                    notificationAllowed = notificationAllowed,
                    onBack = { nav.popBackStack() },
                    onSwitch = { id -> operation(SETTINGS, "切换主机失败") {
                        repository.selectHost(id)
                        diagnosticMessage = null
                    } },
                    onRemove = { id -> operation(SETTINGS, "移除主机失败") {
                        repository.removeHost(id)
                        diagnosticMessage = null
                    } },
                    onPair = { nav.navigate(PAIR) },
                    onBackground = onBackground,
                    onTheme = onTheme,
                    onRequestNotifications = onRequestNotifications,
                    onTestAlert = { testAlertTrigger++ },
                    onRefreshDiagnostics = activeId?.let { id ->
                        {
                            operation(SETTINGS, "诊断连接失败") {
                                val diagnostic = repository.diagnostics(id)
                                val auth = if (diagnostic.hosts.any { it.id == id }) "已验证" else "主机不可见"
                                diagnosticMessage = "REST ${diagnostic.health.status} · Token $auth · WebSocket ${diagnostic.socketState.name}"
                            }
                        }
                    },
                    diagnosticMessage = errors[SETTINGS] ?: diagnosticMessage ?: active?.error,
                )
            }
            composable(
                SESSION,
                arguments = listOf(
                    navArgument("hostId") { type = NavType.StringType },
                    navArgument("sessionId") { type = NavType.StringType },
                    navArgument("permissionId") { type = NavType.StringType; nullable = true; defaultValue = null },
                ),
            ) { sessionEntry ->
                val hostId = requireNotNull(sessionEntry.arguments?.getString("hostId"))
                val sessionId = requireNotNull(sessionEntry.arguments?.getString("sessionId"))
                val key = sessionKey(hostId, sessionId)
                val olderKey = "$key/older"
                val host = state.hostStates[hostId]
                val session = host?.sessions?.get(sessionId)
                val connected = host?.socketState == SocketState.CONNECTED && host.info?.online == true
                val waitingForIdle = session?.summary?.let { summary ->
                    summary.status == Wire.RUNNING && summary.availableModels == null &&
                        summary.availableEfforts == null && summary.availableModes == null
                } == true
                var loadingSession by remember(hostId, sessionId) { mutableStateOf(connected) }
                LaunchedEffect(hostId, sessionId, connected, waitingForIdle) {
                    loadingSession = connected
                    if (connected) {
                        try {
                            repository.loadSession(hostId, sessionId)
                        } catch (cancelled: CancellationException) {
                            throw cancelled
                        } catch (error: Exception) {
                            errors[key] = describe("读取会话失败", error)
                        } finally {
                            loadingSession = false
                        }
                    }
                }
                DisposableEffect(hostId, sessionId) {
                    repository.setActiveSession(hostId, sessionId)
                    onDispose { repository.setActiveSession(null, null) }
                }
                SessionScreen(
                    hostId = hostId,
                    session = session?.summary,
                    timeline = session?.timeline.orEmpty(),
                    pendingPermissions = session?.pending.orEmpty(),
                    requestedPermissionId = sessionEntry.arguments?.getString("permissionId"),
                    connected = connected,
                    silentReconnect = host?.silentReconnect == true,
                    busy = actions[key] == true,
                    loadingConfiguration = loadingSession && session?.summary?.availableModes == null,
                    loadingHistory = loadingSession || session?.loadingHistory == true ||
                        (connected && (session?.historyVersion ?: 0L) == 0L),
                    historyVersion = session?.historyVersion ?: 0L,
                    historyTruncated = session?.historyTruncated == true,
                    hasMoreHistory = session?.hasMoreHistory == true,
                    loadingOlderHistory = session?.loadingOlderHistory == true,
                    onLoadOlderHistory = {
                        var loaded = false
                        attempt(olderKey, "读取更早记录失败") { loaded = repository.loadOlderHistory(hostId, sessionId) }
                        loaded
                    },
                    error = (errors[key] ?: errors[olderKey] ?: host?.error).takeUnless { host?.silentReconnect == true },
                    onBack = { nav.popBackStack() },
                    onRetry = {
                        errors.remove(olderKey)
                        operation(key, "读取会话失败") { repository.loadSession(hostId, sessionId) }
                    },
                    uploadAttachment = { source, progress -> repository.uploadAttachment(hostId, source, progress) },
                    onSend = { text, attachments ->
                        attempt(key, "发送消息失败") { repository.sendPrompt(hostId, sessionId, text, attachments) }
                    },
                    onCancel = { operation(key, "停止任务失败") { repository.cancelSession(hostId, sessionId) } },
                    onPermissionDecision = { id, decision, answers, reason ->
                        operation(key, "提交工具回复失败") {
                            repository.respondPermission(hostId, sessionId, id, decision, answers, reason)
                        }
                    },
                    loadModels = { repository.listModels(hostId) },
                    loadDesktopQuota = { repository.desktopQuota(hostId) },
                    onUpdateConfig = { changes -> repository.updateSession(hostId, sessionId, changes) },
                    loadCommands = { repository.listCommands(hostId, sessionId) },
                    listFiles = { path -> repository.listFiles(hostId, sessionId, path) },
                    downloadManager = downloadManager,
                    onDownloads = ::openDownloads,
                    onCaptureScreenshot = { display -> repository.captureHostScreenshot(hostId, display) },
                    stageFile = { path -> repository.stageFile(hostId, sessionId, path) },
                    downloadFile = { attachment, file, progress -> repository.downloadClientAttachment(hostId, attachment, file, progress) },
                )
            }
        }
        TopAlertBanner(
            repository = repository,
            contentReady = ready,
            testTrigger = testAlertTrigger,
            onOpenSession = { hostId, sessionId ->
                operation(sessionKey(hostId, sessionId), "打开会话失败") {
                    repository.selectHost(hostId)
                    openSession(hostId, sessionId)
                }
            },
            modifier = Modifier.align(Alignment.TopCenter),
        )
    }
}

private fun sessionKey(hostId: String, sessionId: String) = "session/$hostId/$sessionId"

private fun describe(message: String, error: Exception): String =
    error.message?.take(240)?.takeIf(String::isNotBlank)?.let { "$message · $it" } ?: message
