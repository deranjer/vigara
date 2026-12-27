package org.vigara.mobile.ui.common

import androidx.compose.foundation.layout.*
import androidx.compose.material3.*
import androidx.compose.runtime.*
import androidx.compose.ui.Modifier
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.launch

@Composable
fun Operation(label: String, enabled: Boolean = true, confirm: String? = null, action: suspend () -> Unit) {
    var pending by remember { mutableStateOf(false) }
    var busy by remember { mutableStateOf(false) }
    var error by remember { mutableStateOf<String?>(null) }
    val scope = rememberCoroutineScope()
    fun run() {
        pending = false
        busy = true
        error = null
        scope.launch {
            try { action() }
            catch (e: CancellationException) { throw e }
            catch (e: Exception) { error = e.message ?: "Operation failed" }
            finally { busy = false }
        }
    }
    Column {
        TextButton({ if (confirm == null) run() else pending = true }, enabled = enabled && !busy) {
            if (busy) Spinner() else Text(label)
        }
        error?.let { ErrorBanner(it) }
    }
    if (pending && confirm != null) AlertDialog(
        onDismissRequest = { pending = false }, title = { Text(label) }, text = { Text(confirm) },
        confirmButton = { Button(::run) { Text("Confirm") } },
        dismissButton = { TextButton({ pending = false }) { Text("Cancel") } },
    )
}

@Composable
fun Field(label: String, value: String, update: (String) -> Unit) {
    OutlinedTextField(value, update, label = { Text(label) }, singleLine = true, modifier = Modifier.fillMaxWidth().padding(vertical = 3.dp))
}

@Composable
fun Toggle(label: String, checked: Boolean, update: (Boolean) -> Unit) {
    Row(Modifier.fillMaxWidth(), verticalAlignment = androidx.compose.ui.Alignment.CenterVertically) {
        Text(label, Modifier.weight(1f))
        Switch(checked, update)
    }
}
