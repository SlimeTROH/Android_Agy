package com.androidagy.app.ui

import android.os.SystemClock
import androidx.compose.animation.AnimatedVisibility
import androidx.compose.animation.fadeIn
import androidx.compose.animation.fadeOut
import androidx.compose.animation.slideInVertically
import androidx.compose.animation.slideOutVertically
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.statusBarsPadding
import androidx.compose.foundation.layout.widthIn
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.rounded.CheckCircle
import androidx.compose.material.icons.rounded.HelpOutline
import androidx.compose.material.icons.rounded.NotificationsActive
import androidx.compose.material3.CardDefaults
import androidx.compose.material3.ElevatedCard
import androidx.compose.material3.Icon
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberUpdatedState
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.zIndex
import androidx.lifecycle.Lifecycle
import androidx.lifecycle.compose.LocalLifecycleOwner
import androidx.lifecycle.repeatOnLifecycle
import com.androidagy.app.data.repository.AlertSession
import com.androidagy.app.data.repository.CompletionAlerts
import com.androidagy.app.data.repository.HostRepository
import com.androidagy.app.data.repository.PendingAlertKey
import com.androidagy.app.data.repository.RepositoryState
import com.androidagy.app.data.repository.TaskAlertKind
import com.androidagy.app.data.repository.alertKey
import com.androidagy.app.data.repository.alertKind
import kotlinx.coroutines.delay
import kotlinx.coroutines.flow.distinctUntilChanged
import kotlinx.coroutines.flow.map
import kotlinx.coroutines.launch

private data class BannerAlert(
    val kind: TaskAlertKind?,
    val session: AlertSession?,
    val sessionTitle: String,
    val detail: String?,
    val arrivedAt: Long,
    val pendingKey: PendingAlertKey? = null,
)

private fun RepositoryState.bannerSessionTitle(session: AlertSession): String =
    hostStates[session.hostId]?.sessions?.get(session.sessionId)?.summary?.title?.takeIf(String::isNotBlank)
        ?: "会话 ${session.sessionId.take(8)}"

@Composable
internal fun TopAlertBanner(
    repository: HostRepository,
    activeHostId: String?,
    activeSessionId: String?,
    contentReady: Boolean,
    onOpenSession: (hostId: String, sessionId: String) -> Unit,
    modifier: Modifier = Modifier,
    testTrigger: Int = 0,
) {
    val lifecycle = LocalLifecycleOwner.current.lifecycle
    val activeSession by rememberUpdatedState(
        if (activeHostId != null && activeSessionId != null) AlertSession(activeHostId, activeSessionId) else null,
    )
    val seen = remember(repository) { mutableSetOf<PendingAlertKey>() }
    val completions = remember(repository) { CompletionAlerts() }
    var alert by remember(repository) { mutableStateOf<BannerAlert?>(null) }
    var visible by remember(repository) { mutableStateOf(false) }
    var shownTestTrigger by remember(repository) { mutableStateOf(0) }

    LaunchedEffect(repository, lifecycle, contentReady) {
        if (!contentReady) return@LaunchedEffect
        seen += repository.state.value.pendingApprovals.mapNotNull { it.alertKey() }
        lifecycle.repeatOnLifecycle(Lifecycle.State.STARTED) {
            launch {
                repository.state.map { it.pendingApprovals }
                    .distinctUntilChanged().collect { pending ->
                        alert?.pendingKey?.let { key ->
                            if (pending.none { it.alertKey() == key }) visible = false
                        }
                        for (approval in pending) {
                            val key = approval.alertKey() ?: continue
                            if (!seen.add(key) || key.session == activeSession) continue
                            val kind = approval.event.alertKind() ?: continue
                            alert = BannerAlert(
                                kind = kind,
                                session = key.session,
                                sessionTitle = repository.state.value.bannerSessionTitle(key.session),
                                detail = approval.event.title?.takeIf(String::isNotBlank),
                                arrivedAt = SystemClock.elapsedRealtime(),
                                pendingKey = key,
                            )
                            visible = true
                        }
                    }
            }
            repository.events.collect { update ->
                val now = SystemClock.elapsedRealtime()
                if (!completions.accept(update, now)) return@collect
                val session = AlertSession(update.hostId, update.event.sessionId)
                alert = BannerAlert(
                    kind = TaskAlertKind.COMPLETION,
                    session = session,
                    sessionTitle = repository.state.value.bannerSessionTitle(session),
                    detail = null,
                    arrivedAt = now,
                )
                visible = true
            }
        }
    }
    LaunchedEffect(contentReady, testTrigger) {
        if (!contentReady || testTrigger == 0 || testTrigger == shownTestTrigger) return@LaunchedEffect
        shownTestTrigger = testTrigger
        alert = BannerAlert(
            kind = null,
            session = null,
            sessionTitle = "应用内顶部提醒已正常显示",
            detail = null,
            arrivedAt = SystemClock.elapsedRealtime(),
        )
        visible = true
    }
    LaunchedEffect(activeHostId, activeSessionId, alert) {
        val pendingSession = alert?.pendingKey?.session
        if (pendingSession != null && pendingSession == activeSession) visible = false
    }
    LaunchedEffect(alert, visible) {
        if (visible && alert?.pendingKey == null) {
            delay(6_000L)
            visible = false
        }
    }

    AnimatedVisibility(
        visible = visible,
        modifier = modifier.zIndex(10f).statusBarsPadding().padding(horizontal = 12.dp, vertical = 8.dp),
        enter = slideInVertically { -it } + fadeIn(),
        exit = slideOutVertically { -it } + fadeOut(),
    ) {
        val shown = alert ?: return@AnimatedVisibility
        ElevatedCard(
            modifier = Modifier.widthIn(max = 520.dp).fillMaxWidth(),
            colors = CardDefaults.elevatedCardColors(containerColor = MaterialTheme.colorScheme.surfaceContainerHigh),
            elevation = CardDefaults.elevatedCardElevation(defaultElevation = 8.dp),
        ) {
            Column(modifier = Modifier.padding(horizontal = 16.dp, vertical = 10.dp)) {
                Row(horizontalArrangement = Arrangement.spacedBy(12.dp), verticalAlignment = Alignment.CenterVertically) {
                    val icon = when (shown.kind) {
                        TaskAlertKind.APPROVAL -> Icons.Rounded.NotificationsActive
                        TaskAlertKind.CHOICE -> Icons.Rounded.HelpOutline
                        TaskAlertKind.COMPLETION -> Icons.Rounded.CheckCircle
                        null -> Icons.Rounded.NotificationsActive
                    }
                    Icon(icon, contentDescription = null, tint = MaterialTheme.colorScheme.primary)
                    Column(Modifier.weight(1f)) {
                        Text(shown.kind?.title ?: "测试顶部提醒", style = MaterialTheme.typography.titleMedium)
                        Text(shown.sessionTitle, style = MaterialTheme.typography.bodyMedium,
                            maxLines = 1, overflow = TextOverflow.Ellipsis)
                        shown.detail?.takeIf { it != shown.sessionTitle }?.let {
                            Text(it, color = MaterialTheme.colorScheme.onSurfaceVariant,
                                style = MaterialTheme.typography.bodySmall, maxLines = 1, overflow = TextOverflow.Ellipsis)
                        }
                    }
                }
                Row(Modifier.align(Alignment.End)) {
                    TextButton(onClick = { visible = false }) { Text("关闭") }
                    shown.session?.let { session ->
                        TextButton(onClick = {
                            visible = false
                            onOpenSession(session.hostId, session.sessionId)
                        }) { Text("查看") }
                    }
                }
            }
        }
    }
}
