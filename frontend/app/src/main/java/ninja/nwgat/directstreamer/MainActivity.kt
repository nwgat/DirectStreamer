package ninja.nwgat.directstreamer

import android.content.Context
import android.content.Intent
import android.content.res.ColorStateList
import android.graphics.Color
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
        private const val KEY_BACKEND_URL = "backend_url"
        private const val COLOR_DV_OK = "#2ECC71"
        private const val COLOR_DV_WARN = "#F59E0B"
        private const val COLOR_DV_OFF = "#EF4444"
        private const val COLOR_DV_UNKNOWN = "#888888"
    }

    private lateinit var recyclerView: RecyclerView
    private lateinit var headerLayout: LinearLayout
    private lateinit var urlInput: EditText
    private lateinit var updateButton: Button
    private lateinit var dvStatusIcon: ImageView
    private lateinit var dvStatusText: TextView
    private lateinit var dvRecommendationText: TextView
    private var isUpdating = false

    private val backendClient = BackendClient()
    private val apkUpdater by lazy { ApkUpdater(applicationContext) }
    private val adapter = FileAdapter(::launchPlayer)

    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        setContentView(R.layout.activity_main)

        TvWebServer.start(applicationContext)

        recyclerView = findViewById(R.id.recyclerView)
        headerLayout = findViewById(R.id.header_layout)
        urlInput = findViewById(R.id.input_backend_url)
        dvStatusIcon = findViewById(R.id.dv_status_icon)
        dvStatusText = findViewById(R.id.dv_status_text)
        dvRecommendationText = findViewById(R.id.dv_recommendation_text)

        recyclerView.layoutManager = LinearLayoutManager(this)
        recyclerView.adapter = adapter

        val prefs = getSharedPreferences(PREFS_NAME, Context.MODE_PRIVATE)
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

        refreshDolbyVisionStatus()
        fetchConfigAndFiles(currentUrl)
    }

    override fun onResume() {
        super.onResume()
        refreshDolbyVisionStatus()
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
        val intent = Intent(this, PlayerActivity::class.java).apply {
            putExtra(PlayerActivity.EXTRA_URL, fileItem.url)
            putExtra(PlayerActivity.EXTRA_HDR_TYPE, fileItem.hdrType)
            fileItem.subtitleUrl?.let { putExtra(PlayerActivity.EXTRA_SUBTITLE_URL, it) }
            fileItem.audioUrl?.let { putExtra(PlayerActivity.EXTRA_AUDIO_URL, it) }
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
                        if ((position == 0 || adapter.itemCount == 0) && headerLayout.visibility == View.GONE) {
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

    private fun fetchConfigAndFiles(baseUrl: String) {
        lifecycleScope.launch(Dispatchers.IO) {
            backendClient.fetchConfig(baseUrl)
            val files = backendClient.fetchFiles(baseUrl) ?: return@launch
            withContext(Dispatchers.Main) {
                adapter.submitList(files)
            }
        }
    }
}
