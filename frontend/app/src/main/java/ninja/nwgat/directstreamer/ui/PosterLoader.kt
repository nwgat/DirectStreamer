package ninja.nwgat.directstreamer.ui

import android.content.Context
import ninja.nwgat.directstreamer.config.AppConfig
import android.graphics.Bitmap
import android.graphics.BitmapFactory
import android.util.Log
import android.util.LruCache
import android.view.View
import android.widget.ImageView
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext
import okhttp3.Cache
import okhttp3.OkHttpClient
import okhttp3.Request
import java.io.File
import java.util.concurrent.TimeUnit

object PosterLoader {
    private const val TAG = "PosterLoader"
    private const val MAX_DECODE_WIDTH = 600
    private const val MAX_DECODE_HEIGHT = 900

    // Bounded parallelism so posters for visible rows arrive quickly instead of
    // the whole list competing for bandwidth at once.
    @OptIn(kotlinx.coroutines.ExperimentalCoroutinesApi::class)
    private val scope = CoroutineScope(SupervisorJob() + Dispatchers.IO.limitedParallelism(4))

    @Volatile private var diskCache: Cache? = null

    /** Enables a persistent HTTP cache for poster thumbnails; call once from Application/Activity. */
    fun init(context: Context) {
        if (diskCache != null) return
        diskCache = Cache(File(context.cacheDir, "posters"), 30L * 1024 * 1024)
    }

    private val httpClient by lazy {
        OkHttpClient.Builder()
            .apply { diskCache?.let { cache(it) } }
            .connectTimeout(5, TimeUnit.SECONDS)
            .readTimeout(10, TimeUnit.SECONDS)
            .build()
    }

    // Backend downscales via ?w= (width from config thumb_tv_width; 0 = original).
    private fun thumbUrl(url: String): String {
        if (url.startsWith("https://studio.blender.org/") || url.startsWith("https://upload.wikimedia.org/") || url.startsWith("https://i.ytimg.com/")) {
            return url
        }
        val w = AppConfig.thumbTvWidth
        if (w <= 0) return url
        return url + (if (url.contains('?')) "&" else "?") + "w=" + w
    }

    private val cache: LruCache<String, Bitmap> = run {
        val maxKb = (Runtime.getRuntime().maxMemory() / 1024L).toInt()
        val cacheKb = (maxKb / 8).coerceIn(4 * 1024, 32 * 1024)
        object : LruCache<String, Bitmap>(cacheKb) {
            override fun sizeOf(key: String, value: Bitmap): Int = value.byteCount / 1024
        }
    }

    fun load(url: String?, imageView: ImageView, fallbackView: View) {
        imageView.tag = url
        if (url.isNullOrEmpty()) {
            imageView.setImageDrawable(null)
            imageView.visibility = View.INVISIBLE
            fallbackView.visibility = View.VISIBLE
            return
        }

        cache.get(url)?.let { cached ->
            imageView.setImageBitmap(cached)
            imageView.visibility = View.VISIBLE
            fallbackView.visibility = View.GONE
            return
        }

        imageView.setImageDrawable(null)
        imageView.visibility = View.INVISIBLE
        fallbackView.visibility = View.VISIBLE

        scope.launch {
            val bitmap = fetchAndDecode(url)
            if (bitmap != null) {
                cache.put(url, bitmap)
            }
            withContext(Dispatchers.Main) {
                if (imageView.tag != url) return@withContext
                if (bitmap != null) {
                    imageView.setImageBitmap(bitmap)
                    imageView.visibility = View.VISIBLE
                    fallbackView.visibility = View.GONE
                } else {
                    imageView.setImageDrawable(null)
                    imageView.visibility = View.INVISIBLE
                    fallbackView.visibility = View.VISIBLE
                }
            }
        }
    }

    private fun fetchAndDecode(url: String): Bitmap? {
        return try {
            val req = Request.Builder().url(thumbUrl(url)).build()
            httpClient.newCall(req).execute().use { response ->
                if (!response.isSuccessful) return null
                val bytes = response.body?.bytes() ?: return null
                decodeSampledBitmap(bytes, MAX_DECODE_WIDTH, MAX_DECODE_HEIGHT)
            }
        } catch (e: Exception) {
            Log.w(TAG, "Failed to load poster $url", e)
            null
        }
    }

    private fun decodeSampledBitmap(bytes: ByteArray, reqWidth: Int, reqHeight: Int): Bitmap? {
        val bounds = BitmapFactory.Options().apply { inJustDecodeBounds = true }
        BitmapFactory.decodeByteArray(bytes, 0, bytes.size, bounds)
        if (bounds.outWidth <= 0 || bounds.outHeight <= 0) return null

        var sampleSize = 1
        while (bounds.outHeight / (sampleSize * 2) >= reqHeight &&
            bounds.outWidth / (sampleSize * 2) >= reqWidth
        ) {
            sampleSize *= 2
        }

        val decodeOpts = BitmapFactory.Options().apply {
            inSampleSize = sampleSize
            inPreferredConfig = Bitmap.Config.RGB_565
        }
        return BitmapFactory.decodeByteArray(bytes, 0, bytes.size, decodeOpts)
    }
}
