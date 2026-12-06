package com.androidagy.app.ui.session

import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.rounded.ChevronRight
import androidx.compose.material.icons.rounded.Refresh
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.LinearProgressIndicator
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.ModalBottomSheet
import androidx.compose.material3.Surface
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.StrokeCap
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import com.androidagy.app.data.protocol.QuotaSummary
import com.androidagy.app.data.protocol.SessionUsage
import com.androidagy.app.data.protocol.UsageDisplay
import com.androidagy.app.data.protocol.UsageMetrics
import kotlinx.coroutines.CancellationException

/**
 * Ultra-slim single-line telemetry ribbon under the chat top bar.
 */
@Composable
internal fun SessionUsageBar(usage: SessionUsage?, onClick: () -> Unit) {
    val latest = usage?.latest
    val rate = UsageDisplay.rate(latest?.tokensPerSecond)
    val context = UsageDisplay.context(latest)
    val cache = UsageDisplay.percent(UsageDisplay.overallCacheHitPercent(usage))
    val ratio = UsageDisplay.contextRatio(latest)
    if (rate == null && context == null && cache == null) return

    val colors = MaterialTheme.colorScheme
    val summary = buildList {
        context?.let { add("上下文 $it") }
        cache?.let { add("缓存 $it") }
        rate?.let { add(it) }
    }.joinToString("  ·  ")

    Column(
        Modifier
            .fillMaxWidth()
            .clickable(onClick = onClick),
    ) {
        Row(
            Modifier
                .fillMaxWidth()
                .padding(horizontal = 16.dp, vertical = 5.dp),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(6.dp),
        ) {
            Text(
                summary,
                style = MaterialTheme.typography.labelSmall,
                color = colors.onSurfaceVariant,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
                modifier = Modifier.weight(1f),
            )
            Icon(
                Icons.Rounded.ChevronRight,
                contentDescription = "查看用量详情",
                tint = colors.onSurfaceVariant.copy(alpha = 0.7f),
                modifier = Modifier.size(14.dp),
            )
        }
        if (ratio != null) {
            LinearProgressIndicator(
                progress = { ratio.toFloat().coerceIn(0f, 1f) },
                modifier = Modifier.fillMaxWidth().height(2.dp),
                color = when {
                    ratio > 0.90 -> colors.error
                    ratio > 0.70 -> colors.tertiary
                    else -> colors.primary
                },
                trackColor = colors.outlineVariant.copy(alpha = 0.45f),
            )
        } else {
            HorizontalDivider(color = colors.outlineVariant, thickness = 0.5.dp)
        }
    }
}

@OptIn(ExperimentalMaterial3Api::class)
@Composable
internal fun UsageDetailsSheet(usage: SessionUsage?, loadQuota: (suspend () -> QuotaSummary)?, onDismiss: () -> Unit) {
    val latest = usage?.latest
    val total = usage?.cumulative
    val overallCache = UsageDisplay.percent(UsageDisplay.overallCacheHitPercent(usage))
    val colors = MaterialTheme.colorScheme

    ModalBottomSheet(onDismissRequest = onDismiss) {
        Column(
            Modifier
                .fillMaxWidth()
                .verticalScroll(rememberScrollState())
                .padding(start = 20.dp, end = 20.dp, bottom = 28.dp),
            verticalArrangement = Arrangement.spacedBy(12.dp),
        ) {
            Text("性能、上下文与配额", style = MaterialTheme.typography.titleLarge)

            // Quick stat tiles
            Row(Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                StatTile("输出速率", UsageDisplay.rate(latest?.tokensPerSecond) ?: "—", Modifier.weight(1f))
                StatTile("缓存命中", overallCache ?: "—", Modifier.weight(1f))
                StatTile("轮次", usage?.turnCount?.toString() ?: "—", Modifier.weight(0.75f))
            }

            Surface(shape = RoundedCornerShape(14.dp), color = colors.surfaceContainerLow) {
                Column(Modifier.fillMaxWidth().padding(14.dp), verticalArrangement = Arrangement.spacedBy(6.dp)) {
                    Text("最新一轮", style = MaterialTheme.typography.titleSmall)
                    UsageRow("耗时", UsageDisplay.duration(latest?.durationMs))
                    UsageRow("上下文 / 窗口上限", UsageDisplay.context(latest))
                    UsageRow("本轮缓存命中", UsageDisplay.percent(latest?.cacheHitPercent))
                    TokenRows(latest)
                }
            }

            Surface(shape = RoundedCornerShape(14.dp), color = colors.surfaceContainerLow) {
                Column(Modifier.fillMaxWidth().padding(14.dp), verticalArrangement = Arrangement.spacedBy(6.dp)) {
                    Text("本会话累计", style = MaterialTheme.typography.titleSmall)
                    UsageRow("整体缓存命中", overallCache)
                    TokenRows(total)
                }
            }

            if (loadQuota != null) {
                AccountQuotaPanel(loadQuota)
            }
        }
    }
}

