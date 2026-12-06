package com.androidagy.app.data.repository

import android.content.Context
import android.os.SystemClock
import com.androidagy.app.data.network.RelayAddresses
import com.androidagy.app.data.network.RelayApiClient
import com.androidagy.app.data.network.RelayException
import com.androidagy.app.data.network.RelaySocketManager
import com.androidagy.app.data.network.SocketState
import com.androidagy.app.data.network.E2EECrypto
import com.androidagy.app.data.network.ReconnectGrace
import com.androidagy.app.data.network.SocketUpdate
import com.androidagy.app.data.network.UploadSource
import com.androidagy.app.data.network.newRelayTransport
import com.androidagy.app.data.network.hideReconnectNotice
import com.androidagy.app.data.network.isReconnecting
import com.androidagy.app.data.protocol.ApprovalPolicySet
import com.androidagy.app.data.protocol.AttachmentRef
import com.androidagy.app.data.protocol.CommandInfo
import com.androidagy.app.data.protocol.CommandsList
import com.androidagy.app.data.protocol.CommandsListRequest
import com.androidagy.app.data.protocol.EngineStatus
import com.androidagy.app.data.protocol.Envelope
import com.androidagy.app.data.protocol.FilesDownloadRequest
import com.androidagy.app.data.protocol.FilesListRequest
import com.androidagy.app.data.protocol.FilesListResponse
import com.androidagy.app.data.protocol.HealthResponse
import com.androidagy.app.data.protocol.HostInfo
import com.androidagy.app.data.protocol.HostScreenshotRequest
import com.androidagy.app.data.protocol.HostScreenshotResponse
import com.androidagy.app.data.protocol.HostStatus
import com.androidagy.app.data.protocol.ModelList
import com.androidagy.app.data.protocol.PairClaimRequest
import com.androidagy.app.data.protocol.PairQrParser
import com.androidagy.app.data.protocol.AskQuestionAnswer
import com.androidagy.app.data.protocol.PermissionRespond
import com.androidagy.app.data.protocol.ProjectInfo
import com.androidagy.app.data.protocol.ProjectList
import com.androidagy.app.data.protocol.ProtocolJson
import com.androidagy.app.data.protocol.QuotaSummary
import com.androidagy.app.data.protocol.SessionCreate
import com.androidagy.app.data.protocol.SessionDetail
import com.androidagy.app.data.protocol.SessionGet
import com.androidagy.app.data.protocol.SessionSend
import com.androidagy.app.data.protocol.SessionSummary
import com.androidagy.app.data.protocol.SessionUpdate
import com.androidagy.app.data.protocol.SessionsList
import com.androidagy.app.data.protocol.TimelineEvent
import com.androidagy.app.data.protocol.UsageMetrics
import com.androidagy.app.data.protocol.Wire
import com.androidagy.app.data.protocol.WorkspaceList
import java.io.File
import java.io.IOException
import java.time.Instant
import java.util.UUID
import java.util.concurrent.ConcurrentHashMap
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Deferred
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.Job
import kotlinx.coroutines.async
import kotlinx.coroutines.delay
import kotlinx.coroutines.flow.MutableSharedFlow
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.SharedFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asSharedFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.flow.collectLatest
import kotlinx.coroutines.flow.combine
import kotlinx.coroutines.flow.distinctUntilChanged
import kotlinx.coroutines.flow.update
import kotlinx.coroutines.launch
import kotlinx.coroutines.sync.Mutex
import kotlinx.coroutines.sync.withLock
import kotlinx.coroutines.withContext
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.decodeFromJsonElement
import kotlinx.serialization.json.encodeToJsonElement
import okhttp3.OkHttpClient

data class SessionState(
    val summary: SessionSummary? = null,
    val timeline: List<TimelineEvent> = emptyList(),
    val pending: List<TimelineEvent> = emptyList(),
    val historyTruncated: Boolean = false,
    val hasMoreHistory: Boolean = false,
    val nextBeforeIndex: Int? = null,
    val loadingHistory: Boolean = false,
    val loadingOlderHistory: Boolean = false,
    internal val rawHistory: List<TimelineEvent> = emptyList(),
    internal val historyVersion: Long = 0L,
    internal val recent: List<TimelineEvent> = emptyList(),
    internal val revision: Long = 0L,
    internal val liveUsage: UsageMetrics? = null,
)

