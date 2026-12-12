package ninja.nwgat.directstreamer.player

import android.content.Context
import android.hardware.display.DisplayManager
import android.os.Build
import android.provider.Settings
import android.util.Log
import android.view.Display
import dalvik.system.PathClassLoader
import java.io.File

enum class DolbyVisionProcessingMode {
    SINK_LED,
    SOURCE_LED,
    DISABLED,
    UNSUPPORTED,
    UNKNOWN
}

data class DolbyVisionStatus(
    val mode: DolbyVisionProcessingMode,
    val source: String
)

/**
 * Detects whether the Android TV device is configured for Sink-led (TV-led / Standard)
 * or Source-led (Player-led / LLDV) Dolby Vision processing.
 *
 * Checks Amlogic sysfs module parameters, DroidLogic SystemControlManager (when exposed),
 * active HDMI TX status, system properties, and standard Android display HDR capabilities.
 */
object DolbyVisionModeDetector {
    private const val TAG = "DirectStreamer"

    private val AMLOGIC_DV_PARAM_DIRS = listOf(
        "/sys/module/aml_media/parameters",
        "/sys/module/amdolby_vision/parameters"
    )

    private val DROIDLOGIC_JARS = listOf(
        "/vendor/framework/droidlogic.software.core.jar",
        "/vendor/framework/droidlogic.jar",
        "/system/framework/droidlogic.software.core.jar"
    )

    private val DV_TYPE_PROPERTIES = listOf(
        "ubootenv.var.user_prefer_dv_type",
        "ubootenv.var.dolby_status",
        "persist.vendor.sys.dolby_vision.type",
        "persist.vendor.sys.dolbyvision.type"
    )

    fun detect(context: Context): DolbyVisionStatus {
        val status = detectInternal(context)
        Log.i(TAG, "DV mode check: ${status.mode} (${status.source})")
        return status
    }

    private fun detectInternal(context: Context): DolbyVisionStatus {
        val displaySupportsDv = checkDisplaySupportsDolbyVision(context)
        if (displaySupportsDv == false) {
            return DolbyVisionStatus(DolbyVisionProcessingMode.UNSUPPORTED, "Display HDR capabilities")
        }

        if (isDolbyVisionDisabledInSettings(context)) {
            return DolbyVisionStatus(DolbyVisionProcessingMode.DISABLED, "user_disabled_hdr_formats")
        }

        detectFromAmlogicSysfs()?.let { return it }
        detectFromSystemControl(context)?.let { return it }
        detectFromActiveHdmiSysfs()?.let { return it }
        detectFromSystemProperties()?.let { return it }

        return DolbyVisionStatus(DolbyVisionProcessingMode.UNKNOWN, "unexposed")
    }

