package com.androidagy.app.ui.settings

import androidx.compose.foundation.Canvas
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ExperimentalLayoutApi
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.automirrored.rounded.ArrowBack
import androidx.compose.material.icons.rounded.Add
import androidx.compose.material.icons.rounded.CheckCircle
import androidx.compose.material.icons.rounded.Computer
import androidx.compose.material.icons.rounded.DeleteOutline
import androidx.compose.material.icons.rounded.Lock
import androidx.compose.material.icons.rounded.LockOpen
import androidx.compose.material.icons.rounded.NotificationsActive
import androidx.compose.material.icons.rounded.Palette
import androidx.compose.material.icons.rounded.QrCodeScanner
import androidx.compose.material.icons.rounded.Refresh
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.FilledTonalButton
import androidx.compose.material3.FilterChip
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.LinearProgressIndicator
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedButton
import androidx.compose.material3.Scaffold
import androidx.compose.material3.Surface
import androidx.compose.material3.Switch
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.material3.TopAppBar
import androidx.compose.material3.TopAppBarDefaults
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
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.StrokeCap
import androidx.compose.ui.graphics.vector.ImageVector
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import com.androidagy.app.data.protocol.HostStatus
import com.androidagy.app.data.protocol.QuotaSummary
import com.androidagy.app.data.protocol.UsageDisplay
import com.androidagy.app.data.protocol.Wire
import com.androidagy.app.data.repository.HostChoice
import com.androidagy.app.service.AgyMonitorService
import com.androidagy.app.ui.dashboard.transportLabel
import kotlinx.coroutines.CancellationException

enum class ThemeChoice(val label: String) {
    System("跟随系统"),
    Dark("深色"),
    Light("浅色"),
}

@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun SettingsScreen(
    hosts: List<HostChoice>,
    selectedHostId: String?,
    host: HostStatus?,
    online: Boolean,
    backgroundEnabled: Boolean,
    theme: ThemeChoice,
    notificationAllowed: Boolean,
    onBack: (() -> Unit)?,
    onSwitch: (String) -> Unit,
    onRemove: (String) -> Unit,
    onPair: () -> Unit,
    onBackground: (Boolean) -> Unit,
    onTheme: (ThemeChoice) -> Unit,
    onRequestNotifications: () -> Unit,
    onTestAlert: () -> Unit,
    onRefreshDiagnostics: (() -> Unit)? = null,
    diagnosticMessage: String? = null,
    loadQuota: (suspend () -> QuotaSummary)? = null,
    bottomPadding: PaddingValues = PaddingValues(0.dp),
) {
    Scaffold(
        topBar = {
            TopAppBar(
                title = { Text("主机与设置", fontWeight = FontWeight.SemiBold) },
                navigationIcon = {
                    if (onBack != null) {
                        IconButton(onClick = onBack) {
                            Icon(Icons.AutoMirrored.Rounded.ArrowBack, contentDescription = "返回")
                        }
                    }
                },
                actions = {
                    FilledTonalButton(
                        onClick = onPair,
                        contentPadding = PaddingValues(horizontal = 12.dp, vertical = 0.dp),
                        modifier = Modifier.padding(end = 12.dp).height(34.dp),
                    ) {
                        Icon(Icons.Rounded.QrCodeScanner, contentDescription = null, modifier = Modifier.size(16.dp))
                        Spacer(Modifier.width(6.dp))
                        Text("配对", style = MaterialTheme.typography.labelLarge)
                    }
                },
                colors = TopAppBarDefaults.topAppBarColors(containerColor = MaterialTheme.colorScheme.background),
            )
        },
        containerColor = MaterialTheme.colorScheme.background,
    ) { insets ->
        HostSettingsBody(
            hosts = hosts,
            selectedHostId = selectedHostId,
            host = host,
            online = online,
            backgroundEnabled = backgroundEnabled,
            theme = theme,
            notificationAllowed = notificationAllowed,
            onSwitch = onSwitch,
            onRemove = onRemove,
            onPair = onPair,
            onBackground = onBackground,
            onTheme = onTheme,
            onRequestNotifications = onRequestNotifications,
            onTestAlert = onTestAlert,
            onRefreshDiagnostics = onRefreshDiagnostics,
            diagnosticMessage = diagnosticMessage,
            loadQuota = loadQuota,
            modifier = Modifier.fillMaxSize().padding(insets).padding(bottomPadding),
        )
    }
}

