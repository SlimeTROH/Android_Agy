package com.androidagy.app.service

import android.Manifest
import android.annotation.SuppressLint
import android.app.Notification
import android.app.NotificationChannel
import android.app.NotificationManager
import android.app.PendingIntent
import android.app.Service
import android.content.Context
import android.content.Intent
import android.content.pm.PackageManager
import android.content.pm.ServiceInfo
import android.media.AudioAttributes
import android.os.Build
import android.os.IBinder
import android.os.SystemClock
import android.provider.Settings
import androidx.core.app.NotificationCompat
import androidx.core.app.ServiceCompat
import androidx.core.content.ContextCompat
import com.androidagy.app.AgyApplication
import com.androidagy.app.MainActivity
import com.androidagy.app.R
import com.androidagy.app.data.network.SocketState
import com.androidagy.app.data.repository.CompletionAlerts
import com.androidagy.app.data.repository.TaskAlertKind
import com.androidagy.app.data.repository.alertKind
import com.androidagy.app.data.repository.formatAlertDisplay
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.cancel
import kotlinx.coroutines.currentCoroutineContext
import kotlinx.coroutines.ensureActive
import kotlinx.coroutines.flow.combine
import kotlinx.coroutines.flow.distinctUntilChanged
import kotlinx.coroutines.flow.map
import kotlinx.coroutines.launch

class AgyMonitorService : Service() {
    private val scope = CoroutineScope(SupervisorJob() + Dispatchers.Main.immediate)
    private val agy get() = application as AgyApplication
    private val manager get() = getSystemService(NotificationManager::class.java)
    private val approvalNotifications = mutableMapOf<String, Int>()
    private val approvalsInFlight = mutableSetOf<ApprovalNotificationKey>()
    private var started = false
    private var observing = false
    private var latestStartId = 0

    override fun onBind(intent: Intent?): IBinder? = null

    override fun onStartCommand(intent: Intent?, flags: Int, startId: Int): Int {
        latestStartId = startId
        val backgroundEnabled = agy.settings.value.backgroundEnabled
        if (!backgroundEnabled && intent?.action != ACTION_APPROVAL_DECISION) {
            stopSelf(startId)
            return START_NOT_STICKY
        }

        if (!started) {
            createChannels(manager)
            val type = if (Build.VERSION.SDK_INT >= 34) ServiceInfo.FOREGROUND_SERVICE_TYPE_SPECIAL_USE else 0
            ServiceCompat.startForeground(this, STATUS_ID, statusNotification(0, 0), type)
            started = true
        }
        if (backgroundEnabled && !observing) {
            observing = true
            observeConnections()
            observeForegroundSession()
            observeApprovals()
            observeTaskEvents()
        }

        intent?.let { parseApprovalNotificationAction(it.action, it::getStringExtra) }
            ?.let(::handleApprovalDecision)
        stopIfTemporary()
        return if (backgroundEnabled) START_STICKY else START_NOT_STICKY
    }

    private fun handleApprovalDecision(action: ApprovalNotificationAction) {
        val key = action.key
        if (!approvalsInFlight.add(key)) return
        val tag = key.tag
        val id = approvalNotifications.remove(tag) ?: alertNotificationId(tag)
        manager.cancel(tag, id)

        scope.launch {
            try {
                agy.repository.respondPermission(key.hostId, key.sessionId, key.permissionId, action.decision.value)
            } catch (failure: Exception) {
                // A request timeout can occur while the service itself remains active.
                currentCoroutineContext().ensureActive()
                if (!agy.repository.isForegroundSession(key.hostId, key.sessionId)) {
                    val fallback = alert(tag, "审批发送失败", "请点此进入对话处理", key.hostId, key.sessionId)
                    if (updateNotification(tag, id, fallback) && observing &&
                        agy.repository.state.value.pendingApprovals.any {
                            it.hostId == key.hostId && it.event.sessionId == key.sessionId &&
                                it.event.permissionId == key.permissionId
                        }
                    ) {
                        approvalNotifications[tag] = id
                    }
                }
            } finally {
                approvalsInFlight.remove(key)
                stopIfTemporary()
            }
        }
    }

    private fun stopIfTemporary() {
        if (!agy.settings.value.backgroundEnabled && approvalsInFlight.isEmpty()) stopSelf(latestStartId)
    }

    override fun onDestroy() {
        scope.cancel()
        approvalNotifications.forEach { (tag, id) -> manager.cancel(tag, id) }
        approvalNotifications.clear()
        stopForeground(STOP_FOREGROUND_REMOVE)
        super.onDestroy()
    }

    private fun observeConnections() = scope.launch {
        agy.repository.state.map { state ->
            val online = state.hostStates.values.count { it.socketState == SocketState.CONNECTED && it.info?.online == true }
            online to state.hosts.size
        }.distinctUntilChanged().collect { (online, total) ->
            updateNotification(null, STATUS_ID, statusNotification(online, total))
        }
    }

