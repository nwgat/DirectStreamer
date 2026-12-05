package ninja.nwgat.directstreamer.player

import android.content.Context
import android.os.Handler
import android.util.Log
import androidx.media3.common.Format
import androidx.media3.common.MimeTypes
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
    private val hdrType: String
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

        return DefaultAudioSink.Builder(context)
            .setEnableFloatOutput(enableFloatOutput)
            .setEnableAudioTrackPlaybackParams(enableAudioTrackPlaybackParams)
            .setAudioTrackBufferSizeProvider(bufferSizeProvider)
            .build()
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
                    hdrType.contains("Profile 7")

                if (enableDecoderFallback && isProfile7) {
                    Log.w(TAG, "⚠️ [FALLBACK TRIGGERED] Dolby Vision Profile 7 detected -> Forcing HDR10/HEVC substitution")
                    return MediaCodecSelector.DEFAULT
                        .getDecoderInfos(MimeTypes.VIDEO_H265, requiresSecureDecoder, false)
                        .toMutableList()
                }

                val infos = super.getDecoderInfos(codecSelector, format, requiresSecureDecoder).toMutableList()

                val isProfile5or8 = codecs.contains("dvhe.05") ||
                    codecs.contains("dvh1.05") ||
                    codecs.contains("dvhe.08") ||
                    codecs.contains("dvh1.08") ||
                    hdrType.contains("Profile 5") ||
                    hdrType.contains("Profile 8")

                if (isProfile5or8 && format.sampleMimeType == MimeTypes.VIDEO_DOLBY_VISION) {
                    val targetInfo = when (AppConfig.dvforce) {
                        "amlogic" -> infos.find { it.name.equals(AMLOGIC_DV_DECODER, ignoreCase = true) }
                        "yes" -> {
                            val isHardwareDv: (MediaCodecInfo) -> Boolean = { info ->
                                info.hardwareAccelerated &&
                                    !info.softwareOnly &&
                                    info.mimeType.equals(MimeTypes.VIDEO_DOLBY_VISION, ignoreCase = true)
                            }
                            infos.find { info ->
                                val name = info.name.lowercase()
                                isHardwareDv(info) &&
                                    !name.contains("dav1") &&
                                    !name.contains("av1") &&
                                    (name.contains("dvhe") || name.contains("dvh1") || name.contains("hevc"))
                            } ?: infos.find { info ->
                                val name = info.name.lowercase()
                                isHardwareDv(info) && !name.contains("dav1") && !name.contains("av1")
                            } ?: infos.find(isHardwareDv)
                        }
                        else -> null
                    }

                    if (AppConfig.dvforce == "yes" || AppConfig.dvforce == "amlogic") {
                        if (targetInfo != null) {
                            infos.remove(targetInfo)
                            infos.add(0, targetInfo)
                            Log.i(TAG, "🎯 [DV-FORCE:${AppConfig.dvforce}] Prioritized ${targetInfo.name} for DV Profile 5/8")
                        } else {
                            val expected = if (AppConfig.dvforce == "amlogic") AMLOGIC_DV_DECODER else "hardware Dolby Vision decoder"
                            Log.w(TAG, "⚠️ [DV-FORCE:${AppConfig.dvforce}] $expected not found in available codecs!")
                        }
                    }
                }

                return infos
            }
        }
        out.add(videoRenderer)
    }
}
