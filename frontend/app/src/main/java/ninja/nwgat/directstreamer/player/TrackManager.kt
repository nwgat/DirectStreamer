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

    private data class TrackDescriptor(val group: Tracks.Group, val trackIndex: Int)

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

    fun selectExternalAudio(player: ExoPlayer): Boolean {
        val lastAudioGroup = player.currentTracks.groups
            .lastOrNull { it.type == C.TRACK_TYPE_AUDIO }
            ?: return false

        player.trackSelectionParameters = player.trackSelectionParameters.buildUpon()
            .setTrackTypeDisabled(C.TRACK_TYPE_AUDIO, false)
            .clearOverridesOfType(C.TRACK_TYPE_AUDIO)
            .setOverrideForType(TrackSelectionOverride(lastAudioGroup.mediaTrackGroup, 0))
            .build()

        // Initial flush for MergingMediaSource
        player.seekTo(player.currentPosition)
        Log.i(TAG, "Loaded: External Audio Track")
        return true
    }

    fun cycleTracks(player: ExoPlayer?, trackType: Int, allowDisable: Boolean): String {
        val activePlayer = player ?: return "Player not ready"
        return try {
            val availableOptions = mutableListOf<TrackDescriptor?>()
            if (allowDisable) availableOptions.add(null)

            var activeSelectionIndex = if (
                allowDisable && activePlayer.trackSelectionParameters.disabledTrackTypes.contains(trackType)
            ) 0 else -1

            for (group in activePlayer.currentTracks.groups) {
                if (group.type != trackType) continue
                for (i in 0 until group.length) {
                    if (group.isTrackSupported(i)) {
                        availableOptions.add(TrackDescriptor(group, i))
                        if (group.isTrackSelected(i) && activeSelectionIndex == -1) {
                            activeSelectionIndex = availableOptions.lastIndex
                        }
                    }
                }
            }

            if (availableOptions.isEmpty()) return "None available"

            val nextIndex = if (activeSelectionIndex == -1) 0 else (activeSelectionIndex + 1) % availableOptions.size
            val chosenTrack = availableOptions[nextIndex]
            val selectionBuilder = activePlayer.trackSelectionParameters.buildUpon()

            val trackName = if (chosenTrack == null) {
                selectionBuilder.setTrackTypeDisabled(trackType, true)
                "Off"
            } else {
                selectionBuilder.setTrackTypeDisabled(trackType, false)
                selectionBuilder.clearOverridesOfType(trackType)
                selectionBuilder.setOverrideForType(
                    TrackSelectionOverride(chosenTrack.group.mediaTrackGroup, chosenTrack.trackIndex)
                )

                val format = chosenTrack.group.getTrackFormat(chosenTrack.trackIndex)
                val readableLang = format.language?.let { lang ->
                    val display = Locale(lang).displayLanguage
                    if (display.isNotEmpty()) display.replaceFirstChar { it.uppercase() } else lang
                }
                format.label ?: readableLang ?: "Track ${chosenTrack.trackIndex + 1}"
            }

            activePlayer.trackSelectionParameters = selectionBuilder.build()

            // Amlogic hardware decoders often panic when the audio format is swapped mid-stream.
            // A synchronous seekTo flushes the pipeline and allows a safe transition.
            if (trackType == C.TRACK_TYPE_AUDIO) {
                activePlayer.seekTo(activePlayer.currentPosition)
            }

            trackName
        } catch (e: Exception) {
            Log.e(TAG, "Error cycling tracks", e)
            "Cycle Error: ${e.message}"
        }
    }
}