    private fun observeForegroundSession() = scope.launch {
        agy.repository.foregroundSession.collect { session ->
            if (session == null) return@collect
            for (posted in manager.activeNotifications) {
                val tag = posted.tag ?: continue
                val parts = tag.split('/', limit = 4)
                if (parts.size != 4 || (parts[0] != "approval" && parts[0] != "task")) continue
                if (parts[1] != session.hostId || parts[2] != session.sessionId) continue
                manager.cancel(tag, posted.id)
                approvalNotifications.remove(tag)
            }
        }
    }

    private fun observeApprovals() = scope.launch {
        agy.repository.state.map { it.pendingApprovals }
            .combine(agy.notificationPermission) { approvals, allowed -> if (allowed) approvals else emptyList() }
            .distinctUntilChanged()
            .combine(agy.repository.foregroundSession) { approvals, _ -> approvals }
            .collect { approvals ->
                val current = mutableMapOf<String, Int>()
                for (approval in approvals) {
                    val event = approval.event
                    if (agy.repository.isForegroundSession(approval.hostId, event.sessionId)) continue
                    val permissionId = event.permissionId?.takeIf(String::isNotBlank) ?: continue
                    val kind = event.alertKind()
                    if (kind != TaskAlertKind.APPROVAL && kind != TaskAlertKind.CHOICE) continue
                    val key = ApprovalNotificationKey(approval.hostId, event.sessionId, permissionId)
                    if (key in approvalsInFlight) continue
                    val tag = key.tag
                    val existingId = approvalNotifications[tag]
                    if (existingId != null) {
                        current[tag] = existingId
                        continue
                    }
                    val summary = agy.repository.state.value.hostStates[approval.hostId]?.sessions?.get(event.sessionId)?.summary
                    val display = formatAlertDisplay(kind, event.sessionId, summary, event.title)
                    val actions = quickApprovalDecisions(kind).map { decision ->
                        approvalAction(ApprovalNotificationAction(key, decision))
                    }
                    val notice = alert(tag, display.title, display.detail, approval.hostId, event.sessionId, actions)
                    val id = alertNotificationId(tag)
                    if (updateNotification(tag, id, notice)) current[tag] = id
                }
                approvalNotifications.forEach { (tag, id) ->
                    if (tag !in current) manager.cancel(tag, id)
                }
                approvalNotifications.clear()
                approvalNotifications.putAll(current)
            }
    }

    private fun observeTaskEvents() = scope.launch {
        val completions = CompletionAlerts()
        agy.repository.events.collect { update ->
            val now = SystemClock.elapsedRealtime()
            if (!completions.accept(update, now)) return@collect
            val sessionId = update.event.sessionId
            if (agy.repository.isForegroundSession(update.hostId, sessionId)) return@collect
            val tag = "task/${update.hostId}/$sessionId/$now"
            val summary = agy.repository.state.value.hostStates[update.hostId]?.sessions?.get(sessionId)?.summary
            val display = formatAlertDisplay(TaskAlertKind.COMPLETION, sessionId, summary, update.event.title)
            updateNotification(tag, alertNotificationId(tag),
                alert(tag, display.title, display.detail, update.hostId, sessionId))
        }
    }

    private fun statusNotification(online: Int, total: Int): Notification {
        val launch = Intent(this, MainActivity::class.java).addFlags(Intent.FLAG_ACTIVITY_SINGLE_TOP)
        val pending = PendingIntent.getActivity(this, STATUS_ID, launch, PendingIntent.FLAG_IMMUTABLE or PendingIntent.FLAG_UPDATE_CURRENT)
        val detail = if (total == 0) "配对主机后开始监控" else "$online / $total 台主机在线"
        return NotificationCompat.Builder(this, CHANNEL_STATUS)
            .setSmallIcon(R.drawable.ic_monitor)
            .setContentTitle("AndroidAgy 后台监控")
            .setContentText(detail)
            .setContentIntent(pending)
            .setCategory(NotificationCompat.CATEGORY_SERVICE)
            .setOnlyAlertOnce(true)
            .setOngoing(true)
            .build()
    }

    private fun approvalAction(action: ApprovalNotificationAction): NotificationCompat.Action {
        val intent = Intent(this, AgyMonitorService::class.java).setAction(ACTION_APPROVAL_DECISION)
        for ((name, value) in action.extras()) intent.putExtra(name, value)
        val pending = PendingIntent.getForegroundService(this, action.requestCode, intent,
            PendingIntent.FLAG_IMMUTABLE or PendingIntent.FLAG_UPDATE_CURRENT)
        return NotificationCompat.Action.Builder(0, action.decision.label, pending).build()
    }

    private fun alert(
        tag: String,
        title: String,
        detail: String,
        hostId: String,
        sessionId: String,
        actions: List<NotificationCompat.Action> = emptyList(),
    ): Notification = buildAlert(this, tag, title, detail, MainActivity.sessionIntent(this, hostId, sessionId), actions)

    @SuppressLint("MissingPermission")
    private fun updateNotification(tag: String?, id: Int, notification: Notification): Boolean {
        if (!notificationsAllowed(this)) return false
        manager.notify(tag, id, notification)
        return true
    }

