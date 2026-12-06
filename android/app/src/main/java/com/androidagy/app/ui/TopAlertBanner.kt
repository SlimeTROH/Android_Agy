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
import androidx.lifecycle.Lifecycle
import androidx.lifecycle.compose.LocalLifecycleOwner
import androidx.lifecycle.repeatOnLifecycle
import com.androidagy.app.data.network.SocketState
import com.androidagy.app.data.repository.AlertSession
import com.androidagy.app.data.repository.CompletionAlerts
import com.androidagy.app.data.repository.HostRepository
import com.androidagy.app.data.repository.PendingAlertKey
import com.androidagy.app.data.repository.TaskAlertKind
import com.androidagy.app.data.repository.alertKey
import com.androidagy.app.data.repository.alertKind
import kotlinx.coroutines.delay
import kotlinx.coroutines.flow.distinctUntilChanged
import kotlinx.coroutines.flow.map
import kotlinx.coroutines.launch

private data class BannerAlert(
    val kind: TaskAlertKind,
    val session: AlertSession,
    val sessionTitle: String,
    val detail: String?,
    val arrivedAt: Long,
    val pendingKey: PendingAlertKey? = null,
)

@Composable
internal fun TopAlertBanner(
    repository: HostRepository,
    activeHostId: String?,
    activeSessionId: String?,
    contentReady: Boolean,
    onOpenSession: (hostId: String, sessionId: String) -> Unit,
    modifier: Modifier = Modifier,
) {
    val lifecycle = LocalLifecycleOwner.current.lifecycle
    val activeSession by rememberUpdatedState(
        if (activeHostId != null && activeSessionId != null) AlertSession(activeHostId, activeSessionId) else null,
    )
    val seen = remember(repository) { mutableSetOf<PendingAlertKey>() }
    val completions = remember(repository) { CompletionAlerts() }
    var alert by remember(repository) { mutableStateOf<BannerAlert?>(null) }
    var visible by remember(repository) { mutableStateOf(false) }

    LaunchedEffect(repository, lifecycle, contentReady) {
        if (!contentReady) return@LaunchedEffect
        lifecycle.repeatOnLifecycle(Lifecycle.State.STARTED) {
            // Initial and reconnect snapshots populate the approval list silently.
            seen += repository.state.value.pendingApprovals.mapNotNull { it.alertKey() }
            launch {
                repository.state.map { state -> state.pendingApprovals.mapNotNull { it.alertKey() }.toSet() }
                    .distinctUntilChanged().collect { pending ->
                        alert?.pendingKey?.let { if (it !in pending) visible = false }
                    }
            }
            repository.events.collect { update ->
                val event = update.event
                val now = SystemClock.elapsedRealtime()
                val completion = completions.accept(update, now)
                val kind = event.alertKind() ?: return@collect
                val session = AlertSession(update.hostId, event.sessionId)
                val state = repository.state.value
                val host = state.hostStates[update.hostId] ?: return@collect
                if (host.socketState != SocketState.CONNECTED) return@collect
                val key = if (kind == TaskAlertKind.COMPLETION) {
                    if (!completion || (visible && alert?.pendingKey != null)) return@collect
                    null
                } else {
                    val id = event.permissionId?.takeIf(String::isNotBlank) ?: return@collect
                    val pending = PendingAlertKey(session, id)
                    if (!seen.add(pending) || session == activeSession ||
                        state.pendingApprovals.none { it.alertKey() == pending }
                    ) return@collect
                    pending
                }
                alert = BannerAlert(
                    kind = kind,
                    session = session,
                    sessionTitle = host.sessions[event.sessionId]?.summary?.title?.takeIf(String::isNotBlank)
                        ?: "会话 ${event.sessionId.take(8)}",
                    detail = event.title?.takeIf { kind != TaskAlertKind.COMPLETION && it.isNotBlank() },
                    arrivedAt = now,
                    pendingKey = key,
                )
                visible = true
            }
        }
    }
    LaunchedEffect(activeHostId, activeSessionId, alert) {
        val pendingSession = alert?.pendingKey?.session
        if (pendingSession != null && pendingSession == activeSession) visible = false
    }
    LaunchedEffect(alert, visible) {
        if (visible && alert?.kind == TaskAlertKind.COMPLETION) {
            delay(6_000L)
            visible = false
        }
    }

    AnimatedVisibility(
        visible = visible,
        modifier = modifier.statusBarsPadding().padding(horizontal = 12.dp, vertical = 8.dp),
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
                    }
                    Icon(icon, contentDescription = null, tint = MaterialTheme.colorScheme.primary)
                    Column(Modifier.weight(1f)) {
                        Text(shown.kind.title, style = MaterialTheme.typography.titleMedium)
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
                    TextButton(onClick = {
                        visible = false
                        onOpenSession(shown.session.hostId, shown.session.sessionId)
                    }) { Text("查看") }
                }
            }
        }
    }
}
