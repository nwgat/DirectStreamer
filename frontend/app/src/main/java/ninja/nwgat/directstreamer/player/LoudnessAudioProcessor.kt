package ninja.nwgat.directstreamer.player

import android.util.Log
import androidx.media3.common.C
import androidx.media3.common.audio.AudioProcessor
import androidx.media3.common.audio.BaseAudioProcessor
import java.nio.ByteBuffer
import kotlin.math.abs
import kotlin.math.min
import kotlin.math.pow
import kotlin.math.roundToInt
import kotlin.math.roundToLong
import kotlin.math.tanh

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
    private val limiterEnabled: Boolean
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
    }

    val appliedGainDb: Float
    private val linearGain: Float
    private val active: Boolean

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
        if (!active) {
            return AudioProcessor.AudioFormat.NOT_SET
        }
        return when (inputAudioFormat.encoding) {
            C.ENCODING_PCM_16BIT,
            C.ENCODING_PCM_24BIT,
            C.ENCODING_PCM_32BIT,
            C.ENCODING_PCM_FLOAT -> {
                Log.i(
                    TAG,
                    "🔊 [TV-NORM] Active: track=%.1f LUFS (peak=%.1f dBFS) -> target=%.1f LUFS, gain=%+.1f dB, limiter=%s, encoding=%d"
                        .format(
                            trackLufs ?: 0f,
                            trackPeakDbfs ?: 0f,
                            targetLufs,
                            appliedGainDb,
                            limiterEnabled,
                            inputAudioFormat.encoding
                        )
                )
                inputAudioFormat
            }
            else -> AudioProcessor.AudioFormat.NOT_SET
        }
    }

    override fun queueInput(inputBuffer: ByteBuffer) {
        val position = inputBuffer.position()
        val limit = inputBuffer.limit()
        val size = limit - position
        if (size <= 0) return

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
