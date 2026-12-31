package org.vigara.mobile.ui.screens

import androidx.compose.foundation.layout.*
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.*
import androidx.compose.runtime.*
import androidx.compose.ui.Modifier
import androidx.compose.ui.unit.dp
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.*
import org.vigara.mobile.data.*
import org.vigara.mobile.ui.common.*

@Serializable private data class Delivery(val critical: Boolean, val warning: Boolean, val resolved: Boolean)
@Serializable private data class Quiet(val enabled: Boolean, val start: String, val end: String, val timezone: String)
@Serializable private data class Destination(val url: String = "", val topic: String = "")
@Serializable private data class Phone(val id: String, val name: String, val user: String, val mine: Boolean, val direct: Boolean = false, val queued: Int = 0)
@Serializable private data class Channel(
    val id: String, val name: String, val kind: String, val source: String, val target: String, val route: Delivery,
    val config: Destination? = null, val phones: List<Phone> = emptyList(), val lastError: String = "",
)
@Serializable private data class Channels(val channels: List<Channel>, val quietHours: Quiet, val canManage: Boolean, val canStore: Boolean)
@Serializable private data class TestDelivery(val ok: Boolean, val error: String = "")
private const val notifications = "/api/notifications"

private suspend fun VigaraApi.testDelivery(path: String, body: JsonObject? = null) {
    val result = post<TestDelivery>("$notifications/$path", body)
    check(result.ok) { result.error.ifBlank { "Delivery failed" } }
}

@Composable
fun ChannelsScreen(api: VigaraApi, onBack: () -> Unit) {
    val loaded = rememberLoad { api.get<Channels>(notifications) }
    var editing by remember { mutableStateOf<String?>(null) }
    var message by remember { mutableStateOf("") }
    AppScaffold("Delivery settings", onBack = onBack) { padding ->
        Column(Modifier.padding(padding).verticalScroll(rememberScrollState()).padding(16.dp), verticalArrangement = Arrangement.spacedBy(10.dp)) {
            LoadedContent(loaded) { settings ->
                var quiet by remember(settings) { mutableStateOf(settings.quietHours) }
                var routes by remember(settings) { mutableStateOf(settings.channels.associate { it.id to it.route }) }
                if (message.isNotEmpty()) InfoBanner(message)
                if (settings.canManage && settings.canStore) TextButton({ editing = "" }) { Text("Add channel") }
                settings.channels.forEach { c ->
                    key(c.id) {
                        ItemCard {
                            SectionTitle(c.name)
                            Text(c.target)
                            if (c.lastError.isNotEmpty()) ErrorBanner(c.lastError)
                            if (settings.canManage) {
                                val route = routes.getValue(c.id)
                                fun change(value: Delivery) { routes = routes + (c.id to value); message = "" }
                                Toggle("Critical", route.critical) { change(route.copy(critical = it)) }
                                Toggle("Warnings", route.warning) { change(route.copy(warning = it)) }
                                Toggle("Resolved", route.resolved) { change(route.copy(resolved = it)) }
                                Operation("Send test") { api.testDelivery("channels/${c.id}/test"); message = "Test sent to ${c.name}" }
                                if (c.source == "settings") {
                                    TextButton({ editing = c.id }, enabled = settings.canStore) { Text("Edit channel") }
                                    Operation("Remove channel", confirm = "Remove ${c.name}?") {
                                        api.delete("$notifications/channels/${c.id}")
                                        loaded.refresh()
                                    }
                                }
                            }
                            c.phones.forEach { phone ->
                                Text("${phone.name} · ${phone.user} · ${if (phone.direct) "Direct" else "UnifiedPush"}")
                                if (phone.queued > 0) Text("${phone.queued} awaiting confirmation")
                                if (phone.mine || settings.canManage) {
                                    Operation("Test phone") { api.testDelivery("phones/${phone.id}/test"); message = if (phone.direct) "Test queued for ${phone.name}" else "Test sent to ${phone.name}" }
                                    Operation("Remove phone", confirm = "Stop sending alerts to ${phone.name}?") {
                                        api.delete("$notifications/phones/${phone.id}")
                                        loaded.refresh()
                                    }
                                }
                            }
                        }
                    }
                }
                if (settings.canManage) {
                    Toggle("Quiet hours", quiet.enabled) { quiet = quiet.copy(enabled = it) }
                    if (quiet.enabled) {
                        Field("Start HH:mm", quiet.start) { quiet = quiet.copy(start = it) }
                        Field("End HH:mm", quiet.end) { quiet = quiet.copy(end = it) }
                        Field("Time zone", quiet.timezone) { quiet = quiet.copy(timezone = it) }
                    }
                    Operation("Save delivery settings") {
                        api.putUnit("$notifications/settings", buildJsonObject {
                            put("quietHours", AppJson.encodeToJsonElement(quiet))
                            put("routes", AppJson.encodeToJsonElement(routes))
                        })
                        message = "Delivery settings saved"
                        loaded.refresh()
                    }
                }
                editing?.let { id ->
                    ChannelEditor(api, settings.channels.find { it.id == id }) { saved ->
                        editing = null
                        if (saved) loaded.refresh()
                    }
                }
            }
        }
    }
}

@Composable
private fun ChannelEditor(api: VigaraApi, channel: Channel?, close: (Boolean) -> Unit) {
    var kind by remember { mutableStateOf(channel?.kind ?: "ntfy") }
    var name by remember { mutableStateOf(channel?.name.orEmpty()) }
    var url by remember(kind) { mutableStateOf(channel?.config?.url ?: if (kind == "ntfy") "https://ntfy.sh" else "") }
    var topic by remember { mutableStateOf(channel?.config?.topic.orEmpty()) }
    var secret by remember(kind) { mutableStateOf<String?>(null) }
    var tested by remember(kind, url, topic, secret) { mutableStateOf(false) }
    fun body(check: Boolean) = buildJsonObject {
        put("name", name.trim())
        if (channel == null) put("kind", kind) else if (check) put("id", channel.id)
        if (kind != "discord") put("url", url.trim())
        if (kind == "ntfy") put("topic", topic.trim())
        secret?.let { put(if (kind == "discord") "webhookUrl" else "token", it.trim()) }
    }
    AlertDialog(onDismissRequest = { close(false) }, title = { Text("Alert channel") }, text = {
        Column(Modifier.verticalScroll(rememberScrollState())) {
            if (channel == null) Row {
                listOf("ntfy", "gotify", "discord").forEach { option ->
                    FilterChip(kind == option, { kind = option }, label = { Text(option) })
                }
            }
            Field("Name", name) { name = it }
            if (kind != "discord") Field("Server URL", url) { url = it }
            if (kind == "ntfy") Field("Topic", topic) { topic = it }
            PasswordField(secret.orEmpty(), { secret = it }, if (kind == "discord") "Webhook URL" else "Token")
            if (channel != null) Text("Leave the secret untouched to keep it.")
            Operation("Test before saving") { api.testDelivery("channels/check", body(true)); tested = true }
            if (tested) InfoBanner("Test sent")
        }
    }, confirmButton = {
        Operation("Save", name.isNotBlank()) {
            if (channel == null) api.postUnit("$notifications/channels", body(false))
            else api.putUnit("$notifications/channels/${channel.id}", body(false))
            close(true)
        }
    }, dismissButton = { TextButton({ close(false) }) { Text("Cancel") } })
}
