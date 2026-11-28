package ninja.nwgat.directstreamer

import android.content.Context
import android.content.Intent
import android.os.Bundle
import android.view.KeyEvent
import android.view.View
import android.widget.Button
import android.widget.EditText
import android.widget.LinearLayout
import androidx.appcompat.app.AppCompatActivity
import androidx.lifecycle.lifecycleScope
import androidx.recyclerview.widget.LinearLayoutManager
import androidx.recyclerview.widget.RecyclerView
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext
import ninja.nwgat.directstreamer.model.FileItem
import ninja.nwgat.directstreamer.network.BackendClient
import ninja.nwgat.directstreamer.network.TvWebServer
import ninja.nwgat.directstreamer.ui.FileAdapter

class MainActivity : AppCompatActivity() {

    companion object {
        private const val PREFS_NAME = "app_prefs"
        private const val KEY_BACKEND_URL = "backend_url"
    }

    private lateinit var recyclerView: RecyclerView
    private lateinit var headerLayout: LinearLayout
    private lateinit var urlInput: EditText

    private val backendClient = BackendClient()
    private val adapter = FileAdapter(::launchPlayer)

    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        setContentView(R.layout.activity_main)

        TvWebServer.start(applicationContext)

        recyclerView = findViewById(R.id.recyclerView)
        headerLayout = findViewById(R.id.header_layout)
        urlInput = findViewById(R.id.input_backend_url)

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

        fetchConfigAndFiles(currentUrl)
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
