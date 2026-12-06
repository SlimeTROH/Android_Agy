package com.androidagy.app.ui

import android.os.SystemClock
import androidx.compose.animation.AnimatedContent
import androidx.compose.animation.AnimatedVisibility
import androidx.compose.animation.fadeIn
import androidx.compose.animation.fadeOut
import androidx.compose.animation.slideInVertically
import androidx.compose.animation.slideOutVertically
import androidx.compose.animation.togetherWith
import androidx.compose.foundation.gestures.detectVerticalDragGestures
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
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.zIndex
import androidx.lifecycle.Lifecycle
import androidx.lifecycle.compose.LocalLifecycleOwner
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import androidx.lifecycle.repeatOnLifecycle
import com.androidagy.app.data.repository.AlertDisplay
import com.androidagy.app.data.repository.AlertSession
import com.androidagy.app.data.repository.CompletionAlerts
import com.androidagy.app.data.repository.HostRepository
import com.androidagy.app.data.repository.PendingAlertKey
import com.androidagy.app.data.repository.RepositoryState
import com.androidagy.app.data.repository.TaskAlertKind
import com.androidagy.app.data.repository.alertKey
import com.androidagy.app.data.repository.alertKind
import com.androidagy.app.data.repository.formatAlertDisplay
import com.androidagy.app.data.protocol.TimelineEvent
import kotlinx.coroutines.delay
import kotlinx.coroutines.flow.distinctUntilChanged
import kotlinx.coroutines.flow.map
import kotlinx.coroutines.launch

private data class BannerAlert(
    val kind: TaskAlertKind,
    val session: AlertSession?,
    val display: AlertDisplay,
    val arrivedAt: Long,
    val pendingKey: PendingAlertKey? = null,
)

private fun RepositoryState.bannerDisplay(kind: TaskAlertKind, session: AlertSession, event: TimelineEvent? = null): AlertDisplay =
    formatAlertDisplay(kind, hostStates[session.hostId]?.sessions?.get(session.sessionId)?.summary, event)

@Composable
internal fun TopAlertBanner(
    repository: HostRepository,
    contentReady: Boolean,
    onOpenSession: (hostId: String, sessionId: String) -> Unit,
    modifier: Modifier = Modifier,
    testTrigger: Int = 0,
) {
    val lifecycle = LocalLifecycleOwner.current.lifecycle
    val activeSession by repository.foregroundSession.collectAsStateWithLifecycle()
    val seen = remember(repository) { mutableSetOf<PendingAlertKey>() }
    val completions = remember(repository) { CompletionAlerts() }
    var alert by remember(repository) { mutableStateOf<BannerAlert?>(null) }
    var visible by remember(repository) { mutableStateOf(false) }
    var shownTestTrigger by remember(repository) { mutableStateOf(0) }

    fun nextArrival(): Long = maxOf(SystemClock.elapsedRealtimeNanos(), (alert?.arrivedAt ?: -1L) + 1L)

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
                            if (!seen.add(key) || repository.isForegroundSession(key.session.hostId, key.session.sessionId)) continue
                            val kind = approval.event.alertKind() ?: continue
                            alert = BannerAlert(
                                kind = kind,
                                session = key.session,
                                display = repository.state.value.bannerDisplay(kind, key.session, approval.event),
                                arrivedAt = nextArrival(),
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
                if (repository.isForegroundSession(session.hostId, session.sessionId)) return@collect
                alert = BannerAlert(
                    kind = TaskAlertKind.COMPLETION,
                    session = session,
                    display = repository.state.value.bannerDisplay(TaskAlertKind.COMPLETION, session),
                    arrivedAt = nextArrival(),
                )
                visible = true
            }
        }
    }
    LaunchedEffect(contentReady, testTrigger) {
        if (!contentReady || testTrigger == 0 || testTrigger == shownTestTrigger) return@LaunchedEffect
        shownTestTrigger = testTrigger
        alert = BannerAlert(
            kind = TaskAlertKind.COMPLETION,
            session = null,
            display = AlertDisplay("任务完成", "对话：示例对话"),
            arrivedAt = nextArrival(),
        )
        visible = true
    }
    LaunchedEffect(activeSession, alert) {
        if (activeSession != null && alert?.session == activeSession) visible = false
    }
    LaunchedEffect(alert?.arrivedAt, visible) {
        if (visible) {
            delay(4_500L)
            visible = false
        }
    }

    AnimatedVisibility(
        visible = visible,
        modifier = modifier.zIndex(10f).statusBarsPadding().padding(horizontal = 12.dp, vertical = 8.dp),
        enter = slideInVertically { -it } + fadeIn(),
        exit = slideOutVertically { -it } + fadeOut(),
    ) {
        AnimatedContent(
            targetState = alert,
            contentKey = { it?.arrivedAt },
            transitionSpec = {
                (slideInVertically { -it / 2 } + fadeIn()) togetherWith
                    (slideOutVertically { -it / 2 } + fadeOut())
            },
            label = "Top alert replacement",
        ) { shown ->
            if (shown != null) {
                fun dismiss(openSession: Boolean = false) {
                    if (!visible || alert?.arrivedAt != shown.arrivedAt) return
                    visible = false
                    if (openSession) shown.session?.let { onOpenSession(it.hostId, it.sessionId) }
                }

                ElevatedCard(
                    onClick = { dismiss(openSession = true) },
                    modifier = Modifier.widthIn(max = 520.dp).fillMaxWidth()
                        .pointerInput(shown.arrivedAt) {
                            val threshold = 24.dp.toPx()
                            var verticalDrag = 0f
                            detectVerticalDragGestures(
                                onDragStart = { verticalDrag = 0f },
                                onVerticalDrag = { _, amount ->
                                    verticalDrag += amount
                                    if (verticalDrag <= -threshold) dismiss()
                                },
                            )
                        },
                    colors = CardDefaults.elevatedCardColors(containerColor = MaterialTheme.colorScheme.surfaceContainerHigh),
                    elevation = CardDefaults.elevatedCardElevation(defaultElevation = 8.dp),
                ) {
                    Row(
                        modifier = Modifier.padding(horizontal = 16.dp, vertical = 10.dp),
                        horizontalArrangement = Arrangement.spacedBy(12.dp),
                        verticalAlignment = Alignment.CenterVertically,
                    ) {
                        val icon = when (shown.kind) {
                            TaskAlertKind.APPROVAL -> Icons.Rounded.NotificationsActive
                            TaskAlertKind.CHOICE -> Icons.Rounded.HelpOutline
                            TaskAlertKind.COMPLETION -> Icons.Rounded.CheckCircle
                        }
                        Icon(icon, contentDescription = null, tint = MaterialTheme.colorScheme.primary)
                        Column(Modifier.weight(1f)) {
                            Text(shown.display.title, style = MaterialTheme.typography.titleMedium,
                                maxLines = 1, overflow = TextOverflow.Ellipsis)
                            Text(shown.display.detail, color = MaterialTheme.colorScheme.onSurfaceVariant,
                                style = MaterialTheme.typography.bodySmall,
                                maxLines = if (shown.kind == TaskAlertKind.COMPLETION) 1 else 3, overflow = TextOverflow.Ellipsis)
                        }
                    }
                }
            }
        }
    }
}
