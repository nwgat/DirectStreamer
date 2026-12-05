package ninja.nwgat.directstreamer.config

import android.net.Uri
import org.json.JSONObject

object AppConfig {
    @Volatile var showToasts: Boolean = true
    @Volatile var fallback: Boolean = true
    @Volatile var dvforce: Boolean = true
    @Volatile var tunneling: Boolean = false
    @Volatile var subtitles: String = "always"

    fun updateFromJson(json: JSONObject) {
        showToasts = json.optString("show_toasts", "yes") == "yes"
        fallback = json.optString("fallback", "yes") == "yes"
        dvforce = json.optString("dvforce", "yes") == "yes"
        tunneling = json.optString("tunneling", "no") == "yes"
        subtitles = json.optString("subtitles", "always")
    }

    fun updateFromUri(uri: Uri) {
        uri.getQueryParameter("show_toasts")?.let { showToasts = (it == "yes") }
        uri.getQueryParameter("fallback")?.let { fallback = (it == "yes") }
        uri.getQueryParameter("dvforce")?.let { dvforce = (it == "yes") }
        uri.getQueryParameter("tunneling")?.let { tunneling = (it == "yes") }
        uri.getQueryParameter("subtitles")?.let {
            if (it == "always" || it == "off") subtitles = it
        }
    }
}
