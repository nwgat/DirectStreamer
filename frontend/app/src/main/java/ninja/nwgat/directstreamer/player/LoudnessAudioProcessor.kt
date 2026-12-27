package ninja.nwgat.directstreamer.player

import android.util.Log
import androidx.media3.common.C
import androidx.media3.common.audio.AudioProcessor
import androidx.media3.common.audio.BaseAudioProcessor
import ninja.nwgat.directstreamer.config.AppConfig
import ninja.nwgat.directstreamer.network.BackendClient
import org.json.JSONObject
import java.nio.ByteBuffer
import java.util.concurrent.atomic.AtomicBoolean
import java.util.concurrent.atomic.AtomicLong
import kotlin.concurrent.thread
import kotlin.math.abs
import kotlin.math.min
import kotlin.math.pow
import kotlin.math.roundToInt
import kotlin.math.roundToLong
import kotlin.math.tanh

/**
 * Holds the latest TV-side loudness normalization state for `/status` inspection
 * and reports playback activation/bypass events to the Go backend via HTTP `/api/tv/log`.
 */
object TvNormStatus {
    private val backendClient = BackendClient()
    private val buffersProcessed = AtomicLong(0L)

    @Volatile private var active: Boolean = false
    @Volatile private var reason: String = "idle"
    @Volatile private var fileLabel: String = ""
    @Volatile private var trackLufs: Float? = null
    @Volatile private var trackPeak: Float? = null
    @Volatile private var targetLufs: Float = AppConfig.tvNormTargetLufs
    @Volatile private var gainDb: Float = 0f
    @Volatile private var limiter: Boolean = AppConfig.tvNormLimiter
    @Volatile private var encoding: String = ""
    @Volatile private var sampleRate: Int = 0
    @Volatile private var channels: Int = 0

    fun recordBuffer(): Long = buffersProcessed.incrementAndGet()

    fun reportActive(
        backendBaseUrl: String?,
        file: String,
        lufs: Float,
        peak: Float,
        target: Float,
        appliedGainDb: Float,
        limiterEnabled: Boolean,
        encodingName: String,
        rateHz: Int,
        channelCount: Int
    ) {
        active = true
        reason = "active"
        fileLabel = file
        trackLufs = lufs
        trackPeak = peak
        targetLufs = target
        gainDb = appliedGainDb
        limiter = limiterEnabled
        encoding = encodingName
        sampleRate = rateHz
        channels = channelCount

        val payload = buildLogPayload(isActive = true)
        sendAsync(backendBaseUrl, payload)
    }

    fun reportBypassed(
        backendBaseUrl: String?,
        file: String,
        bypassReason: String,
        notifyBackend: Boolean = true
    ) {
        active = false
        buffersProcessed.set(0L)
        reason = bypassReason
        fileLabel = file
        trackLufs = null
        trackPeak = null
        targetLufs = AppConfig.tvNormTargetLufs
        gainDb = 0f
        limiter = AppConfig.tvNormLimiter
        encoding = ""
        sampleRate = 0
        channels = 0

        if (notifyBackend) {
            sendAsync(backendBaseUrl, buildLogPayload(isActive = false))
        }
    }

    fun resetBuffers() {
        buffersProcessed.set(0L)
    }

    fun toJson(): JSONObject {
        return JSONObject().apply {
            put("active", active)
            put("buffers_processed", buffersProcessed.get())
            put("reason", reason)
            put("file", fileLabel)
            put("config_mode", AppConfig.audioNormMode)
            put("config_target_lufs", AppConfig.tvNormTargetLufs.toDouble())
            put("config_limiter", AppConfig.tvNormLimiter)
            put("config_tunneling", AppConfig.tunneling)
            trackLufs?.let { put("track_lufs", it.toDouble()) }
            trackPeak?.let { put("track_peak", it.toDouble()) }
            put("target_lufs", targetLufs.toDouble())
            put("gain_db", gainDb.toDouble())
            put("limiter", limiter)
            put("encoding", encoding)
            put("sample_rate", sampleRate)
            put("channels", channels)
        }
    }

    private fun buildLogPayload(isActive: Boolean): JSONObject {
        return JSONObject().apply {
            put("event", "tv_norm")
            put("active", isActive)
            put("reason", reason)
            put("mode", AppConfig.audioNormMode)
            put("file", fileLabel)
            put("tunneling", AppConfig.tunneling)
            put("limiter", limiter)
            put("target_lufs", targetLufs.toDouble())
            put("gain_db", gainDb.toDouble())
            trackLufs?.let { put("track_lufs", it.toDouble()) }
            trackPeak?.let { put("track_peak", it.toDouble()) }
            put("encoding", encoding)
            put("sample_rate", sampleRate)
            put("channels", channels)
        }
    }

