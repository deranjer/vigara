package org.vigara.mobile.push

import android.Manifest
import android.app.Activity
import android.app.NotificationChannel
import android.app.NotificationManager
import android.app.PendingIntent
import android.content.Context
import android.content.Intent
import android.content.pm.PackageManager
import android.os.Build
import androidx.core.app.NotificationCompat
import androidx.core.app.NotificationManagerCompat
import androidx.core.content.ContextCompat
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.launch
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put
import org.unifiedpush.android.connector.FailedReason
import org.unifiedpush.android.connector.PushService
import org.unifiedpush.android.connector.UnifiedPush
import org.unifiedpush.android.connector.data.PushEndpoint
import org.unifiedpush.android.connector.data.PushMessage
import org.vigara.mobile.MainActivity
import org.vigara.mobile.R
import org.vigara.mobile.VigaraApp
import org.vigara.mobile.data.AppJson
import org.vigara.mobile.data.VigaraApi

/** Where this phone stands with push notifications, as shown on the Notifications screen. */
data class PushStatus(val enabled: Boolean = false, val phoneId: String = "", val distributor: String = "", val error: String = "", val waiting: Boolean = false, val direct: Boolean = true)

@Serializable private data class PhoneId(val id: String = "")
@Serializable private data class PushKey(val vapidKey: String = "")

/** The decrypted message the server sends (see RenderPush on the server). */
@Serializable private data class AlertPush(
    val kind: String = "", val severity: String = "", val title: String = "", val body: String = "", val incident: String = "", val url: String = "",
)

/**
 * Manages direct and UnifiedPush registrations. State lives in shared preferences so the background service sees it too.
 */
object Push {
    const val EXTRA_OPEN = "org.vigara.mobile.OPEN"
    private const val PREFS = "vigara_push"
    private val scope = CoroutineScope(SupervisorJob() + Dispatchers.IO)

    val status = MutableStateFlow(PushStatus())
    /** Set when a notification is tapped; the app shell opens that tab and clears it. */
    val openRequest = MutableStateFlow<String?>(null)

    private fun prefs(context: Context) = context.getSharedPreferences(PREFS, Context.MODE_PRIVATE)

    fun load(context: Context) {
        val p = prefs(context)
        status.value = PushStatus(
            // Older installs only supported UnifiedPush. Keep their registrations intact.
            direct = p.getBoolean("direct", !p.getBoolean("enabled", false)),
            enabled = p.getBoolean("enabled", false), phoneId = p.getString("phone", "").orEmpty(),
            distributor = UnifiedPush.getAckDistributor(context).orEmpty(), error = p.getString("error", "").orEmpty(),
        )
    }

    private fun save(context: Context, update: (PushStatus) -> PushStatus) {
        val next = update(status.value)
        status.value = next
        prefs(context).edit().putBoolean("direct", next.direct).putBoolean("enabled", next.enabled).putString("phone", next.phoneId).putString("error", next.error).apply()
    }

    fun distributors(context: Context): List<String> = UnifiedPush.getDistributors(context).filter { it != context.packageName }

    fun canNotify(context: Context) = NotificationManagerCompat.from(context).areNotificationsEnabled() && (Build.VERSION.SDK_INT < 33 ||
        ContextCompat.checkSelfPermission(context, Manifest.permission.POST_NOTIFICATIONS) == PackageManager.PERMISSION_GRANTED)

    private val phoneName get() = listOf(Build.MANUFACTURER.replaceFirstChar { it.titlecase() }, Build.MODEL).distinct().joinToString(" ")

    fun enableDirect(activity: Activity) {
        val app = activity.application as VigaraApp
        val api = app.api
        val server = api.serverUrl
        val install = prefs(app).getString("install", null) ?: java.util.UUID.randomUUID().toString().also {
            prefs(app).edit().putString("install", it).apply()
        }
        val pending = PushStatus(direct = true, waiting = true)
        save(app) { pending }
        scope.launch(Dispatchers.Main) {
            try {
                val result = api.put<PhoneId>("/api/notifications/phones", buildJsonObject {
                    put("name", phoneName)
                    put("directInstall", install)
                })
                if (status.value !== pending || server != api.serverUrl) {
                    if (server == api.serverUrl && !status.value.enabled && !status.value.waiting && result.id.isNotEmpty()) {
                        api.delete("/api/notifications/phones/${result.id}")
                    }
                    return@launch
                }
                require(result.id.isNotBlank())
                prefs(app).edit().putString("server", server).apply()
                save(app) { PushStatus(enabled = true, phoneId = result.id, direct = true) }
                startDirect(app)
            } catch (e: Exception) {
                if (status.value === pending) save(app) {
                    PushStatus(error = "Direct registration failed. Check the connection and update the Vigara server if needed. ${e.message.orEmpty()}")
                }
            }
        }
    }

