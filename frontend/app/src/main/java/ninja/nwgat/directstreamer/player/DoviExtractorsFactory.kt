package ninja.nwgat.directstreamer.player

import android.net.Uri
import android.util.Log
import androidx.media3.common.C
import androidx.media3.common.DataReader
import androidx.media3.common.Format
import androidx.media3.common.util.ParsableByteArray
import androidx.media3.common.util.UnstableApi
import androidx.media3.extractor.DefaultExtractorsFactory
import androidx.media3.extractor.Extractor
import androidx.media3.extractor.ExtractorInput
import androidx.media3.extractor.ExtractorOutput
import androidx.media3.extractor.ExtractorsFactory
import androidx.media3.extractor.PositionHolder
import androidx.media3.extractor.SeekMap
import androidx.media3.extractor.TrackOutput
import ninja.nwgat.directstreamer.config.AppConfig
import java.io.ByteArrayOutputStream
import java.io.IOException

/**
 * ExtractorsFactory that wraps video TrackOutputs to convert Dolby Vision Profile 7
 * samples to Profile 8.1 in real time:
 *  - Rewrites Format.codecs from dvhe.07.* / dvh1.07.* to dvhe.08.* / dvh1.08.*
 *  - Drops Enhancement Layer NALUs (HEVC type 63 / UNSPEC63)
 *  - Rewrites RPU NALUs (HEVC type 62 / UNSPEC62) via libdovi (DoviBridge)
 *
 * Non-P7 tracks (including audio, subtitles, and non-P7 video) pass through untouched.
 */
