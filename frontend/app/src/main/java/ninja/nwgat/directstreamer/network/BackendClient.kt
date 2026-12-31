package ninja.nwgat.directstreamer.network

import android.net.Uri
import android.util.Log
import ninja.nwgat.directstreamer.config.AppConfig
import ninja.nwgat.directstreamer.model.FileItem
import okhttp3.MediaType.Companion.toMediaType
import okhttp3.OkHttpClient
import okhttp3.Request
import okhttp3.RequestBody.Companion.toRequestBody
import org.json.JSONArray
import org.json.JSONObject
import java.util.concurrent.TimeUnit

class BackendClient(
    private val httpClient: OkHttpClient = OkHttpClient.Builder()
        .connectTimeout(5, TimeUnit.SECONDS)
        .readTimeout(10, TimeUnit.SECONDS)
        .build()
) {
    companion object {
        private const val TAG = "BackendClient"
        private val JSON_MEDIA_TYPE = "application/json; charset=utf-8".toMediaType()
    }

    fun postTvLog(baseUrl: String, payload: JSONObject) {
        val url = "${baseUrl.trimEnd('/')}/api/tv/log"
        val body = payload.toString().toRequestBody(JSON_MEDIA_TYPE)
        val req = Request.Builder()
            .url(url)
            .post(body)
            .build()
        try {
            httpClient.newCall(req).execute().close()
        } catch (e: Exception) {
            Log.w(TAG, "Failed to post TV log to $url", e)
        }
    }

    fun registerTv(baseUrl: String): Boolean {
        val url = "${baseUrl.trimEnd('/')}/api/tv/register"
        val req = Request.Builder()
            .url(url)
            .post(ByteArray(0).toRequestBody(null))
            .build()
        return try {
            httpClient.newCall(req).execute().use { response ->
                response.isSuccessful
            }
        } catch (e: Exception) {
            Log.w(TAG, "Failed to register TV IP with $baseUrl", e)
            false
        }
    }

    fun fetchConfig(baseUrl: String) {
        val req = Request.Builder().url("$baseUrl/api/config").build()
        try {
            httpClient.newCall(req).execute().use { response ->
                if (response.isSuccessful) {
                    val body = response.body?.string() ?: "{}"
                    AppConfig.updateFromJson(JSONObject(body))
                }
            }
        } catch (e: Exception) {
            Log.w(TAG, "Failed to fetch config from $baseUrl", e)
        }
    }

    fun fetchFilesJson(baseUrl: String): String? {
        val req = Request.Builder().url("${baseUrl.trimEnd('/')}/api/files").build()
        return try {
            httpClient.newCall(req).execute().use { response ->
                if (!response.isSuccessful) return null
                response.body?.string()
            }
        } catch (e: Exception) {
            Log.w(TAG, "Failed to fetch files from $baseUrl", e)
            null
        }
    }

    fun fetchFiles(baseUrl: String): List<FileItem>? {
        val rawJson = fetchFilesJson(baseUrl) ?: return null
        return parseFileItems(baseUrl, rawJson)
    }

    fun parseFileItems(baseUrl: String, rawJson: String): List<FileItem>? {
        return try {
            parseFileItems(baseUrl, JSONArray(rawJson))
        } catch (e: Exception) {
            Log.w(TAG, "Failed to parse cached/remote files JSON", e)
            null
        }
    }

    private fun parseFileItems(baseUrl: String, jsonArray: JSONArray): List<FileItem> {
        val files = ArrayList<FileItem>(jsonArray.length())
        for (i in 0 until jsonArray.length()) {
            val obj = jsonArray.getJSONObject(i)
            val resolvedUrl = rewriteHost(baseUrl, obj.getString("url"))
            val subUrl = obj.optString("subtitle_url", "").takeIf { it.isNotEmpty() }
                ?.let { rewriteHost(baseUrl, it) }
            val audioUrl = obj.optString("audio_url", "").takeIf { it.isNotEmpty() }
                ?.let { rewriteHost(baseUrl, it) }
            val posterUrl = obj.optString("poster_url", "").takeIf { it.isNotEmpty() }
                ?.let { rewriteHost(baseUrl, it) }

            val title = obj.optString("title", "").takeIf { it.isNotEmpty() }
            val imdbId = obj.optString("imdb_id", "").takeIf { it.isNotEmpty() }
            val audioLufs = if (obj.has("audio_lufs") && !obj.isNull("audio_lufs")) {
                obj.optDouble("audio_lufs", Double.NaN).takeIf { !it.isNaN() }?.toFloat()
            } else null
            val audioPeak = if (obj.has("audio_peak") && !obj.isNull("audio_peak")) {
                obj.optDouble("audio_peak", Double.NaN).takeIf { !it.isNaN() }?.toFloat()
            } else null

            val year = obj.optInt("year", 0)
            val modTime = obj.optLong("mod_time", 0L)

            files.add(
                FileItem(
                    name = obj.getString("name"),
                    url = resolvedUrl,
                    type = obj.getString("type"),
                    hdrType = obj.optString("hdr_type", ""),
                    title = title,
                    imdbId = imdbId,
                    subtitleUrl = subUrl,
                    audioUrl = audioUrl,
                    audioLufs = audioLufs,
                    audioPeak = audioPeak,
                    posterUrl = posterUrl,
                    year = year,
                    modTime = modTime
                )
            )
        }
        return files
    }

    private fun rewriteHost(baseUrl: String, rawUrl: String): String {
        val encodedPath = Uri.parse(rawUrl).encodedPath ?: return rawUrl
        return baseUrl.trimEnd('/') + encodedPath
    }
}
