package ninja.nwgat.directstreamer.player

import android.util.Log

/**
 * JNI bridge to the Rust `libdovi` (`dovi_jni`) native library for real-time
 * Dolby Vision Profile 7 -> Profile 8.1 RPU metadata conversion.
 */
object DoviBridge {
    private const val TAG = "DirectStreamer"

    val isAvailable: Boolean by lazy {
        try {
            System.loadLibrary("dovi_jni")
            Log.i(TAG, "libdovi_jni loaded successfully")
            true
        } catch (e: UnsatisfiedLinkError) {
            Log.w(TAG, "libdovi_jni not available; P7->P8.1 live conversion disabled: ${e.message}")
            false
        }
    }

    /**
     * Converts a single UNSPEC62 (RPU) HEVC NALU (without start code or length prefix)
     * from Dolby Vision Profile 7 to Profile 8.1.
     *
     * Returns the converted UNSPEC62 NALU bytes, or null if conversion failed or library is unavailable.
     */
    fun convertRpuToP81(nalu: ByteArray): ByteArray? {
        if (!isAvailable || nalu.isEmpty()) return null
        return try {
            nativeConvertRpuToP81(nalu)
        } catch (t: Throwable) {
            Log.w(TAG, "nativeConvertRpuToP81 failed: ${t.message}")
            null
        }
    }

    @JvmStatic
    private external fun nativeConvertRpuToP81(nalu: ByteArray): ByteArray?
}
