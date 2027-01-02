package ninja.nwgat.directstreamer.ui

import android.graphics.Color
import android.text.SpannableStringBuilder
import android.text.Spanned
import android.text.style.ImageSpan
import android.view.LayoutInflater
import android.view.View
import android.view.ViewGroup
import android.widget.ImageView
import android.widget.TextView
import androidx.core.content.ContextCompat
import androidx.recyclerview.widget.DiffUtil
import androidx.recyclerview.widget.ListAdapter
import androidx.recyclerview.widget.RecyclerView
import ninja.nwgat.directstreamer.R
import ninja.nwgat.directstreamer.config.AppConfig
import ninja.nwgat.directstreamer.model.FileItem
import kotlin.math.roundToInt

class FileAdapter(
    private val onClick: (FileItem) -> Unit
) : ListAdapter<FileItem, RecyclerView.ViewHolder>(DiffCallback) {

    enum class ViewMode {
        LIST,
        POSTER
    }

    companion object {
        private const val VIEW_TYPE_LIST = 0
        private const val VIEW_TYPE_POSTER = 1
        private const val POSTER_ASPECT_RATIO = 2f / 3f
        private const val FOOTER_ESTIMATE_DP = 76
        private const val MIN_CARD_WIDTH_DP = 180
        private const val MAX_CARD_WIDTH_DP = 340
    }

    var viewMode: ViewMode = ViewMode.LIST
        set(value) {
            if (field != value) {
                field = value
                notifyDataSetChanged()
            }
        }

    class ListViewHolder(view: View) : RecyclerView.ViewHolder(view) {
        val textView: TextView = view.findViewById(android.R.id.text1)
    }

    class PosterViewHolder(view: View) : RecyclerView.ViewHolder(view) {
        val posterImage: ImageView = view.findViewById(R.id.poster_image)
        val posterFallback: TextView = view.findViewById(R.id.poster_fallback)
        val audioBadge: ImageView = view.findViewById(R.id.poster_audio_badge)
        val hdrBadge: TextView = view.findViewById(R.id.poster_hdr_badge)
        val titleView: TextView = view.findViewById(R.id.poster_title)
        val metaView: TextView = view.findViewById(R.id.poster_meta)
    }

    override fun getItemViewType(position: Int): Int =
        if (viewMode == ViewMode.POSTER) VIEW_TYPE_POSTER else VIEW_TYPE_LIST

    override fun onCreateViewHolder(parent: ViewGroup, viewType: Int): RecyclerView.ViewHolder {
        val inflater = LayoutInflater.from(parent.context)
        if (viewType == VIEW_TYPE_POSTER) {
            val view = inflater.inflate(R.layout.item_poster, parent, false)
            applyPosterCardWidth(parent, view)
            view.setOnFocusChangeListener { v, hasFocus ->
                val scale = if (hasFocus) 1.04f else 1.0f
                v.animate().scaleX(scale).scaleY(scale).setDuration(120).start()
                v.elevation = if (hasFocus) 12f else 0f
            }
            return PosterViewHolder(view)
        }

        val view = inflater.inflate(android.R.layout.simple_list_item_1, parent, false)
        view.isFocusable = true
        view.isFocusableInTouchMode = true
        view.setBackgroundResource(R.drawable.item_selector)

        val textView = view.findViewById<TextView>(android.R.id.text1)
        textView.textSize = 22f
        textView.setTextColor(Color.WHITE)
        textView.setPadding(48, 32, 48, 32)
        return ListViewHolder(view)
    }

    override fun onBindViewHolder(holder: RecyclerView.ViewHolder, position: Int) {
        val item = getItem(position)
        when (holder) {
            is ListViewHolder -> bindListItem(holder, item)
            is PosterViewHolder -> bindPosterItem(holder, item)
        }
    }

    private fun bindListItem(holder: ListViewHolder, item: FileItem) {
        val displayTitle = item.title ?: item.name
        val text = SpannableStringBuilder().apply {
            append(displayTitle)
            if (item.year > 0 && !displayTitle.contains(item.year.toString())) append(" (${item.year})")
            if (item.subtitleUrl != null) append(" [CC]")
            if (item.audioUrl != null) {
                if (AppConfig.showAudioIcon) {
                    val icon = ContextCompat.getDrawable(holder.itemView.context, R.drawable.ic_audio)?.mutate()
                    if (icon != null) {
                        val size = holder.textView.textSize.roundToInt()
                        icon.setTint(Color.parseColor("#4DA3FF"))
                        icon.setBounds(0, 0, size, size)
                        append("  ")
                        val start = length
                        append(" ")
                        setSpan(ImageSpan(icon, ImageSpan.ALIGN_BOTTOM), start, length, Spanned.SPAN_EXCLUSIVE_EXCLUSIVE)
                    }
                }
                append(" [External Audio]")
            }
        }
        holder.textView.text = text
        holder.itemView.setOnClickListener { onClick(item) }
    }

    private fun bindPosterItem(holder: PosterViewHolder, item: FileItem) {
        val displayTitle = item.title ?: item.name.substringBeforeLast('.', item.name)
        holder.titleView.text = displayTitle
        holder.posterFallback.text = displayTitle

        holder.audioBadge.visibility = if (AppConfig.showAudioIcon && item.audioUrl != null) {
            View.VISIBLE
        } else {
            View.GONE
        }

        if (item.hdrType.isNotEmpty()) {
            holder.hdrBadge.text = item.hdrType
            holder.hdrBadge.visibility = View.VISIBLE
        } else {
            holder.hdrBadge.visibility = View.GONE
        }

        val metaParts = buildList {
            if (item.year > 0 && !displayTitle.contains(item.year.toString())) add(item.year.toString())
            if (item.subtitleUrl != null) add("[CC]")
            if (item.audioUrl != null) add("[External Audio]")
        }
        if (metaParts.isNotEmpty()) {
            holder.metaView.text = metaParts.joinToString(" ")
            holder.metaView.visibility = View.VISIBLE
        } else {
            holder.metaView.visibility = View.GONE
        }

        PosterLoader.load(item.posterUrl, holder.posterImage, holder.posterFallback)
        holder.itemView.setOnClickListener { onClick(item) }
    }

    private fun applyPosterCardWidth(parent: ViewGroup, cardView: View) {
        val parentHeight = parent.height - parent.paddingTop - parent.paddingBottom
        if (parentHeight <= 0) return

        val density = parent.resources.displayMetrics.density
        val footerPx = (FOOTER_ESTIMATE_DP * density).roundToInt()
        val posterHeight = (parentHeight - footerPx).coerceAtLeast(1)
        val minWidthPx = (MIN_CARD_WIDTH_DP * density).roundToInt()
        val maxWidthPx = (MAX_CARD_WIDTH_DP * density).roundToInt()
        val cardWidth = (posterHeight * POSTER_ASPECT_RATIO).roundToInt().coerceIn(minWidthPx, maxWidthPx)

        val params = cardView.layoutParams
        params.width = cardWidth
        params.height = ViewGroup.LayoutParams.MATCH_PARENT
        cardView.layoutParams = params
    }

    private object DiffCallback : DiffUtil.ItemCallback<FileItem>() {
        override fun areItemsTheSame(oldItem: FileItem, newItem: FileItem): Boolean =
            oldItem.url == newItem.url

        override fun areContentsTheSame(oldItem: FileItem, newItem: FileItem): Boolean =
            oldItem == newItem
    }
}
