package org.vigara.mobile.ui.screens

import androidx.compose.foundation.layout.*
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.*
import androidx.compose.runtime.*
import androidx.compose.ui.Modifier
import androidx.compose.ui.unit.dp
import kotlinx.serialization.json.*
import org.vigara.mobile.data.*
import org.vigara.mobile.ui.common.*

@Composable
internal fun DeviceTools(api: VigaraApi, user: User, device: Device, refresh: () -> Unit, back: () -> Unit) {
    var reinstall by remember { mutableStateOf(false) }
    if (reinstall) {
        androidx.compose.ui.window.Dialog({ reinstall = false }, properties = androidx.compose.ui.window.DialogProperties(usePlatformDefaultWidth = false)) {
            AddDeviceScreen(api, user, { reinstall = false }, device)
        }
        return
    }
    Column(Modifier.verticalScroll(rememberScrollState()).padding(16.dp), verticalArrangement = Arrangement.spacedBy(8.dp)) {
        SectionTitle("24-hour trends")
        val trends = rememberLoad(device.id) { api.get<JsonObject>("/api/inventory/devices/${device.id}/trends?range=24h") }
        LoadedContent(trends) { history ->
            history["series"]?.jsonArray?.forEach { item ->
                val row = item.jsonObject
                val values = row["values"]?.jsonArray.orEmpty().mapNotNull { it.jsonPrimitive.doubleOrNull }
                if (values.isNotEmpty()) {
                    val labels = (row["labels"] as? JsonObject)?.values.orEmpty().joinToString { it.jsonPrimitive.content }
                    KeyValue(prettyMetric(row.str("name")) + " " + labels, "%.2f – %.2f %s".format(values.min(), values.max(), row.str("unit")))
                }
            }
        }
        device.telemetryDelivery?.let { delivery ->
            SectionTitle("Telemetry delivery")
            delivery.forEach { (field, value) -> KeyValue(field, value.jsonPrimitive.contentOrNull ?: "—") }
        }
        if (!user.isAdmin) return@Column
        if (device.agentId != null) {
            val path = "/api/devices/${device.id}/agent-update"
            val update = rememberLoad(device.id, pollMs = 15_000) { api.get<JsonObject>(path) }
            SectionTitle("Agent updates")
            LoadedContent(update) { data ->
                KeyValue("Installed", data.str("currentVersion"))
                val available = (data["available"] as? JsonObject)?.str("version")
                val status = data["status"] as? JsonObject
                KeyValue(status?.str("state").orEmpty(), status?.str("message").orEmpty())
                if (data.str("canManage") == "true") {
                    val automatic = data.str("automatic") == "true"
                    Operation(if (automatic) "Disable automatic updates" else "Enable automatic updates", confirm = "Change automatic installation on ${device.name}?") {
                        api.postUnit(path, buildJsonObject { put("automatic", !automatic) })
                        update.refresh()
                    }
                    if (available != null) Operation("Install $available", confirm = "Update the agent on ${device.name}?") {
                        api.postUnit(path, buildJsonObject { put("updateNow", true) })
                        update.refresh()
                    }
                }
            }
            TextButton({ reinstall = true }) { Text("Create reinstall bundle") }
        }
        if (device.source in setOf("network-tcp", "synology-snmp")) {
            val synology = device.source == "synology-snmp"
            if (synology) SynologyTools(api, device.id) else RouterTools(api, device.id)
            MonitorSettings(api, synology, device, refresh)
        }
        SectionTitle("Delete device")
        var confirmation by remember { mutableStateOf("") }
        Field("Type ${device.name} to confirm", confirmation) { confirmation = it }
        Operation("Delete device", confirmation == device.name && confirmation.isNotBlank(), "Remove ${device.name} and its monitoring history?") {
            api.delete("/api/devices/${device.id}", buildJsonObject { put("name", confirmation) })
            back()
        }
    }
}

@Composable
fun NewMonitor(api: VigaraApi, back: () -> Unit) {
    var synology by remember { mutableStateOf(false) }
    AppScaffold("Add monitor", onBack = back) { padding ->
        Column(Modifier.padding(padding).padding(12.dp).verticalScroll(rememberScrollState())) {
            Toggle("Synology SNMP instead of TCP", synology) { synology = it }
            key(synology) { MonitorSettings(api, synology, null, back) }
        }
    }
}

