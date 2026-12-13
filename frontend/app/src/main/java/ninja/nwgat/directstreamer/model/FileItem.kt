package ninja.nwgat.directstreamer.model

data class FileItem(
    val name: String,
    val url: String,
    val type: String,
    val hdrType: String,
    val subtitleUrl: String? = null,
    val audioUrl: String? = null,
    val posterUrl: String? = null
)
