package com.androidagy.app

import android.app.Application
import androidx.core.content.edit
import com.androidagy.app.data.files.FileDownloadManager
import com.androidagy.app.data.repository.HostRepository
import com.androidagy.app.service.AgyMonitorService
import com.androidagy.app.ui.settings.ThemeChoice
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.asStateFlow

data class AppSettings(
    val backgroundEnabled: Boolean = false,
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

    override fun onCreate() {
        super.onCreate()
        AgyMonitorService.prepareNotificationChannels(this)
        currentSettings.value = AppSettings(
            backgroundEnabled = preferences.getBoolean("monitor", false),
            theme = ThemeChoice.entries.firstOrNull { it.name == preferences.getString("theme", null) }
                ?: ThemeChoice.System,
        )
        repository = HostRepository(this, scope)
        repository.setMonitoringEnabled(true)
        downloadManager = FileDownloadManager(this)
        refreshNotificationPermission()
    }

    fun updateSettings(transform: (AppSettings) -> AppSettings) {
        val next = transform(currentSettings.value)
        currentSettings.value = next
        preferences.edit {
            putBoolean("monitor", next.backgroundEnabled)
            putString("theme", next.theme.name)
        }
    }

    fun setInteractive(value: Boolean) {
        if (value) repository.onForegroundResume()
    }

    fun refreshNotificationPermission() {
        currentNotificationPermission.value = AgyMonitorService.notificationsAllowed(this)
    }
}
