package com.androidagy.app

import android.Manifest
import android.content.Context
import android.content.Intent
import android.content.pm.PackageManager
import android.net.Uri
import android.os.Build
import android.os.Bundle
import android.provider.Settings
import android.widget.Toast
import androidx.activity.ComponentActivity
import androidx.activity.compose.setContent
import androidx.activity.enableEdgeToEdge
import androidx.activity.result.contract.ActivityResultContracts
import androidx.compose.runtime.SideEffect
import androidx.compose.runtime.getValue
import androidx.core.content.ContextCompat
import androidx.core.content.edit
import androidx.core.view.WindowCompat
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import com.androidagy.app.service.AgyMonitorService
import com.androidagy.app.ui.AgyNavigation
import com.androidagy.app.ui.theme.AgyTheme
import com.androidagy.app.ui.theme.darkTheme
import kotlinx.coroutines.flow.MutableStateFlow

data class SessionLink(val hostId: String, val sessionId: String)

class MainActivity : ComponentActivity() {
    private val agy get() = application as AgyApplication
    private val sessionLink = MutableStateFlow<SessionLink?>(null)
    private val notificationPermission = registerForActivityResult(ActivityResultContracts.RequestPermission()) {
        agy.refreshNotificationPermission()
    }

    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        acceptSessionLink(intent)
        enableEdgeToEdge()
        setContent {
            val settings by agy.settings.collectAsStateWithLifecycle()
            val requestedLink by sessionLink.collectAsStateWithLifecycle()
            val allowed by agy.notificationPermission.collectAsStateWithLifecycle()
            val dark = darkTheme(settings.theme)
            SideEffect {
                val bars = WindowCompat.getInsetsController(window, window.decorView)
                bars.isAppearanceLightStatusBars = !dark
                bars.isAppearanceLightNavigationBars = !dark
            }
            AgyTheme(dark) {
                AgyNavigation(
                    repository = agy.repository,
                    downloadManager = agy.downloadManager,
                    settings = settings,
                    sessionLink = requestedLink,
                    consumeSessionLink = { sessionLink.value = null },
                    notificationAllowed = allowed,
                    onRequestNotifications = ::requestNotifications,
                    onBackground = ::toggleMonitoring,
                    onApproval = { policy -> agy.updateSettings { it.copy(approvalPolicy = policy) } },
                    onTheme = { choice -> agy.updateSettings { it.copy(theme = choice) } },
                )
            }
        }
    }

    override fun onNewIntent(intent: Intent) {
        super.onNewIntent(intent)
        setIntent(intent)
        acceptSessionLink(intent)
    }

    override fun onStart() {
        super.onStart()
        agy.setInteractive(true)
        if (agy.settings.value.backgroundEnabled) startMonitor()
    }

    override fun onResume() {
        super.onResume()
        agy.refreshNotificationPermission()
    }

    override fun onStop() {
        agy.setInteractive(false)
        super.onStop()
    }

    private fun acceptSessionLink(intent: Intent?) {
        if (intent?.action != OPEN_SESSION) return
        val host = intent.getStringExtra(HOST)?.takeIf(String::isNotBlank) ?: return
        val session = intent.getStringExtra(SESSION)?.takeIf(String::isNotBlank) ?: return
        sessionLink.value = SessionLink(host, session)
        intent.action = Intent.ACTION_MAIN
        intent.removeExtra(HOST)
        intent.removeExtra(SESSION)
    }

    private fun requestNotifications() {
        if (Build.VERSION.SDK_INT >= 33 && ContextCompat.checkSelfPermission(this, Manifest.permission.POST_NOTIFICATIONS)
            != PackageManager.PERMISSION_GRANTED
        ) {
            val requested = getPreferences(MODE_PRIVATE).getBoolean("notification-requested", false)
            if (!requested || shouldShowRequestPermissionRationale(Manifest.permission.POST_NOTIFICATIONS)) {
                getPreferences(MODE_PRIVATE).edit { putBoolean("notification-requested", true) }
                notificationPermission.launch(Manifest.permission.POST_NOTIFICATIONS)
                return
            }
        }
        startActivity(Intent(Settings.ACTION_APP_NOTIFICATION_SETTINGS).putExtra(Settings.EXTRA_APP_PACKAGE, packageName))
    }

    private fun toggleMonitoring(enabled: Boolean) {
        agy.updateSettings { it.copy(backgroundEnabled = enabled) }
        if (enabled) {
            if (startMonitor() && !agy.notificationPermission.value) requestNotifications()
        } else {
            AgyMonitorService.stop(this)
        }
    }

    private fun startMonitor(): Boolean = try {
        AgyMonitorService.start(this)
        true
    } catch (_: IllegalStateException) {
        agy.updateSettings { it.copy(backgroundEnabled = false) }
        Toast.makeText(this, "系统暂时无法启动后台监控，请从设置重试", Toast.LENGTH_LONG).show()
        false
    }

    companion object {
        private const val OPEN_SESSION = "com.androidagy.app.OPEN_SESSION"
        private const val HOST = "hostId"
        private const val SESSION = "sessionId"

        fun sessionIntent(context: Context, hostId: String, sessionId: String): Intent =
            Intent(context, MainActivity::class.java)
                .setAction(OPEN_SESSION)
                .setData(Uri.Builder().scheme("androidagy").authority("session").appendPath(hostId).appendPath(sessionId).build())
                .putExtra(HOST, hostId)
                .putExtra(SESSION, sessionId)
                .addFlags(Intent.FLAG_ACTIVITY_CLEAR_TOP or Intent.FLAG_ACTIVITY_SINGLE_TOP)
    }
}
