package com.androidagy.app.data.protocol

import kotlinx.serialization.ExperimentalSerializationApi
import kotlinx.serialization.Serializable
import kotlinx.serialization.Transient
import kotlinx.serialization.json.Json
import kotlinx.serialization.json.JsonArray
import kotlinx.serialization.json.JsonElement
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.decodeFromJsonElement

@OptIn(ExperimentalSerializationApi::class)
val ProtocolJson = Json {
    ignoreUnknownKeys = true
    explicitNulls = false
}

object Wire {
    const val VERSION = 1
    const val MAX_FRAME_BYTES = 2 * 1024 * 1024
    const val MAX_ATTACHMENT_BYTES = 20L * 1024 * 1024
    const val REQUEST = "request"
    const val RESPONSE = "response"
    const val EVENT = "event"

    const val ACP = "acp"
    const val DESKTOP = "desktop"
    const val ASK = "ask"
    const val AUTO = "auto"
    const val ALLOW_ONCE = "allow_once"
    const val ALLOW_SESSION = "allow_session"
    const val DENY = "deny"
    const val RUNNING = "running"
    const val IDLE = "idle"
    const val DELETED = "deleted"
    const val FAILED = "error"

    const val USER_MESSAGE = "user_message"
    const val THOUGHT_DELTA = "thought_delta"
    const val TEXT_DELTA = "text_delta"
    const val TOOL_CALL = "tool_call"
    const val TOOL_UPDATE = "tool_update"
    const val DIFF = "diff"
    const val STATUS_CHANGE = "status_change"
    const val PERMISSION_REQUEST = "permission_request"
    const val PERMISSION_RESPONSE = "permission_response"
    const val ERROR = "error"
    const val DONE = "done"
    const val USAGE_UPDATE = "usage_update"
    const val PLAN_UPDATE = "plan_update"

    const val HOST_STATUS = "host.status"
    const val HOST_SCREENSHOT = "host.screenshot"
    const val TIMELINE_EVENT = "timeline.event"
    const val SESSION_STATUS = "session.status"
    const val EVENTS_REPLAY = "events.replay"
    const val ENCRYPTED_FRAME = "e2ee.frame"
    const val SESSIONS_LIST = "sessions.list"
    const val SESSIONS_GET = "sessions.get"
    const val SESSIONS_CREATE = "sessions.create"
    const val SESSIONS_SEND = "sessions.send"
    const val SESSIONS_CANCEL = "sessions.cancel"
    const val SESSIONS_UPDATE = "sessions.update"
    const val SESSIONS_DELETE = "sessions.delete"
    const val SESSIONS_SET_APPROVAL = "sessions.set_approval_policy"
    const val PERMISSION_RESPOND = "permission.respond"
    const val MODELS_LIST = "models.list"
    const val WORKSPACES_LIST = "workspaces.list"
    const val PROJECTS_LIST = "projects.list"
    const val QUOTA_GET = "quota.get"
    const val COMMANDS_LIST = "commands.list"
    const val FILES_LIST = "files.list"
    const val FILES_DOWNLOAD = "files.download"
}

@Serializable
data class Envelope(
    val v: Int,
    val type: String,
    val method: String,
    val id: String? = null,
    val hostId: String? = null,
    val sessionId: String? = null,
    val seq: Long = 0L,
    val data: JsonElement? = null,
    val error: WireError? = null,
)

@Serializable
data class WireError(val code: String, val message: String)

@Serializable
data class ErrorResponse(val error: WireError)

@Serializable
data class HealthResponse(val status: String)

@Serializable
data class HostInfo(
    val id: String,
    val name: String,
    val online: Boolean,
    val lastSeen: String? = null,
    val mode: String? = null,
)

@Serializable
data class EngineStatus(val engine: String, val available: Boolean, val detail: String? = null)

@Serializable
data class HostStatus(val host: HostInfo, val engines: List<EngineStatus>)

@Serializable
data class HostScreenshotRequest(val display: Int = 0, val maxWidth: Int = 0, val quality: Int = 0)

