package ninja.nwgat.directstreamer.network

import android.content.Context
import android.content.Intent
import android.net.Uri
import android.util.Log
import ninja.nwgat.directstreamer.PlayerActivity
import ninja.nwgat.directstreamer.config.AppConfig
import java.io.BufferedReader
import java.io.InputStreamReader
import java.net.ServerSocket
import java.net.Socket
import java.util.concurrent.atomic.AtomicBoolean
import kotlin.concurrent.thread

object TvWebServer {
    private const val TAG = "TvWebServer"
    private val isRunning = AtomicBoolean(false)
    @Volatile private var serverSocket: ServerSocket? = null

    fun start(context: Context, port: Int = 8080) {
        if (!isRunning.compareAndSet(false, true)) return
        val appContext = context.applicationContext

        thread(start = true, isDaemon = true, name = "DirectStreamer-TvWebServer") {
            try {
                val socket = ServerSocket(port)
                serverSocket = socket
                while (isRunning.get()) {
                    try {
                        val client = socket.accept()
                        thread(isDaemon = true) { handleClient(appContext, client) }
                    } catch (e: Exception) {
                        if (isRunning.get()) Log.w(TAG, "Accept error", e)
                    }
                }
            } catch (e: Exception) {
                Log.e(TAG, "Failed to start server on port $port", e)
                isRunning.set(false)
            }
        }
    }

    fun stop() {
        isRunning.set(false)
        try {
            serverSocket?.close()
        } catch (_: Exception) {
        } finally {
            serverSocket = null
        }
    }

    private fun handleClient(context: Context, client: Socket) {
        client.use { socket ->
            try {
                socket.soTimeout = 5000
                val reader = BufferedReader(InputStreamReader(socket.inputStream))
                val requestLine = reader.readLine() ?: return
                // Drain request headers so closing the socket does not trigger a TCP RST.
                while (true) {
                    val headerLine = reader.readLine() ?: break
                    if (headerLine.isEmpty()) break
                }
                val parts = requestLine.split(" ")
                if (parts.size < 2 || parts[0] != "GET") {
                    writeResponse(socket, "405 Method Not Allowed", """{"error":"method not allowed"}""")
                    return
                }

                val uri = Uri.parse("http://localhost${parts[1]}")
                when (uri.path) {
                    "/play" -> handlePlay(context, socket, uri)
                    "/config" -> handleConfig(socket, uri)
                    "/status" -> handleStatus(socket)
                    else -> writeResponse(socket, "404 Not Found", """{"error":"not found"}""")
                }
            } catch (e: Exception) {
                Log.w(TAG, "Client handling error", e)
            }
        }
    }

    private fun handlePlay(context: Context, socket: Socket, uri: Uri) {
        val url = uri.getQueryParameter("url")
        if (url.isNullOrBlank()) {
            writeResponse(socket, "400 Bad Request", """{"error":"missing url"}""")
            return
        }

        val parsed = Uri.parse(url)
        val host = parsed.host?.lowercase() ?: ""
        if (host == "youtube.com" || host.endsWith(".youtube.com") || host == "youtu.be") {
            val ytIntent = Intent(Intent.ACTION_VIEW, parsed).apply {
                addFlags(Intent.FLAG_ACTIVITY_NEW_TASK)
            }
            try {
                context.startActivity(ytIntent)
            } catch (e: Exception) {
                Log.e(TAG, "Failed to open YouTube URL: $url", e)
                writeResponse(socket, "500 Internal Server Error", """{"error":"failed to open youtube"}""")
                return
            }
            writeResponse(socket, "200 OK", """{"status":"success"}""")
            return
        }

        val intent = Intent(context, PlayerActivity::class.java).apply {
            putExtra(PlayerActivity.EXTRA_URL, url)
            uri.getQueryParameter("sub")?.let { putExtra(PlayerActivity.EXTRA_SUBTITLE_URL, it) }
            uri.getQueryParameter("hdr")?.let { putExtra(PlayerActivity.EXTRA_HDR_TYPE, it) }
            uri.getQueryParameter("audio")?.let { putExtra(PlayerActivity.EXTRA_AUDIO_URL, it) }
            uri.getQueryParameter("lufs")?.toFloatOrNull()?.takeIf { it.isFinite() }?.let {
                putExtra(PlayerActivity.EXTRA_AUDIO_LUFS, it)
            }
            uri.getQueryParameter("peak")?.toFloatOrNull()?.takeIf { it.isFinite() }?.let {
                putExtra(PlayerActivity.EXTRA_AUDIO_PEAK, it)
            }
            addFlags(Intent.FLAG_ACTIVITY_NEW_TASK or Intent.FLAG_ACTIVITY_CLEAR_TOP)
        }
        try {
            context.startActivity(intent)
        } catch (e: Exception) {
            Log.e(TAG, "Failed to launch PlayerActivity for $url", e)
            writeResponse(socket, "500 Internal Server Error", """{"error":"failed to start player"}""")
            return
        }
        writeResponse(socket, "200 OK", """{"status":"success"}""")
    }

    private fun handleConfig(socket: Socket, uri: Uri) {
        AppConfig.updateFromUri(uri)
        writeResponse(socket, "200 OK", """{"status":"success"}""")
    }

    private fun handleStatus(socket: Socket) {
        val json = ninja.nwgat.directstreamer.player.TvNormStatus.toJson().toString()
        writeResponse(socket, "200 OK", json)
    }

    private fun writeResponse(socket: Socket, status: String, body: String) {
        val bodyBytes = body.toByteArray(Charsets.UTF_8)
        val headers = buildString {
            append("HTTP/1.1 $status\r\n")
            append("Content-Type: application/json\r\n")
            append("Content-Length: ${bodyBytes.size}\r\n")
            append("Access-Control-Allow-Origin: *\r\n")
            append("Connection: close\r\n\r\n")
        }
        socket.outputStream.write(headers.toByteArray(Charsets.UTF_8))
        socket.outputStream.write(bodyBytes)
        socket.outputStream.flush()
    }
}
