package org.vigara.mobile.ui.screens

import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.rememberScrollState
import androidx.compose.material3.*
import androidx.compose.runtime.*
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.text.TextRange
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.input.TextFieldValue
import androidx.compose.ui.unit.sp
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.delay
import kotlinx.coroutines.withContext
import kotlinx.serialization.json.*
import org.yaml.snakeyaml.LoaderOptions
import org.yaml.snakeyaml.Yaml
import org.yaml.snakeyaml.error.MarkedYAMLException
import org.yaml.snakeyaml.nodes.*

internal data class Diagnostic(val line: Int, val message: String)
internal data class ComposeKeys(val root: Set<String>, val service: Set<String>)

// Only compose syntax nodes. Never construct objects from tags in a stack file.
internal fun diagnoseYaml(source: String, keys: ComposeKeys?): Diagnostic? {
    val root = try {
        Yaml(LoaderOptions().apply { nestingDepthLimit = 64; codePointLimit = 1_048_576 }).compose(source.reader())
    } catch (error: MarkedYAMLException) {
        return Diagnostic(error.problemMark?.line ?: 0, error.problem ?: "Invalid YAML")
    } catch (error: org.yaml.snakeyaml.error.YAMLException) {
        return Diagnostic(0, error.message ?: "Invalid YAML")
    }
    if (keys == null || root == null) return null
    fun checkMap(node: Node, valid: Set<String>?, depth: Int): Diagnostic? {
        if (node !is MappingNode) return Diagnostic(node.startMark.line, "Expected a mapping")
        val names = mutableSetOf<String>()
        for (entry in node.value) {
            val key = entry.keyNode as? ScalarNode ?: continue
            val name = key.value
            if (name == "<<") continue
            if (!names.add(name)) return Diagnostic(key.startMark.line, "Duplicate key: $name")
            if (valid != null && name !in valid && !name.startsWith("x-")) return Diagnostic(key.startMark.line, "Unknown Compose key: $name")
            if (depth == 0 && name == "services") checkMap(entry.valueNode, null, 1)?.let { return it }
            if (depth == 1) checkMap(entry.valueNode, keys.service, 2)?.let { return it }
        }
        return null
    }
    return checkMap(root, keys.root, 0)
}

@Composable
internal fun CodeEditor(path: String, content: String, editable: Boolean, modifier: Modifier, change: (String) -> Unit) {
    val assets = LocalContext.current.assets
    val yaml = path.endsWith(".yaml") || path.endsWith(".yml")
    val compose = yaml && path.substringAfterLast('/').contains("compose", ignoreCase = true)
    val schema = remember(compose) {
        if (!compose) null else {
            val spec = Json.parseToJsonElement(assets.open("compose-spec.json").bufferedReader().use { it.readText() }).jsonObject
            ComposeKeys(spec.getValue("properties").jsonObject.keys,
                spec.getValue("\$defs").jsonObject.getValue("service").jsonObject.getValue("properties").jsonObject.keys)
        }
    }
    var field by remember(path) { mutableStateOf(TextFieldValue(content)) }
    if (field.text != content) field = TextFieldValue(content)
    var issue by remember(path) { mutableStateOf<Diagnostic?>(null) }
    LaunchedEffect(path, content) {
        issue = null
        if (yaml) {
            delay(450)
            issue = withContext(Dispatchers.Default) { diagnoseYaml(content, schema) }
        }
    }
    fun update(next: TextFieldValue) {
        field = next
        if (editable && next.text != content) change(next.text)
    }
    fun insert(text: String) {
        val range = field.selection
        update(TextFieldValue(content.replaceRange(range.min, range.max, text), TextRange(range.min + text.length)))
    }
    issue?.let { error ->
        TextButton({
            val offset = content.lineSequence().take(error.line).sumOf { it.length + 1 }.coerceAtMost(content.length)
            field = field.copy(selection = TextRange(offset))
        }) { Text("Line ${error.line + 1} · ${error.message}", color = MaterialTheme.colorScheme.error, maxLines = 2) }
    }
    Row(Modifier.horizontalScroll(rememberScrollState())) {
        val pos = field.selection.min
        val prefix = content.take(pos).substringAfterLast('\n')
        TextButton({ field = field.copy(selection = TextRange(0)) }) { Text("Top") }
        TextButton({ field = field.copy(selection = TextRange(content.length)) }) { Text("End") }
        if (editable) {
            TextButton({ insert("  ") }) { Text("Indent") }
            TextButton({ insert("\n" + prefix.takeWhile { it == ' ' }) }) { Text("New line") }
            if (schema != null && prefix.trimStart().all { it.isLetterOrDigit() || it == '_' }) {
                val typed = prefix.trimStart()
                val keys = if (prefix == typed) schema.root else schema.service
                keys.filter { it.startsWith(typed) }.sorted().forEach { key ->
                    TextButton({ insert(key.removePrefix(typed) + ": ") }) { Text(key) }
                }
            }
        }
    }
    OutlinedTextField(field, ::update, readOnly = !editable, modifier = modifier,
        textStyle = TextStyle(fontFamily = FontFamily.Monospace, fontSize = 12.sp, lineHeight = 16.sp),
        keyboardOptions = androidx.compose.foundation.text.KeyboardOptions(autoCorrectEnabled = false, keyboardType = androidx.compose.ui.text.input.KeyboardType.Ascii))
}
