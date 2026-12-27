package org.vigara.mobile.ui.screens

import androidx.compose.foundation.layout.*
import androidx.compose.material3.*
import androidx.compose.runtime.*
import java.time.*
import java.time.temporal.ChronoUnit
import kotlinx.serialization.json.*
import org.vigara.mobile.data.*
import org.vigara.mobile.ui.common.*

@Composable
internal fun ScheduleEditor(api: VigaraApi, id: String, current: Availability, refresh: () -> Unit) {
    val base = "/api/devices/$id"
    var editing by remember { mutableStateOf(false) }
    TextButton({ editing = !editing }) { Text(if (editing) "Cancel" else "Edit awake schedule") }
    if (editing) {
        val awake = current.awake
        val week = listOf("Monday", "Tuesday", "Wednesday", "Thursday", "Friday", "Saturday", "Sunday")
        var days by remember { mutableStateOf(awake?.weekdays ?: week) }
        var enabled by remember { mutableStateOf(awake != null) }
        var start by remember { mutableStateOf(awake?.start ?: "08:00") }
        var end by remember { mutableStateOf(awake?.end ?: "18:00") }
        var zone by remember { mutableStateOf(awake?.timezone ?: ZoneId.systemDefault().id) }
        Toggle("Limit expected hours", enabled) { enabled = it }
        if (enabled) {
            week.chunked(3).forEach { row ->
                Row { row.forEach { day ->
                    FilterChip(day in days, { days = if (day in days) days - day else days + day }, label = { Text(day.take(3)) })
                } }
            }
            Field("Start HH:mm", start) { start = it }
            Field("End HH:mm", end) { end = it }
            Field("Time zone", zone) { zone = it }
        }
        Operation("Save schedule", !enabled || (days.isNotEmpty() && start != end)) {
            api.putUnit("$base/availability", buildJsonObject {
                put("awake", if (!enabled) JsonNull else buildJsonObject {
                    put("weekdays", JsonArray(days.map(::JsonPrimitive)))
                    put("start", start); put("end", end); put("timezone", zone.trim())
                })
            })
            editing = false
            refresh()
        }
    }
    current.maintenance.forEach { window ->
        Operation("Cancel maintenance · " + formatTime(window.startsAt), confirm = "Resume normal alerting for this window?") {
            api.delete("$base/maintenance/${window.id}")
            refresh()
        }
    }
    var adding by remember { mutableStateOf(false) }
    TextButton({ adding = !adding }) { Text(if (adding) "Cancel" else "Add maintenance") }
    if (adding) {
        val now = remember { LocalDateTime.now().truncatedTo(ChronoUnit.MINUTES) }
        var from by remember { mutableStateOf(now.toString()) }
        var until by remember { mutableStateOf(now.plusHours(1).toString()) }
        Text("Phone time · " + ZoneId.systemDefault().id)
        Field("Start YYYY-MM-DDTHH:mm", from) { from = it }
        Field("End YYYY-MM-DDTHH:mm", until) { until = it }
        Operation("Schedule maintenance") {
            fun instant(value: String) = LocalDateTime.parse(value).atZone(ZoneId.systemDefault()).toInstant()
            val start = instant(from)
            val end = instant(until)
            require(end > start) { "End must follow start" }
            api.postUnit("$base/maintenance", buildJsonObject { put("startsAt", start.toString()); put("endsAt", end.toString()) })
            adding = false
            refresh()
        }
    }
}