@OptIn(ExperimentalLayoutApi::class)
@Composable
fun HostSettingsBody(
    hosts: List<HostChoice>,
    selectedHostId: String?,
    host: HostStatus?,
    online: Boolean,
    backgroundEnabled: Boolean,
    theme: ThemeChoice,
    notificationAllowed: Boolean,
    onSwitch: (String) -> Unit,
    onRemove: (String) -> Unit,
    onPair: () -> Unit,
    onBackground: (Boolean) -> Unit,
    onTheme: (ThemeChoice) -> Unit,
    onRequestNotifications: () -> Unit,
    onTestAlert: () -> Unit,
    onRefreshDiagnostics: (() -> Unit)? = null,
    diagnosticMessage: String? = null,
    loadQuota: (suspend () -> QuotaSummary)? = null,
    modifier: Modifier = Modifier,
) {
    val context = LocalContext.current
    var removing by remember { mutableStateOf<HostChoice?>(null) }
    var testAlertBlocked by remember { mutableStateOf(false) }
    val active = hosts.firstOrNull { it.id == selectedHostId }
    val activeStatus = host?.takeIf { it.host.id == active?.id }
    val colors = MaterialTheme.colorScheme

    Column(
        modifier = modifier
            .verticalScroll(rememberScrollState())
            .padding(horizontal = 16.dp, vertical = 8.dp),
        verticalArrangement = Arrangement.spacedBy(14.dp),
    ) {
        // Active host hero status card
        if (active != null) {
            Surface(
                shape = RoundedCornerShape(18.dp),
                color = colors.surfaceContainerLow,
                modifier = Modifier.fillMaxWidth(),
            ) {
                Column(
                    Modifier.fillMaxWidth().padding(16.dp),
                    verticalArrangement = Arrangement.spacedBy(10.dp),
                ) {
                    Row(
                        Modifier.fillMaxWidth(),
                        verticalAlignment = Alignment.CenterVertically,
                        horizontalArrangement = Arrangement.spacedBy(12.dp),
                    ) {
                        Surface(
                            shape = RoundedCornerShape(12.dp),
                            color = if (online) colors.secondaryContainer else colors.surfaceContainerHigh,
                            modifier = Modifier.size(42.dp),
                        ) {
                            Box(contentAlignment = Alignment.Center) {
                                Icon(
                                    Icons.Rounded.Computer,
                                    contentDescription = null,
                                    tint = if (online) colors.onSecondaryContainer else colors.onSurfaceVariant,
                                    modifier = Modifier.size(22.dp),
                                )
                            }
                        }
                        Column(Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(2.dp)) {
                            Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(6.dp)) {
                                Text(
                                    activeStatus?.host?.name?.takeIf(String::isNotBlank) ?: active.name,
                                    style = MaterialTheme.typography.titleMedium,
                                    maxLines = 1,
                                    overflow = TextOverflow.Ellipsis,
                                )
                                StatusBadge(
                                    label = if (online) "在线" else "离线",
                                    container = if (online) colors.secondaryContainer else colors.surfaceContainerHigh,
                                    foreground = if (online) colors.onSecondaryContainer else colors.onSurfaceVariant,
                                    dot = online,
                                )
                            }
                            Text(
                                active.origin,
                                style = MaterialTheme.typography.bodySmall,
                                color = colors.onSurfaceVariant,
                                maxLines = 1,
                                overflow = TextOverflow.Ellipsis,
                            )
                        }
                    }

                    Row(
                        Modifier.fillMaxWidth(),
                        horizontalArrangement = Arrangement.spacedBy(8.dp),
                        verticalAlignment = Alignment.CenterVertically,
                    ) {
                        val encrypted = active.tlsPinned || active.origin.startsWith("https://", ignoreCase = true)
                        StatusBadge(
                            label = if (active.tlsPinned) "TLS 1.3 指纹锁定" else if (encrypted) "HTTPS 加密" else "局域网 / 明文",
                            container = if (encrypted) colors.primaryContainer else colors.tertiaryContainer,
                            foreground = if (encrypted) colors.onPrimaryContainer else colors.onTertiaryContainer,
                            icon = if (encrypted) Icons.Rounded.Lock else Icons.Rounded.LockOpen,
                        )
                        activeStatus?.host?.mode?.transportLabel()?.let { mode ->
                            StatusBadge(mode, colors.surfaceContainerHigh, colors.onSurfaceVariant)
                        }
                    }

                    active.tlsPin?.let { pin ->
                        Text(
                            "指纹 ${pin.take(28)}…",
                            style = MaterialTheme.typography.labelSmall,
                            fontFamily = FontFamily.Monospace,
                            color = colors.onSurfaceVariant,
                            maxLines = 1,
                            overflow = TextOverflow.Ellipsis,
                        )
                    }
                }
            }
        }

        // Live Account Quota Card
        if (online && loadQuota != null) {
            AccountQuotaCard(loadQuota)
        }

        // Paired hosts list
        SectionLabel("已配对主机")
        GroupedSection {
            if (hosts.isEmpty()) {
                Row(
                    Modifier.fillMaxWidth().padding(16.dp),
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.SpaceBetween,
                ) {
                    Text("尚未配对电脑主机", color = colors.onSurfaceVariant, style = MaterialTheme.typography.bodyMedium)
                    FilledTonalButton(onClick = onPair) {
                        Icon(Icons.Rounded.Add, contentDescription = null, modifier = Modifier.size(16.dp))
                        Spacer(Modifier.width(4.dp))
                        Text("去配对")
                    }
                }
            } else {
                hosts.forEachIndexed { index, item ->
                    if (index > 0) HorizontalDivider(color = colors.outlineVariant, thickness = 0.5.dp, modifier = Modifier.padding(start = 16.dp))
                    val isCurrent = item.id == selectedHostId
                    Row(
                        Modifier
                            .fillMaxWidth()
                            .clickable(enabled = !isCurrent) { onSwitch(item.id) }
                            .padding(horizontal = 16.dp, vertical = 11.dp),
                        verticalAlignment = Alignment.CenterVertically,
                        horizontalArrangement = Arrangement.spacedBy(10.dp),
                    ) {
                        Column(Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(2.dp)) {
                            Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(6.dp)) {
                                Text(item.name, style = MaterialTheme.typography.titleSmall, maxLines = 1, overflow = TextOverflow.Ellipsis)
                                if (item.tlsPinned) {
                                    Icon(Icons.Rounded.Lock, contentDescription = "TLS 指纹锁定", tint = colors.primary, modifier = Modifier.size(13.dp))
                                }
                            }
                            Text(item.origin, style = MaterialTheme.typography.bodySmall, color = colors.onSurfaceVariant, maxLines = 1, overflow = TextOverflow.Ellipsis)
                        }
                        if (isCurrent) {
                            Icon(Icons.Rounded.CheckCircle, contentDescription = "当前主机", tint = colors.primary, modifier = Modifier.size(20.dp))
                        } else {
                            Text("切换", color = colors.primary, style = MaterialTheme.typography.labelLarge)
                        }
                        IconButton(onClick = { removing = item }, modifier = Modifier.size(34.dp)) {
                            Icon(Icons.Rounded.DeleteOutline, contentDescription = "移除主机", tint = colors.onSurfaceVariant, modifier = Modifier.size(18.dp))
                        }
                    }
                }
                HorizontalDivider(color = colors.outlineVariant, thickness = 0.5.dp)
                Row(
                    Modifier
                        .fillMaxWidth()
                        .clickable(onClick = onPair)
                        .padding(horizontal = 16.dp, vertical = 12.dp),
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(8.dp),
                ) {
                    Icon(Icons.Rounded.QrCodeScanner, contentDescription = null, tint = colors.primary, modifier = Modifier.size(18.dp))
                    Text("扫码或手动添加新主机", color = colors.primary, style = MaterialTheme.typography.labelLarge)
                }
            }
        }

        // Preferences
        SectionLabel("偏好与通知")
        GroupedSection {
            Column(Modifier.fillMaxWidth().padding(horizontal = 16.dp, vertical = 12.dp), verticalArrangement = Arrangement.spacedBy(8.dp)) {
                Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                    Icon(Icons.Rounded.Palette, contentDescription = null, tint = colors.onSurfaceVariant, modifier = Modifier.size(18.dp))
                    Text("外观主题", style = MaterialTheme.typography.titleSmall)
                }
                Row(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                    ThemeChoice.entries.forEach { choice ->
                        FilterChip(choice == theme, { onTheme(choice) }, { Text(choice.label) })
                    }
                }
            }
            HorizontalDivider(color = colors.outlineVariant, thickness = 0.5.dp, modifier = Modifier.padding(start = 16.dp))
            Row(
                Modifier.fillMaxWidth().padding(horizontal = 16.dp, vertical = 10.dp),
                horizontalArrangement = Arrangement.spacedBy(12.dp),
                verticalAlignment = Alignment.CenterVertically,
            ) {
                Column(Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(2.dp)) {
                    Text("后台长连接保活", style = MaterialTheme.typography.titleSmall)
                    Text("切到后台仍实时接收工具审批与完成提醒", style = MaterialTheme.typography.bodySmall, color = colors.onSurfaceVariant)
                }
                Switch(checked = backgroundEnabled, onCheckedChange = onBackground)
            }
            HorizontalDivider(color = colors.outlineVariant, thickness = 0.5.dp, modifier = Modifier.padding(start = 16.dp))
            Row(
                Modifier.fillMaxWidth().padding(horizontal = 16.dp, vertical = 10.dp),
                horizontalArrangement = Arrangement.SpaceBetween,
                verticalAlignment = Alignment.CenterVertically,
            ) {
                Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                    Icon(Icons.Rounded.NotificationsActive, contentDescription = null, tint = colors.onSurfaceVariant, modifier = Modifier.size(18.dp))
                    Text("系统通知权限", style = MaterialTheme.typography.titleSmall)
                }
                if (notificationAllowed) {
                    Text("已开启", color = colors.secondary, style = MaterialTheme.typography.labelLarge)
                } else {
                    TextButton(onClick = onRequestNotifications) { Text("去开启") }
                }
            }
            FlowRow(
                Modifier.fillMaxWidth().padding(start = 8.dp, end = 8.dp, bottom = 6.dp),
                horizontalArrangement = Arrangement.spacedBy(8.dp),
            ) {
                TextButton(onClick = { AgyMonitorService.openAlertChannelSettings(context) }) {
                    Text("悬浮通知设置")
                }
                TextButton(onClick = {
                    testAlertBlocked = !AgyMonitorService.sendTestAlert(context)
                    onTestAlert()
                }) {
                    Text("测试提醒弹窗")
                }
            }
            if (testAlertBlocked) {
                Text(
                    "系统提醒未发送，请检查通知权限与悬浮通知设置。",
                    modifier = Modifier.padding(start = 16.dp, end = 16.dp, bottom = 12.dp),
                    style = MaterialTheme.typography.bodySmall,
                    color = colors.onSurfaceVariant,
                )
            }
        }

        // Diagnostics
        SectionLabel("连接诊断")
        GroupedSection {
            Column(Modifier.fillMaxWidth().padding(16.dp), verticalArrangement = Arrangement.spacedBy(8.dp)) {
                DiagnosticRow("协议版本", "WebSocket v${Wire.VERSION}")
                active?.let {
                    DiagnosticRow("连接状态", if (online) "在线" else "离线")
                    activeStatus?.engines?.let { engines ->
                        val state = when {
                            !online -> "主机离线"
                            engines.any { e -> e.available } -> "正常可用"
                            else -> "不可用"
                        }
                        DiagnosticRow("Antigravity 服务", state)
                    }
                    activeStatus?.host?.lastSeen?.let { seen -> DiagnosticRow("最后心跳", seen) }
                } ?: DiagnosticRow("状态", "等待配对")
                diagnosticMessage?.let {
                    Text(it, style = MaterialTheme.typography.bodySmall, color = colors.onSurfaceVariant)
                }
                if (active != null && onRefreshDiagnostics != null) {
                    OutlinedButton(onClick = onRefreshDiagnostics, modifier = Modifier.padding(top = 4.dp)) {
                        Icon(Icons.Rounded.Refresh, contentDescription = null, modifier = Modifier.size(16.dp))
                        Spacer(Modifier.width(6.dp))
                        Text("重新检测链路")
                    }
                }
            }
        }

        Spacer(Modifier.height(16.dp))
    }

    removing?.let { item ->
        AlertDialog(
            onDismissRequest = { removing = null },
            title = { Text("移除主机") },
            text = { Text("将从此设备移除「${item.name}」的加密配对信息，下次连接需要重新扫码。") },
            confirmButton = {
                TextButton(onClick = { removing = null; onRemove(item.id) }) {
                    Text("移除", color = colors.error)
                }
            },
            dismissButton = { TextButton(onClick = { removing = null }) { Text("取消") } },
        )
    }
}