    private fun checkDisplaySupportsDolbyVision(context: Context): Boolean? {
        return runCatching {
            val dm = context.getSystemService(Context.DISPLAY_SERVICE) as? DisplayManager ?: return null
            val display = dm.getDisplay(Display.DEFAULT_DISPLAY) ?: return null

            var sawCapabilities = false
            @Suppress("DEPRECATION")
            val hdrTypes = display.hdrCapabilities?.supportedHdrTypes
            if (hdrTypes != null) {
                sawCapabilities = true
                if (hdrTypes.contains(Display.HdrCapabilities.HDR_TYPE_DOLBY_VISION)) {
                    return true
                }
            }

            if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.UPSIDE_DOWN_CAKE) {
                val modeHdrTypes = display.mode.supportedHdrTypes
                sawCapabilities = true
                if (modeHdrTypes.contains(Display.HdrCapabilities.HDR_TYPE_DOLBY_VISION)) {
                    return true
                }
            }

            if (sawCapabilities) false else null
        }.getOrNull()
    }

    private fun isDolbyVisionDisabledInSettings(context: Context): Boolean {
        return runCatching {
            val raw = Settings.Global.getString(context.contentResolver, "user_disabled_hdr_formats")
                ?: return false
            raw.split(',')
                .mapNotNull { it.trim().toIntOrNull() }
                .contains(Display.HdrCapabilities.HDR_TYPE_DOLBY_VISION)
        }.getOrDefault(false)
    }

    private fun detectFromAmlogicSysfs(): DolbyVisionStatus? {
        for (dir in AMLOGIC_DV_PARAM_DIRS) {
            val enable = readTextFile("$dir/dolby_vision_enable")
            if (enable != null && (enable.equals("N", ignoreCase = true) || enable == "0")) {
                return DolbyVisionStatus(
                    DolbyVisionProcessingMode.DISABLED,
                    "$dir/dolby_vision_enable=$enable"
                )
            }

            val llPolicy = readTextFile("$dir/dolby_vision_ll_policy")
            parseLlPolicy(llPolicy)?.let { mode ->
                return DolbyVisionStatus(mode, "$dir/dolby_vision_ll_policy=$llPolicy")
            }
        }
        return null
    }

    private fun detectFromSystemControl(context: Context): DolbyVisionStatus? {
        val scClass = loadSystemControlClass(context) ?: return null
        val sc = runCatching { scClass.getMethod("getInstance").invoke(null) }.getOrNull() ?: return null

        runCatching {
            val dvType = scClass.getMethod("getDolbyVisionType").invoke(sc) as? Int
            if (dvType == 1 || dvType == 2 || dvType == 3) {
                parseDvTypeInt(dvType)?.let { mode ->
                    return DolbyVisionStatus(mode, "SystemControl.getDolbyVisionType=$dvType")
                }
            }
        }

        val getBootenv = runCatching {
            scClass.getMethod("getBootenv", String::class.java, String::class.java)
        }.getOrNull()
        if (getBootenv != null) {
            val dvEnable = runCatching {
                getBootenv.invoke(sc, "ubootenv.var.dv_enable", "__unset__") as? String
            }.getOrNull()?.trim()
            if (dvEnable == "0") {
                return DolbyVisionStatus(
                    DolbyVisionProcessingMode.DISABLED,
                    "SystemControl.ubootenv.var.dv_enable=0"
                )
            }
            for (key in listOf("ubootenv.var.user_prefer_dv_type", "ubootenv.var.dolby_status")) {
                val value = runCatching { getBootenv.invoke(sc, key, "__unset__") as? String }.getOrNull()?.trim()
                if (value == "__unset__") continue
                parseDvTypeString(value)?.let { mode ->
                    return DolbyVisionStatus(mode, "SystemControl.$key=$value")
                }
            }
        }

        val readSysFs = runCatching {
            scClass.getMethod("readSysFs", String::class.java)
        }.getOrNull()
        if (readSysFs != null) {
            for (dir in AMLOGIC_DV_PARAM_DIRS) {
                val enable = runCatching {
                    readSysFs.invoke(sc, "$dir/dolby_vision_enable") as? String
                }.getOrNull()?.trim()
                if (enable != null && (enable.equals("N", ignoreCase = true) || enable == "0")) {
                    return DolbyVisionStatus(
                        DolbyVisionProcessingMode.DISABLED,
                        "SystemControl.$dir/dolby_vision_enable=$enable"
                    )
                }

                val llPolicy = runCatching {
                    readSysFs.invoke(sc, "$dir/dolby_vision_ll_policy") as? String
                }.getOrNull()?.trim()
                parseLlPolicy(llPolicy)?.let { mode ->
                    return DolbyVisionStatus(mode, "SystemControl.$dir/dolby_vision_ll_policy=$llPolicy")
                }
            }
        }

        return null
    }

    private fun loadSystemControlClass(context: Context): Class<*>? {
        val className = "com.droidlogic.app.SystemControlManager"
        runCatching { return Class.forName(className) }

        for (jarPath in DROIDLOGIC_JARS) {
            val jar = File(jarPath)
            if (!jar.canRead()) continue
            runCatching {
                val loader = PathClassLoader(jarPath, context.classLoader)
                return loader.loadClass(className)
            }
        }
        return null
    }

    private fun detectFromActiveHdmiSysfs(): DolbyVisionStatus? {
        val hdrStatus = readTextFile("/sys/class/amhdmitx/amhdmitx0/hdmi_hdr_status")
        if (!hdrStatus.isNullOrEmpty()) {
            when {
                hdrStatus.contains("DolbyVision-Std", ignoreCase = true) -> {
                    return DolbyVisionStatus(DolbyVisionProcessingMode.SINK_LED, "hdmi_hdr_status=$hdrStatus")
                }
                hdrStatus.contains("DolbyVision-Lowlatency", ignoreCase = true) -> {
                    return DolbyVisionStatus(DolbyVisionProcessingMode.SOURCE_LED, "hdmi_hdr_status=$hdrStatus")
                }
            }
        }

        val dvMode = readTextFile("/sys/class/amdolby_vision/dv_mode")
        if (!dvMode.isNullOrEmpty()) {
            val lastLine = dvMode.lineSequence().lastOrNull { it.isNotBlank() }?.trim().orEmpty()
            when {
                lastLine.contains("IPT_TUNNEL", ignoreCase = true) -> {
                    return DolbyVisionStatus(DolbyVisionProcessingMode.SINK_LED, "dv_mode=$lastLine")
                }
                lastLine.contains("IPT", ignoreCase = true) -> {
                    return DolbyVisionStatus(DolbyVisionProcessingMode.SOURCE_LED, "dv_mode=$lastLine")
                }
            }
        }

        return null
    }

    private fun detectFromSystemProperties(): DolbyVisionStatus? {
        val getMethod = runCatching {
            Class.forName("android.os.SystemProperties")
                .getMethod("get", String::class.java, String::class.java)
        }.getOrNull() ?: return null

        for (prop in DV_TYPE_PROPERTIES) {
            val value = runCatching { getMethod.invoke(null, prop, "") as? String }.getOrNull()?.trim()
            parseDvTypeString(value)?.let { mode ->
                return DolbyVisionStatus(mode, "prop:$prop=$value")
            }
        }
        return null
    }

    private fun readTextFile(path: String): String? {
        return runCatching {
            val file = File(path)
            if (!file.canRead()) return null
            file.readText().trim().takeIf { it.isNotEmpty() }
        }.getOrNull()
    }

    internal fun parseLlPolicy(raw: String?): DolbyVisionProcessingMode? {
        return when (raw?.trim()) {
            "0" -> DolbyVisionProcessingMode.SINK_LED
            "1", "2" -> DolbyVisionProcessingMode.SOURCE_LED
            else -> null
        }
    }

    internal fun parseDvTypeInt(value: Int?): DolbyVisionProcessingMode? {
        return when (value) {
            0 -> DolbyVisionProcessingMode.DISABLED
            1 -> DolbyVisionProcessingMode.SINK_LED
            2, 3 -> DolbyVisionProcessingMode.SOURCE_LED
            else -> null
        }
    }

    internal fun parseDvTypeString(raw: String?): DolbyVisionProcessingMode? {
        val trimmed = raw?.trim().orEmpty()
        if (trimmed.isEmpty() || trimmed.equals("none", ignoreCase = true)) return null
        return parseDvTypeInt(trimmed.toIntOrNull())
    }
}
