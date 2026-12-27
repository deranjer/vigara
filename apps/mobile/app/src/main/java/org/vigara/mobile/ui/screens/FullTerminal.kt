package org.vigara.mobile.ui.screens

import android.annotation.SuppressLint
import android.util.Base64
import android.webkit.*
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.runtime.*
import androidx.compose.ui.Modifier
import androidx.compose.ui.viewinterop.AndroidView
import org.vigara.mobile.data.*

private const val origin = "https://appassets.androidplatform.net/"

@SuppressLint("SetJavaScriptEnabled")
@Composable
internal fun FullTerminal(api: VigaraApi, path: String, name: String) {
    var session by remember { mutableStateOf<ScreenSession?>(null) }
    DisposableEffect(Unit) { onDispose { session?.dispose() } }
    AndroidView(modifier = Modifier.fillMaxSize(), factory = { context ->
        WebView(context).apply {
            contentDescription = "Terminal on $name"
            settings.allowFileAccess = false
            settings.allowContentAccess = false
            settings.blockNetworkLoads = true
            settings.javaScriptEnabled = true
            webViewClient = object : WebViewClient() {
                override fun shouldOverrideUrlLoading(view: WebView, request: WebResourceRequest) = true
                override fun shouldInterceptRequest(view: WebView, request: WebResourceRequest): WebResourceResponse {
                    val file = request.url.toString().removePrefix(origin)
                    val mime = when (file) {
                        "index.html" -> "text/html"
                        "screen.js", "xterm.js", "addon-fit.js" -> "application/javascript"
                        "xterm.css" -> "text/css"
                        else -> return WebResourceResponse("text/plain", "utf-8", null)
                    }
                    return WebResourceResponse(mime, "utf-8", context.assets.open("terminal/$file"))
                }
            }
            session = ScreenSession(this, api, path)
            addJavascriptInterface(session!!, "AndroidTerminal")
            loadUrl(origin + "index.html")
        }
    })
}

// Only the fixed local document can load. No URL, cookie or credential crosses the bridge.
class ScreenSession(private val view: WebView, private val api: VigaraApi, private val path: String) : TerminalListener {
    private var socket: TerminalSocket? = null
    @Volatile private var closed = false
    @JavascriptInterface fun ready(cols: Int, rows: Int) {
        view.post {
            if (!closed && socket == null) {
                socket = api.openTerminal(path + "cols=" + cols.coerceIn(10,500) + "&rows=" + rows.coerceIn(10,500), this)
            }
        }
    }
    @JavascriptInterface fun input(text: String) { view.post { socket?.send(text.toByteArray()) } }
    @JavascriptInterface fun resize(cols: Int, rows: Int) {
        view.post { socket?.resize(cols.coerceIn(10,500), rows.coerceIn(10,500)) }
    }
    override fun onOpen() = Unit
    override fun onOutput(bytes: ByteArray) {
        val encoded = Base64.encodeToString(bytes, Base64.NO_WRAP)
        view.post { if (!closed) view.evaluateJavascript("window.output('$encoded')", null) }
    }
    override fun onText(text: String) { onOutput(("\r\n" + text + "\r\n").toByteArray()) }
    override fun onClosed(error: String?) { onOutput(("\r\n" + (error ?: "Disconnected") + "\r\n").toByteArray()) }
    fun dispose() {
        closed = true
        socket?.close()
        socket = null
        view.removeJavascriptInterface("AndroidTerminal")
        view.destroy()
    }
}
