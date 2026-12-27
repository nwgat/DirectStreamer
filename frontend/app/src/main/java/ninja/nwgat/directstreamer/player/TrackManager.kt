package ninja.nwgat.directstreamer.player

import android.util.Log
import androidx.media3.common.C
import androidx.media3.common.TrackSelectionOverride
import androidx.media3.common.Tracks
import androidx.media3.exoplayer.ExoPlayer
import java.util.Locale

object TrackManager {
    private const val TAG = "DirectStreamer"
    const val EXTERNAL_SRT_ID = "ext-srt"
    const val EXTERNAL_SRT_LABEL = "External (SRT)"

    data class TrackDescriptor(val group: Tracks.Group, val trackIndex: Int)

    data class TrackOption(
        val descriptor: TrackDescriptor?,
        val label: String
    )

    data class TrackList(
        val options: List<TrackOption>,
        val activeIndex: Int
    )

    fun selectExternalSubtitle(player: ExoPlayer): Boolean {
        for (group in player.currentTracks.groups) {
            if (group.type != C.TRACK_TYPE_TEXT) continue
            for (i in 0 until group.length) {
                val format = group.getTrackFormat(i)
                if (format.id == EXTERNAL_SRT_ID || format.label == EXTERNAL_SRT_LABEL) {
                    player.trackSelectionParameters = player.trackSelectionParameters.buildUpon()
                        .setOverrideForType(TrackSelectionOverride(group.mediaTrackGroup, i))
                        .setTrackTypeDisabled(C.TRACK_TYPE_TEXT, false)
                        .build()
                    Log.i(TAG, "Loaded: External (SRT)")
                    return true
                }
            }
        }
        return false
    }

    fun selectExternalAudio(player: ExoPlayer, seekPositionMs: Long = player.currentPosition): Boolean {
        val lastAudioGroup = player.currentTracks.groups
            .lastOrNull { it.type == C.TRACK_TYPE_AUDIO }
            ?: return false

        player.trackSelectionParameters = player.trackSelectionParameters.buildUpon()
            .setTrackTypeDisabled(C.TRACK_TYPE_AUDIO, false)
            .clearOverridesOfType(C.TRACK_TYPE_AUDIO)
            .setOverrideForType(TrackSelectionOverride(lastAudioGroup.mediaTrackGroup, 0))
            .build()

        // Initial flush for MergingMediaSource
        player.seekTo(seekPositionMs)
        Log.i(TAG, "Loaded: External Audio Track")
        return true
    }

    fun getTrackList(player: ExoPlayer, trackType: Int, allowDisable: Boolean): TrackList {
        val options = mutableListOf<TrackOption>()
        if (allowDisable) {
            options.add(TrackOption(descriptor = null, label = "Off"))
        }

        var activeIndex = if (
            allowDisable && player.trackSelectionParameters.disabledTrackTypes.contains(trackType)
        ) 0 else -1

        var trackCounter = 0
        for (group in player.currentTracks.groups) {
            if (group.type != trackType) continue
            for (i in 0 until group.length) {
                if (group.isTrackSupported(i)) {
                    trackCounter++
                    val format = group.getTrackFormat(i)
                    val readableLang = format.language?.let { lang ->
                        val display = Locale(lang).displayLanguage
                        if (display.isNotEmpty()) display.replaceFirstChar { it.uppercase() } else lang
                    }
                    val label = format.label ?: readableLang ?: "Track $trackCounter"
                    options.add(TrackOption(TrackDescriptor(group, i), label))
                    if (group.isTrackSelected(i) && activeIndex == -1) {
                        activeIndex = options.lastIndex
                    }
                }
            }
        }

        return TrackList(options = options, activeIndex = activeIndex)
    }

    fun applyTrackOption(player: ExoPlayer, trackType: Int, option: TrackOption) {
        try {
            val selectionBuilder = player.trackSelectionParameters.buildUpon()
            if (option.descriptor == null) {
                selectionBuilder.setTrackTypeDisabled(trackType, true)
            } else {
                selectionBuilder.setTrackTypeDisabled(trackType, false)
                selectionBuilder.clearOverridesOfType(trackType)
                selectionBuilder.setOverrideForType(
                    TrackSelectionOverride(
                        option.descriptor.group.mediaTrackGroup,
                        option.descriptor.trackIndex
                    )
                )
            }

            player.trackSelectionParameters = selectionBuilder.build()

            // Amlogic hardware decoders often panic when the audio format is swapped mid-stream.
            // A synchronous seekTo flushes the pipeline and allows a safe transition.
            if (trackType == C.TRACK_TYPE_AUDIO) {
                player.seekTo(player.currentPosition)
            }
        } catch (e: Exception) {
            Log.e(TAG, "Error applying track selection", e)
        }
    }
}