@Composable
private fun MonitorSettings(api: VigaraApi, synology: Boolean, device: Device?, done: () -> Unit) {
    var name by remember { mutableStateOf(device?.name.orEmpty()) }
    var address by remember { mutableStateOf(device?.target.orEmpty()) }
    var port by remember { mutableStateOf(device?.port?.toString() ?: "443") }
    var v3 by remember { mutableStateOf(device?.snmpVersion != "2c") }
    var username by remember { mutableStateOf("") }
    var auth by remember { mutableStateOf("") }
    var privacy by remember { mutableStateOf("") }
    var protocol by remember { mutableStateOf("sha256") }
    var credentials by remember { mutableStateOf(device == null) }
    SectionTitle(if (synology) "Synology monitor" else "TCP monitor")
    Field("Name", name) { name = it }
    Field("Address", address) { address = it }
    if (!synology) Field("Port", port) { port = it }
    else {
        if (device != null) Toggle("Replace credentials", credentials) { credentials = it }
        if (credentials) {
            Toggle("SNMPv3", v3) { v3 = it; auth = "" }
            if (v3) {
                Field("Username", username) { username = it }
                Field("Authentication protocol", protocol) { protocol = it }
                PasswordField(privacy, { privacy = it }, "Privacy password")
            }
            PasswordField(auth, { auth = it }, if (v3) "Authentication password" else "Community")
        }
    }
    Operation("Save monitor", name.isNotBlank() && address.isNotBlank() && (synology || (port.toIntOrNull() ?: 0) in 1..65535)) {
        val base = "/api/inventory/" + if (synology) "synology" else "network"
        val body = buildJsonObject {
            put("name", name.trim()); put("address", address.trim())
            if (!synology) put("port", port.toInt()) else {
                put("version", if (v3) "3" else "2c")
                if (credentials) {
                    if (!v3) put("community", auth) else put("v3", buildJsonObject {
                        put("username", username); put("authProtocol", protocol); put("authPassword", auth); put("privacyPassword", privacy)
                    })
                }
            }
        }
        if (device == null) api.postUnit(base, body) else api.putUnit("$base/${device.id}", body)
        auth = ""; privacy = ""; credentials = false
        done()
    }
}

@Composable
private fun RouterTools(api: VigaraApi, id: String) {
    SectionTitle("TP-Link")
    val base = "/api/inventory/network/$id/tplink-"
    var password by remember { mutableStateOf("") }
    var report by remember { mutableStateOf<JsonObject?>(null) }
    val telemetry = rememberLoad(id) { api.get<JsonObject>(base + "telemetry") }
    PasswordField(password, { password = it }, "Router password")
    Operation("Save credentials", password.isNotBlank()) {
        api.putUnit(base + "credentials", buildJsonObject { put("password", password) })
        password = ""
    }
    Operation("Remove credentials", confirm = "Remove saved router access?") { api.delete(base + "credentials") }
    Operation("Test TP-Link") { report = api.post<JsonObject>(base + "test") }
    (report ?: telemetry.data)?.forEach { (label, value) -> KeyValue(label, value.toString().take(500)) }
}

@Composable
private fun SynologyTools(api: VigaraApi, id: String) {
    SectionTitle("Synology SNMP")
    val base = "/api/inventory/synology/$id"
    val status = rememberLoad { api.get<JsonObject>("/api/inventory/synology/status") }
    LoadedContent(status) { data -> data.forEach { (name, value) -> KeyValue(name, value.toString()) } }
    val tracked = rememberLoad(id) { api.get<List<JsonObject>>("$base/tracked") }
    LoadedContent(tracked) { rows ->
        rows.forEach { row ->
            val enabled = row.str("enabled") == "true"
            Operation((if (enabled) "Pause " else "Resume ") + row.str("name")) {
                api.patchUnit("$base/tracked/" + row.str("id"), buildJsonObject { put("enabled", !enabled) })
                tracked.refresh()
            }
        }
    }
    var root by remember { mutableStateOf(".1.3.6.1.4.1.6574") }
    var page by remember(root) { mutableStateOf<JsonObject?>(null) }
    var oid by remember { mutableStateOf("") }
    var name by remember { mutableStateOf("") }
    var unit by remember { mutableStateOf("") }
    Field("MIB root", root) { root = it }
    Operation("Browse MIB") { page = api.post("$base/browse", buildJsonObject { put("root", root); put("after", "") }) }
    page?.get("rows")?.jsonArray?.forEach { entry ->
        val row = entry.jsonObject
        TextButton({ oid = row.str("oid") }, enabled = row.str("type") in listOf("Integer", "Gauge32", "Uinteger32", "TimeTicks", "Counter32", "Counter64")) {
            Text(row.str("oid") + " · " + row.str("value"))
        }
    }
    val next = page?.str("next").orEmpty()
    if (next.isNotEmpty()) Operation("Next page") { page = api.post("$base/browse", buildJsonObject { put("root", root); put("after", next) }) }
    if (oid.isNotEmpty()) {
        Field("Metric name", name) { name = it }
        Field("Unit", unit) { unit = it }
        Operation("Track $oid", name.isNotBlank()) {
            api.postUnit("$base/tracked", buildJsonObject { put("oid", oid); put("name", name); put("unit", unit) })
            oid = ""; name = ""; unit = ""
            tracked.refresh()
        }
    }
}
