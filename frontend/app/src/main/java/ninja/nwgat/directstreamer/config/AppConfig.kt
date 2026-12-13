package ninja.nwgat.directstreamer.config

import android.net.Uri
import org.json.JSONObject

object AppConfig {
    @Volatile var showToasts: Boolean = true
    @Volatile var fallback: Boolean = true
    @Volatile var dvforce: String = "yes"
    @Volatile var tunneling: Boolean = false
    @Volatile var subtitles: String = "always"
    @Volatile var viewMode: String = "list"
    @Volatile var onConfigChanged: (() -> Unit)? = null

    fun updateFromJson(json: JSONObject) {
        showToasts = json.optString("show_toasts", "yes") == "yes"
        fallback = json.optString("fallback", "yes") == "yes"
        dvforce = json.optString("dvforce", "yes").lowercase()
        tunneling = json.optString("tunneling", "no") == "yes"
        subtitles = json.optString("subtitles", "always")
        val mode = json.optString("view_mode", "").lowercase()
        if (mode == "list" || mode == "poster") {
            viewMode = mode
        }
        onConfigChanged?.invoke()
    }

    fun updateFromUri(uri: Uri) {
        uri.getQueryParameter("show_toasts")?.let { showToasts = (it == "yes") }
        uri.getQueryParameter("fallback")?.let { fallback = (it == "yes") }
        uri.getQueryParameter("dvforce")?.lowercase()?.let {
            if (it == "yes" || it == "amlogic" || it == "no") dvforce = it
        }
        uri.getQueryParameter("tunneling")?.let { tunneling = (it == "yes") }
        uri.getQueryParameter("subtitles")?.let {
            if (it == "always" || it == "off") subtitles = it
        }
        uri.getQueryParameter("view_mode")?.lowercase()?.let {
            if (it == "list" || it == "poster") viewMode = it
        }
        onConfigChanged?.invoke()
    }
}
