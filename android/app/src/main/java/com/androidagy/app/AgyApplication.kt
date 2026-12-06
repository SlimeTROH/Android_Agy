package com.androidagy.app

import android.app.Application
import androidx.core.content.edit
import com.androidagy.app.data.files.DownloadTaskStatus
import com.androidagy.app.data.files.FileDownloadManager
import com.androidagy.app.data.repository.HostRepository
import com.androidagy.app.service.AgyMonitorService
import com.androidagy.app.ui.settings.ThemeChoice
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.flow.distinctUntilChanged
import kotlinx.coroutines.flow.map
import kotlinx.coroutines.launch

data class AppSettings(
    val backgroundEnabled: Boolean = false,
    val approvalPolicy: String = "ask",
    val theme: ThemeChoice = ThemeChoice.System,
)

class AgyApplication : Application() {
    private val scope = CoroutineScope(SupervisorJob() + Dispatchers.Main.immediate)
    private val preferences by lazy { getSharedPreferences("agy-settings", MODE_PRIVATE) }
    private val currentSettings = MutableStateFlow(AppSettings())
    val settings = currentSettings.asStateFlow()
    private val currentNotificationPermission = MutableStateFlow(false)
    val notificationPermission = currentNotificationPermission.asStateFlow()
    lateinit var repository: HostRepository
        private set
    lateinit var downloadManager: FileDownloadManager
        private set

    private var interactive = false
    private var foregroundMonitor = false

    override fun onCreate() {
        super.onCreate()
        currentSettings.value = AppSettings(
            backgroundEnabled = preferences.getBoolean("monitor", false),
            approvalPolicy = if (preferences.getString("approval", "ask") == "auto") "auto" else "ask",
            theme = ThemeChoice.entries.firstOrNull { it.name == preferences.getString("theme", null) }
                ?: ThemeChoice.System,
        )
        repository = HostRepository(this, scope)
        downloadManager = FileDownloadManager(this)
        scope.launch {
            downloadManager.tasks.map { tasks -> tasks.any { it.status == DownloadTaskStatus.STAGING } }
                .distinctUntilChanged().collect { reconcileConnections() }
        }
        refreshNotificationPermission()
        reconcileConnections()
    }

    fun updateSettings(transform: (AppSettings) -> AppSettings) {
        val next = transform(currentSettings.value)
        currentSettings.value = next
        preferences.edit {
            putBoolean("monitor", next.backgroundEnabled)
            putString("approval", next.approvalPolicy)
            putString("theme", next.theme.name)
        }
    }

    fun setInteractive(value: Boolean) {
        interactive = value
        reconcileConnections()
    }

    fun setForegroundMonitor(value: Boolean) {
        foregroundMonitor = value
        reconcileConnections()
    }

    fun refreshNotificationPermission() {
        currentNotificationPermission.value = AgyMonitorService.notificationsAllowed(this)
    }

    private fun reconcileConnections() {
        val staging = downloadManager.tasks.value.any { it.status == DownloadTaskStatus.STAGING }
        repository.setMonitoringEnabled(interactive || foregroundMonitor || staging)
    }
}
