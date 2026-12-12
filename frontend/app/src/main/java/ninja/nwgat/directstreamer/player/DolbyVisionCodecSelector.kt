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

            if (codec1.softwareOnly != codec2.softwareOnly) {
                return@sortWith if (codec1.softwareOnly) 1 else -1
            }

            val name1 = codec1.name.lowercase()
            val name2 = codec2.name.lowercase()

            val isHevc1 = name1.contains("dvhe") || name1.contains("dvh1") || name1.contains("hevc")
            val isHevc2 = name2.contains("dvhe") || name2.contains("dvh1") || name2.contains("hevc")
            if (isHevc1 != isHevc2) return@sortWith if (isHevc1) -1 else 1

            if (isHevc1 && isHevc2) {
                val isNonSt1 = name1.contains("dtr") || name1.contains("stn")
                val isNonSt2 = name2.contains("dtr") || name2.contains("stn")
                if (isNonSt1 != isNonSt2) return@sortWith if (isNonSt1) 1 else -1
            }

            val isOtherCodec1 = name1.contains("dav1") || name1.contains("av1") || name1.contains("dvav") || name1.contains("avc")
            val isOtherCodec2 = name2.contains("dav1") || name2.contains("av1") || name2.contains("dvav") || name2.contains("avc")
            if (isOtherCodec1 != isOtherCodec2) return@sortWith if (isOtherCodec1) 1 else -1

            0
        }
        return decoders
    }
}
