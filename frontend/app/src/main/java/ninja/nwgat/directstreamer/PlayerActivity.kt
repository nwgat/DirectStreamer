package ninja.nwgat.directstreamer

import android.content.Intent
import android.content.pm.ActivityInfo
import android.net.Uri
import android.os.Build
import android.os.Bundle
import android.os.Handler
import android.os.Looper
import android.view.KeyEvent
import android.view.View
import android.view.WindowManager
import android.widget.TextView
import androidx.appcompat.app.AppCompatActivity
import androidx.media3.common.AudioAttributes
import androidx.media3.common.C
import androidx.media3.common.Format
import androidx.media3.common.MediaItem
import androidx.media3.common.MimeTypes
import androidx.media3.common.PlaybackException
import androidx.media3.common.Player
import androidx.media3.common.Tracks
import androidx.media3.datasource.okhttp.OkHttpDataSource
import androidx.media3.exoplayer.DecoderReuseEvaluation
import androidx.media3.exoplayer.DefaultLoadControl
import androidx.media3.exoplayer.ExoPlayer
import androidx.media3.exoplayer.analytics.AnalyticsListener
import androidx.media3.exoplayer.mediacodec.MediaCodecRenderer
import androidx.media3.exoplayer.source.DefaultMediaSourceFactory
import androidx.media3.exoplayer.source.MergingMediaSource
import androidx.media3.exoplayer.trackselection.DefaultTrackSelector
import androidx.media3.exoplayer.upstream.DefaultAllocator
import androidx.media3.ui.PlayerView
import ninja.nwgat.directstreamer.config.AppConfig
import ninja.nwgat.directstreamer.player.DirectStreamerRenderersFactory
import ninja.nwgat.directstreamer.player.TrackManager
import okhttp3.OkHttpClient
import java.util.concurrent.TimeUnit

class PlayerActivity : AppCompatActivity() {

    companion object {
        const val EXTRA_URL = "URL"
        const val EXTRA_SUBTITLE_URL = "SUBTITLE_URL"
        const val EXTRA_AUDIO_URL = "AUDIO_URL"
        const val EXTRA_AUDIO_LUFS = "AUDIO_LUFS"
        const val EXTRA_AUDIO_PEAK = "AUDIO_PEAK"
        const val EXTRA_HDR_TYPE = "HDR_TYPE"

        private const val DECODER_FLUSH_STARTUP_DELAY_MS = 600L
        private const val DECODER_FLUSH_RETRY_DELAY_MS = 1500L
        private const val SEEK_DEBOUNCE_MS = 800L
        private const val SEEK_INCREMENT_MS = 15000L
        private const val TRACK_APPLY_DEBOUNCE_MS = 400L
        private const val TRACK_HOLD_REPEAT_INTERVAL_MS = 120L
        private const val OSD_HIDE_DELAY_MS = 2000L
        private const val MAX_RETRY_COUNT = 5
    }

    private var player: ExoPlayer? = null
    private lateinit var playerView: PlayerView
    private lateinit var osdToast: TextView

    private var videoUrl: String? = null
    private var subtitleUrl: String? = null
    private var audioUrl: String? = null
    private var audioLufs: Float? = null
    private var audioPeak: Float? = null
    private var hdrType: String = ""
    private var detectedWindowHdrMode = false

    private val streamHttpClient = OkHttpClient.Builder()
        .connectTimeout(15, TimeUnit.SECONDS)
        .readTimeout(30, TimeUnit.SECONDS)
        .retryOnConnectionFailure(true)
        .build()

    private val playbackHandler = Handler(Looper.getMainLooper())
    private val trackHandler = Handler(Looper.getMainLooper())
    private val osdHandler = Handler(Looper.getMainLooper())
    private val hideOsdRunnable = Runnable { osdToast.visibility = View.GONE }

    private var isFirstFrameRendered = false
    private var retryCount = 0
    private var pendingSeekPositionMs = C.TIME_UNSET

