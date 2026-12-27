package org.vigara.mobile.ui.screens

import androidx.compose.foundation.layout.*
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.*
import androidx.compose.runtime.*
import androidx.compose.ui.Modifier
import androidx.compose.ui.unit.dp
import androidx.compose.ui.window.Dialog
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.*
import org.vigara.mobile.data.*
import org.vigara.mobile.ui.common.*

@Serializable private data class FileEntry(val name: String, val kind: String, val size: Long = 0)
@Serializable private data class Directory(val entries: List<FileEntry> = emptyList(), val truncated: Boolean = false)
@Serializable private data class MountText(val content: String, val version: String, val writable: Boolean)
@Serializable private data class Registry(val registry: String, val image: String, val username: String, val status: String)
@Serializable private data class RegistryResult(val state: String, val registries: List<Registry> = emptyList())
@Serializable private data class Ping(val roundTripMillis: Double)

@Composable
internal fun BrowseStorage(api: VigaraApi, host: String, id: String, mount: String? = null) {
    var shown by remember(host, id, mount) { mutableStateOf(false) }
    TextButton({ shown = true }) { Text("Browse " + (mount ?: id)) }
    if (!shown) return
    key(host, id, mount) {
        val base = "/api/docker/$host/files"
        var folder by remember { mutableStateOf("") }
        var path by remember { mutableStateOf("") }
        var file by remember { mutableStateOf<MountText?>(null) }
        var draft by remember { mutableStateOf("") }
        fun request(target: String, version: String? = null) = buildJsonObject {
            put("kind", if (mount == null) "volume" else "mount")
            put("id", id); put("path", target)
            if (mount != null) put("mount", mount)
            if (version != null) { put("version", version); put("content", draft) }
        }
        val listing = rememberLoad(folder) { api.post<Directory>("$base/list", request(folder)) }
        val dirty = file?.let { it.content != draft } ?: false
        Dialog({ if (!dirty) shown = false }) {
            Surface(shape = MaterialTheme.shapes.medium) {
                Column(Modifier.verticalScroll(rememberScrollState()).padding(12.dp)) {
                    Text((mount ?: id) + " / " + if (file == null) folder else path)
                    Operation("Close", confirm = if (dirty) "Discard unsaved edits?" else null) { shown = false }
                    val opened = file
                    if (opened == null) {
                        if (folder.isNotBlank()) TextButton({ folder = folder.substringBeforeLast('/', "") }) { Text("Up a folder") }
                        LoadedContent(listing) { directory ->
                            if (directory.truncated) InfoBanner("Showing the first 500 entries")
                            if (directory.entries.isEmpty()) Text("Empty folder")
                            directory.entries.forEach { entry ->
                                val child = listOf(folder, entry.name).filter { it.isNotEmpty() }.joinToString("/")
                                key(child) {
                                    when (entry.kind) {
                                        "directory" -> TextButton({ folder = child }) { Text(entry.name + "/") }
                                        "file" -> Operation(entry.name, entry.size <= 65536) {
                                            val result = api.post<MountText>("$base/read", request(child))
                                            path = child; draft = result.content; file = result
                                        }
                                        else -> Text("${entry.name} · ${entry.kind}")
                                    }
                                }
                            }
                        }
                    } else {
                        OutlinedTextField(draft, { draft = it }, readOnly = !opened.writable, minLines = 8, maxLines = 18)
                        if (dirty && opened.writable) {
                            Text(changedLines(opened.content, draft))
                            val bytes = draft.toByteArray().size
                            Operation("Save · $bytes / 65536 bytes", bytes <= 65536, "Write $path on the host?") {
                                val saved = api.post<MountText>("$base/write", request(path, opened.version))
                                file = saved; draft = saved.content; listing.refresh()
                            }
                        }
                        Operation("Back to files", confirm = if (dirty) "Discard unsaved edits?" else null) { file = null }
                    }
                }
            }
        }
    }
}

@Composable
fun DockerTools(api: VigaraApi, back: () -> Unit) {
    val fleet = rememberLoad { api.get<Fleet>("/api/containers").hosts }
    AppScaffold("Docker hosts", onBack = back) { padding ->
        Column(Modifier.padding(padding).padding(12.dp).verticalScroll(rememberScrollState())) {
            LoadedContent(fleet) { hosts ->
                hosts.forEach { host ->
                    key(host.agentId) {
                        SectionTitle(host.name)
                        var ping by remember { mutableStateOf<Double?>(null) }
                        Operation("Test connection") { ping = api.post<Ping>("/api/channel/agents/${host.agentId}/ping").roundTripMillis }
                        ping?.let { Text("$it ms") }
                        var open by remember { mutableStateOf(false) }
                        TextButton({ open = !open }) { Text("Registry credentials") }
                        if (open) RegistryEditor(api, host.agentId)
                    }
                }
            }
        }
    }
}

@Composable
private fun RegistryEditor(api: VigaraApi, host: String) {
    if (!api.serverUrl.startsWith("https://")) { InfoBanner("Use HTTPS for registry credentials."); return }
    val path = "/api/docker/$host/registry/credential"
    val inventory = rememberLoad { api.post<RegistryResult>(path, buildJsonObject { put("action", "list"); put("image", "") }) }
    var image by remember { mutableStateOf("") }
    var username by remember { mutableStateOf("") }
    var token by remember { mutableStateOf("") }
    var status by remember { mutableStateOf("") }
    LoadedContent(inventory) { data ->
        Text(data.state)
        data.registries.forEach { registry ->
            TextButton({ image = registry.image; username = registry.username; token = "" }) {
                Text("${registry.registry} · ${registry.username} · ${registry.status}")
            }
        }
        Field("Image reference", image) { image = it }
        Field("Registry username", username) { username = it }
        PasswordField(token, { token = it }, "Registry token")
        listOf("test", "save", "remove").forEach { action ->
            Operation(action.replaceFirstChar { it.uppercase() }, image.isNotBlank() && (action != "save" || (username.isNotEmpty() && token.isNotEmpty())),
                if (action == "test") null else "$action credentials for $image on this host?") {
                val result = api.post<RegistryResult>(path, buildJsonObject {
                    put("action", action); put("image", image.trim())
                    if (action == "save") { put("username", username); put("token", token) }
                })
                status = result.state
                token = ""
                inventory.refresh()
            }
        }
        Text(status)
    }
}
