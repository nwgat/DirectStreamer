package ninja.nwgat.directstreamer.model

data class FileItem(
    val name: String,
    val url: String,
    val type: String,
    val hdrType: String,
    val title: String? = null,
    val imdbId: String? = null,
    val subtitleUrl: String? = null,
    val audioUrl: String? = null,
    val audioLufs: Float? = null,
    val audioPeak: Float? = null,
    val posterUrl: String? = null,
    val year: Int = 0,
    val modTime: Long = 0L
)