    private inner class TrackCycler(
        private val trackType: Int,
        private val prefix: String,
        private val allowDisable: Boolean
    ) {
        private var pendingOptions: List<TrackManager.TrackOption> = emptyList()
        private var pendingIndex: Int = -1
        private var lastStepTimeMs: Long = 0L

        private val applyRunnable = Runnable {
            val activePlayer = player
            val option = pendingOptions.getOrNull(pendingIndex)
            resetState()
            if (activePlayer != null && option != null) {
                TrackManager.applyTrackOption(activePlayer, trackType, option)
            }
        }

        fun step(isRepeat: Boolean) {
            val activePlayer = player ?: run {
                showToast("$prefix: Player not ready")
                return
            }

            val now = android.os.SystemClock.uptimeMillis()
            if (isRepeat && now - lastStepTimeMs < TRACK_HOLD_REPEAT_INTERVAL_MS) {
                return
            }
            lastStepTimeMs = now

            if (pendingOptions.isEmpty() || pendingIndex == -1) {
                val trackList = TrackManager.getTrackList(activePlayer, trackType, allowDisable)
                if (trackList.options.isEmpty()) {
                    showToast("$prefix: None available")
                    return
                }
                pendingOptions = trackList.options
                pendingIndex = trackList.activeIndex
            }

            // Advance continuously and wrap cleanly past "Off" without stopping
            pendingIndex = if (pendingIndex == -1) 0 else (pendingIndex + 1) % pendingOptions.size
            val chosen = pendingOptions[pendingIndex]

            val totalTracks = if (allowDisable) pendingOptions.size - 1 else pendingOptions.size
            val displayText = if (chosen.descriptor == null) {
                "$prefix: Off"
            } else {
                val trackNum = if (allowDisable) pendingIndex else pendingIndex + 1
                "$prefix ($trackNum/$totalTracks): ${chosen.label}"
            }
            showToast(displayText)

            trackHandler.removeCallbacks(applyRunnable)
            trackHandler.postDelayed(applyRunnable, TRACK_APPLY_DEBOUNCE_MS)
        }

        fun cancel() {
            trackHandler.removeCallbacks(applyRunnable)
            resetState()
        }

        private fun resetState() {
            pendingOptions = emptyList()
            pendingIndex = -1
        }
    }

    private val subtitleCycler = TrackCycler(C.TRACK_TYPE_TEXT, "Subtitle", allowDisable = true)
    private val audioCycler = TrackCycler(C.TRACK_TYPE_AUDIO, "Audio", allowDisable = false)

    private val executeSeekRunnable = Runnable {
        if (pendingSeekPositionMs != C.TIME_UNSET) {
            val targetPos = pendingSeekPositionMs
            pendingSeekPositionMs = C.TIME_UNSET
            val activePlayer = player
            if (activePlayer != null) {
                activePlayer.seekTo(targetPos)
            } else {
                videoUrl?.let { initializePlayer(it, subtitleUrl, audioUrl, targetPos) }
            }
        }
    }

    private fun isDolbyVisionTypeString(type: String): Boolean {
        val lower = type.lowercase()
        return lower.contains("dolby") || lower.contains("dovi")
    }

    private fun isProfile7TypeString(type: String): Boolean {
        return type.contains("Profile 7", ignoreCase = true)
    }

    private fun isDolbyVisionFormat(format: Format): Boolean {
        val codecs = format.codecs?.lowercase() ?: ""
        return format.sampleMimeType == MimeTypes.VIDEO_DOLBY_VISION ||
            codecs.startsWith("dvhe") ||
            codecs.startsWith("dvh1") ||
            codecs.startsWith("dvav") ||
            codecs.startsWith("dav1")
    }

    private fun isProfile7Format(format: Format): Boolean {
        val codecs = format.codecs?.lowercase() ?: ""
        return codecs.contains("dvhe.07") || codecs.contains("dvh1.07")
    }