@Composable
private fun StatTile(label: String, value: String, modifier: Modifier = Modifier) {
    val colors = MaterialTheme.colorScheme
    Surface(shape = RoundedCornerShape(12.dp), color = colors.surfaceContainerLow, modifier = modifier) {
        Column(Modifier.padding(horizontal = 12.dp, vertical = 10.dp), verticalArrangement = Arrangement.spacedBy(3.dp)) {
            Text(label, style = MaterialTheme.typography.labelSmall, color = colors.onSurfaceVariant)
            Text(value, style = MaterialTheme.typography.titleSmall, fontWeight = FontWeight.SemiBold, maxLines = 1, overflow = TextOverflow.Ellipsis)
        }
    }
}

@Composable
private fun TokenRows(metrics: UsageMetrics?) {
    UsageRow("新输入", UsageDisplay.tokens(metrics?.inputTokens))
    UsageRow("缓存读取", UsageDisplay.tokens(metrics?.cachedReadTokens))
    UsageRow("缓存写入", UsageDisplay.tokens(metrics?.cachedWriteTokens))
    UsageRow("思考", UsageDisplay.tokens(metrics?.thoughtTokens))
    UsageRow("输出", UsageDisplay.tokens(metrics?.outputTokens))
    UsageRow("总计 Token", UsageDisplay.tokens(metrics?.totalTokens))
}

@Composable
private fun UsageRow(label: String, value: String?) {
    Row(Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(12.dp)) {
        Text(label, Modifier.weight(1f), style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant)
        Text(value ?: "—", style = MaterialTheme.typography.bodySmall, fontWeight = FontWeight.Medium)
    }
}

@Composable
private fun AccountQuotaPanel(load: suspend () -> QuotaSummary) {
    var result by remember { mutableStateOf<QuotaSummary?>(null) }
    var loading by remember { mutableStateOf(true) }
    var failed by remember { mutableStateOf<String?>(null) }
    var refresh by remember { mutableIntStateOf(0) }
    val colors = MaterialTheme.colorScheme

    LaunchedEffect(refresh) {
        loading = true
        failed = null
        try {
            result = load()
        } catch (cancelled: CancellationException) {
            throw cancelled
        } catch (error: Exception) {
            failed = error.message?.takeIf(String::isNotBlank) ?: "当前无法查询账户配额"
        } finally {
            loading = false
        }
    }

    Surface(shape = RoundedCornerShape(14.dp), color = colors.surfaceContainerLow) {
        Column(Modifier.fillMaxWidth().padding(14.dp), verticalArrangement = Arrangement.spacedBy(8.dp)) {
            Row(Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.SpaceBetween, verticalAlignment = Alignment.CenterVertically) {
                Text("Antigravity 账户配额", style = MaterialTheme.typography.titleSmall)
                IconButton(enabled = !loading, onClick = { refresh++ }, modifier = Modifier.size(30.dp)) {
                    Icon(Icons.Rounded.Refresh, contentDescription = "刷新配额", tint = colors.onSurfaceVariant, modifier = Modifier.size(17.dp))
                }
            }
            if (loading) LinearProgressIndicator(Modifier.fillMaxWidth().clip(CircleShape))
            failed?.let { Text(it, color = colors.error, style = MaterialTheme.typography.bodySmall) }
            result?.let { quota ->
                if (quota.groups.isEmpty()) Text("未报告配额项", style = MaterialTheme.typography.bodySmall, color = colors.onSurfaceVariant)
                for (group in quota.groups) {
                    for (bucket in group.buckets) {
                        val frac = bucket.remainingFraction?.toFloat()?.coerceIn(0f, 1f)
                        Column(verticalArrangement = Arrangement.spacedBy(4.dp)) {
                            Row(Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.SpaceBetween) {
                                Text(bucket.displayName, style = MaterialTheme.typography.bodySmall, maxLines = 1, overflow = TextOverflow.Ellipsis, modifier = Modifier.weight(1f))
                                Text(
                                    if (bucket.disabled) "不可用" else frac?.let { "剩余 ${UsageDisplay.percent(100.0 * it)}" } ?: "—",
                                    style = MaterialTheme.typography.labelMedium,
                                    color = if (bucket.disabled || (frac != null && frac < 0.2f)) colors.error else colors.secondary,
                                )
                            }
                            if (frac != null) {
                                LinearProgressIndicator(
                                    progress = { frac },
                                    modifier = Modifier.fillMaxWidth().height(5.dp).clip(CircleShape),
                                    strokeCap = StrokeCap.Round,
                                    color = if (frac < 0.2f) colors.error else if (frac < 0.5f) colors.tertiary else colors.secondary,
                                    trackColor = colors.surfaceContainerHigh,
                                )
                            }
                        }
                    }
                }
            }
        }
    }
}
