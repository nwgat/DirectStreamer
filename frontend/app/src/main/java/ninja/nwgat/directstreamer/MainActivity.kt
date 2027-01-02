package ninja.nwgat.directstreamer

import android.content.Context
import android.content.Intent
import android.content.res.ColorStateList
import android.graphics.Color
import android.net.Uri
import android.os.Bundle
import android.view.KeyEvent
import android.view.View
import android.widget.Button
import android.widget.EditText
import android.widget.ImageView
import android.widget.LinearLayout
import android.widget.TextView
import android.widget.Toast
import androidx.appcompat.app.AppCompatActivity
import androidx.lifecycle.lifecycleScope
import androidx.recyclerview.widget.LinearLayoutManager
import androidx.recyclerview.widget.RecyclerView
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext
import ninja.nwgat.directstreamer.config.AppConfig
import ninja.nwgat.directstreamer.model.FileItem
import ninja.nwgat.directstreamer.network.ApkUpdater
import ninja.nwgat.directstreamer.network.BackendClient
import ninja.nwgat.directstreamer.network.TvWebServer
import ninja.nwgat.directstreamer.player.DolbyVisionModeDetector
import ninja.nwgat.directstreamer.player.DolbyVisionProcessingMode
import ninja.nwgat.directstreamer.ui.FileAdapter

class MainActivity : AppCompatActivity() {

    companion object {
        private const val PREFS_NAME = "app_prefs"
        private const val PREFS_FILES_CACHE = "files_cache"
        private const val KEY_BACKEND_URL = "backend_url"
        private const val KEY_VIEW_MODE = "view_mode"
        private const val KEY_SORT_MODE = "sort_mode"
        private const val KEY_FILES_CACHE_PREFIX = "files_"
        private const val COLOR_DV_OK = "#2ECC71"
        private const val COLOR_DV_WARN = "#F59E0B"
        private const val COLOR_DV_OFF = "#EF4444"
        private const val COLOR_DV_UNKNOWN = "#888888"

        private val DEMO_FILES: List<FileItem> = listOf(
            Triple("Wing It!", 2023, "u9lj-c29dxI" to "https://studio.blender.org/files/public/thumbnail/5a/7f/5a7f8d34e775b6697359b0b346768b00_s.webp"),
            Triple("Charge", 2022, "UXqq0ZvbOnk" to "https://studio.blender.org/files/public/thumbnail/b5/70/b570f74834b1285d3c7d3b0d2931312f_s.webp"),
            Triple("Sprite Fright", 2021, "_cMxraX_5RE" to "https://studio.blender.org/files/public/thumbnail/0e/ba/0ebafd023db8012c9cf45729aae3f0a3_s.webp"),
            Triple("Coffee Run", 2020, "PVGeM40dABA" to "https://studio.blender.org/files/public/thumbnail/e1/61/e16126cd776e07cb2df9984884302271_s.webp"),
            Triple("Spring", 2019, "WhWc3b3KhnY" to "https://studio.blender.org/files/public/thumbnail/b8/49/b84972d44b98524e033df9f2cb031c9d_s.webp"),
            Triple("Hero", 2018, "pKmSdY56VtY" to "https://studio.blender.org/files/public/thumbnail/47/87/4787fcf7db77c2c751fb052d8313f9df_s.webp"),
            Triple("Agent 327: Operation Barbershop", 2017, "mN0zPOpADL4" to "https://studio.blender.org/files/public/thumbnail/9c/6c/9c6c0e494cc2603ec7c67c5ef8cf3e24_s.webp"),
            Triple("Caminandes: Llamigos", 2016, "SkVqJ1SGeL0" to "https://studio.blender.org/files/public/thumbnail/fe/e4/fee4b4ac994a3876e7fd952988d9ccb9_s.webp"),
            Triple("Cosmos Laundromat", 2015, "Y-rmzh0PI3c" to "https://studio.blender.org/files/public/thumbnail/94/55/94559f6e2562bfc8498072adcfa56dfa_s.webp"),
            Triple("Caminandes: Gran Dillama", 2013, "Z4C82eyhwgU" to "https://studio.blender.org/files/public/thumbnail/68/96/68965b9b766cc7b45a50479bc622201e_s.webp"),
            Triple("Tears of Steel", 2012, "R6MlUcmOul8" to "https://studio.blender.org/files/public/thumbnail/a9/bc/a9bc1e6f8c771621f1dc7ed06cfbb11c_s.webp"),
            Triple("Sintel", 2010, "eRsGyueVLvQ" to "https://studio.blender.org/files/public/thumbnail/7b/1a/7b1ac6abc0c220d909b02a9c60500cf9_s.webp"),
            Triple("Big Buck Bunny", 2008, "aqz-KE-bpKQ" to "https://studio.blender.org/files/public/thumbnail/bd/04/bd0431f8cc0400345741fa9e05036d7e_s.webp"),
            Triple("Elephants Dream", 2006, "TLkA0RELQ1g" to "https://studio.blender.org/files/public/thumbnail/18/4e/184ef8780b4449281ed1540a9821d94c_s.webp")
        ).mapIndexed { idx, (title, year, pair) ->
            val (youtubeId, posterUrl) = pair
            FileItem(
                name = "$title ($year)",
                title = title,
                url = "https://www.youtube.com/watch?v=$youtubeId",
                type = "video/mp4",
                hdrType = "Blender",
                posterUrl = posterUrl,
                year = year,
                modTime = (year.toLong() * 100_000L) - idx
            )
        }
    }