data class HostState(
    val info: HostInfo? = null,
    val engines: List<EngineStatus> = emptyList(),
    val socketState: SocketState = SocketState.DISCONNECTED,
    val sessions: Map<String, SessionState> = emptyMap(),
    val projects: List<ProjectInfo> = emptyList(),
    val error: String? = null,
    internal val withinReconnectGrace: Boolean = false,
) {
    internal val silentReconnect: Boolean get() = hideReconnectNotice(socketState, withinReconnectGrace)
}

data class RepositoryState(
    val hosts: List<HostProfile> = emptyList(),
    val activeHostId: String? = null,
    val hostStates: Map<String, HostState> = emptyMap(),
    val storageError: String? = null,
) {
    val activeHost: HostState? get() = activeHostId?.let(hostStates::get)
    val pendingApprovals: List<PendingApproval> get() = hostStates.flatMap { (hostId, host) ->
        host.sessions.values.filter { it.summary?.acceptsApprovals() == true }.flatMap { session ->
            session.pending.filter { it.sessionId == session.summary?.id && it.type == Wire.PERMISSION_REQUEST && !it.permissionId.isNullOrBlank() }
                .distinctBy(TimelineEvent::permissionId).map { PendingApproval(hostId, it) }
        }
    }
    val activePendingApprovals: List<PendingApproval> get() = pendingApprovals.filter { it.hostId == activeHostId }
}

data class PendingApproval(val hostId: String, val event: TimelineEvent)
data class HostEvent(val hostId: String, val event: TimelineEvent)
data class RelayDiagnostics(val health: HealthResponse, val hosts: List<HostInfo>, val socketState: SocketState)

