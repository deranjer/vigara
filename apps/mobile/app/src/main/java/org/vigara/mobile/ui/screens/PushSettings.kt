package org.vigara.mobile.ui.screens

import android.Manifest
import android.content.Intent
import android.net.Uri
import android.os.Build
import android.os.PowerManager
import android.provider.Settings
import androidx.activity.compose.rememberLauncherForActivityResult
import androidx.activity.result.contract.ActivityResultContracts
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.selection.selectable
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.Button
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedButton
import androidx.compose.material3.RadioButton
import androidx.compose.material3.SnackbarHostState
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.collectAsState
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.launch
import kotlinx.serialization.Serializable
import org.vigara.mobile.data.ApiException
import org.vigara.mobile.data.VigaraApi
import org.vigara.mobile.push.Push
import org.vigara.mobile.ui.common.AppScaffold
import org.vigara.mobile.ui.common.ErrorBanner
import org.vigara.mobile.ui.common.InfoBanner
import org.vigara.mobile.ui.common.KeyValue
import org.vigara.mobile.ui.common.Palette
import org.vigara.mobile.ui.common.SectionTitle
import org.vigara.mobile.ui.common.StatusText

@Serializable private data class TestResult(val ok: Boolean = false, val error: String = "")

private val distributorNames = mapOf("io.heckel.ntfy" to "ntfy", "org.unifiedpush.distributor.nextpush" to "NextPush", "org.unifiedpush.distributor.sunup" to "Sunup")
private val testErrors = mapOf("gone" to "the push app no longer has this phone registered", "request_failed" to "the push server could not be reached", "rejected" to "the push server refused the message")