    fun startDirect(context: Context) {
        val current = status.value
        if (!current.enabled || !current.direct || current.phoneId.isBlank()) return
        val app = context.applicationContext as VigaraApp
        if (prefs(app).getString("server", "") != app.api.serverUrl) {
            save(app) { PushStatus() }
            return
        }
        try {
            ContextCompat.startForegroundService(app, Intent(app, DirectService::class.java))
        } catch (_: IllegalStateException) {
            connection.value = "Android paused monitoring. Open Vigara to reconnect."
        }
    }

    val connection = MutableStateFlow("Connecting…")

    /**
     * Pick the push app (the user's default, or the system chooser) and register with it. The
     * endpoint arrives later in [AlertPushService.onNewEndpoint], which tells the server.
     */
    fun enable(activity: Activity) {
        save(activity) { PushStatus(enabled = true, direct = false, waiting = true) }
        UnifiedPush.tryUseCurrentOrDefaultDistributor(activity) { ok ->
            if (!status.value.enabled || status.value.direct) return@tryUseCurrentOrDefaultDistributor
            if (ok) register(activity)
            else save(activity) { it.copy(waiting = false, error = "No push app was chosen.") }
            status.value = status.value.copy(distributor = UnifiedPush.getSavedDistributor(activity).orEmpty())
        }
    }

    /** On start: make sure an enabled phone is still registered and the server has its endpoint. */
    fun refresh(activity: Activity, userId: String) {
        val p = prefs(activity)
        val previousUser = p.getString("owner", userId)
        p.edit().putString("owner", userId).apply()
        if (status.value.direct && previousUser != userId) {
            activity.stopService(Intent(activity, DirectService::class.java))
            save(activity) { PushStatus() }
            return
        }
        if (!status.value.enabled) return
        if (status.value.direct) return startDirect(activity)
        UnifiedPush.tryUseCurrentOrDefaultDistributor(activity) { ok -> if (ok) register(activity) }
    }

    /**
     * Register with the server's VAPID key, so push apps that require one accept the
     * registration and only this server can push to the endpoint. A server without a
     * key (an older version) gets a plain registration.
     */
    private fun register(activity: Activity) {
        val context = activity.applicationContext
        val api = (context as VigaraApp).api
        scope.launch {
            val key = runCatching { api.get<PushKey>("/api/notifications/push-key").vapidKey }.getOrDefault("")
            try {
                if (status.value.direct || !status.value.enabled) return@launch
                UnifiedPush.register(context, vapid = key.ifEmpty { null })
            } catch (e: Exception) {
                save(context) { it.copy(waiting = false, error = "The push app could not register this phone.") }
            }
        }
    }

    /** Stop notifications: unregister from the push app and forget this phone on the server. */
    suspend fun disable(context: Context, api: VigaraApi) {
        val previous = status.value
        save(context) { PushStatus(direct = previous.direct) }
        if (previous.direct) {
            context.stopService(Intent(context, DirectService::class.java))
            context.getSystemService(NotificationManager::class.java).cancel(3)
        } else if (previous.enabled) UnifiedPush.unregister(context)
        if (previous.phoneId.isNotEmpty()) {
            runCatching { api.delete("/api/notifications/phones/${previous.phoneId}") }.onFailure {
                if (!status.value.enabled && !status.value.waiting) save(context) {
                    it.copy(error = "Notifications are off locally. If this phone is still listed on the server, remove it in Settings › Notifications.")
                }
            }
        }
    }

    internal fun onEndpoint(context: Context, api: VigaraApi, endpoint: PushEndpoint) {
        if (status.value.direct || !status.value.enabled) return
        val keys = endpoint.pubKeySet
        if (keys == null) {
            save(context) { it.copy(waiting = false, error = "This push app does not support encrypted messages. Update it, or choose another.") }
            return
        }
        if (!api.hasServer) return
        scope.launch {
            try {
                val result = api.put<PhoneId>("/api/notifications/phones", buildJsonObject {
                    put("name", phoneName); put("endpoint", endpoint.url); put("p256dh", keys.pubKey); put("auth", keys.auth)
                })
                if (status.value.direct || !status.value.enabled) return@launch
                save(context) { it.copy(enabled = true, phoneId = result.id, waiting = false, error = "", distributor = UnifiedPush.getAckDistributor(context).orEmpty()) }
            } catch (e: Exception) {
                save(context) { it.copy(waiting = false, error = "The server did not accept this phone: ${e.message}") }
            }
        }
    }