    companion object {
        private const val STATUS_ID = 972
        private const val CHANNEL_STATUS = "agy-connection"
        private const val CHANNEL_ALERTS = "agy-alerts-popup-v3"

        internal fun prepareNotificationChannels(context: Context) {
            createChannels(context.getSystemService(NotificationManager::class.java))
        }

        private fun createChannels(manager: NotificationManager) {
            manager.deleteNotificationChannel("agy-approval")
            manager.deleteNotificationChannel("agy-task")
            manager.deleteNotificationChannel("agy-alerts-popup-v2")
            manager.createNotificationChannels(listOf(
                NotificationChannel(CHANNEL_STATUS, "连接状态", NotificationManager.IMPORTANCE_LOW).apply {
                    description = "后台 WebSocket 连接状态"
                    setShowBadge(false)
                },
                NotificationChannel(CHANNEL_ALERTS, "重要提醒（审批/选择/完成）", NotificationManager.IMPORTANCE_HIGH).apply {
                    description = "需要审批、需要选择或任务完成时弹出顶部提醒"
                    enableVibration(true)
                    vibrationPattern = longArrayOf(0, 180, 100, 180)
                    enableLights(true)
                    setSound(Settings.System.DEFAULT_NOTIFICATION_URI, AudioAttributes.Builder()
                        .setUsage(AudioAttributes.USAGE_NOTIFICATION)
                        .setContentType(AudioAttributes.CONTENT_TYPE_SONIFICATION)
                        .build())
                    lockscreenVisibility = Notification.VISIBILITY_PUBLIC
                },
            ))
        }

        private fun alertNotificationId(tag: String): Int = tag.hashCode()

        private fun buildAlert(
            context: Context,
            tag: String,
            title: String,
            detail: String,
            launch: Intent,
            actions: List<NotificationCompat.Action> = emptyList(),
        ): Notification {
            val flags = PendingIntent.FLAG_IMMUTABLE or PendingIntent.FLAG_UPDATE_CURRENT
            val pending = PendingIntent.getActivity(context, tag.hashCode(), launch, flags)
            return NotificationCompat.Builder(context, CHANNEL_ALERTS)
                .setSmallIcon(R.drawable.ic_monitor)
                .setContentTitle(title)
                .setContentText(detail)
                .setStyle(NotificationCompat.BigTextStyle().bigText(detail))
                .setContentIntent(pending)
                .setPriority(NotificationCompat.PRIORITY_HIGH)
                .setCategory(NotificationCompat.CATEGORY_MESSAGE)
                .setDefaults(NotificationCompat.DEFAULT_ALL)
                .setVisibility(NotificationCompat.VISIBILITY_PUBLIC)
                .setTicker(title)
                .setWhen(System.currentTimeMillis())
                .setShowWhen(true)
                .setOnlyAlertOnce(false)
                .setAutoCancel(true)
                .apply { actions.forEach { addAction(it) } }
                .build()
        }

        @SuppressLint("MissingPermission")
        fun sendTestAlert(context: Context): Boolean {
            val manager = context.getSystemService(NotificationManager::class.java)
            createChannels(manager)
            if (!notificationsAllowed(context) ||
                manager.getNotificationChannel(CHANNEL_ALERTS)?.importance == NotificationManager.IMPORTANCE_NONE
            ) return false
            val tag = "test/${SystemClock.elapsedRealtimeNanos()}"
            val launch = Intent(context, MainActivity::class.java).addFlags(Intent.FLAG_ACTIVITY_SINGLE_TOP)
            val notice = buildAlert(context, tag, "任务完成", "对话：示例对话", launch)
            manager.notify(tag, alertNotificationId(tag), notice)
            return true
        }

        fun openAlertChannelSettings(context: Context) {
            createChannels(context.getSystemService(NotificationManager::class.java))
            val channelSettings = Intent(Settings.ACTION_CHANNEL_NOTIFICATION_SETTINGS)
                .putExtra(Settings.EXTRA_APP_PACKAGE, context.packageName)
                .putExtra(Settings.EXTRA_CHANNEL_ID, CHANNEL_ALERTS)
                .addFlags(Intent.FLAG_ACTIVITY_NEW_TASK)
            if (runCatching { context.startActivity(channelSettings) }.isSuccess) return
            context.startActivity(Intent(Settings.ACTION_APP_NOTIFICATION_SETTINGS)
                .putExtra(Settings.EXTRA_APP_PACKAGE, context.packageName)
                .addFlags(Intent.FLAG_ACTIVITY_NEW_TASK))
        }

        fun start(context: Context) = ContextCompat.startForegroundService(context, Intent(context, AgyMonitorService::class.java))

        fun stop(context: Context) = context.stopService(Intent(context, AgyMonitorService::class.java))

        fun notificationsAllowed(context: Context): Boolean {
            val permitted = Build.VERSION.SDK_INT < 33 || ContextCompat.checkSelfPermission(
                context, Manifest.permission.POST_NOTIFICATIONS,
            ) == PackageManager.PERMISSION_GRANTED
            return permitted && context.getSystemService(NotificationManager::class.java).areNotificationsEnabled()
        }
    }
}
