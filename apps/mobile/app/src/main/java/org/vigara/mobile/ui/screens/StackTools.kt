package org.vigara.mobile.ui.screens

import androidx.compose.foundation.layout.*
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.*
import androidx.compose.runtime.*
import androidx.compose.ui.Modifier
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.unit.dp
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.*
import org.vigara.mobile.data.*
import org.vigara.mobile.ui.common.*

@Serializable private data class CleanupPreview(val volumes: List<String> = emptyList(), val keptVolumes: List<String> = emptyList(), val bindPaths: List<String> = emptyList(), val token: String = "")
@Serializable private data class Published(val id: String, val stackId: String, val composeService: String, val name: String, val url: String, val updatedAt: String, val published: Boolean, val orphaned: Boolean)
@Serializable private data class Tags(val repository: String, val tags: List<String>, val next: String = "")

internal fun changedLines(before: String, after: String): String {
    val a = before.lines()
    val b = after.lines()
    val limit = minOf(a.size, b.size)
    var start = 0
    while (start < limit && a[start] == b[start]) start++
    var end = 0
    while (end < limit - start && a[a.lastIndex - end] == b[b.lastIndex - end]) end++
    return buildString {
        appendLine("Line ${start + 1}")
        for (i in start until a.size - end) appendLine("− " + a[i])
        for (i in start until b.size - end) appendLine("+ " + b[i])
    }
}

@Composable
internal fun StackTools(api: VigaraApi, id: String, edit: StackEditState, admin: Boolean, back: () -> Unit) {
    val base = edit.base
    val deployed = rememberLoad(base) { api.get<StackSnapshot?>("$base/deployed-snapshot") }
    var compare by remember { mutableStateOf(false) }
    Column(Modifier.verticalScroll(rememberScrollState()).padding(12.dp), verticalArrangement = Arrangement.spacedBy(8.dp)) {
        SectionTitle("Changes")
        Toggle("Compare saved with deployed", compare) { compare = it }
        val before = if (compare) deployed.data?.files else edit.savedFiles
        val after = if (compare) edit.savedFiles else edit.files
        if (before == null) Text(deployed.error ?: "No deployed snapshot")
        else {
            val paths = (before.keys + after.keys).filter { before[it] != after[it] }
            if (paths.isEmpty()) Text("No differences")
            paths.forEach { path ->
                Text(path, style = MaterialTheme.typography.titleSmall)
                if (isEncrypted(path)) Text("Encrypted content changed")
                else Text(changedLines(before[path].orEmpty(), after[path].orEmpty()), fontFamily = FontFamily.Monospace)
            }
        }
        if (!admin) return@Column
        SectionTitle("Image tags")
        var image by remember { mutableStateOf("") }
        var tags by remember(image) { mutableStateOf<Tags?>(null) }
        Field("Image repository or reference", image) { image = it }
        Operation(if (tags == null) "List tags" else "More tags", image.isNotBlank() && (tags == null || !tags?.next.isNullOrBlank())) {
            val page = api.post<Tags>("$base/image-tags", buildJsonObject {
                put("image", image.trim()); tags?.let { put("last", it.next) }
            })
            tags = page.copy(tags = tags?.tags.orEmpty() + page.tags)
        }
        tags?.let { page ->
            androidx.compose.foundation.text.selection.SelectionContainer { Text(page.tags.joinToString("\n") { "${page.repository}:$it" }) }
        }
        Publications(api, id)
        var deleting by remember { mutableStateOf(false) }
        TextButton({ deleting = !deleting }) { Text(if (deleting) "Cancel deletion" else "Review stack deletion") }
        if (deleting) {
            val preview = rememberLoad { api.get<CleanupPreview>("$base/delete-preview") }
            LoadedContent(preview) { p ->
                var skip by remember { mutableStateOf(false) }
                var volumes by remember { mutableStateOf(false) }
                var confirm by remember { mutableStateOf("") }
                Text("Keep volumes: " + p.keptVolumes.joinToString())
                Text("Bind paths: " + p.bindPaths.joinToString())
                Toggle("Skip device cleanup", skip) { skip = it; volumes = false }
                if (!skip && p.token.isNotBlank() && p.volumes.isNotEmpty()) {
                    Toggle("Delete volumes: " + p.volumes.joinToString(), volumes) { volumes = it }
                }
                Field("Type $id to confirm", confirm) { confirm = it }
                Operation("Delete stack", confirm == id && !edit.unpersisted, "Delete $id? This cannot be undone.") {
                    api.delete(base, buildJsonObject {
                        put("confirm", id); put("skipDevice", skip)
                        if (volumes && !skip) put("volumeToken", p.token)
                    })
                    back()
                }
            }
        }
    }
}