    internal fun onFailed(context: Context, reason: FailedReason) {
        if (status.value.direct || !status.value.enabled) return
        save(context) {
            it.copy(waiting = false, error = when (reason) {
                FailedReason.NETWORK -> "The push app could not reach its server. Try again when online."
                FailedReason.ACTION_REQUIRED -> "The push app needs attention. Open it, then try again."
                FailedReason.VAPID_REQUIRED -> "This push app requires a server key Vigara does not send yet. Choose another push app."
                else -> "The push app could not register this phone."
            })
        }
    }

    internal fun onUnregistered(context: Context, api: VigaraApi) {
        if (status.value.direct || !status.value.enabled) return
        val id = status.value.phoneId
        save(context) { PushStatus(error = "The push app removed this phone's registration.") }
        if (id.isNotEmpty()) scope.launch { runCatching { api.delete("/api/notifications/phones/$id") } }
    }

    // ---- Notifications ----

    private const val CHANNEL_CRITICAL = "alerts_critical"
    private const val CHANNEL_WARNING = "alerts_warning"
    private const val CHANNEL_CLEARED = "alerts_cleared"

    fun createChannels(context: Context) {
        val manager = context.getSystemService(NotificationManager::class.java) ?: return
        manager.createNotificationChannels(listOf(
            NotificationChannel(CHANNEL_CRITICAL, "Critical alerts", NotificationManager.IMPORTANCE_HIGH).apply { description = "Alerts marked critical" },
            NotificationChannel(CHANNEL_WARNING, "Warnings", NotificationManager.IMPORTANCE_DEFAULT).apply { description = "Alerts marked warning, and tests" },
            NotificationChannel(CHANNEL_CLEARED, "Cleared alerts", NotificationManager.IMPORTANCE_LOW).apply { description = "When an alert stops firing" },
        ))
    }

    internal fun show(context: Context, message: PushMessage) {
        if (status.value.direct || !status.value.enabled) return
        if (!message.decrypted || !canNotify(context)) return
        showAlert(context, message.content.decodeToString())
    }

    internal fun showAlert(context: Context, content: String): Boolean {
        if (!canNotify(context)) return false
        val alert = runCatching { AppJson.decodeFromString<AlertPush>(content) }.getOrNull() ?: return false
        val channel = when {
            alert.kind == "resolved" -> CHANNEL_CLEARED
            alert.kind == "firing" && alert.severity == "critical" -> CHANNEL_CRITICAL
            else -> CHANNEL_WARNING
        }
        val open = Intent(context, MainActivity::class.java).addFlags(Intent.FLAG_ACTIVITY_NEW_TASK or Intent.FLAG_ACTIVITY_SINGLE_TOP).putExtra(EXTRA_OPEN, "alerts")
        val tap = PendingIntent.getActivity(context, 0, open, PendingIntent.FLAG_IMMUTABLE or PendingIntent.FLAG_UPDATE_CURRENT)
        val notification = NotificationCompat.Builder(context, channel)
            .setSmallIcon(R.drawable.ic_notification)
            .setContentTitle(alert.title)
            .setContentText(alert.body)
            .setStyle(NotificationCompat.BigTextStyle().bigText(alert.body))
            .setContentIntent(tap)
            .setAutoCancel(true)
            .setCategory(NotificationCompat.CATEGORY_STATUS)
            .build()
        // One notification per alert: when it clears, the cleared message replaces the firing one.
        val tag = alert.incident.ifEmpty { alert.kind }
        return try { NotificationManagerCompat.from(context).notify(tag, 1, notification); true } catch (_: SecurityException) { false }
    }
}

/** Receives endpoints and alerts from the UnifiedPush distributor. */
class AlertPushService : PushService() {
    private val api get() = (application as VigaraApp).api

    override fun onNewEndpoint(endpoint: PushEndpoint, instance: String) = Push.onEndpoint(this, api, endpoint)
    override fun onMessage(message: PushMessage, instance: String) = Push.show(this, message)
    override fun onRegistrationFailed(reason: FailedReason, instance: String) = Push.onFailed(this, reason)
    override fun onUnregistered(instance: String) = Push.onUnregistered(this, api)
}
