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
import android.os.Build
import android.os.IBinder
import androidx.core.app.NotificationCompat
import androidx.core.app.ServiceCompat
import androidx.core.content.ContextCompat
import com.androidagy.app.AgyApplication
import com.androidagy.app.MainActivity
import com.androidagy.app.R
import com.androidagy.app.data.network.SocketState
import com.androidagy.app.data.protocol.TimelineEvent
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.cancel
import kotlinx.coroutines.flow.combine
import kotlinx.coroutines.flow.distinctUntilChanged
import kotlinx.coroutines.flow.map
import kotlinx.coroutines.launch
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.contentOrNull

class AgyMonitorService : Service() {
    private val scope = CoroutineScope(SupervisorJob() + Dispatchers.Main.immediate)
    private val agy get() = application as AgyApplication
    private val manager get() = getSystemService(NotificationManager::class.java)
    private val approvalTags = mutableSetOf<String>()
    private var started = false

    override fun onBind(intent: Intent?): IBinder? = null

    override fun onStartCommand(intent: Intent?, flags: Int, startId: Int): Int {
        if (!agy.settings.value.backgroundEnabled) {
            stopSelf(startId)
            return START_NOT_STICKY
        }
        if (!started) {
            createChannels()
            val type = if (Build.VERSION.SDK_INT >= 34) ServiceInfo.FOREGROUND_SERVICE_TYPE_SPECIAL_USE else 0
            ServiceCompat.startForeground(this, STATUS_ID, statusNotification(0, 0), type)
            started = true
            agy.setForegroundMonitor(true)
            observeConnections()
            observeApprovals()
            observeTaskEvents()
        }
        return START_STICKY
    }

    override fun onDestroy() {
        scope.cancel()
        approvalTags.forEach { manager.cancel(it, ALERT_ID) }
        approvalTags.clear()
        agy.setForegroundMonitor(false)
        stopForeground(STOP_FOREGROUND_REMOVE)
        super.onDestroy()
    }

    private fun createChannels() {
        manager.createNotificationChannels(listOf(
            NotificationChannel(CHANNEL_STATUS, "连接状态", NotificationManager.IMPORTANCE_LOW).apply {
                description = "后台 WebSocket 连接状态"
                setShowBadge(false)
            },
            NotificationChannel(CHANNEL_APPROVAL, "工具审批", NotificationManager.IMPORTANCE_HIGH).apply {
                description = "工具等待审批时提醒"
            },
            NotificationChannel(CHANNEL_TASK, "任务完成与失败", NotificationManager.IMPORTANCE_HIGH).apply {
                description = "任务结束或发生错误时提醒"
            },
        ))
    }

    private fun observeConnections() = scope.launch {
        agy.repository.state.map { state ->
            val online = state.hostStates.values.count { it.socketState == SocketState.CONNECTED && it.info?.online == true }
            online to state.hosts.size
        }.distinctUntilChanged().collect { (online, total) ->
            updateNotification(null, STATUS_ID, statusNotification(online, total))
        }
    }

    private fun observeApprovals() = scope.launch {
        agy.repository.state.map { it.pendingApprovals }
            .combine(agy.notificationPermission) { approvals, allowed -> if (allowed) approvals else emptyList() }
            .distinctUntilChanged()
            .collect { approvals ->
                val current = mutableSetOf<String>()
                for (approval in approvals) {
                    val event = approval.event
                    val permissionId = event.permissionId?.takeIf(String::isNotBlank) ?: continue
                    val tag = "approval/${approval.hostId}/${event.sessionId}/$permissionId"
                    if (tag in approvalTags) {
                        current += tag
                        continue
                    }
                    val notice = alert(
                        CHANNEL_APPROVAL,
                        "工具等待审批",
                        event.title?.takeIf(String::isNotBlank) ?: "打开会话查看工具参数与 Diff",
                        approval.hostId,
                        event.sessionId,
                    )
                    if (updateNotification(tag, ALERT_ID, notice)) current += tag
                }
                (approvalTags - current).forEach { manager.cancel(it, ALERT_ID) }
                approvalTags.clear()
                approvalTags.addAll(current)
            }
    }

    private fun observeTaskEvents() = scope.launch {
        agy.repository.events.collect { update ->
            val event = update.event
            val failed = event.type == "error" || event.status == "error"
            if (!failed && event.type != "done" && !desktopFinished(event)) return@collect
            val stopReason = (event.data as? JsonObject)?.get("stopReason") as? JsonPrimitive
            val title = when {
                failed -> "任务失败"
                stopReason?.contentOrNull == "cancelled" -> "任务已停止"
                else -> "任务已完成"
            }
            val body = "点按查看任务时间线"
            val tag = "task/${update.hostId}/${event.sessionId}/${event.timestamp.orEmpty()}/$title"
            updateNotification(tag, ALERT_ID, alert(CHANNEL_TASK, title, body, update.hostId, event.sessionId))
        }
    }

    private fun desktopFinished(event: TimelineEvent): Boolean {
        if (event.engine != "desktop" || event.type != "status_change" || event.status != "idle") return false
        val previous = (event.data as? JsonObject)?.get("previousRunState") as? JsonPrimitive
        return previous?.contentOrNull == "RUN_STATE_RUNNING"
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

    private fun alert(channel: String, title: String, detail: String, hostId: String, sessionId: String): Notification {
        val launch = MainActivity.sessionIntent(this, hostId, sessionId)
        val flags = PendingIntent.FLAG_IMMUTABLE or PendingIntent.FLAG_UPDATE_CURRENT
        val pending = PendingIntent.getActivity(this, 0, launch, flags)
        return NotificationCompat.Builder(this, channel)
            .setSmallIcon(R.drawable.ic_monitor)
            .setContentTitle(title)
            .setContentText(detail)
            .setStyle(NotificationCompat.BigTextStyle().bigText(detail))
            .setContentIntent(pending)
            .setVisibility(NotificationCompat.VISIBILITY_PRIVATE)
            .setOnlyAlertOnce(true)
            .setAutoCancel(true)
            .build()
    }

    @SuppressLint("MissingPermission")
    private fun updateNotification(tag: String?, id: Int, notification: Notification): Boolean {
        if (!notificationsAllowed(this)) return false
        manager.notify(tag, id, notification)
        return true
    }

    companion object {
        private const val STATUS_ID = 972
        private const val ALERT_ID = 973
        private const val CHANNEL_STATUS = "agy-connection"
        private const val CHANNEL_APPROVAL = "agy-approval"
        private const val CHANNEL_TASK = "agy-task"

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
