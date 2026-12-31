package org.vigara.mobile.push

import android.app.NotificationChannel
import android.app.NotificationManager
import android.app.PendingIntent
import android.app.Service
import android.content.BroadcastReceiver
import android.content.Context
import android.content.Intent
import android.os.IBinder
import androidx.core.app.NotificationCompat
import kotlinx.coroutines.CompletableDeferred
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.Job
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.cancel
import kotlinx.coroutines.delay
import kotlinx.coroutines.isActive
import kotlinx.coroutines.launch
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.jsonObject
import kotlinx.serialization.json.put
import okhttp3.Response
import okhttp3.WebSocket
import okhttp3.WebSocketListener
import org.vigara.mobile.MainActivity
import org.vigara.mobile.R
import org.vigara.mobile.VigaraApp
import org.vigara.mobile.data.AppJson
import org.vigara.mobile.data.str

class DirectBootReceiver : BroadcastReceiver() {
    override fun onReceive(context: Context, intent: Intent) = Push.startDirect(context)
}

/** One user-visible monitor per installation. Android may still suspend its network in Doze. */
class DirectService : Service() {
    private val scope = CoroutineScope(SupervisorJob() + Dispatchers.IO)
    private var monitor: Job? = null
    private val api get() = (application as VigaraApp).api

    override fun onBind(intent: Intent?): IBinder? = null

    override fun onStartCommand(intent: Intent?, flags: Int, startId: Int): Int {
        val current = Push.status.value
        if (!current.enabled || !current.direct || current.phoneId.isBlank()) {
            stopSelf()
            return START_NOT_STICKY
        }
        if (monitor?.isActive == true) return START_STICKY
        getSystemService(NotificationManager::class.java).createNotificationChannel(
            NotificationChannel("monitor", "Direct connection", NotificationManager.IMPORTANCE_LOW)
        )
        getSystemService(NotificationManager::class.java).cancel(3)
        report("Connecting…")
        monitor = scope.launch {
            var backoff = 1000L
            while (isActive && activePhone(current.phoneId)) {
                if (!Push.canNotify(this@DirectService)) {
                    Push.connection.value = "Allow notifications and reopen Vigara to reconnect."
                    break
                }
                when (listen(current.phoneId)) {
                    401, 403 -> {
                        paused("Sign in again to resume direct alerts.")
                        break
                    }
                    404 -> {
                        paused("Phone registration missing. Turn notifications off and on again.")
                        break
                    }
                }
                if (!isActive || !activePhone(current.phoneId)) return@launch
                if (Push.connection.value == "Connected") backoff = 1000L
                report("Disconnected · retrying in ${backoff / 1000}s")
                delay(backoff)
                backoff = (backoff * 2).coerceAtMost(60000L)
            }
            stopSelf(startId)
        }
        return START_STICKY
    }

    private fun activePhone(id: String) = Push.status.value.let { it.enabled && it.direct && it.phoneId == id }

    private suspend fun listen(id: String): Int {
        val finished = CompletableDeferred<Int>()
        val socket = api.directSocket(id, object : WebSocketListener() {
            override fun onOpen(webSocket: WebSocket, response: Response) {
                if (!finished.isCompleted && activePhone(id)) report("Connected")
            }

            override fun onMessage(webSocket: WebSocket, text: String) {
                if (finished.isCompleted || !activePhone(id)) return
                val message = runCatching { AppJson.parseToJsonElement(text).jsonObject }.getOrNull()
                val sequence = message?.str("id")
                val alert = message?.get("alert")
                if (sequence == null || alert == null) {
                    finished.complete(0)
                    return
                }
                // If a connection dropped after posting but before the ack, don't alert twice.
                val prefs = getSharedPreferences("vigara_push", MODE_PRIVATE)
                val token = "$id/$sequence"
                if (prefs.getString("received", "") != token) {
                    if (!Push.showAlert(this@DirectService, alert.toString())) {
                        finished.complete(0)
                        return
                    }
                    prefs.edit().putString("received", token).apply()
                }
                if (!webSocket.send(buildJsonObject { put("ack", sequence) }.toString())) finished.complete(0)
            }

            override fun onClosing(webSocket: WebSocket, code: Int, reason: String) { finished.complete(0) }
            override fun onFailure(webSocket: WebSocket, t: Throwable, response: Response?) { finished.complete(response?.code ?: 0) }
        })
        return try { finished.await() } finally {
            finished.cancel()
            socket.cancel()
        }
    }

    private fun paused(reason: String) {
        Push.connection.value = reason
        if (Push.canNotify(this)) {
            try {
                getSystemService(NotificationManager::class.java).notify(3, notification(reason, false))
            } catch (_: SecurityException) { /* Notification permission changed while connecting. */ }
        }
    }

    private fun report(state: String) {
        Push.connection.value = state
        startForeground(2, notification(state, true))
    }

    private fun notification(state: String, monitoring: Boolean): android.app.Notification {
        val open = Intent(this, MainActivity::class.java).putExtra(Push.EXTRA_OPEN, "notifications")
        val tap = PendingIntent.getActivity(this, 2, open, PendingIntent.FLAG_IMMUTABLE or PendingIntent.FLAG_UPDATE_CURRENT)
        return NotificationCompat.Builder(this, "monitor")
            .setSmallIcon(R.drawable.ic_notification)
            .setContentTitle("Vigara · Direct alerts")
            .setContentText(state)
            .setContentIntent(tap)
            .setOnlyAlertOnce(true)
            .setOngoing(monitoring)
            .setAutoCancel(!monitoring)
            .build()
    }

    override fun onDestroy() {
        scope.cancel()
        super.onDestroy()
    }
}
