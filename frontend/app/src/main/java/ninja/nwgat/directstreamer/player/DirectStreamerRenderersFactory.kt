package ninja.nwgat.directstreamer.player

import android.content.Context
import android.os.Handler
import android.util.Log
import androidx.media3.common.Format
import androidx.media3.common.MimeTypes
import androidx.media3.common.audio.AudioProcessor
import androidx.media3.exoplayer.DefaultRenderersFactory
import androidx.media3.exoplayer.Renderer
import androidx.media3.exoplayer.audio.AudioSink
import androidx.media3.exoplayer.audio.DefaultAudioSink
import androidx.media3.exoplayer.audio.DefaultAudioTrackBufferSizeProvider
import androidx.media3.exoplayer.mediacodec.MediaCodecInfo
import androidx.media3.exoplayer.mediacodec.MediaCodecSelector
import androidx.media3.exoplayer.video.MediaCodecVideoRenderer
import androidx.media3.exoplayer.video.VideoRendererEventListener
import ninja.nwgat.directstreamer.config.AppConfig
import java.util.ArrayList

class DirectStreamerRenderersFactory(
    context: Context,
    private val hdrType: String,
    private val audioLufs: Float? = null,
    private val audioPeak: Float? = null,
    private val fileLabel: String = "",
    private val backendBaseUrl: String? = null
) : DefaultRenderersFactory(context) {

    companion object {
        private const val TAG = "DirectStreamer"
        private const val AMLOGIC_DV_DECODER = "c2.amlogic.dolby-vision.dvhe.decoder"
    }

    init {
        setMediaCodecSelector(DolbyVisionCodecSelector())
        setEnableDecoderFallback(AppConfig.fallback)
    }

    override fun buildAudioSink(
        context: Context,
        enableFloatOutput: Boolean,
        enableAudioTrackPlaybackParams: Boolean
    ): AudioSink {
        val bufferSizeProvider = DefaultAudioTrackBufferSizeProvider.Builder()
            .setMinPcmBufferDurationUs(500_000)
            .setMaxPcmBufferDurationUs(1_500_000)
            .setPcmBufferMultiplicationFactor(4)
            .setPassthroughBufferDurationUs(1_000_000)
            .build()

        val sinkBuilder = DefaultAudioSink.Builder(context)
            .setEnableFloatOutput(enableFloatOutput)
            .setEnableAudioTrackPlaybackParams(enableAudioTrackPlaybackParams)
            .setAudioTrackBufferSizeProvider(bufferSizeProvider)

        when {
            AppConfig.audioNormMode != "client" -> {
                TvNormStatus.reportBypassed(
                    backendBaseUrl,
                    fileLabel,
                    "enc_audio_norm=${AppConfig.audioNormMode}",
                    notifyBackend = false
                )
            }
            AppConfig.tunneling -> {
                TvNormStatus.reportBypassed(backendBaseUrl, fileLabel, "tunneling enabled")
            }
            audioLufs == null -> {
                TvNormStatus.reportBypassed(backendBaseUrl, fileLabel, "no audio_lufs metadata")
            }
            else -> {
                val processor = LoudnessAudioProcessor(
                    enabled = true,
                    trackLufs = audioLufs,
                    trackPeakDbfs = audioPeak,
                    targetLufs = AppConfig.tvNormTargetLufs,
                    limiterEnabled = AppConfig.tvNormLimiter,
                    fileLabel = fileLabel,
                    backendBaseUrl = backendBaseUrl
                )
                sinkBuilder.setAudioProcessors(arrayOf<AudioProcessor>(processor))
            }
        }

        return sinkBuilder.build()
    }

    override fun buildVideoRenderers(
        context: Context,
        extensionRendererMode: Int,
        mediaCodecSelector: MediaCodecSelector,
        enableDecoderFallback: Boolean,
        eventHandler: Handler,
        eventListener: VideoRendererEventListener,
        allowedVideoJoiningTimeMs: Long,
        out: ArrayList<Renderer>
    ) {
        val videoRenderer = object : MediaCodecVideoRenderer(
            context,
            mediaCodecSelector,
            allowedVideoJoiningTimeMs,
            enableDecoderFallback,
            eventHandler,
            eventListener,
            MAX_DROPPED_VIDEO_FRAME_COUNT_TO_NOTIFY
        ) {
            override fun getDecoderInfos(
                codecSelector: MediaCodecSelector,
                format: Format,
                requiresSecureDecoder: Boolean
            ): MutableList<MediaCodecInfo> {
                val codecs = format.codecs?.lowercase() ?: ""
                val isProfile7 = codecs.contains("dvhe.07") ||
                    codecs.contains("dvh1.07") ||
                    hdrType.contains("Profile 7", ignoreCase = true)

                val liveDv7To81 = AppConfig.dv7To81 && DoviBridge.isAvailable
                if (enableDecoderFallback && isProfile7 && !liveDv7To81) {
                    Log.w(TAG, "⚠️ [FALLBACK TRIGGERED] Dolby Vision Profile 7 detected -> Forcing HDR10/HEVC substitution")
                    val hevcDecoders = MediaCodecSelector.DEFAULT
                        .getDecoderInfos(MimeTypes.VIDEO_H265, requiresSecureDecoder, AppConfig.tunneling)
                        .ifEmpty {
                            MediaCodecSelector.DEFAULT.getDecoderInfos(MimeTypes.VIDEO_H265, requiresSecureDecoder, false)
                        }
                    return hevcDecoders.toMutableList()
                }

                val infos = super.getDecoderInfos(codecSelector, format, requiresSecureDecoder).toMutableList()

                val isAv1OrAvcDv = codecs.startsWith("dav1") || codecs.startsWith("dvav")
                val isHevcDv = (!isProfile7 || liveDv7To81) &&
                    !isAv1OrAvcDv &&
                    format.sampleMimeType == MimeTypes.VIDEO_DOLBY_VISION

                if (isHevcDv && (AppConfig.dvforce == "yes" || AppConfig.dvforce == "amlogic")) {
                    val targetInfo = when (AppConfig.dvforce) {
                        "amlogic" -> infos.find { it.name.equals(AMLOGIC_DV_DECODER, ignoreCase = true) }
                        "yes" -> selectHardwareHevcDvDecoder(infos)
                        else -> null
                    }

                    if (targetInfo != null) {
                        infos.remove(targetInfo)
                        infos.add(0, targetInfo)
                        Log.i(TAG, "🎯 [DV-FORCE:${AppConfig.dvforce}] Prioritized ${targetInfo.name} for DV (codecs=${format.codecs})")
                    } else {
                        val expected = if (AppConfig.dvforce == "amlogic") AMLOGIC_DV_DECODER else "hardware Dolby Vision decoder"
                        Log.w(TAG, "⚠️ [DV-FORCE:${AppConfig.dvforce}] $expected not found in available codecs!")
                    }
                }

                return infos
            }

            private fun selectHardwareHevcDvDecoder(infos: List<MediaCodecInfo>): MediaCodecInfo? {
                val dvDecoders = infos.filter { info ->
                    !info.softwareOnly &&
                        info.mimeType.equals(MimeTypes.VIDEO_DOLBY_VISION, ignoreCase = true)
                }
                val hwDvDecoders = dvDecoders.filter { it.hardwareAccelerated }.ifEmpty { dvDecoders }

                fun isHevcCandidate(info: MediaCodecInfo): Boolean {
                    val name = info.name.lowercase()
                    return !name.contains("dav1") &&
                        !name.contains("av1") &&
                        !name.contains("dvav") &&
                        !name.contains("avc")
                }

                return hwDvDecoders.find { info ->
                    val name = info.name.lowercase()
                    isHevcCandidate(info) &&
                        (name.contains("dvhe") || name.contains("dvh1") || name.contains("hevc")) &&
                        !name.contains("dtr") &&
                        !name.contains("stn")
                } ?: hwDvDecoders.find { info ->
                    val name = info.name.lowercase()
                    isHevcCandidate(info) &&
                        (name.contains("dvhe") || name.contains("dvh1") || name.contains("hevc"))
                } ?: hwDvDecoders.find(::isHevcCandidate)
                    ?: hwDvDecoders.firstOrNull()
            }
        }
        out.add(videoRenderer)
    }
}
