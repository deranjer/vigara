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

@Serializable private data class Window(val days: List<Int>, val start: String, val minutes: Int, val timezone: String)
@Serializable private data class Schedule(val intervalMinutes: Int, val maintenance: Window, val version: Long)
@Serializable private data class Policy(
    val stackId: String, val enabled: Boolean, val maintenance: Window? = null, val excludedServices: List<String> = emptyList(),
    val services: List<String> = emptyList(), val configuration: String = "", val pausedReason: String = "", val version: Long,
    val tracking: Map<String,String> = emptyMap(),
)

@Composable
private fun WindowEditor(value: Window, update: (Window) -> Unit) {
    listOf("Sun", "Mon", "Tue", "Wed", "Thu", "Fri", "Sat").withIndex().chunked(3).forEach { row ->
        Row { row.forEach { (i, day) ->
            FilterChip(i in value.days, { update(value.copy(days = if (i in value.days) value.days - i else value.days + i)) }, label = { Text(day) })
        } }
    }
    Field("Window start HH:mm", value.start) { update(value.copy(start = it)) }
    Field("Length in minutes", value.minutes.toString()) { update(value.copy(minutes = it.toIntOrNull() ?: 0)) }
    Field("Time zone", value.timezone) { update(value.copy(timezone = it)) }
}

@Composable
internal fun UpdatePolicies(api: VigaraApi, stack: String? = null) {
    val settingsPath = "/api/image-updates/settings"
    val global = rememberLoad { api.get<Schedule>(settingsPath) }
    var notice by remember { mutableStateOf("") }
    Column(Modifier.verticalScroll(rememberScrollState()).padding(12.dp)) {
        if (notice.isNotEmpty()) InfoBanner(notice)
        LoadedContent(global) { schedule ->
            if (stack == null) {
                var draft by remember(schedule) { mutableStateOf(schedule) }
                SectionTitle("Global checks and maintenance")
                Field("Check interval in minutes", draft.intervalMinutes.toString()) { draft = draft.copy(intervalMinutes = it.toIntOrNull() ?: 0) }
                WindowEditor(draft.maintenance) { draft = draft.copy(maintenance = it) }
                Operation("Save global schedule", draft.intervalMinutes in 15..10080 && draft.maintenance.days.isNotEmpty()) {
                    api.putUnit(settingsPath, AppJson.encodeToJsonElement(draft))
                    global.refresh()
                    notice = "Global schedule saved"
                }
            } else {
                val path = "/api/stacks/$stack/update-policy"
                val policy = rememberLoad(stack) { api.get<Policy>(path) }
                LoadedContent(policy) { saved ->
                    var draft by remember(saved) { mutableStateOf(saved) }
                    if (saved.pausedReason.isNotBlank()) ErrorBanner(saved.pausedReason)
                    Toggle("Automatically update $stack", draft.enabled) { draft = draft.copy(enabled = it) }
                    Toggle("Custom maintenance window", draft.maintenance != null) {
                        draft = draft.copy(maintenance = if (it) schedule.maintenance else null)
                    }
                    draft.maintenance?.let { window -> WindowEditor(window) { draft = draft.copy(maintenance = it) } }
                    SectionTitle("Exclude services from automatic updates")
                    saved.services.forEach { service ->
                        val excluded = draft.excludedServices
                        Toggle(service, service in excluded) { draft = draft.copy(excludedServices = if (it) excluded + service else excluded - service) }
                    }
                    Operation("Save update policy", confirm = if (draft.enabled) "Allow unattended deployments of included services on $stack during maintenance?" else null) {
                        api.putUnit(path, AppJson.encodeToJsonElement(draft))
                        policy.refresh()
                        notice = "Policy saved"
                    }
                }
            }
        }
    }
}

@Composable
internal fun UpdateActions(api: VigaraApi, item: UpdateItem, healthy: Boolean, refresh: () -> Unit) {
    val base = "/api/image-updates/containers/${item.agentId}/${item.containerId}"
    var open by remember { mutableStateOf(false) }
    TextButton({ open = !open }) { Text(if (open) "Close" else "Tracking and updates") }
    if (!open) return
    Column(Modifier.padding(horizontal = 16.dp)) {
        var tag by remember(item.trackingTag) { mutableStateOf(item.trackingTag) }
        Field("Monitor tag", tag) { tag = it }
        Operation("Save and check") {
            api.putUnit("$base/tracking", buildJsonObject { put("tag", tag.trim()) })
            refresh()
        }
        Operation(if (item.ignored) "Resume monitoring" else "Ignore") {
            api.putUnit(base, buildJsonObject { put("ignored", !item.ignored) })
            refresh()
        }
        val r = item.result
        if (healthy && !item.ignored && item.stackId.isNotBlank() && r.service.isNotBlank() && r.manifest.isNotBlank() && r.status == "available") {
            Operation("Update ${r.service}", confirm = "Deploy ${item.stackId}/${r.service} on ${item.device} using ${r.image} at ${r.manifest}?") {
                api.postUnit("/api/stacks/${item.stackId}/image-updates", buildJsonObject {
                    put("services", buildJsonObject { put(r.service, r.manifest) })
                })
                refresh()
                open = false
            }
        }
    }
}