@Serializable
data class HostScreenshotResponse(
    val mimeType: String,
    val width: Int,
    val height: Int,
    val display: Int,
    val displayCount: Int,
    val sizeBytes: Int,
    val capturedAt: String,
    val dataBase64: String,
)

@Serializable
data class UsageMetrics(
    val inputTokens: Long? = null,
    val outputTokens: Long? = null,
    val cachedReadTokens: Long? = null,
    val cachedWriteTokens: Long? = null,
    val thoughtTokens: Long? = null,
    val totalTokens: Long? = null,
    val contextTokens: Long? = null,
    val contextWindow: Long? = null,
    val cacheHitPercent: Double? = null,
    val tokensPerSecond: Double? = null,
    val durationMs: Long? = null,
)

@Serializable
data class SessionUsage(
    val latest: UsageMetrics? = null,
    val cumulative: UsageMetrics? = null,
    val turnCount: Int = 0,
)

@Serializable
data class SessionSummary(
    val id: String,
    val engine: String,
    val status: String,
    val title: String? = null,
    val cwd: String? = null,
    val model: String? = null,
    val projectId: String? = null,
    val projectName: String? = null,
    val archived: Boolean = false,
    val mode: String? = null,
    val effort: String? = null,
    val approvalPolicy: String? = null,
    val createdAt: String? = null,
    val updatedAt: String? = null,
    val initialPromptError: String? = null,
    val usage: SessionUsage? = null,
    val availableModels: List<ModelInfo>? = null,
    val availableEfforts: List<String>? = null,
    val modelName: String? = null,
    val projectPath: String? = null,
    val availableModes: List<String>? = null,
)

@Serializable
data class TimelineEvent(
    val type: String,
    val sessionId: String,
    val engine: String,
    val timestamp: String? = null,
    val text: String? = null,
    val status: String? = null,
    val toolCallId: String? = null,
    val title: String? = null,
    val permissionId: String? = null,
    val decision: String? = null,
    val errorCode: String? = null,
    val stepIndex: Long? = null,
    val source: String? = null,
    val model: String? = null,
    val inputTokens: Long? = null,
    val outputTokens: Long? = null,
    val data: JsonElement? = null,
    val usage: UsageMetrics? = null,
    val modelName: String? = null,
    @Transient internal val localSendId: String? = null,
    @Transient internal val awaitingUserEcho: Boolean = false,
) {
    val attachments: List<AttachmentRef>
        get() {
            if (type != Wire.USER_MESSAGE) return emptyList()
            val values = (data as? JsonObject)?.get("attachments") as? JsonArray ?: return emptyList()
            return values.mapNotNull { value ->
                runCatching { ProtocolJson.decodeFromJsonElement<AttachmentRef>(value) }.getOrNull()
            }
        }
}

@Serializable
data class SessionCreate(
    val engine: String? = null,
    val title: String? = null,
    val cwd: String? = null,
    val model: String? = null,
    val projectId: String? = null,
    val environmentId: String? = null,
    val mode: String? = null,
    val effort: String? = null,
    val approvalPolicy: String? = null,
    val prompt: String? = null,
    val attachments: List<AttachmentRef> = emptyList(),
)

@Serializable
data class SessionUpdate(
    val title: String? = null,
    val model: String? = null,
    val archived: Boolean? = null,
    val mode: String? = null,
    val effort: String? = null,
    val approvalPolicy: String? = null,
)