    private lateinit var recyclerView: RecyclerView
    private lateinit var headerLayout: LinearLayout
    private lateinit var urlInput: EditText
    private lateinit var updateButton: Button
    private lateinit var viewModeButton: Button
    private lateinit var sortModeButton: Button
    private lateinit var dvStatusIcon: ImageView
    private lateinit var dvStatusText: TextView
    private lateinit var dvRecommendationText: TextView
    private var isUpdating = false
    private var currentFiles: List<FileItem> = emptyList()

    private val backendClient = BackendClient()
    private val apkUpdater by lazy { ApkUpdater(applicationContext) }
    private val adapter = FileAdapter(::launchPlayer)

    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        ninja.nwgat.directstreamer.ui.PosterLoader.init(applicationContext)
        setContentView(R.layout.activity_main)

        TvWebServer.start(applicationContext)

        recyclerView = findViewById(R.id.recyclerView)
        headerLayout = findViewById(R.id.header_layout)
        urlInput = findViewById(R.id.input_backend_url)
        dvStatusIcon = findViewById(R.id.dv_status_icon)
        dvStatusText = findViewById(R.id.dv_status_text)
        dvRecommendationText = findViewById(R.id.dv_recommendation_text)
        viewModeButton = findViewById(R.id.btn_toggle_view_mode)
        sortModeButton = findViewById(R.id.btn_toggle_sort_mode)

        val prefs = getSharedPreferences(PREFS_NAME, Context.MODE_PRIVATE)
        val savedMode = prefs.getString(KEY_VIEW_MODE, AppConfig.viewMode) ?: "list"
        AppConfig.viewMode = if (savedMode == "poster") "poster" else "list"
        val savedSort = prefs.getString(KEY_SORT_MODE, AppConfig.sortMode) ?: "recent"
        AppConfig.sortMode = AppConfig.normalizeSortMode(savedSort)

        recyclerView.adapter = adapter
        applyViewMode(AppConfig.viewMode, persistLocal = false)
        applySortMode(AppConfig.sortMode, persistLocal = false)

        val currentUrl = prefs.getString(KEY_BACKEND_URL, BuildConfig.BACKEND_URL) ?: BuildConfig.BACKEND_URL
        urlInput.setText(currentUrl)

        findViewById<Button>(R.id.btn_save_url).setOnClickListener {
            val newUrl = urlInput.text.toString().trim().trimEnd('/')
            prefs.edit().putString(KEY_BACKEND_URL, newUrl).apply()
            fetchConfigAndFiles(newUrl)
            headerLayout.visibility = View.GONE
            recyclerView.requestFocus()
        }

        updateButton = findViewById(R.id.btn_update_apk)
        updateButton.setOnClickListener {
            startApkUpdate(urlInput.text.toString().trim().trimEnd('/'))
        }

