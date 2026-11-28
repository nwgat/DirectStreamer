package ninja.nwgat.directstreamer.ui

import android.graphics.Color
import android.view.LayoutInflater
import android.view.View
import android.view.ViewGroup
import android.widget.TextView
import androidx.recyclerview.widget.DiffUtil
import androidx.recyclerview.widget.ListAdapter
import androidx.recyclerview.widget.RecyclerView
import ninja.nwgat.directstreamer.R
import ninja.nwgat.directstreamer.model.FileItem

class FileAdapter(
    private val onClick: (FileItem) -> Unit
) : ListAdapter<FileItem, FileAdapter.ViewHolder>(DiffCallback) {

    class ViewHolder(view: View) : RecyclerView.ViewHolder(view) {
        val textView: TextView = view.findViewById(android.R.id.text1)
    }

    override fun onCreateViewHolder(parent: ViewGroup, viewType: Int): ViewHolder {
        val view = LayoutInflater.from(parent.context)
            .inflate(android.R.layout.simple_list_item_1, parent, false)
        view.isFocusable = true
        view.isFocusableInTouchMode = true
        view.setBackgroundResource(R.drawable.item_selector)

        val textView = view.findViewById<TextView>(android.R.id.text1)
        textView.textSize = 22f
        textView.setTextColor(Color.WHITE)
        textView.setPadding(48, 32, 48, 32)
        return ViewHolder(view)
    }

    override fun onBindViewHolder(holder: ViewHolder, position: Int) {
        val item = getItem(position)
        val label = buildString {
            append(item.name)
            if (item.subtitleUrl != null) append(" [CC]")
            if (item.audioUrl != null) append(" [External Audio]")
        }
        holder.textView.text = label
        holder.itemView.setOnClickListener { onClick(item) }
    }

    private object DiffCallback : DiffUtil.ItemCallback<FileItem>() {
        override fun areItemsTheSame(oldItem: FileItem, newItem: FileItem): Boolean =
            oldItem.url == newItem.url

        override fun areContentsTheSame(oldItem: FileItem, newItem: FileItem): Boolean =
            oldItem == newItem
    }
}