@UnstableApi
class DoviExtractorsFactory(
    private val delegate: ExtractorsFactory = DefaultExtractorsFactory()
) : ExtractorsFactory {

    override fun createExtractors(): Array<Extractor> {
        return delegate.createExtractors().map(::wrapIfNeeded).toTypedArray()
    }

    override fun createExtractors(
        uri: Uri,
        responseHeaders: Map<String, List<String>>
    ): Array<Extractor> {
        return delegate.createExtractors(uri, responseHeaders).map(::wrapIfNeeded).toTypedArray()
    }

    private fun wrapIfNeeded(extractor: Extractor): Extractor {
        return DoviConvertingExtractor(extractor)
    }

    private class DoviConvertingExtractor(
        private val delegate: Extractor
    ) : Extractor {

        override fun sniff(input: ExtractorInput): Boolean = delegate.sniff(input)

        override fun init(output: ExtractorOutput) {
            delegate.init(DoviExtractorOutput(output))
        }

        override fun read(input: ExtractorInput, seekPosition: PositionHolder): Int {
            return delegate.read(input, seekPosition)
        }

        override fun seek(position: Long, timeUs: Long) {
            delegate.seek(position, timeUs)
        }

        override fun release() {
            delegate.release()
        }

        override fun getUnderlyingImplementation(): Extractor = delegate.underlyingImplementation
    }

    private class DoviExtractorOutput(
        private val delegate: ExtractorOutput
    ) : ExtractorOutput {

        override fun track(id: Int, type: Int): TrackOutput {
            val base = delegate.track(id, type)
            return if (type == C.TRACK_TYPE_VIDEO) {
                DoviVideoTrackOutput(base)
            } else {
                base
            }
        }

        override fun endTracks() = delegate.endTracks()

        override fun seekMap(seekMap: SeekMap) = delegate.seekMap(seekMap)
    }

    private class DoviVideoTrackOutput(
        private val delegate: TrackOutput
    ) : TrackOutput {

        companion object {
            private const val TAG = "DirectStreamer"
            private const val NAL_TYPE_UNSPEC62_RPU = 62
            private const val NAL_TYPE_UNSPEC63_EL = 63
            private const val DEFAULT_NALU_LENGTH_SIZE = 4
        }

        private var active = false
        private var naluLengthSize = DEFAULT_NALU_LENGTH_SIZE
        private val sampleBuffer = ByteArrayOutputStream(256 * 1024)
        private val scratch = ByteArray(16 * 1024)
        private var loggedFirstConversion = false

        override fun format(format: Format) {
            val codecs = format.codecs
            val isP7 = codecs != null && (
                codecs.contains("dvhe.07", ignoreCase = true) ||
                    codecs.contains("dvh1.07", ignoreCase = true)
                )

            if (isP7 && AppConfig.dv7To81 && DoviBridge.isAvailable) {
                active = true
                naluLengthSize = parseNaluLengthSize(format.initializationData)
                val rewrittenCodecs = rewriteProfile7CodecsTo81(codecs!!)
                val rewrittenFormat = format.buildUpon()
                    .setCodecs(rewrittenCodecs)
                    .build()
                Log.i(
                    TAG,
                    "✨ [libdovi REAL-TIME DV7->8.1] Active: codecs=$codecs -> $rewrittenCodecs " +
                        "(naluLengthSize=$naluLengthSize)"
                )
                delegate.format(rewrittenFormat)
            } else {
                active = false
                if (isP7 && AppConfig.dv7To81 && !DoviBridge.isAvailable) {
                    Log.w(TAG, "⚠️ [libdovi REAL-TIME DV7->8.1] Requested, but libdovi_jni is unavailable; leaving track unchanged")
                }
                delegate.format(format)
            }
        }

        @Throws(IOException::class)
        override fun sampleData(
            input: DataReader,
            length: Int,
            allowEndOfInput: Boolean,
            sampleDataPart: Int
        ): Int {
            if (!active) {
                return delegate.sampleData(input, length, allowEndOfInput, sampleDataPart)
            }
            val toRead = minOf(length, scratch.size)
            val bytesRead = input.read(scratch, 0, toRead)
            if (bytesRead == C.RESULT_END_OF_INPUT) {
                if (allowEndOfInput) return C.RESULT_END_OF_INPUT
                throw IOException("Unexpected end of input while buffering DV7 sample")
            }
            sampleBuffer.write(scratch, 0, bytesRead)
            return bytesRead
        }

        override fun sampleData(data: ParsableByteArray, length: Int, sampleDataPart: Int) {
            if (!active) {
                delegate.sampleData(data, length, sampleDataPart)
                return
            }
            if (length > 0) {
                sampleBuffer.write(data.data, data.position, length)
                data.skipBytes(length)
            }
        }

        override fun sampleMetadata(
            timeUs: Long,
            flags: Int,
            size: Int,
            offset: Int,
            cryptoData: TrackOutput.CryptoData?
        ) {
            if (!active) {
                delegate.sampleMetadata(timeUs, flags, size, offset, cryptoData)
                return
            }

            val raw = sampleBuffer.toByteArray()
            sampleBuffer.reset()

            if (size <= 0 || raw.isEmpty()) {
                delegate.sampleMetadata(timeUs, flags, size, offset, cryptoData)
                return
            }

            val stats = ConversionStats()
            val converted = convertSample(raw, naluLengthSize, stats)
            if (!loggedFirstConversion && (stats.elDropped > 0 || stats.rpuConverted > 0 || stats.rpuFailed > 0)) {
                loggedFirstConversion = true
                Log.i(
                    TAG,
                    "✨ [libdovi REAL-TIME DV7->8.1] First sample converted (${stats.framing}): ${raw.size} -> ${converted.size} bytes " +
                        "(elDropped=${stats.elDropped}, rpuConverted=${stats.rpuConverted}, rpuFailed=${stats.rpuFailed})"
                )
            } else if (!loggedFirstConversion && stats.framing != "passthrough") {
                loggedFirstConversion = true
                Log.i(
                    TAG,
                    "ℹ️ [libdovi REAL-TIME DV7->8.1] First sample seen (${stats.framing}, ${raw.size} bytes): no EL/RPU NALUs found yet"
                )
            }

            delegate.sampleData(ParsableByteArray(converted), converted.size)
            delegate.sampleMetadata(timeUs, flags, converted.size, offset, cryptoData)
        }

        private class ConversionStats(
            var framing: String = "passthrough",
            var elDropped: Int = 0,
            var rpuConverted: Int = 0,
            var rpuFailed: Int = 0
        )

        private fun convertSample(raw: ByteArray, lenSize: Int, stats: ConversionStats): ByteArray {
            if (startsWithAnnexBStartCode(raw)) {
                stats.framing = "annex-b"
                return convertAnnexBSample(raw, stats)
            }
            if (lenSize in 1..4) {
                stats.framing = "length-prefixed($lenSize)"
                return convertLengthPrefixedSample(raw, lenSize, stats)
            }
            return raw
        }

        private fun startsWithAnnexBStartCode(data: ByteArray): Boolean {
            if (data.size >= 4 &&
                data[0] == 0.toByte() && data[1] == 0.toByte() &&
                data[2] == 0.toByte() && data[3] == 1.toByte()
            ) {
                return true
            }
            if (data.size >= 3 &&
                data[0] == 0.toByte() && data[1] == 0.toByte() &&
                data[2] == 1.toByte()
            ) {
                return true
            }
            return false
        }

        private fun findAnnexBStartCode(data: ByteArray, from: Int, limit: Int): Pair<Int, Int>? {
            var i = from
            while (i + 2 < limit) {
                if (data[i] == 0.toByte() && data[i + 1] == 0.toByte()) {
                    if (data[i + 2] == 1.toByte()) {
                        return i to 3
                    }
                    if (i + 3 < limit && data[i + 2] == 0.toByte() && data[i + 3] == 1.toByte()) {
                        return i to 4
                    }
                }
                i++
            }
            return null
        }

        private fun convertAnnexBSample(raw: ByteArray, stats: ConversionStats): ByteArray {
            val first = findAnnexBStartCode(raw, 0, raw.size) ?: return raw
            val out = ByteArrayOutputStream(raw.size)
            var modified = false

            if (first.first > 0) {
                out.write(raw, 0, first.first)
            }

            var startCodePos = first.first
            var startCodeLen = first.second

            while (true) {
                val naluStart = startCodePos + startCodeLen
                val next = findAnnexBStartCode(raw, naluStart, raw.size)
                val naluEnd = next?.first ?: raw.size
                val naluLen = naluEnd - naluStart

                if (naluLen > 0) {
                    val nalType = (raw[naluStart].toInt() and 0x7E) ushr 1
                    when (nalType) {
                        NAL_TYPE_UNSPEC63_EL -> {
                            stats.elDropped++
                            modified = true
                        }
                        NAL_TYPE_UNSPEC62_RPU -> {
                            val rpuBytes = raw.copyOfRange(naluStart, naluEnd)
                            val convertedRpu = DoviBridge.convertRpuToP81(rpuBytes)
                            if (convertedRpu != null && convertedRpu.isNotEmpty()) {
                                out.write(raw, startCodePos, startCodeLen)
                                out.write(convertedRpu)
                                stats.rpuConverted++
                                modified = true
                            } else {
                                out.write(raw, startCodePos, startCodeLen)
                                out.write(raw, naluStart, naluLen)
                                stats.rpuFailed++
                            }
                        }
                        else -> {
                            out.write(raw, startCodePos, startCodeLen)
                            out.write(raw, naluStart, naluLen)
                        }
                    }
                } else {
                    out.write(raw, startCodePos, startCodeLen)
                }

                if (next == null) break
                startCodePos = next.first
                startCodeLen = next.second
            }

            return if (modified) out.toByteArray() else raw
        }

        private fun convertLengthPrefixedSample(raw: ByteArray, lenSize: Int, stats: ConversionStats): ByteArray {
            val out = ByteArrayOutputStream(raw.size)
            var pos = 0
            var modified = false

            while (pos + lenSize <= raw.size) {
                var naluLen = 0
                for (i in 0 until lenSize) {
                    naluLen = (naluLen shl 8) or (raw[pos + i].toInt() and 0xFF)
                }
                val naluStart = pos + lenSize
                val naluEnd = naluStart + naluLen
                if (naluLen <= 0 || naluEnd > raw.size) {
                    return raw
                }

                val nalType = (raw[naluStart].toInt() and 0x7E) ushr 1
                when (nalType) {
                    NAL_TYPE_UNSPEC63_EL -> {
                        stats.elDropped++
                        modified = true
                    }
                    NAL_TYPE_UNSPEC62_RPU -> {
                        val rpuBytes = raw.copyOfRange(naluStart, naluEnd)
                        val convertedRpu = DoviBridge.convertRpuToP81(rpuBytes)
                        if (convertedRpu != null && convertedRpu.isNotEmpty()) {
                            writeLength(out, convertedRpu.size, lenSize)
                            out.write(convertedRpu)
                            stats.rpuConverted++
                            modified = true
                        } else {
                            writeLength(out, naluLen, lenSize)
                            out.write(raw, naluStart, naluLen)
                            stats.rpuFailed++
                        }
                    }
                    else -> {
                        writeLength(out, naluLen, lenSize)
                        out.write(raw, naluStart, naluLen)
                    }
                }
                pos = naluEnd
            }

            if (pos != raw.size) {
                return raw
            }
            return if (modified) out.toByteArray() else raw
        }

        private fun writeLength(out: ByteArrayOutputStream, len: Int, lenSize: Int) {
            for (i in (lenSize - 1) downTo 0) {
                out.write((len ushr (i * 8)) and 0xFF)
            }
        }

        private fun parseNaluLengthSize(initData: List<ByteArray>): Int {
            // HEVCDecoderConfigurationRecord (hvcC): byte 21 bottom 2 bits hold lengthSizeMinusOne.
            val hvcc = initData.firstOrNull() ?: return DEFAULT_NALU_LENGTH_SIZE
            if (hvcc.size > 21) {
                val lenSize = (hvcc[21].toInt() and 0x03) + 1
                if (lenSize in 1..4) return lenSize
            }
            return DEFAULT_NALU_LENGTH_SIZE
        }

        private fun rewriteProfile7CodecsTo81(codecs: String): String {
            return codecs
                .replace(Regex("(?i)dvhe\\.07"), "dvhe.08")
                .replace(Regex("(?i)dvh1\\.07"), "dvh1.08")
        }
    }
}