@Composable
private fun Publications(api: VigaraApi, id: String) {
    SectionTitle("Published services")
    val base = "/api/publications/services"
    val entries = rememberLoad(id) { api.get<List<Published>>(base).filter { it.stackId == id } }
    val uri = androidx.compose.ui.platform.LocalUriHandler.current
    LoadedContent(entries) { list ->
        list.forEach { entry ->
            Text(entry.name + when { entry.orphaned -> " · orphaned"; entry.published -> " · published"; else -> " · hidden" })
            TextButton({ uri.openUri(entry.url) }, enabled = entry.url.startsWith("https://") || entry.url.startsWith("http://")) { Text(entry.url) }
            if (entry.published) Operation("Unpublish", confirm = "Remove ${entry.name} from the catalog?") {
                api.postUnit("$base/${entry.id}/unpublish", buildJsonObject { put("updatedAt", entry.updatedAt) })
                entries.refresh()
            }
        }
        var service by remember { mutableStateOf("") }
        var name by remember { mutableStateOf("") }
        var url by remember { mutableStateOf("") }
        Field("Compose service", service) { service = it }
        Field("Display name", name) { name = it }
        Field("Service URL", url) { url = it }
        Operation("Publish service", service.isNotBlank() && name.isNotBlank() && url.isNotBlank(), "Publish $name at $url to catalog readers?") {
            api.postUnit(base, buildJsonObject {
                put("stackId", id); put("composeService", service.trim()); put("name", name.trim())
                put("url", url.trim()); put("published", true); put("categories", JsonArray(emptyList()))
            })
            service = ""; name = ""; url = ""
            entries.refresh()
        }
    }
}

@Serializable private data class Binding(val profileId: String, val agentId: String, val epoch: Long)
@Serializable private data class Placements(val commit: String, val files: Map<String,String> = emptyMap(), val bindings: List<Binding> = emptyList(), val validationError: String = "")

@Composable
fun ProfilesScreen(api: VigaraApi, back: () -> Unit) {
    val base = "/api/stack-placements"
    val saved = rememberLoad { api.get<Placements>(base) }
    val devices = rememberLoad { api.get<SetupDevices>("/api/stacks/setup").devices }
    val stacks = rememberLoad { api.get<StackListing>("/api/stacks").stacks }
    AppScaffold("Stack profiles", onBack = back) { padding ->
        Column(Modifier.padding(padding).verticalScroll(rememberScrollState()).padding(12.dp)) {
            LoadedContent(saved) { original ->
                var files by remember(original) { mutableStateOf(original.files) }
                var path by remember { mutableStateOf("") }
                var profile by remember { mutableStateOf("") }
                val valid = profile.length <= 63 && profile.matches(Regex("[a-z0-9]+(-[a-z0-9]+)*"))
                val profilePath = "profiles/$profile/vigara-profile.yaml"
                if (original.validationError.isNotBlank()) ErrorBanner(original.validationError)
                Field("Profile ID", profile) { profile = it }
                if (profilePath !in files) TextButton({
                    path = profilePath
                    files = files + (path to "apiVersion: vigara.io/v1\nkind: ServerProfile\nprofileId: $profile\ndisplayName: \"$profile\"\nrequirements:\n  mounts: []\n  networks: []\n  volumes: []\n  startupDependencies: []\n")
                }, enabled = valid) { Text("Create profile") }
                SectionTitle("Placement files")
                files.keys.sorted().forEach { file ->
                    TextButton({ path = file; profile = file.substringAfter('/').substringBefore('/') }) { Text(file) }
                }
                files[path]?.let { content ->
                    OutlinedTextField(content, { files = files + (path to it) }, label = { Text(path) }, minLines = 8, modifier = Modifier.fillMaxWidth())
                    Operation("Remove file from draft", confirm = "Remove $path from this draft?") { files = files - path }
                }
                Operation("Save placements", files != original.files, "Commit these placement files to Git?") {
                    api.putUnit(base, buildJsonObject { put("commit", original.commit); put("files", AppJson.encodeToJsonElement(files)) })
                    saved.refresh()
                }
                if (valid && profilePath in files) {
                    SectionTitle("Add disabled assignment to $profile")
                    LoadedContent(stacks) { list ->
                        list.forEach { stack ->
                            val target = "assignments/$profile/${stack.id}.yaml"
                            if (target !in files) TextButton({
                                path = target
                                files = files + (path to "apiVersion: vigara.io/v1\nkind: DeploymentAssignment\nassignmentId: ${stack.id}-$profile\nstackId: ${stack.id}\nprofileId: $profile\nenvironment: production\nownership:\n  mode: exclusive\n  ownershipEpoch: 1\nenabled: false\n")
                            }) { Text(stack.id) }
                        }
                    }
                    val binding = original.bindings.firstOrNull { it.profileId == profile }
                    if (binding != null) Text("Bound to ${binding.agentId} · epoch ${binding.epoch}")
                    else LoadedContent(devices) { list ->
                        list.forEach { d ->
                            Operation("Bind to ${d.name}", files == original.files && d.message.isBlank(), "Bind $profile to ${d.name}?") {
                                api.postUnit("$base/bindings", buildJsonObject {
                                    put("profileId", profile); put("agentId", d.agentId); put("commit", original.commit)
                                })
                                saved.refresh()
                            }
                        }
                    }
                }
            }
        }
    }
}