/** The user chooses a delivery method before granting permission. */
@Composable
fun PushSettingsScreen(api: VigaraApi, onBack: () -> Unit) {
    val context = LocalContext.current
    val activity = androidx.activity.compose.LocalActivity.current ?: return
    val status by Push.status.collectAsState()
    val snackbar = remember { SnackbarHostState() }
    val scope = rememberCoroutineScope()
    var checks by remember { mutableIntStateOf(0) }
    var testing by remember { mutableStateOf(false) }
    // Re-read installed push apps and the permission whenever the screen comes back into view.
    val distributors = remember(checks) { Push.distributors(context) }
    val allowed = remember(checks) { Push.canNotify(context) }
    val connection by Push.connection.collectAsState()
    var direct by rememberSaveable { mutableStateOf(status.direct) }
    val unrestricted = remember(checks) {
        context.getSystemService(PowerManager::class.java).isIgnoringBatteryOptimizations(context.packageName)
    }
    fun enable() {
        if (direct) Push.enableDirect(activity) else Push.enable(activity)
    }
    var permissionDenied by rememberSaveable { mutableStateOf(false) }
    val permission = rememberLauncherForActivityResult(ActivityResultContracts.RequestPermission()) { granted ->
        checks++
        permissionDenied = !granted
        if (granted) enable()
    }
    androidx.lifecycle.compose.LifecycleResumeEffect(Unit) {
        checks++
        if (Push.canNotify(context)) Push.startDirect(context)
        onPauseOrDispose { }
    }

    AppScaffold("Notifications", onBack = onBack, snackbar = snackbar) { padding ->
        Column(Modifier.padding(padding).padding(16.dp).verticalScroll(rememberScrollState()), verticalArrangement = Arrangement.spacedBy(12.dp)) {
            val on = status.enabled && status.phoneId.isNotEmpty()
            val usingDirect = if (on) status.direct else direct
            StatusText(
                when {
                    status.waiting -> "Registering…"
                    !on -> "Off"
                    !allowed -> "Blocked by Android"
                    usingDirect -> "Direct · $connection"
                    else -> "UnifiedPush · On"
                },
                when {
                    status.waiting -> Palette.warn
                    !on -> Palette.idle
                    !allowed || (usingDirect && connection != "Connected") -> Palette.warn
                    else -> Palette.good
                },
            )
            if (status.error.isNotEmpty()) ErrorBanner(status.error)
            if (!on && !status.waiting) {
                SectionTitle("Delivery method")
                for ((value, label) in listOf(true to "Direct from Vigara (default)", false to "UnifiedPush")) {
                    Row(Modifier.fillMaxWidth().selectable(direct == value, role = Role.RadioButton) { direct = value }
                        .padding(vertical = 12.dp), verticalAlignment = Alignment.CenterVertically) {
                        RadioButton(selected = direct == value, onClick = null)
                        Text(label, Modifier.padding(start = 12.dp))
                    }
                }
            }
            if (usingDirect) {
                Text("Vigara connects to your server without another app. An ongoing notification shows connection status. Keep your VPN connected if your server needs it.")
                if (api.serverUrl.startsWith("http://")) ErrorBanner("This connection is unencrypted. Use HTTPS to protect your session and alerts.")
            } else {
                Text("A UnifiedPush app such as ntfy shares a connection across apps. Vigara encrypts alerts for this phone before sending them through the distributor.")
            }
            if (!allowed && (on || Build.VERSION.SDK_INT < 33 || permissionDenied)) ErrorBanner("Allow Vigara notifications in Android settings.")
            if (!usingDirect && distributors.isEmpty() && !on) {
                InfoBanner("Install a UnifiedPush app, open it once, then return here.")
                Button({ context.startActivity(Intent(Intent.ACTION_VIEW, Uri.parse("https://f-droid.org/packages/io.heckel.ntfy/"))) }) { Text("Get ntfy from F-Droid") }
                TextButton({ context.startActivity(Intent(Intent.ACTION_VIEW, Uri.parse("https://unifiedpush.org/users/distributors/"))) }) { Text("Other push apps") }
            } else if (!on) {
                Button({
                    if (Build.VERSION.SDK_INT >= 33 && !allowed) permission.launch(Manifest.permission.POST_NOTIFICATIONS) else enable()
                }, enabled = !status.waiting && (allowed || Build.VERSION.SDK_INT >= 33)) { Text("Turn on notifications") }
            }

            if (on) {
                SectionTitle("This phone")
                if (!usingDirect) KeyValue("Push app", distributorNames[status.distributor] ?: status.distributor.ifEmpty { "—" })
                KeyValue("Server", api.serverUrl)
                Button({
                    scope.launch {
                        testing = true
                        try {
                            val r = api.post<TestResult>("/api/notifications/phones/${status.phoneId}/test")
                            snackbar.showSnackbar(if (r.ok && usingDirect) "Test queued. It will arrive when connected." else if (r.ok) "Test sent." else "Test failed: ${testErrors[r.error] ?: r.error.replace('_', ' ')}.")
                        } catch (e: ApiException) {
                            snackbar.showSnackbar(e.message ?: "The test could not be sent.")
                        } finally { testing = false }
                    }
                }, enabled = !testing) { Text("Send a test notification") }
                OutlinedButton({ scope.launch { Push.disable(context, api) } }) { Text("Turn off") }
                Text("Turn off notifications to change delivery methods.", style = MaterialTheme.typography.bodySmall)
            } else if (status.enabled || status.waiting) {
                OutlinedButton({ scope.launch { Push.disable(context, api) } }) { Text("Cancel setup") }
            }

            if (usingDirect) {
                SectionTitle("Background delivery")
                InfoBanner("Android may pause the connection during deep sleep or Battery Saver. Alerts can arrive late. If you force-stop Vigara, open it again to reconnect. Sign in again when your session expires. Vigara queues up to 100 alerts for 24 hours.")
                Text(if (unrestricted) "Battery optimization is off for Vigara. Android can still delay alerts."
                     else "For fewer delays, open App info → App battery usage → Allow background usage and choose Unrestricted. Names vary by phone. This can use more battery.")
                OutlinedButton({ context.startActivity(Intent(Settings.ACTION_APPLICATION_DETAILS_SETTINGS, Uri.parse("package:${context.packageName}"))) }) {
                    Text("Open Vigara app info")
                }
            }

            SectionTitle("How it works")
            Text(
                "Admins choose alerts and quiet hours in Settings › Notifications on the web. Muted alerts are never sent.",
                style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant,
            )
            if (on || !allowed) TextButton({
                val intent = Intent(android.provider.Settings.ACTION_APP_NOTIFICATION_SETTINGS).putExtra(android.provider.Settings.EXTRA_APP_PACKAGE, context.packageName)
                context.startActivity(intent)
            }) { Text("Notification sounds and categories") }
        }
    }
}