@Composable
private fun AccountQuotaCard(loadQuota: suspend () -> QuotaSummary) {
    var quota by remember { mutableStateOf<QuotaSummary?>(null) }
    var loading by remember { mutableStateOf(true) }
    var error by remember { mutableStateOf<String?>(null) }
    var tick by remember { mutableIntStateOf(0) }
    val colors = MaterialTheme.colorScheme

    LaunchedEffect(tick) {
        loading = true
        error = null
        try {
            quota = loadQuota()
        } catch (cancelled: CancellationException) {
            throw cancelled
        } catch (e: Exception) {
            error = e.message?.takeIf(String::isNotBlank) ?: "暂无法读取账户配额"
        } finally {
            loading = false
        }
    }

    SectionLabel("模型配额")
    GroupedSection {
        Column(Modifier.fillMaxWidth().padding(16.dp), verticalArrangement = Arrangement.spacedBy(10.dp)) {
            Row(Modifier.fillMaxWidth(), verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.SpaceBetween) {
                Text("Antigravity 账户额度", style = MaterialTheme.typography.titleSmall)
                IconButton(onClick = { tick++ }, enabled = !loading, modifier = Modifier.size(30.dp)) {
                    Icon(Icons.Rounded.Refresh, contentDescription = "刷新配额", tint = colors.onSurfaceVariant, modifier = Modifier.size(18.dp))
                }
            }
            if (loading) {
                LinearProgressIndicator(Modifier.fillMaxWidth().clip(CircleShape))
            }
            error?.let {
                Text(it, style = MaterialTheme.typography.bodySmall, color = colors.onSurfaceVariant)
            }
            quota?.let { data ->
                if (data.groups.isEmpty()) {
                    Text("当前账号未报告配额项", style = MaterialTheme.typography.bodySmall, color = colors.onSurfaceVariant)
                }
                for (group in data.groups) {
                    for (bucket in group.buckets) {
                        val frac = bucket.remainingFraction?.toFloat()?.coerceIn(0f, 1f)
                        Column(verticalArrangement = Arrangement.spacedBy(4.dp)) {
                            Row(Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.SpaceBetween) {
                                Text(bucket.displayName, style = MaterialTheme.typography.bodySmall, maxLines = 1, overflow = TextOverflow.Ellipsis, modifier = Modifier.weight(1f))
                                Text(
                                    if (bucket.disabled) "不可用" else frac?.let { "剩余 ${UsageDisplay.percent(100.0 * it)}" } ?: "—",
                                    style = MaterialTheme.typography.labelMedium,
                                    color = when {
                                        bucket.disabled -> colors.error
                                        frac != null && frac < 0.2f -> colors.error
                                        frac != null && frac < 0.5f -> colors.tertiary
                                        else -> colors.secondary
                                    },
                                )
                            }
                            if (frac != null) {
                                LinearProgressIndicator(
                                    progress = { frac },
                                    modifier = Modifier.fillMaxWidth().height(5.dp).clip(CircleShape),
                                    strokeCap = StrokeCap.Round,
                                    color = when {
                                        frac < 0.2f -> colors.error
                                        frac < 0.5f -> colors.tertiary
                                        else -> colors.secondary
                                    },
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

@Composable
private fun SectionLabel(text: String) {
    Text(
        text,
        modifier = Modifier.padding(start = 6.dp, top = 2.dp),
        style = MaterialTheme.typography.labelMedium,
        color = MaterialTheme.colorScheme.onSurfaceVariant,
    )
}

@Composable
private fun GroupedSection(content: @Composable () -> Unit) {
    Surface(
        shape = RoundedCornerShape(16.dp),
        color = MaterialTheme.colorScheme.surfaceContainerLow,
        modifier = Modifier.fillMaxWidth(),
    ) {
        Column(Modifier.fillMaxWidth()) { content() }
    }
}

@Composable
private fun StatusBadge(
    label: String,
    container: Color,
    foreground: Color,
    dot: Boolean = false,
    icon: ImageVector? = null,
) {
    Surface(shape = RoundedCornerShape(999.dp), color = container, contentColor = foreground) {
        Row(
            Modifier.padding(horizontal = 8.dp, vertical = 3.dp),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(4.dp),
        ) {
            if (dot) Canvas(Modifier.size(6.dp)) { drawCircle(foreground) }
            if (icon != null) Icon(icon, contentDescription = null, modifier = Modifier.size(12.dp))
            Text(label, style = MaterialTheme.typography.labelSmall)
        }
    }
}

@Composable
private fun DiagnosticRow(label: String, value: String) {
    Row(
        Modifier.fillMaxWidth(),
        horizontalArrangement = Arrangement.spacedBy(12.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        Text(label, modifier = Modifier.weight(1f), style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant)
        Text(value, style = MaterialTheme.typography.bodySmall, fontWeight = FontWeight.Medium, maxLines = 1, overflow = TextOverflow.Ellipsis)
    }
}