    /**
     * ActivityInfo.COLOR_MODE_HDR requests an HDR10/extended-sRGB UI window surface.
     * Android has no Dolby Vision window color mode, so enabling COLOR_MODE_HDR during
     * native Dolby Vision playback conflicts with the hardware DV video plane / HDMI
     * signaling and produces dull or incorrect colors. Keep DEFAULT for active DV and
     * only enable COLOR_MODE_HDR for HDR10/HLG (including DV Profile 7 HDR10 fallback).
     */
    private fun shouldUseWindowHdrMode(type: String): Boolean {
        if (isDolbyVisionTypeString(type)) {
            return AppConfig.fallback && isProfile7TypeString(type)
        }
        val lower = type.lowercase()
        return lower.contains("hdr") || lower.contains("hlg")
    }

    private fun updateWindowHdrMode(enableHdr: Boolean) {
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.O) {
            val targetMode = if (enableHdr) ActivityInfo.COLOR_MODE_HDR else ActivityInfo.COLOR_MODE_DEFAULT
            if (window.colorMode != targetMode) {
                window.colorMode = targetMode
                android.util.Log.i("DirectStreamer", "Window colorMode set to ${if (enableHdr) "HDR" else "DEFAULT"}")
            }
        }
    }

    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        window.addFlags(WindowManager.LayoutParams.FLAG_KEEP_SCREEN_ON)
        setContentView(R.layout.activity_player)

        playerView = findViewById(R.id.player_view)
        osdToast = findViewById(R.id.osd_toast)
        playerView.useController = false

        videoUrl = intent.getStringExtra(EXTRA_URL) ?: return
        subtitleUrl = intent.getStringExtra(EXTRA_SUBTITLE_URL)
        audioUrl = intent.getStringExtra(EXTRA_AUDIO_URL)
        audioLufs = intent.optionalFloatExtra(EXTRA_AUDIO_LUFS)
        audioPeak = intent.optionalFloatExtra(EXTRA_AUDIO_PEAK)
        hdrType = intent.getStringExtra(EXTRA_HDR_TYPE) ?: ""
        updateWindowHdrMode(shouldUseWindowHdrMode(hdrType))
    }

    private fun Intent.optionalFloatExtra(key: String): Float? {
        if (!hasExtra(key)) return null
        val value = getFloatExtra(key, Float.NaN)
        return if (value.isFinite()) value else null
    }

    private fun resolveBackendBaseUrl(streamUrl: String): String {
        val saved = getSharedPreferences("app_prefs", MODE_PRIVATE)
            .getString("backend_url", null)
            ?.trim()
            ?.takeIf { it.isNotEmpty() && !it.contains("127.0.0.1") }
        if (saved != null) return saved

        val parsed = Uri.parse(streamUrl)
        val scheme = parsed.scheme
        val host = parsed.host
        if (!scheme.isNullOrEmpty() && !host.isNullOrEmpty()) {
            val portPart = if (parsed.port > 0) ":${parsed.port}" else ""
            return "$scheme://$host$portPart"
        }
        return BuildConfig.BACKEND_URL
    }

    override fun onNewIntent(intent: Intent?) {
        super.onNewIntent(intent)
        setIntent(intent)
        val newUrl = intent?.getStringExtra(EXTRA_URL) ?: return
        val newSub = intent.getStringExtra(EXTRA_SUBTITLE_URL)
        val newAudio = intent.getStringExtra(EXTRA_AUDIO_URL)
        val newLufs = intent.optionalFloatExtra(EXTRA_AUDIO_LUFS)
        val newPeak = intent.optionalFloatExtra(EXTRA_AUDIO_PEAK)
        val newHdr = intent.getStringExtra(EXTRA_HDR_TYPE) ?: ""

        if (newUrl != videoUrl || newSub != subtitleUrl || newHdr != hdrType ||
            newAudio != audioUrl || newLufs != audioLufs || newPeak != audioPeak
        ) {
            videoUrl = newUrl
            subtitleUrl = newSub
            audioUrl = newAudio
            audioLufs = newLufs
            audioPeak = newPeak
            hdrType = newHdr
            val useWindowHdr = shouldUseWindowHdrMode(newHdr)
            detectedWindowHdrMode = useWindowHdr
            releasePlayer(resetHdrMode = !useWindowHdr)
            updateWindowHdrMode(useWindowHdr)
            playbackHandler.postDelayed(
                { initializePlayer(newUrl, newSub, newAudio, 0L) },
                DECODER_FLUSH_STARTUP_DELAY_MS
            )
        }
    }

    override fun onStart() {
        super.onStart()
        playbackHandler.postDelayed({
            if (player == null && videoUrl != null) {
                initializePlayer(videoUrl!!, subtitleUrl, audioUrl, 0L)
            }
        }, DECODER_FLUSH_STARTUP_DELAY_MS)
    }

    private fun initializePlayer(url: String, subUrl: String?, extAudioUrl: String?, startPositionMs: Long) {
        isFirstFrameRendered = false
        playbackHandler.removeCallbacksAndMessages(null)
        playerView.visibility = View.VISIBLE

        var hasForcedExternalSub = false
        var hasForcedExternalAudio = false
        var hasSeekedForExternalAudio = false

        // Respect the 128 MB target buffer cap so 4K remuxes don't exhaust TV RAM and stall AudioTrack.
        val loadControl = DefaultLoadControl.Builder()
            .setAllocator(DefaultAllocator(true, C.DEFAULT_BUFFER_SEGMENT_SIZE))
            .setBufferDurationsMs(15000, 30000, 2500, 5000)
            .setTargetBufferBytes(128 * 1024 * 1024)
            .setPrioritizeTimeOverSizeThresholds(false)
            .setBackBuffer(0, false)
            .build()

        val fileLabel = Uri.parse(url).lastPathSegment ?: url
        val backendBaseUrl = resolveBackendBaseUrl(url)
        val renderersFactory = DirectStreamerRenderersFactory(
            this,
            hdrType,
            audioLufs,
            audioPeak,
            fileLabel,
            backendBaseUrl
        )
        val mediaSourceFactory = DefaultMediaSourceFactory(OkHttpDataSource.Factory(streamHttpClient))

        val trackSelector = DefaultTrackSelector(this)
        val trackParams = trackSelector.buildUponParameters()
            .setPreferredTextLanguage("en")
            .setSelectUndeterminedTextLanguage(true)
            .setTunnelingEnabled(AppConfig.tunneling)
            .apply {
                if (AppConfig.subtitles == "off") {
                    setTrackTypeDisabled(C.TRACK_TYPE_TEXT, true)
                }
                if (extAudioUrl != null) {
                    setTrackTypeDisabled(C.TRACK_TYPE_AUDIO, true)
                }
            }
        trackSelector.setParameters(trackParams)

        val exoPlayer = ExoPlayer.Builder(this)
            .setRenderersFactory(renderersFactory)
            .setMediaSourceFactory(mediaSourceFactory)
            .setTrackSelector(trackSelector)
            .setLoadControl(loadControl)
            .setVideoChangeFrameRateStrategy(C.VIDEO_CHANGE_FRAME_RATE_STRATEGY_OFF)
            .build()
        player = exoPlayer

        val audioAttributes = AudioAttributes.Builder()
            .setUsage(C.USAGE_MEDIA)
            .setContentType(C.AUDIO_CONTENT_TYPE_MOVIE)
            .build()
        exoPlayer.setAudioAttributes(audioAttributes, true)
        exoPlayer.videoScalingMode = C.VIDEO_SCALING_MODE_SCALE_TO_FIT
        playerView.player = exoPlayer

        exoPlayer.addAnalyticsListener(object : AnalyticsListener {
            override fun onVideoDecoderInitialized(
                eventTime: AnalyticsListener.EventTime,
                decoderName: String,
                initializedTimestampMs: Long,
                initializationDurationMs: Long
            ) {
                android.util.Log.i("DirectStreamer", "Video decoder initialized: $decoderName")
            }

            override fun onVideoInputFormatChanged(
                eventTime: AnalyticsListener.EventTime,
                format: Format,
                decoderReuseEvaluation: DecoderReuseEvaluation?
            ) {
                android.util.Log.i(
                    "DirectStreamer",
                    "Video format: mime=${format.sampleMimeType} codecs=${format.codecs} " +
                        "size=${format.width}x${format.height} color=${format.colorInfo}"
                )
            }
        })

        exoPlayer.addListener(object : Player.Listener {
            override fun onTracksChanged(tracks: Tracks) {
                var selectedVideoFormat: Format? = null
                for (group in tracks.groups) {
                    if (group.type == C.TRACK_TYPE_VIDEO && group.isSelected) {
                        for (i in 0 until group.length) {
                            if (group.isTrackSelected(i)) {
                                selectedVideoFormat = group.getTrackFormat(i)
                                break
                            }
                        }
                    }
                    if (selectedVideoFormat != null) break
                }

                val useWindowHdr = if (selectedVideoFormat != null) {
                    val computed = if (isDolbyVisionFormat(selectedVideoFormat)) {
                        AppConfig.fallback && (isProfile7Format(selectedVideoFormat) || isProfile7TypeString(hdrType))
                    } else {
                        val colorTransfer = selectedVideoFormat.colorInfo?.colorTransfer ?: Format.NO_VALUE
                        val isNonDvHdr = colorTransfer == C.COLOR_TRANSFER_ST2084 ||
                            colorTransfer == C.COLOR_TRANSFER_HLG
                        isNonDvHdr || shouldUseWindowHdrMode(hdrType)
                    }
                    detectedWindowHdrMode = computed
                    computed
                } else {
                    detectedWindowHdrMode || shouldUseWindowHdrMode(hdrType)
                }
                updateWindowHdrMode(useWindowHdr)
            }

            override fun onPlaybackStateChanged(playbackState: Int) {
                if (playbackState != Player.STATE_READY) return
                var trackChanged = false

                if (AppConfig.subtitles != "off" && subUrl != null && !hasForcedExternalSub) {
                    if (TrackManager.selectExternalSubtitle(exoPlayer)) {
                        hasForcedExternalSub = true
                        trackChanged = true
                    }
                }

                if (extAudioUrl != null && !hasForcedExternalAudio) {
                    if (TrackManager.selectExternalAudio(exoPlayer)) {
                        hasForcedExternalAudio = true
                        trackChanged = true
                    }
                }

                if (trackChanged) return

                if (startPositionMs > 0 && extAudioUrl != null && !hasSeekedForExternalAudio) {
                    hasSeekedForExternalAudio = true
                    exoPlayer.seekTo(startPositionMs)
                    exoPlayer.play()
                    return
                }

                if (exoPlayer.playWhenReady && !isFirstFrameRendered) {
                    scheduleFirstFrameWatchdog(startPositionMs)
                }
            }

            override fun onRenderedFirstFrame() {
                isFirstFrameRendered = true
                retryCount = 0
                playbackHandler.removeCallbacksAndMessages(null)
            }

            override fun onPlayerError(error: PlaybackException) {
                // Capture the exact moment of failure to prevent resetting playback to 0:00
                val currentPos = player?.currentPosition?.takeIf { it > 0 } ?: startPositionMs
                if (error.cause is MediaCodecRenderer.DecoderInitializationException) {
                    showToast("Decoder failed. Retrying... ($retryCount)")
                    retryPlayback(currentPos)
                } else {
                    showToast("Error: ${error.message}")
                    if (retryCount < MAX_RETRY_COUNT) retryPlayback(currentPos)
                }
            }
        })

        configureMediaSource(exoPlayer, mediaSourceFactory, url, subUrl, extAudioUrl)

        if (startPositionMs > 0 && extAudioUrl == null) {
            exoPlayer.seekTo(startPositionMs)
        }

        exoPlayer.prepare()
        if (extAudioUrl == null || startPositionMs == 0L) {
            exoPlayer.play()
        }
    }

    private fun configureMediaSource(
        exoPlayer: ExoPlayer,
        mediaSourceFactory: DefaultMediaSourceFactory,
        url: String,
        subUrl: String?,
        extAudioUrl: String?
    ) {
        val mediaItemBuilder = MediaItem.Builder().setUri(url)

        if (!subUrl.isNullOrEmpty()) {
            val subtitleConfig = MediaItem.SubtitleConfiguration.Builder(Uri.parse(subUrl))
                .setMimeType(MimeTypes.APPLICATION_SUBRIP)
                .setLanguage("en")
                .setLabel(TrackManager.EXTERNAL_SRT_LABEL)
                .setId(TrackManager.EXTERNAL_SRT_ID)
                .setSelectionFlags(C.SELECTION_FLAG_DEFAULT or C.SELECTION_FLAG_FORCED)
                .build()
            mediaItemBuilder.setSubtitleConfigurations(listOf(subtitleConfig))
        }

        val videoMediaItem = mediaItemBuilder.build()

        if (!extAudioUrl.isNullOrEmpty()) {
            val videoSource = mediaSourceFactory.createMediaSource(videoMediaItem)

            val audioItemBuilder = MediaItem.Builder().setUri(Uri.parse(extAudioUrl))
            when {
                extAudioUrl.endsWith(".eac3", ignoreCase = true) -> audioItemBuilder.setMimeType(MimeTypes.AUDIO_E_AC3)
                extAudioUrl.endsWith(".ac3", ignoreCase = true) -> audioItemBuilder.setMimeType(MimeTypes.AUDIO_AC3)
                extAudioUrl.endsWith(".flac", ignoreCase = true) -> audioItemBuilder.setMimeType(MimeTypes.AUDIO_FLAC)
            }

            val audioSource = mediaSourceFactory.createMediaSource(audioItemBuilder.build())
            exoPlayer.setMediaSource(MergingMediaSource(true, true, videoSource, audioSource))
        } else {
            exoPlayer.setMediaItem(videoMediaItem)
        }
    }

    private fun scheduleFirstFrameWatchdog(startPositionMs: Long) {
        playbackHandler.postDelayed({
            if (!isFirstFrameRendered && player != null) {
                player?.pause()
                player?.play()
                playbackHandler.postDelayed({
                    if (!isFirstFrameRendered) {
                        showToast("Codec stalled in reclaim loop. Forcing surface reset...")
                        retryPlayback(player?.currentPosition ?: startPositionMs)
                    }
                }, 2500)
            }
        }, 1500)
    }

    private fun retryPlayback(fallbackPos: Long) {
        val resumePos = player?.currentPosition?.takeIf { it > 0 } ?: fallbackPos
        playbackHandler.removeCallbacksAndMessages(null)
        retryCount++
        releasePlayer(resetHdrMode = false)
        playbackHandler.postDelayed(
            { videoUrl?.let { initializePlayer(it, subtitleUrl, audioUrl, resumePos) } },
            DECODER_FLUSH_RETRY_DELAY_MS
        )
    }

    private fun releasePlayer(resetHdrMode: Boolean = true) {
        subtitleCycler.cancel()
        audioCycler.cancel()
        playbackHandler.removeCallbacks(executeSeekRunnable)
        playbackHandler.removeCallbacksAndMessages(null)
        if (resetHdrMode) {
            detectedWindowHdrMode = false
            updateWindowHdrMode(false)
        }
        val playerToRelease = player ?: return
        playerToRelease.playWhenReady = false
        playerToRelease.clearVideoSurface()
        player = null
        playerView.player = null
        if (resetHdrMode) {
            playerView.visibility = View.GONE
        }
        try {
            playerToRelease.stop()
            playerToRelease.clearMediaItems()
            playerToRelease.release()
        } catch (e: Exception) {
            e.printStackTrace()
        }
    }

    private fun queueRelativeSeek(deltaMs: Long) {
        val activePlayer = player ?: return
        val duration = activePlayer.duration
        if (duration == C.TIME_UNSET) return

        if (pendingSeekPositionMs == C.TIME_UNSET) {
            pendingSeekPositionMs = activePlayer.currentPosition
        }
        pendingSeekPositionMs = (pendingSeekPositionMs + deltaMs).coerceIn(0L, duration)
        showToast("${formatTime(pendingSeekPositionMs)} / ${formatTime(duration)}")

        playbackHandler.removeCallbacks(executeSeekRunnable)
        playbackHandler.postDelayed(executeSeekRunnable, SEEK_DEBOUNCE_MS)
    }

    private fun showToast(message: String) {
        if (!AppConfig.showToasts) return
        osdToast.text = message
        osdToast.visibility = View.VISIBLE
        osdHandler.removeCallbacks(hideOsdRunnable)
        osdHandler.postDelayed(hideOsdRunnable, OSD_HIDE_DELAY_MS)
    }

    private fun formatTime(timeMs: Long): String {
        val totalMs = maxOf(0L, timeMs)
        val hours = totalMs / 3600000
        val minutes = (totalMs % 3600000) / 60000
        val seconds = (totalMs % 60000) / 1000
        return String.format("%d:%02d:%02d", hours, minutes, seconds)
    }

    override fun onKeyDown(keyCode: Int, event: KeyEvent?): Boolean {
        if (event == null) return super.onKeyDown(keyCode, event)
        when (keyCode) {
            KeyEvent.KEYCODE_BACK -> {
                if (event.repeatCount == 0) {
                    releasePlayer()
                    playbackHandler.postDelayed({ finish() }, 150)
                }
                return true
            }
            KeyEvent.KEYCODE_DPAD_LEFT, KeyEvent.KEYCODE_MEDIA_REWIND -> {
                queueRelativeSeek(-SEEK_INCREMENT_MS)
                return true
            }
            KeyEvent.KEYCODE_DPAD_RIGHT, KeyEvent.KEYCODE_MEDIA_FAST_FORWARD -> {
                queueRelativeSeek(SEEK_INCREMENT_MS)
                return true
            }
            KeyEvent.KEYCODE_DPAD_UP -> {
                subtitleCycler.step(isRepeat = event.repeatCount > 0)
                return true
            }
            KeyEvent.KEYCODE_DPAD_DOWN -> {
                audioCycler.step(isRepeat = event.repeatCount > 0)
                return true
            }
            KeyEvent.KEYCODE_MEDIA_PLAY -> {
                if (event.repeatCount == 0) player?.play()
                return true
            }
            KeyEvent.KEYCODE_MEDIA_PAUSE -> {
                if (event.repeatCount == 0) player?.pause()
                return true
            }
            KeyEvent.KEYCODE_DPAD_CENTER,
            KeyEvent.KEYCODE_MEDIA_PLAY_PAUSE,
            KeyEvent.KEYCODE_ENTER,
            KeyEvent.KEYCODE_SPACE -> {
                if (event.repeatCount == 0) {
                    player?.let { if (it.playWhenReady) it.pause() else it.play() }
                }
                return true
            }
        }
        return super.onKeyDown(keyCode, event)
    }

    override fun onPause() {
        super.onPause()
        player?.pause()
        osdHandler.removeCallbacksAndMessages(null)
    }

    override fun onStop() {
        super.onStop()
        releasePlayer(resetHdrMode = true)
        osdHandler.removeCallbacksAndMessages(null)
    }

    override fun onDestroy() {
        super.onDestroy()
        releasePlayer(resetHdrMode = true)
        osdHandler.removeCallbacksAndMessages(null)
    }
}
