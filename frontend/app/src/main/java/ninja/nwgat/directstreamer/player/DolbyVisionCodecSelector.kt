package ninja.nwgat.directstreamer.player

import androidx.media3.common.MimeTypes
import androidx.media3.exoplayer.mediacodec.MediaCodecInfo
import androidx.media3.exoplayer.mediacodec.MediaCodecSelector

class DolbyVisionCodecSelector : MediaCodecSelector {
    override fun getDecoderInfos(
        mimeType: String,
        requiresSecureDecoder: Boolean,
        requiresTunnelingDecoder: Boolean
    ): List<MediaCodecInfo> {
        val decoders = MediaCodecSelector.DEFAULT
            .getDecoderInfos(mimeType, requiresSecureDecoder, requiresTunnelingDecoder)
            .toMutableList()

        if (mimeType != MimeTypes.VIDEO_DOLBY_VISION && mimeType != "video/dolby-vision") {
            return decoders
        }

        decoders.sortWith { codec1, codec2 ->
            val isHw1 = codec1.hardwareAccelerated && !codec1.softwareOnly
            val isHw2 = codec2.hardwareAccelerated && !codec2.softwareOnly
            if (isHw1 != isHw2) return@sortWith if (isHw1) -1 else 1

            val name1 = codec1.name.lowercase()
            val name2 = codec2.name.lowercase()

            val isHevc1 = name1.contains("dvhe") || name1.contains("dvh1") || name1.contains("hevc")
            val isHevc2 = name2.contains("dvhe") || name2.contains("dvh1") || name2.contains("hevc")
            if (isHevc1 != isHevc2) return@sortWith if (isHevc1) -1 else 1

            val isAv11 = name1.contains("dav1") || name1.contains("av1")
            val isAv12 = name2.contains("dav1") || name2.contains("av1")
            if (isAv11 != isAv12) return@sortWith if (isAv11) 1 else -1

            0
        }
        return decoders
    }
}