@Serializable data class SessionSend(val text: String, val attachments: List<AttachmentRef> = emptyList())
@Serializable data class SessionGet(val historyLimit: Int = 0, val beforeIndex: Int? = null)
@Serializable data class SessionDetail(
    val session: SessionSummary,
    val history: List<TimelineEvent>,
    val historyTruncated: Boolean = false,
    val hasMoreHistory: Boolean = false,
    val nextBeforeIndex: Int? = null,
    val pendingPermissions: List<TimelineEvent>? = null,
)
@Serializable data class SessionsList(
    val sessions: List<SessionSummary>,
    val engines: List<EngineStatus>,
    val projects: List<ProjectInfo>? = null,
)
@Serializable data class ProjectInfo(
    val id: String,
    val name: String,
    val path: String? = null,
    val engine: String,
    val sessionCount: Int = 0,
)
@Serializable data class ProjectList(val projects: List<ProjectInfo>)
@Serializable data class CommandInfo(
    val name: String,
    val description: String,
    val category: String,
    val source: String,
    val argumentHint: String? = null,
)
@Serializable data class CommandsListRequest(val cwd: String? = null)
@Serializable data class CommandsList(val commands: List<CommandInfo>)
@Serializable data class FilesListRequest(val path: String? = null)
@Serializable data class FilesDownloadRequest(val path: String)
@Serializable data class FileEntry(
    val name: String,
    val path: String,
    val isDir: Boolean,
    val size: Long = 0,
    val modifiedAt: String? = null,
    val kind: String,
)
@Serializable data class FilesListResponse(
    val root: String,
    val currentPath: String,
    val entries: List<FileEntry>,
)
@Serializable data class AttachmentRef(
    val id: String,
    val name: String,
    val mimeType: String,
    val size: Long,
    val kind: String,
    val localPath: String? = null,
    val downloadUrl: String? = null,
    val ciphertextSha256: String? = null,
)
@Serializable data class ModelInfo(val id: String, val name: String, val engine: String)
@Serializable data class ModelList(val models: List<ModelInfo>)
@Serializable data class QuotaSummary(val description: String? = null, val groups: List<QuotaGroup> = emptyList())
@Serializable data class QuotaGroup(
    val displayName: String,
    val description: String? = null,
    val buckets: List<QuotaBucket> = emptyList(),
)
@Serializable data class QuotaBucket(
    val bucketId: String,
    val displayName: String,
    val description: String? = null,
    val window: String? = null,
    val resetTime: String? = null,
    val remainingFraction: Double? = null,
    val disabled: Boolean = false,
)
@Serializable data class WorkspaceInfo(val path: String, val name: String)
@Serializable data class WorkspaceList(val workspaces: List<WorkspaceInfo>)
@Serializable data class HostsList(val hosts: List<HostInfo>)
@Serializable data class ApprovalPolicySet(val approvalPolicy: String)
@Serializable data class AskQuestionAnswer(
    val question: String? = null,
    val selectedOptionIds: List<String>? = null,
    val writeInResponse: String? = null,
    val skipped: Boolean = false,
)
@Serializable data class PermissionRespond(
    val permissionId: String,
    val decision: String,
    val answers: List<AskQuestionAnswer>? = null,
    val reason: String? = null,
)

@Serializable data class PairCreateRequest(val hostId: String, val hostName: String? = null)
@Serializable data class PairCreateResponse(
    val pairCode: String,
    val pairToken: String,
    val expiresAt: String,
    val qr: PairQrPayload,
)
@Serializable data class PairClaimRequest(val pairCode: String? = null, val pairToken: String? = null, val deviceName: String)
@Serializable data class PairClaimResponse(
    val deviceToken: String,
    val deviceId: String,
    val hostId: String,
    val wsUrl: String,
    val expiresAt: String,
)
@Serializable data class DeviceRevokeRequest(val deviceId: String)
@Serializable data class PairQrPayload(
    val v: Int,
    val relayUrl: String,
    val pairToken: String,
    val hostId: String,
    val expiresAt: String,
    val hostName: String? = null,
    val tlsPin: String? = null,
    val e2eeKey: String? = null,
) {
    override fun toString(): String = "PairQrPayload(v=$v, hostId=$hostId, expiresAt=$expiresAt)"
}
@Serializable data class ReplayRequest(val afterSeq: Long)
@Serializable data class ReplayResponse(val events: List<Envelope>, val oldestSeq: Long, val latestSeq: Long, val gap: Boolean)
