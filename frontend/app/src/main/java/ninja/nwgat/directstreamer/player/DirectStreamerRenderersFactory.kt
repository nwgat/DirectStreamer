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
        setMediaCodecSelector(AmlogicDolbyVisionCodecSelector())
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

                if (AppConfig.dvforce && isProfile5or8 && format.sampleMimeType == MimeTypes.VIDEO_DOLBY_VISION) {
                    val targetInfo = infos.find { it.name.equals(AMLOGIC_DV_DECODER, ignoreCase = true) }
                    if (targetInfo != null) {
                        infos.remove(targetInfo)
                        infos.add(0, targetInfo)
                        Log.i(TAG, "🎯 [DV-FORCE] Prioritized $AMLOGIC_DV_DECODER for DV Profile 5/8")
                    } else {
                        Log.w(TAG, "⚠️ [DV-FORCE] Target decoder $AMLOGIC_DV_DECODER not found in available codecs!")
                    }
                }

                return infos
            }
        }
        out.add(videoRenderer)
    }
}