        viewModeButton.setOnClickListener {
            val nextMode = if (adapter.viewMode == FileAdapter.ViewMode.POSTER) "list" else "poster"
            AppConfig.viewMode = nextMode
            applyViewMode(nextMode, persistLocal = true)
            headerLayout.visibility = View.GONE
            recyclerView.requestFocus()
        }

        sortModeButton.setOnClickListener {
            val nextSort = when (AppConfig.sortMode) {
                "recent" -> "release"
                "release" -> "alpha"
                else -> "recent"
            }
            AppConfig.sortMode = nextSort
            applySortMode(nextSort, persistLocal = true)
            headerLayout.visibility = View.GONE
            recyclerView.requestFocus()
        }

        AppConfig.onConfigChanged = {
            runOnUiThread {
                applyViewMode(AppConfig.viewMode, persistLocal = true)
                applySortMode(AppConfig.sortMode, persistLocal = true)
                adapter.notifyDataSetChanged()
            }
        }

        refreshDolbyVisionStatus()
        fetchConfigAndFiles(currentUrl)
    }

    override fun onDestroy() {
        AppConfig.onConfigChanged = null
        super.onDestroy()
    }

    override fun onResume() {
        super.onResume()
        refreshDolbyVisionStatus()
        applyViewMode(AppConfig.viewMode, persistLocal = false)
        applySortMode(AppConfig.sortMode, persistLocal = false)
        val baseUrl = getSharedPreferences(PREFS_NAME, Context.MODE_PRIVATE)
            .getString(KEY_BACKEND_URL, BuildConfig.BACKEND_URL) ?: BuildConfig.BACKEND_URL
        lifecycleScope.launch(Dispatchers.IO) {
            backendClient.registerTv(baseUrl)
        }
    }

    private fun applyViewMode(mode: String, persistLocal: Boolean) {
        val target = if (mode.equals("poster", ignoreCase = true)) {
            FileAdapter.ViewMode.POSTER
        } else {
            FileAdapter.ViewMode.LIST
        }

        if (persistLocal) {
            getSharedPreferences(PREFS_NAME, Context.MODE_PRIVATE)
                .edit()
                .putString(KEY_VIEW_MODE, if (target == FileAdapter.ViewMode.POSTER) "poster" else "list")
                .apply()
        }

        viewModeButton.text = if (target == FileAdapter.ViewMode.POSTER) "Mode: Poster" else "Mode: List"

        val desiredOrientation = if (target == FileAdapter.ViewMode.POSTER) {
            LinearLayoutManager.HORIZONTAL
        } else {
            LinearLayoutManager.VERTICAL
        }
        val currentLm = recyclerView.layoutManager as? LinearLayoutManager
        if (currentLm == null || currentLm.orientation != desiredOrientation) {
            recyclerView.layoutManager = LinearLayoutManager(this, desiredOrientation, false)
            recyclerView.recycledViewPool.clear()
        }
        adapter.viewMode = target
    }

    private fun applySortMode(mode: String, persistLocal: Boolean) {
        val normalized = AppConfig.normalizeSortMode(mode)
        AppConfig.sortMode = normalized

        if (persistLocal) {
            getSharedPreferences(PREFS_NAME, Context.MODE_PRIVATE)
                .edit()
                .putString(KEY_SORT_MODE, normalized)
                .apply()
        }

        sortModeButton.text = when (normalized) {
            "release" -> "Sort: Release"
            "alpha" -> "Sort: A-Z"
            else -> "Sort: Recent"
        }

        val activeFiles = displayedFiles()
        if (activeFiles.isNotEmpty()) {
            adapter.submitList(sortFiles(activeFiles, normalized))
        }
    }

    private fun displayedFiles(): List<FileItem> =
        if (AppConfig.demoMode) DEMO_FILES else currentFiles

    private fun sortKey(item: FileItem): String =
        (item.title ?: item.name.substringBeforeLast('.', item.name)).lowercase()

    private fun sortFiles(files: List<FileItem>, mode: String): List<FileItem> {
        return when (AppConfig.normalizeSortMode(mode)) {
            "alpha" -> files.sortedWith(
                compareBy<FileItem> { sortKey(it) }
                    .thenByDescending { it.modTime }
            )
            "release" -> files.sortedWith(
                compareBy<FileItem> { if (it.year > 0) 0 else 1 }
                    .thenByDescending { it.year }
                    .thenBy { sortKey(it) }
                    .thenByDescending { it.modTime }
            )
            else -> files.sortedWith(
                compareByDescending<FileItem> { it.modTime }
                    .thenBy { sortKey(it) }
            )
        }
    }

    private fun startApkUpdate(baseUrl: String) {
        if (isUpdating) return
        if (baseUrl.isEmpty()) {
            Toast.makeText(this, "Set a backend URL first", Toast.LENGTH_SHORT).show()
            return
        }
        if (!apkUpdater.canInstall()) {
            Toast.makeText(
                this,
                "Allow DirectStreamer to install apps, then press Update APK again",
                Toast.LENGTH_LONG
            ).show()
            apkUpdater.requestInstallPermission()
            return
        }

        isUpdating = true
        updateButton.isEnabled = false
        updateButton.text = "Downloading..."

        lifecycleScope.launch {
            try {
                val apk = withContext(Dispatchers.IO) {
                    apkUpdater.download(baseUrl) { percent ->
                        runOnUiThread { updateButton.text = "Downloading $percent%" }
                    }
                }
                apkUpdater.install(apk)
            } catch (e: Exception) {
                Toast.makeText(this@MainActivity, "Update failed: ${e.message}", Toast.LENGTH_LONG).show()
            } finally {
                isUpdating = false
                updateButton.isEnabled = true
                updateButton.text = "Update APK"
            }
        }
    }

    private fun launchPlayer(fileItem: FileItem) {
        val parsed = Uri.parse(fileItem.url)
        val host = parsed.host?.lowercase() ?: ""
        if (host == "youtube.com" || host.endsWith(".youtube.com") || host == "youtu.be") {
            try {
                startActivity(Intent(Intent.ACTION_VIEW, parsed))
            } catch (e: Exception) {
                Toast.makeText(this, "Failed to open YouTube: ${e.message}", Toast.LENGTH_SHORT).show()
            }
            return
        }
        val intent = Intent(this, PlayerActivity::class.java).apply {
            putExtra(PlayerActivity.EXTRA_URL, fileItem.url)
            putExtra(PlayerActivity.EXTRA_HDR_TYPE, fileItem.hdrType)
            fileItem.subtitleUrl?.let { putExtra(PlayerActivity.EXTRA_SUBTITLE_URL, it) }
            fileItem.audioUrl?.let { putExtra(PlayerActivity.EXTRA_AUDIO_URL, it) }
            fileItem.audioLufs?.let { putExtra(PlayerActivity.EXTRA_AUDIO_LUFS, it) }
            fileItem.audioPeak?.let { putExtra(PlayerActivity.EXTRA_AUDIO_PEAK, it) }
        }
        startActivity(intent)
    }

    override fun dispatchKeyEvent(event: KeyEvent): Boolean {
        if (event.action == KeyEvent.ACTION_DOWN) {
            when (event.keyCode) {
                KeyEvent.KEYCODE_DPAD_UP -> {
                    if (recyclerView.hasFocus()) {
                        val focusedChild = recyclerView.focusedChild
                        val position = focusedChild?.let { recyclerView.getChildAdapterPosition(it) } ?: -1
                        val atTop = adapter.viewMode == FileAdapter.ViewMode.POSTER ||
                            position == 0 ||
                            adapter.itemCount == 0
                        if (atTop && headerLayout.visibility == View.GONE) {
                            headerLayout.visibility = View.VISIBLE
                            refreshDolbyVisionStatus()
                            urlInput.requestFocus()
                            return true
                        }
                    }
                }
                KeyEvent.KEYCODE_DPAD_DOWN -> {
                    if (headerLayout.hasFocus() || headerLayout.visibility == View.VISIBLE) {
                        val focusView = currentFocus
                        if (focusView == headerLayout ||
                            focusView?.parent == headerLayout ||
                            focusView?.parent?.parent == headerLayout
                        ) {
                            headerLayout.visibility = View.GONE
                            recyclerView.requestFocus()
                            return true
                        }
                    }
                }
                KeyEvent.KEYCODE_DPAD_LEFT -> {
                    if (headerLayout.visibility == View.VISIBLE && currentFocus == urlInput) {
                        viewModeButton.requestFocus()
                        return true
                    }
                }
            }
        }
        return super.dispatchKeyEvent(event)
    }

    private fun refreshDolbyVisionStatus() {
        lifecycleScope.launch {
            val status = withContext(Dispatchers.IO) {
                DolbyVisionModeDetector.detect(applicationContext)
            }
            val (tintHex, label, recommendation) = when (status.mode) {
                DolbyVisionProcessingMode.SINK_LED -> Triple(
                    COLOR_DV_OK,
                    "Dolby Vision: Sink-led (TV-led)",
                    "Recommended TV picture mode: DV Cinema Home Bright"
                )
                DolbyVisionProcessingMode.SOURCE_LED -> Triple(
                    COLOR_DV_WARN,
                    "Dolby Vision: Source-led (LLDV) — switch to Sink-led in Display settings",
                    "Recommended: Sink-led DV + TV picture mode DV Cinema Home Bright"
                )
                DolbyVisionProcessingMode.DISABLED -> Triple(
                    COLOR_DV_OFF,
                    "Dolby Vision: Disabled — enable Sink-led in Display settings",
                    "Recommended: Sink-led DV + TV picture mode DV Cinema Home Bright"
                )
                DolbyVisionProcessingMode.UNSUPPORTED -> Triple(
                    COLOR_DV_UNKNOWN,
                    "Dolby Vision: Not supported by display",
                    "Recommended for DV TVs: Sink-led DV + TV picture mode DV Cinema Home Bright"
                )
                DolbyVisionProcessingMode.UNKNOWN -> Triple(
                    COLOR_DV_UNKNOWN,
                    "Dolby Vision: Mode unreadable — verify Sink-led in Display settings",
                    "Recommended TV picture mode: DV Cinema Home Bright"
                )
            }
            dvStatusIcon.imageTintList = ColorStateList.valueOf(Color.parseColor(tintHex))
            dvStatusText.text = label
            dvRecommendationText.text = recommendation
        }
    }

    private fun cacheKey(baseUrl: String): String =
        KEY_FILES_CACHE_PREFIX + baseUrl.trimEnd('/')

    private fun saveCachedFiles(baseUrl: String, rawJson: String) {
        getSharedPreferences(PREFS_FILES_CACHE, Context.MODE_PRIVATE)
            .edit()
            .putString(cacheKey(baseUrl), rawJson)
            .apply()
    }

    private fun loadCachedFiles(baseUrl: String): List<FileItem>? {
        val rawJson = getSharedPreferences(PREFS_FILES_CACHE, Context.MODE_PRIVATE)
            .getString(cacheKey(baseUrl), null) ?: return null
        return backendClient.parseFileItems(baseUrl, rawJson)
    }

    private fun fetchConfigAndFiles(baseUrl: String) {
        val freshLoaded = java.util.concurrent.atomic.AtomicBoolean(false)

        // Show cached file list immediately while fresh data loads in the background.
        lifecycleScope.launch(Dispatchers.IO) {
            val cached = loadCachedFiles(baseUrl) ?: return@launch
            withContext(Dispatchers.Main) {
                if (!freshLoaded.get()) {
                    currentFiles = cached
                    adapter.submitList(sortFiles(displayedFiles(), AppConfig.sortMode))
                }
            }
        }

        // Run registration, config, and file list fetches concurrently so startup is not blocked.
        lifecycleScope.launch(Dispatchers.IO) {
            backendClient.registerTv(baseUrl)
        }
        lifecycleScope.launch(Dispatchers.IO) {
            backendClient.fetchConfig(baseUrl)
        }
        lifecycleScope.launch(Dispatchers.IO) {
            val rawJson = backendClient.fetchFilesJson(baseUrl) ?: return@launch
            val files = backendClient.parseFileItems(baseUrl, rawJson) ?: return@launch
            saveCachedFiles(baseUrl, rawJson)
            freshLoaded.set(true)
            withContext(Dispatchers.Main) {
                currentFiles = files
                adapter.submitList(sortFiles(displayedFiles(), AppConfig.sortMode))
            }
        }
    }
}