    private fun sendAsync(backendBaseUrl: String?, payload: JSONObject) {
        val url = backendBaseUrl?.takeIf { it.isNotBlank() } ?: return
        thread(isDaemon = true, name = "DirectStreamer-TvLog") {
            backendClient.postTvLog(url, payload)
        }
    }
}

/**
 * Real-time PCM loudness normalizer for Media3/ExoPlayer.
 *
 * Uses server-measured EBU R128 integrated loudness (LUFS) and sample peak (dBFS)
 * to apply gain during decoding on Android TV without server-side audio filtering.
 * When [limiterEnabled] is true, applies a transparent soft-knee tanh limiter above
 * -1.5 dBFS so quiet movie dialogue gets full lift without clipping loud peaks.
 * When false, clamps linear gain to preserve -1.0 dBFS headroom with untouched dynamics.
 */
class LoudnessAudioProcessor(
    private val enabled: Boolean,
    private val trackLufs: Float?,
    private val trackPeakDbfs: Float?,
    private val targetLufs: Float,
    private val limiterEnabled: Boolean,
    private val fileLabel: String = "",
    private val backendBaseUrl: String? = null
) : BaseAudioProcessor() {

    companion object {
        private const val TAG = "DirectStreamer"
        private const val MIN_GAIN_DB = -12f
        private const val MAX_GAIN_DB = 18f
        private const val HEADROOM_DB = -1.0f
        private const val LIMITER_KNEE = 0.84139514f // -1.5 dBFS
        private const val LIMITER_CEILING = 0.94406086f // -0.5 dBFS
        private const val LIMITER_HEADROOM = LIMITER_CEILING - LIMITER_KNEE
        private const val PCM_24_SCALE = 8388608f
        private const val PCM_24_MAX = 8388607f

        private fun encodingName(encoding: Int): String = when (encoding) {
            C.ENCODING_PCM_16BIT -> "PCM-16"
            C.ENCODING_PCM_24BIT -> "PCM-24"
            C.ENCODING_PCM_32BIT -> "PCM-32"
            C.ENCODING_PCM_FLOAT -> "PCM-FLOAT"
            else -> "encoding=$encoding"
        }
    }

    val appliedGainDb: Float
    private val linearGain: Float
    private val active: Boolean
    private val reportedActive = AtomicBoolean(false)

    @Volatile private var configuredEncoding: String = ""
    @Volatile private var configuredSampleRate: Int = 0
    @Volatile private var configuredChannels: Int = 0

    init {
        if (!enabled || trackLufs == null || !trackLufs.isFinite()) {
            appliedGainDb = 0f
            linearGain = 1f
            active = false
        } else {
            var desiredDb = (targetLufs - trackLufs).coerceIn(MIN_GAIN_DB, MAX_GAIN_DB)
            if (!limiterEnabled) {
                val peak = trackPeakDbfs?.takeIf { it.isFinite() } ?: 0f
                val maxLinearDb = HEADROOM_DB - peak
                desiredDb = min(desiredDb, maxLinearDb).coerceAtLeast(MIN_GAIN_DB)
            }
            appliedGainDb = desiredDb
            linearGain = 10.0.pow(desiredDb / 20.0).toFloat()
            active = abs(desiredDb) >= 0.05f
        }
    }

    override fun onConfigure(inputAudioFormat: AudioProcessor.AudioFormat): AudioProcessor.AudioFormat {
        reportedActive.set(false)
        TvNormStatus.resetBuffers()
        if (!active) {
            TvNormStatus.reportBypassed(backendBaseUrl, fileLabel, "gain within 0.05 dB of target")
            return AudioProcessor.AudioFormat.NOT_SET
        }
        return when (inputAudioFormat.encoding) {
            C.ENCODING_PCM_16BIT,
            C.ENCODING_PCM_24BIT,
            C.ENCODING_PCM_32BIT,
            C.ENCODING_PCM_FLOAT -> {
                configuredEncoding = encodingName(inputAudioFormat.encoding)
                configuredSampleRate = inputAudioFormat.sampleRate
                configuredChannels = inputAudioFormat.channelCount
                Log.i(
                    TAG,
                    "🔊 [TV-NORM] Configured: track=%.1f LUFS (peak=%.1f dBFS) -> target=%.1f LUFS, gain=%+.1f dB, limiter=%s, pcm=%s %dHz %dch"
                        .format(
                            trackLufs ?: 0f,
                            trackPeakDbfs ?: 0f,
                            targetLufs,
                            appliedGainDb,
                            limiterEnabled,
                            configuredEncoding,
                            configuredSampleRate,
                            configuredChannels
                        )
                )
                inputAudioFormat
            }
            else -> {
                TvNormStatus.reportBypassed(
                    backendBaseUrl,
                    fileLabel,
                    "unsupported/passthrough ${encodingName(inputAudioFormat.encoding)}"
                )
                AudioProcessor.AudioFormat.NOT_SET
            }
        }
    }

    override fun queueInput(inputBuffer: ByteBuffer) {
        val position = inputBuffer.position()
        val limit = inputBuffer.limit()
        val size = limit - position
        if (size <= 0) return

        TvNormStatus.recordBuffer()
        if (reportedActive.compareAndSet(false, true)) {
            TvNormStatus.reportActive(
                backendBaseUrl = backendBaseUrl,
                file = fileLabel,
                lufs = trackLufs ?: 0f,
                peak = trackPeakDbfs ?: 0f,
                target = targetLufs,
                appliedGainDb = appliedGainDb,
                limiterEnabled = limiterEnabled,
                encodingName = configuredEncoding,
                rateHz = configuredSampleRate,
                channelCount = configuredChannels
            )
        }

        val outputBuffer = replaceOutputBuffer(size)
        val gain = linearGain
        val useLimiter = limiterEnabled

        when (inputAudioFormat.encoding) {
            C.ENCODING_PCM_16BIT -> {
                var i = position
                while (i + 1 < limit) {
                    val sample = inputBuffer.getShort(i) / 32768f
                    val processed = processSample(sample * gain, useLimiter)
                    val out = (processed * 32767f).roundToInt().coerceIn(-32768, 32767)
                    outputBuffer.putShort(out.toShort())
                    i += 2
                }
            }
            C.ENCODING_PCM_24BIT -> {
                var i = position
                while (i + 2 < limit) {
                    val b0 = inputBuffer.get(i).toInt() and 0xFF
                    val b1 = inputBuffer.get(i + 1).toInt() and 0xFF
                    val b2 = inputBuffer.get(i + 2).toInt()
                    val raw = b0 or (b1 shl 8) or (b2 shl 16)
                    val processed = processSample((raw / PCM_24_SCALE) * gain, useLimiter)
                    val out = (processed * PCM_24_MAX).roundToInt().coerceIn(-8388608, 8388607)
                    outputBuffer.put((out and 0xFF).toByte())
                    outputBuffer.put(((out shr 8) and 0xFF).toByte())
                    outputBuffer.put(((out shr 16) and 0xFF).toByte())
                    i += 3
                }
            }
            C.ENCODING_PCM_32BIT -> {
                var i = position
                while (i + 3 < limit) {
                    val sample = (inputBuffer.getInt(i).toDouble() / 2147483648.0).toFloat()
                    val processed = processSample(sample * gain, useLimiter)
                    val out = (processed.toDouble() * 2147483647.0)
                        .roundToLong()
                        .coerceIn(Int.MIN_VALUE.toLong(), Int.MAX_VALUE.toLong())
                        .toInt()
                    outputBuffer.putInt(out)
                    i += 4
                }
            }
            C.ENCODING_PCM_FLOAT -> {
                var i = position
                while (i + 3 < limit) {
                    val sample = inputBuffer.getFloat(i)
                    outputBuffer.putFloat(processSample(sample * gain, useLimiter))
                    i += 4
                }
            }
        }

        inputBuffer.position(limit)
        outputBuffer.flip()
    }

    private fun processSample(value: Float, useLimiter: Boolean): Float {
        if (!useLimiter) {
            return value.coerceIn(-1f, 1f)
        }
        val mag = abs(value)
        if (mag <= LIMITER_KNEE) {
            return value
        }
        val excess = ((mag - LIMITER_KNEE) / LIMITER_HEADROOM).toDouble()
        val limited = LIMITER_KNEE + LIMITER_HEADROOM * tanh(excess).toFloat()
        return if (value < 0f) -limited else limited
    }
}
