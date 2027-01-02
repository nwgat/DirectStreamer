package ninja.nwgat.directstreamer.config

import android.net.Uri
import org.json.JSONObject

object AppConfig {
    @Volatile var showToasts: Boolean = true
    @Volatile var pauseRemaining: Boolean = true
    @Volatile var fallback: Boolean = true
    @Volatile var dvforce: String = "yes"
    @Volatile var dv7To81: Boolean = false
    @Volatile var tunneling: Boolean = false
    @Volatile var subtitles: String = "always"
    @Volatile var audioNormMode: String = "no"
    @Volatile var tvNormTargetLufs: Float = -14f
    @Volatile var tvNormLimiter: Boolean = true
    @Volatile var viewMode: String = "list"
    @Volatile var sortMode: String = "recent"
    @Volatile var demoMode: Boolean = false
    @Volatile var showAudioIcon: Boolean = true
    /** Server-side poster thumbnail width in px; 0 = original image. */
    @Volatile var thumbTvWidth: Int = 600
    @Volatile var onConfigChanged: (() -> Unit)? = null

    fun updateFromJson(json: JSONObject) {
        showToasts = json.optString("show_toasts", "yes") == "yes"
        pauseRemaining = json.optString("pause_remaining", "yes") == "yes"
        fallback = json.optString("fallback", "yes") == "yes"
        dvforce = json.optString("dvforce", "yes").lowercase()
        dv7To81 = json.optString("dv7to81", "no") == "yes"
        tunneling = json.optString("tunneling", "no") == "yes"
        subtitles = json.optString("subtitles", "always")
        audioNormMode = normalizeNormMode(json.optString("enc_audio_norm", "no"))
        json.optString("tv_norm_target", "").toFloatOrNull()?.let {
            if (it.isFinite() && it in -30f..-6f) tvNormTargetLufs = it
        }
        if (json.has("tv_norm_limiter")) {
            tvNormLimiter = json.optString("tv_norm_limiter", "yes") != "no"
        }
        val mode = json.optString("view_mode", "").lowercase()
        if (mode == "list" || mode == "poster") {
            viewMode = mode
        }
        if (json.has("sort_mode")) {
            sortMode = normalizeSortMode(json.optString("sort_mode", "recent"))
        }
        if (json.has("demo_mode")) {
            demoMode = json.optString("demo_mode", "no") == "yes"
        }
        if (json.has("show_audio_icon")) {
            showAudioIcon = json.optString("show_audio_icon", "yes") != "no"
        }
        json.optString("thumb_tv_width", "").toIntOrNull()?.let {
            if (it in 0..1280) thumbTvWidth = it
        }
        onConfigChanged?.invoke()
    }

    fun updateFromUri(uri: Uri) {
        uri.getQueryParameter("show_toasts")?.let { showToasts = (it == "yes") }
        uri.getQueryParameter("pause_remaining")?.let { pauseRemaining = (it == "yes") }
        uri.getQueryParameter("fallback")?.let { fallback = (it == "yes") }
        uri.getQueryParameter("dvforce")?.lowercase()?.let {
            if (it == "yes" || it == "amlogic" || it == "no") dvforce = it
        }
        uri.getQueryParameter("dv7to81")?.let { dv7To81 = (it == "yes") }
        uri.getQueryParameter("tunneling")?.let { tunneling = (it == "yes") }
        uri.getQueryParameter("subtitles")?.let {
            if (it == "always" || it == "off") subtitles = it
        }
        uri.getQueryParameter("enc_audio_norm")?.let {
            audioNormMode = normalizeNormMode(it)
        }
        uri.getQueryParameter("tv_norm_target")?.toFloatOrNull()?.let {
            if (it.isFinite() && it in -30f..-6f) tvNormTargetLufs = it
        }
        uri.getQueryParameter("tv_norm_limiter")?.let {
            tvNormLimiter = (it != "no")
        }
        uri.getQueryParameter("view_mode")?.lowercase()?.let {
            if (it == "list" || it == "poster") viewMode = it
        }
        uri.getQueryParameter("sort_mode")?.let {
            sortMode = normalizeSortMode(it)
        }
        uri.getQueryParameter("demo_mode")?.let {
            demoMode = (it == "yes")
        }
        uri.getQueryParameter("show_audio_icon")?.let {
            showAudioIcon = (it != "no")
        }
        onConfigChanged?.invoke()
    }

    fun normalizeSortMode(raw: String): String {
        return when (raw.trim().lowercase()) {
            "release", "year", "date" -> "release"
            "alpha", "alphabetical", "name", "title" -> "alpha"
            else -> "recent"
        }
    }

    private fun normalizeNormMode(raw: String): String {
        return when (raw.trim().lowercase()) {
            "client", "ebur128" -> "client"
            "dynaudnorm" -> "dynaudnorm"
            "yes", "loudnorm" -> "loudnorm"
            else -> "no"
        }
    }
}