class HostRepository(
    context: Context,
    private val scope: CoroutineScope,
    private val transport: OkHttpClient = newRelayTransport(),
) {
    private val store = SecureHostStore(context.applicationContext)
    private val storeMutex = Mutex()
    private val api = RelayApiClient(transport)
    private val links = ConcurrentHashMap<String, HostLink>()
    private val foregroundResumes = MutableStateFlow(0L)
    @Volatile private var monitoring = false
    @Volatile private var activeSession: ActiveSession? = null
    private val _foregroundSession = MutableStateFlow<AlertSession?>(null)
    internal val foregroundSession: StateFlow<AlertSession?> = _foregroundSession.asStateFlow()
    private val _state = MutableStateFlow(RepositoryState())
    val state: StateFlow<RepositoryState> = _state.asStateFlow()
    private val _events = MutableSharedFlow<HostEvent>(extraBufferCapacity = 64)
    val events: SharedFlow<HostEvent> = _events.asSharedFlow()

    val initialized: Deferred<Unit> = scope.async {
        try {
            val saved = withContext(Dispatchers.IO) { store.load() }
            _state.value = RepositoryState(
                hosts = saved.hosts,
                activeHostId = saved.activeHostId?.takeIf { id -> saved.hosts.any { it.hostId == id } }
                    ?: saved.hosts.firstOrNull()?.hostId,
                hostStates = saved.hosts.associate { it.hostId to HostState() },
            )
            for (profile in saved.hosts) attach(profile)
        } catch (error: Exception) {
            if (error is CancellationException) throw error
            _state.update { it.copy(storageError = "无法打开设备凭证：${error.message.orEmpty()}") }
        }
    }

    fun setMonitoringEnabled(enabled: Boolean) {
        monitoring = enabled
        for (link in links.values) link.socket.setEnabled(enabled)
    }

    fun onForegroundResume() {
        foregroundResumes.update { it + 1L }
        for (link in links.values) link.socket.retryNow()
    }

    fun setActiveSession(hostId: String?, sessionId: String?) {
        activeSession = if (hostId != null && sessionId != null) ActiveSession(hostId, sessionId) else null
    }

    fun setForegroundSession(hostId: String?, sessionId: String?) {
        _foregroundSession.value = if (hostId != null && sessionId != null) AlertSession(hostId, sessionId) else null
    }

    fun isForegroundSession(hostId: String, sessionId: String): Boolean =
        foregroundSession.value.matchesConversation(hostId, sessionId)

    suspend fun pair(relayUrl: String, pairCode: String, deviceName: String, tlsPin: String? = null, e2eeKey: String? = null): HostProfile =
        pair(relayUrl, PairClaimRequest(pairCode = pairCode.trim(), deviceName = deviceName.trim()), tlsPin, e2eeKey)

    suspend fun pair(relayUrl: String, input: PairClaimRequest, tlsPin: String? = null, e2eeKey: String? = null): HostProfile =
        claim(relayUrl, input, null, null, tlsPin, e2eeKey)

    suspend fun pairQr(raw: String, deviceName: String): HostProfile {
        val qr = PairQrParser.parse(raw)
        require(Instant.parse(qr.expiresAt).isAfter(Instant.now())) { "配对二维码已过期" }
        return claim(qr.relayUrl, PairClaimRequest(pairToken = qr.pairToken, deviceName = deviceName.trim()),
            qr.hostId, qr.hostName, qr.tlsPin, qr.e2eeKey)
    }

    private suspend fun claim(
        relayUrl: String,
        input: PairClaimRequest,
        expectedHost: String?,
        qrName: String?,
        tlsPin: String?,
        e2eeKey: String?,
    ): HostProfile {
        initialized.await()
        e2eeKey?.let(E2EECrypto::validateKey)
        val address = RelayAddresses.origin(relayUrl, tlsPin)
        val pin = tlsPin ?: _state.value.hosts.firstOrNull {
            it.tlsPinned && (it.hostId == expectedHost || RelayAddresses.origin(it.relayUrl) == address)
        }?.tlsPin
        val origin = RelayAddresses.origin(relayUrl, pin).toString().trimEnd('/')
        val pairingApi = if (pin == null) api else RelayApiClient.pinned(transport, address, pin)
        val claim = pairingApi.claim(origin, if (e2eeKey == null) input else input.copy(deviceName = "AndroidAgy"))
        require(expectedHost == null || claim.hostId == expectedHost) { "配对结果与二维码上的主机不一致" }
        require(pin != null || _state.value.hosts.none { it.hostId == claim.hostId && it.tlsPinned }) {
            "重新配对固定了 TLS 证书指纹的主机时，需要有效的证书指纹"
        }
        if (e2eeKey != null) RelayAddresses.socket(claim.wsUrl, address)
        val info = recoverable { pairingApi.hosts(origin, claim.deviceToken).firstOrNull { it.id == claim.hostId } }
        val profile = HostProfile(
            hostId = claim.hostId, name = qrName ?: info?.name ?: claim.hostId, relayUrl = origin,
            wsUrl = claim.wsUrl, token = claim.deviceToken, deviceId = claim.deviceId, expiresAt = claim.expiresAt, tlsPin = pin,
            e2eeKey = e2eeKey,
        )
        storeMutex.withLock {
            require(profile.tlsPinned || _state.value.hosts.none { it.hostId == profile.hostId && it.tlsPinned }) {
                "重新配对固定了 TLS 证书指纹的主机时，需要有效的证书指纹"
            }
            require(profile.e2eeEnabled || _state.value.hosts.none { it.hostId == profile.hostId && it.e2eeEnabled }) {
                "请扫描包含端到端加密密钥的配对二维码"
            }
            val profiles = _state.value.hosts.filterNot { it.hostId == profile.hostId } + profile
            save(profiles, profile.hostId)
            links.remove(profile.hostId)?.close()
            _state.update {
                it.copy(hosts = profiles, activeHostId = profile.hostId, storageError = null,
                    hostStates = it.hostStates + (profile.hostId to HostState(info = info)))
            }
            attach(profile, pairingApi)
        }
        return profile
    }

    suspend fun selectHost(hostId: String) {
        initialized.await()
        storeMutex.withLock {
            val current = _state.value
            require(current.hosts.any { it.hostId == hostId }) { "这台主机未配对" }
            if (current.activeHostId == hostId) return
            save(current.hosts, hostId)
            _state.update { it.copy(activeHostId = hostId) }
        }
    }

    suspend fun removeHost(hostId: String) {
        initialized.await()
        storeMutex.withLock {
            val current = _state.value
            val profiles = current.hosts.filterNot { it.hostId == hostId }
            val active = if (hostId == current.activeHostId) profiles.firstOrNull()?.hostId else current.activeHostId
            save(profiles, active)
            links.remove(hostId)?.close()
            _state.update { it.copy(hosts = profiles, activeHostId = active, hostStates = it.hostStates - hostId) }
        }
    }

    suspend fun diagnostics(hostId: String): RelayDiagnostics {
        val target = link(hostId)
        return RelayDiagnostics(target.api.health(target.profile.relayUrl),
            target.api.hosts(target.profile.relayUrl, target.profile.token), target.socket.status.value.state)
    }

    suspend fun refresh(hostId: String) {
        val link = link(hostId)
        refresh(link)
    }

    private suspend fun refresh(link: HostLink) {
        val profile = link.profile
        val host = link.api.hosts(profile.relayUrl, profile.token).firstOrNull { it.id == profile.hostId }
        if (host != null) updateHost(link) { it.copy(info = host, error = null) }
        if (host?.online == false) return
        val status = link.socket.request<HostStatus>(Wire.HOST_STATUS)
        updateHost(link) { it.copy(info = status.host, engines = status.engines, error = null) }
        refreshSessions(link)
    }

    private suspend fun refreshSessions(link: HostLink) {
        val result = link.socket.request<SessionsList>(Wire.SESSIONS_LIST)
        val available = result.engines.filter(EngineStatus::available).map(EngineStatus::engine).toSet()
        val listed = result.sessions.map(SessionSummary::id).toSet()
        for (session in result.sessions) {
            if (session.status == Wire.RUNNING) link.socket.trackSession(session.id)
        }
        updateHost(link) { host ->
            val sessions = host.sessions.mapValues { (id, session) ->
                val previous = session.summary
                if (id !in listed && previous != null && previous.engine in available && !previous.archived) {
                    session.copy(summary = previous.copy(status = Wire.DELETED), pending = emptyList())
                } else session
            }.toMutableMap()
            for (summary in result.sessions) {
                val existing = sessions[summary.id] ?: SessionState()
                sessions[summary.id] = existing.withSummary(preferLatest(existing.summary, summary))
            }
            host.copy(sessions = sessions, projects = result.projects ?: host.projects, engines = result.engines, error = null)
        }
        if (result.projects == null) {
            val projects = requestProjects(link)
            updateHost(link) { it.copy(projects = projects) }
        }
        // A process restart loses the in-memory cursors. Recover approvals that
        // were already solicited on running sessions before this socket opened.
        for (summary in result.sessions) {
            if (!summary.acceptsApprovals()) {
                link.warmed.remove(summary.id)
            } else if (link.warmed.add(summary.id) ||
                _state.value.hostStates[link.profile.hostId]?.sessions?.get(summary.id)?.pending?.isNotEmpty() == true
            ) {
                scope.launch {
                    attempt(link) {
                        try {
                            loadSession(link, summary.id, false)
                        } catch (error: Exception) {
                            link.warmed.remove(summary.id)
                            throw error
                        }
                    }
                }
            }
        }
    }

    suspend fun loadSession(hostId: String, sessionId: String): SessionDetail = loadSession(link(hostId), sessionId, false)

    private suspend fun loadSession(link: HostLink, sessionId: String, afterGap: Boolean): SessionDetail =
        link.sessionLoadLocks.computeIfAbsent(sessionId) { Mutex() }.withLock {
            link.socket.trackSession(sessionId)
            val before = _state.value.hostStates[link.profile.hostId]?.sessions?.get(sessionId)
            val revision = before?.revision ?: 0L
            updateSession(link, sessionId) { it.copy(loadingHistory = true) }
            try {
                val detail = link.socket.request<SessionDetail>(Wire.SESSIONS_GET, sessionId,
                    ProtocolJson.encodeToJsonElement(SessionGet(historyLimit = 80)))
                val cursor = detail.nextBeforeIndex
                    ?.takeIf { it > 0 && (detail.hasMoreHistory || detail.historyTruncated) }
                updateSession(link, sessionId) { current ->
                    val prefix = earlierHistoryPrefix(
                        current.rawHistory, current.nextBeforeIndex ?: 0, detail.history, cursor,
                    )
                    val history = prependTimelineHistory(prefix, detail.history)
                    val merged = mergeTimelineHistory(history, current.recent, current.revision, revision, afterGap,
                        current.timeline.filter(TimelineEvent::isUnconfirmedUserMessage))
                    val rebuilt = TimelineCoalescer.reduce(merged)
                    val summary = preferLatest(current.summary, detail.session)
                    val pending = current.pendingFromSnapshot(detail, summary, before)
                    val timeline = pending.fold(rebuilt) { state, event -> TimelineCoalescer.append(state, event) }.timeline
                    val next = if (prefix.isEmpty()) cursor else current.nextBeforeIndex
                    current.withSummary(summary).copy(
                        timeline = timeline, pending = pending, rawHistory = merged,
                        historyVersion = current.historyVersion + 1L, nextBeforeIndex = next,
                        hasMoreHistory = next != null,
                        historyTruncated = if (prefix.isEmpty()) detail.historyTruncated else current.historyTruncated,
                    )
                }
                link.warmed.add(sessionId)
                detail
            } finally {
                updateSession(link, sessionId) { it.copy(loadingHistory = false) }
            }
        }

    suspend fun loadOlderHistory(hostId: String, sessionId: String): Boolean {
        val link = link(hostId)
        val cursor = _state.value.hostStates[hostId]?.sessions?.get(sessionId)?.nextBeforeIndex ?: return false
        return link.sessionLoadLocks.computeIfAbsent(sessionId) { Mutex() }.withLock {
            val current = _state.value.hostStates[hostId]?.sessions?.get(sessionId)
            if (current == null || !current.hasMoreHistory || current.nextBeforeIndex != cursor || current.loadingOlderHistory) {
                return@withLock false
            }
            updateSession(link, sessionId) { it.copy(loadingOlderHistory = true) }
            try {
                val older = link.socket.request<SessionDetail>(Wire.SESSIONS_GET, sessionId,
                    ProtocolJson.encodeToJsonElement(SessionGet(historyLimit = 80, beforeIndex = cursor)))
                val next = older.nextBeforeIndex
                    ?.takeIf { it in 1 until cursor && (older.hasMoreHistory || older.historyTruncated) }
                updateSession(link, sessionId) { latest ->
                    val raw = prependTimelineHistory(older.history, latest.rawHistory)
                    val merged = mergeTimelineHistory(raw, latest.recent, latest.revision, latest.revision, false,
                        latest.timeline.filter(TimelineEvent::isUnconfirmedUserMessage))
                    val timeline = latest.pending.fold(TimelineCoalescer.reduce(merged), TimelineCoalescer::append).timeline
                    latest.copy(
                        rawHistory = merged, timeline = timeline,
                        historyVersion = latest.historyVersion + 1L, nextBeforeIndex = next, hasMoreHistory = next != null,
                        historyTruncated = older.historyTruncated,
                    )
                }
                older.history.isNotEmpty()
            } finally {
                updateSession(link, sessionId) { it.copy(loadingOlderHistory = false) }
            }
        }
    }

    suspend fun listModels(hostId: String) = link(hostId).socket.request<ModelList>(Wire.MODELS_LIST).models

    suspend fun captureHostScreenshot(hostId: String, display: Int = 0): HostScreenshotResponse =
        link(hostId).socket.request(Wire.HOST_SCREENSHOT,
            data = ProtocolJson.encodeToJsonElement(HostScreenshotRequest(display = display)))

    suspend fun desktopQuota(hostId: String): QuotaSummary = link(hostId).socket.request(Wire.QUOTA_GET)

    suspend fun listCommands(hostId: String, sessionId: String? = null, cwd: String? = null): List<CommandInfo> =
        link(hostId).socket.request<CommandsList>(Wire.COMMANDS_LIST, sessionId,
            ProtocolJson.encodeToJsonElement(CommandsListRequest(cwd))).commands

    suspend fun listFiles(hostId: String, sessionId: String, path: String? = null): FilesListResponse =
        link(hostId).socket.request(Wire.FILES_LIST, sessionId, ProtocolJson.encodeToJsonElement(FilesListRequest(path)))

    suspend fun stageFile(hostId: String, sessionId: String, path: String): AttachmentRef =
        link(hostId).socket.request(Wire.FILES_DOWNLOAD, sessionId, ProtocolJson.encodeToJsonElement(FilesDownloadRequest(path)))

    suspend fun downloadClientAttachment(
        hostId: String,
        attachment: AttachmentRef,
        destFile: File,
        onProgress: (downloaded: Long, total: Long?) -> Unit = { _, _ -> },
    ) {
        val target = link(hostId)
        target.api.downloadClientAttachment(target.profile.relayUrl, target.profile.token, attachment.id, destFile,
            crypto = target.crypto, reference = attachment, onProgress = onProgress)
    }

    suspend fun listWorkspaces(hostId: String) = link(hostId).socket.request<WorkspaceList>(Wire.WORKSPACES_LIST).workspaces

    suspend fun listProjects(hostId: String): List<ProjectInfo> {
        val link = link(hostId)
        val projects = requestProjects(link)
        updateHost(link) { it.copy(projects = projects) }
        return projects
    }

    private suspend fun requestProjects(link: HostLink): List<ProjectInfo> = try {
        link.socket.request<ProjectList>(Wire.PROJECTS_LIST).projects
    } catch (error: RelayException) {
        if (error.wireError.code != "method_not_found") throw error
        emptyList()
    }

    suspend fun createSession(hostId: String, body: SessionCreate): SessionSummary {
        val link = link(hostId)
        val result = link.socket.request<SessionSummary>(Wire.SESSIONS_CREATE, data = ProtocolJson.encodeToJsonElement(body))
        link.socket.trackSession(result.id)
        updateSession(link, result.id) { it.withSummary(preferLatest(it.summary, result)) }
        return result
    }

    suspend fun updateSession(hostId: String, sessionId: String, body: SessionUpdate): SessionSummary {
        val link = link(hostId)
        val result = link.socket.request<SessionSummary>(Wire.SESSIONS_UPDATE, sessionId, ProtocolJson.encodeToJsonElement(body))
        updateSession(link, sessionId) { it.withSummary(preferLatest(it.summary, result)) }
        return result
    }

    suspend fun deleteSession(hostId: String, sessionId: String) {
        val link = link(hostId)
        link.socket.requestData(Wire.SESSIONS_DELETE, sessionId)
        updateSession(link, sessionId) { it.copy(summary = it.summary?.copy(status = Wire.DELETED), pending = emptyList()) }
    }

    suspend fun uploadAttachment(
        hostId: String,
        source: UploadSource,
        onProgress: (uploaded: Long, total: Long?) -> Unit = { _, _ -> },
    ): AttachmentRef {
        val target = link(hostId)
        return target.api.uploadAttachment(target.profile.relayUrl, target.profile.token, source, target.crypto, onProgress)
    }

    suspend fun sendPrompt(hostId: String, sessionId: String, text: String, attachments: List<AttachmentRef> = emptyList()) {
        require(text.isNotBlank() || attachments.isNotEmpty()) { "请输入任务消息或添加附件" }
        val target = link(hostId)
        val summary = _state.value.hostStates[hostId]?.sessions?.get(sessionId)?.summary
        val localId = UUID.randomUUID().toString()
        val message = TimelineEvent(Wire.USER_MESSAGE, sessionId, summary?.engine ?: Wire.ACP,
            timestamp = Instant.now().toString(), text = text, status = "pending",
            data = attachments.takeIf { it.isNotEmpty() }?.let { files ->
                buildJsonObject { put("attachments", ProtocolJson.encodeToJsonElement(files)) }
            },
            localSendId = localId, awaitingUserEcho = true,
        )
        updateSession(target, sessionId) { it.applyTimelineEvent(message) }
        try {
            target.socket.trackSession(sessionId)
            target.socket.requestData(Wire.SESSIONS_SEND, sessionId, ProtocolJson.encodeToJsonElement(SessionSend(text, attachments)))
            // Desktop echoes through its transcript. Idle ACP submissions can be shown
            // without a badge immediately and still reconcile their subsequent echo.
            val status = if (summary?.status == Wire.RUNNING || summary?.engine == Wire.DESKTOP) "queued" else null
            updateSession(target, sessionId) { it.finishLocalSend(localId, status) }
        } catch (error: Exception) {
            updateSession(target, sessionId) { it.finishLocalSend(localId, "failed") }
            throw error
        }
    }

    suspend fun cancelSession(hostId: String, sessionId: String) {
        link(hostId).socket.requestData(Wire.SESSIONS_CANCEL, sessionId)
    }

    suspend fun setApproval(hostId: String, sessionId: String, policy: String): SessionSummary {
        val link = link(hostId)
        val result = link.socket.request<SessionSummary>(Wire.SESSIONS_SET_APPROVAL, sessionId,
            ProtocolJson.encodeToJsonElement(ApprovalPolicySet(policy)))
        updateSession(link, sessionId) { it.withSummary(preferLatest(it.summary, result)) }
        return result
    }

    suspend fun respondPermission(
        hostId: String,
        sessionId: String,
        permissionId: String,
        decision: String,
        answers: List<AskQuestionAnswer>? = null,
        reason: String? = null,
    ) {
        val link = link(hostId)
        link.socket.requestData(Wire.PERMISSION_RESPOND, sessionId,
            ProtocolJson.encodeToJsonElement(PermissionRespond(permissionId, decision, answers, reason)))
        updateSession(link, sessionId) { it.copy(pending = it.pending.filterNot { item -> item.permissionId == permissionId }) }
    }

    private suspend fun save(profiles: List<HostProfile>, active: String?) {
        withContext(Dispatchers.IO) { store.save(StoredHosts(profiles, active)) }
    }

    private suspend fun link(hostId: String): HostLink {
        initialized.await()
        return links[hostId] ?: throw IOException("主机未配对")
    }

    private fun attach(profile: HostProfile, pairedApi: RelayApiClient? = null) {
        val client = pairedApi ?: profile.tlsPin?.let { pin ->
            RelayApiClient.pinned(transport, RelayAddresses.origin(profile.relayUrl, pin), pin)
        } ?: api
        val pinnedOrigin = client.pinnedOrigin ?: if (profile.e2eeEnabled) RelayAddresses.origin(profile.relayUrl) else null
        val socket = RelaySocketManager(profile.hostId, profile.wsUrl, profile.token, scope, client.client, pinnedOrigin, profile.e2eeKey)
        val link = HostLink(profile, socket, client)
        links.put(profile.hostId, link)?.close()
        link.jobs += scope.launch {
            val grace = ReconnectGrace()
            var lastResume = foregroundResumes.value
            socket.status.combine(foregroundResumes) { status, resume ->
                status to if (status.state.isReconnecting) resume else null
            }.distinctUntilChanged().collectLatest { (status, resume) ->
                val remaining = grace.remaining(status.state, SystemClock.elapsedRealtime(), resume != null && resume != lastResume)
                if (resume != null) lastResume = resume
                updateHost(link) { it.copy(socketState = status.state, error = status.detail, withinReconnectGrace = remaining > 0L) }
                if (status.state == SocketState.CONNECTED) syncConnectedHost(link)
                if (remaining > 0L) {
                    delay(remaining)
                    updateHost(link) { it.copy(withinReconnectGrace = false) }
                }
            }
        }
        link.jobs += scope.launch {
            socket.events.collect { update ->
                attempt(link) {
                    when (update) {
                        is SocketUpdate.Gap -> {
                            link.gaps.add(update.sessionId)
                            recoverGaps(link)
                        }
                        is SocketUpdate.Message -> receive(link, update.envelope)
                    }
                }
            }
        }
        socket.setEnabled(monitoring)
    }

    private suspend fun syncConnectedHost(link: HostLink) {
        link.warmed.clear()
        attempt(link) { refresh(link) }
        attempt(link) { recoverGaps(link) }
        val active = activeSession ?: return
        val hostId = link.profile.hostId
        if (active.hostId == hostId && links[hostId] === link &&
            link.socket.status.value.state == SocketState.CONNECTED &&
            _state.value.hostStates[hostId]?.info?.online != false
        ) {
            attempt(link) { loadSession(link, active.sessionId, false) }
        }
    }

    private suspend fun recoverGaps(link: HostLink) {
        link.gapMutex.withLock {
            if (link.gaps.isEmpty()) return
            for (sessionId in link.gaps.toList()) {
                try {
                    loadSession(link, sessionId, true)
                    link.gaps.remove(sessionId)
                } catch (error: RelayException) {
                    if (error.wireError.code != "not_found") throw error
                    link.gaps.remove(sessionId)
                    updateSession(link, sessionId) { it.copy(summary = it.summary?.copy(status = Wire.DELETED), pending = emptyList()) }
                }
            }
            refreshSessions(link)
        }
    }

    private suspend fun receive(link: HostLink, envelope: Envelope) {
        val data = envelope.data ?: return
        when (envelope.method) {
            Wire.HOST_STATUS -> {
                val presence = ProtocolJson.decodeFromJsonElement<HostInfo>(data)
                val wasOnline = _state.value.hostStates[link.profile.hostId]?.info?.online == true
                updateHost(link) { it.copy(info = presence) }
                if (presence.online && !wasOnline && link.socket.status.value.state == SocketState.CONNECTED) {
                    scope.launch { syncConnectedHost(link) }
                }
            }
            Wire.SESSION_STATUS -> {
                val summary = ProtocolJson.decodeFromJsonElement<SessionSummary>(data)
                if (summary.id != envelope.sessionId) return
                updateSession(link, summary.id) { current ->
                    val partial = summary.createdAt == null
                    val patch = if (!partial || (data as? JsonObject)?.containsKey("archived") == true) summary
                        else summary.copy(archived = current.summary?.archived ?: summary.archived)
                    current.withSummary(preferLatest(current.summary, patch, partial = partial))
                }
            }
            Wire.TIMELINE_EVENT -> {
                val event = ProtocolJson.decodeFromJsonElement<TimelineEvent>(data)
                if (event.sessionId != envelope.sessionId) return
                updateSession(link, event.sessionId) { it.applyTimelineEvent(event) }
                if (links[link.profile.hostId] === link) _events.emit(HostEvent(link.profile.hostId, event))
            }
        }
    }

    private suspend fun attempt(link: HostLink, action: suspend () -> Unit) {
        try {
            action()
        } catch (error: Exception) {
            if (error is CancellationException) throw error
            updateHost(link) { it.copy(error = error.message ?: "Relay 请求失败") }
        }
    }

    private suspend fun <T> recoverable(action: suspend () -> T): T? = try {
        action()
    } catch (error: Exception) {
        if (error is CancellationException) throw error
        null
    }

    private fun updateHost(link: HostLink, change: (HostState) -> HostState) {
        val id = link.profile.hostId
        _state.update { state ->
            if (links[id] !== link) state else {
                val host = state.hostStates[id] ?: HostState()
                state.copy(hostStates = state.hostStates + (id to change(host)))
            }
        }
    }

    private fun updateSession(link: HostLink, sessionId: String, change: (SessionState) -> SessionState) =
        updateHost(link) { host ->
            val current = host.sessions[sessionId] ?: SessionState()
            host.copy(sessions = host.sessions + (sessionId to change(current)))
        }

    private data class ActiveSession(val hostId: String, val sessionId: String)

    private class HostLink(val profile: HostProfile, val socket: RelaySocketManager, val api: RelayApiClient) {
        val crypto = profile.e2eeKey?.let { E2EECrypto(it, profile.hostId) }
        val jobs = mutableListOf<Job>()
        val gaps = ConcurrentHashMap.newKeySet<String>()
        val warmed = ConcurrentHashMap.newKeySet<String>()
        val gapMutex = Mutex()
        val sessionLoadLocks = ConcurrentHashMap<String, Mutex>()

        fun close() {
            for (job in jobs) job.cancel()
            socket.close()
        }
    }
}
