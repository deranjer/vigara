package org.vigara.mobile.ui.screens

import androidx.compose.foundation.layout.*
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.material3.*
import androidx.compose.runtime.*
import androidx.compose.ui.Modifier
import androidx.compose.ui.unit.dp
import kotlinx.serialization.json.*
import org.vigara.mobile.data.*
import org.vigara.mobile.ui.common.*

internal fun JsonObject.str(name: String) = (get(name) as? JsonPrimitive)?.contentOrNull.orEmpty()

@Composable
internal fun AuditLog(api: VigaraApi) {
    val audit = rememberLoad(pollMs = 30_000) { api.get<List<JsonObject>>("/api/audit?limit=100") }
    var search by remember { mutableStateOf("") }
    Field("Find recent activity", search) { search = it }
    LoadedContent(audit) { rows ->
        LazyColumn(contentPadding = PaddingValues(12.dp)) {
            items(rows.filter { it.toString().contains(search, ignoreCase = true) }) { row ->
                ListItem(headlineContent = { Text(row.str("action") + " · " + row.str("outcome")) },
                    supportingContent = { Text(listOf(row.str("actorName"), row.str("targetKind"), row.str("targetId"), formatTime(row.str("occurredAt"))).filter { it.isNotBlank() }.joinToString(" · ")) })
            }
        }
    }
}

@Composable
internal fun McpInstructions(api: VigaraApi) {
    val path = "/api/mcp/deployment-instructions"
    val saved = rememberLoad { api.get<JsonObject>(path).str("instructions") }
    LoadedContent(saved) { initial ->
        var draft by remember(initial) { mutableStateOf(initial) }
        Column(Modifier.padding(12.dp)) {
            OutlinedTextField(draft, { draft = it }, label = { Text("MCP deployment instructions") }, minLines = 6, maxLines = 14, modifier = Modifier.fillMaxWidth())
            Operation("Save instructions", draft != initial, "Update the instructions shared with connected AI clients?") {
                api.putUnit(path, buildJsonObject { put("instructions", draft) })
                saved.refresh()
            }
        }
    }
}

@Composable
internal fun Retention(api: VigaraApi, task: ScheduledTask, refresh: () -> Unit) {
    var purge by remember(task.settings) { mutableStateOf(task.settings.str("purgeOld") == "true") }
    var keep by remember(task.settings) { mutableStateOf(task.settings.str("keepVersions").ifEmpty { "2" }) }
    Toggle("Purge older agent bundles", purge) { purge = it }
    Field("Versions to retain (1–20)", keep) { keep = it }
    Operation("Save bundle retention", (keep.toIntOrNull() ?: 0) in 1..20) {
        api.patchUnit("/api/admin/scheduled-tasks/${task.id}", buildJsonObject {
            put("enabled", task.enabled)
            put("settings", buildJsonObject { put("purgeOld", purge); put("keepVersions", keep.toInt()) })
        })
        refresh()
    }
}
