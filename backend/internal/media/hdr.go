package media

import (
	"bytes"
	"os/exec"
	"strings"
)

// DetectHDRType inspects the primary video stream with ffprobe and classifies its HDR format.
func DetectHDRType(filePath string) string {
	cmd := exec.Command("ffprobe", "-v", "error", "-select_streams", "v:0", "-show_streams", filePath)
	var stdoutBuf bytes.Buffer
	cmd.Stdout = &stdoutBuf
	if err := cmd.Run(); err != nil {
		return "Scanning Error"
	}
	return ClassifyProbeOutput(stdoutBuf.String())
}

// ClassifyProbeOutput parses raw ffprobe stream output into a human-readable HDR label.
func ClassifyProbeOutput(raw string) string {
	probeOutput := strings.ToLower(raw)

	if strings.Contains(probeOutput, "dovi") ||
		strings.Contains(probeOutput, "dv_version") ||
		strings.Contains(probeOutput, "dvhe") ||
		strings.Contains(probeOutput, "dvh1") ||
		strings.Contains(probeOutput, "dvc1") {
		profileVersion := ""
		profiles := []string{"5", "7", "8", "4", "9"}
		for _, p := range profiles {
			if strings.Contains(probeOutput, "dv_profile="+p) {
				profileVersion = " Profile " + p
				break
			}
		}
		if profileVersion == "" {
			for _, p := range profiles {
				if strings.Contains(probeOutput, "profile: "+p) ||
					strings.Contains(probeOutput, "profile="+p) {
					profileVersion = " Profile " + p
					break
				}
			}
		}
		return "◗◖ Dolby Vision" + profileVersion
	}

	if strings.Contains(probeOutput, "smpte2084") ||
		strings.Contains(probeOutput, "arib-std-b67") ||
		strings.Contains(probeOutput, "bt2020") ||
		strings.Contains(probeOutput, "smpte2094") {
		return "HDR10 / HLG"
	}

	return "SDR"
}
