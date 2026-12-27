package org.vigara.mobile.ui.screens

import androidx.compose.foundation.layout.*
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.material3.*
import androidx.compose.runtime.*
import androidx.compose.ui.Modifier
import androidx.compose.ui.unit.dp
import org.vigara.mobile.data.*
import org.vigara.mobile.ui.common.*

internal fun pathCovers(source: String, path: String): Boolean {
    fun normalize(value: String): String {
        val windows = value.startsWith("\\\\") || value.getOrNull(1) == ':'
        return (if (windows) value.replace('\\', '/').lowercase() else value).trimEnd('/')
    }
    if (source.isBlank()) return false
    val parent = normalize(source)
    val child = normalize(path)
    return parent == child || child.startsWith("$parent/")
}

@Composable
fun FleetBackups(api: VigaraApi, user: User, back: () -> Unit) {
    val policies = rememberLoad { api.get<List<BackupPolicy>>("/api/backups/policies") }
    val devices = rememberLoad { api.inventory().devices }
    val hosts = rememberLoad { api.get<Fleet>("/api/containers").hosts }
    var selection by remember { mutableStateOf<Pair<Device, String>?>(null) }
    AppScaffold("Fleet backups", onBack = back, actions = {
        TextButton({ policies.refresh(); hosts.refresh(); devices.refresh() }) { Text("Refresh") }
    }) { padding ->
        Column(Modifier.padding(padding)) {
            LoadedContent(policies) { list ->
                LazyColumn(contentPadding = PaddingValues(12.dp), verticalArrangement = Arrangement.spacedBy(8.dp)) {
                    item { SectionTitle("Policies and history") }
                    if (list.isEmpty()) item { Text("No backup policies yet") }
                    items(list, key = { it.id }) { policy ->
                        val device = devices.data?.find { it.id == policy.deviceId }
                        ItemCard {
                            Text(device?.name ?: policy.deviceId, style = MaterialTheme.typography.titleMedium)
                            Text(policy.name + if (policy.enabled) " · " + policy.schedule.time + " " + policy.schedule.timezone else " · Paused")
                            Text(policy.includedPaths.joinToString("\n"))
                            if (user.isAdmin && device != null && policy.profileId == "managed") {
                                TextButton({ selection = device to "" }) { Text("Edit policy") }
                            }
                            var show by remember { mutableStateOf(false) }
                            TextButton({ show = !show }) { Text(if (show) "Hide history" else "Run history") }
                            if (show) {
                                val runs = rememberLoad(policy.id, pollMs = 30_000) {
                                    api.get<List<BackupJob>>("/api/backups/policies/${policy.id}/history?limit=60")
                                }
                                LoadedContent(runs) { history ->
                                    if (history.isEmpty()) Text("No runs yet")
                                    history.forEach { run ->
                                        KeyValue(formatTime(run.scheduledFor), run.outcome.ifBlank { run.executionStatus.ifBlank { run.status } })
                                        if (run.errorMessage.isNotBlank()) ErrorBanner(run.errorMessage)
                                    }
                                }
                            }
                        }
                    }
                    if (user.isAdmin) item {
                        SectionTitle("Set up a device")
                        LoadedContent(devices) { all ->
                            all.filter { device -> device.agentId != null && list.none { it.deviceId == device.id && it.profileId == "managed" } }.forEach { device ->
                                TextButton({ selection = device to "" }) { Text(device.name) }
                            }
                        }
                    }
                    item { SectionTitle("Named volumes without an enabled backup") }
                    hosts.error?.let { item { ErrorBanner(it) } }
                    items(hosts.data.orEmpty(), key = { "host-" + it.agentId }) { host ->
                        Text(host.name, style = MaterialTheme.typography.titleSmall)
                        if (host.state != "ok") Text("Coverage unavailable · " + host.state)
                        else {
                            val volumes = rememberLoad(host.agentId to hosts.data) {
                                api.get<VolumeList>("/api/docker/${host.agentId}/volumes").volumes.orEmpty()
                            }
                            LoadedContent(volumes) { rows ->
                                val missing = rows.filter { volume ->
                                    !volume.anonymous && volume.mountpoint.isNotBlank() && list.none { p ->
                                        p.enabled && p.agentId == host.agentId && p.includedPaths.any { pathCovers(it, volume.mountpoint) }
                                    }
                                }
                                if (missing.isEmpty()) Text("No uncovered named volumes found")
                                missing.forEach { volume ->
                                    KeyValue(volume.name, volume.mountpoint)
                                    val device = devices.data?.find { it.agentId == host.agentId }
                                    if (user.isAdmin && device != null) TextButton({ selection = device to volume.mountpoint }) { Text("Add to backup") }
                                }
                            }
                        }
                    }
                }
            }
        }
    }
    selection?.let { (device, path) ->
        val base = "/api/backups/devices/${device.id}"
        val managed = rememberLoad(device.id) { api.get<ManagedView>("$base/managed") }
        val view = managed.data
        if (view == null || !view.available) AlertDialog(onDismissRequest = { selection = null }, text = {
            Text(managed.error ?: if (managed.loading) "Loading settings…" else "Managed backups unavailable")
        }, confirmButton = { TextButton({ selection = null }) { Text("Close") } })
        else {
            val current = view.config ?: ManagedConfig(schedule = BackupSchedule(weekdayNames, "02:00", java.util.TimeZone.getDefault().id))
            val paths = if (path.isBlank()) current.sourcePaths else (current.sourcePaths + path).distinct()
            BackupEditDialog(api, base, current.copy(password = null, expectedRevision = view.revision, sourcePaths = paths), view.initialized) {
                selection = null
                if (it) policies.refresh()
            }
        }
    }
}
