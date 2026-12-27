package media

import (
	"bytes"
	"context"
	"os/exec"
	"regexp"
	"strings"
	"time"
)

const ffprobeTimeout = 30 * time.Second

// ProbeResult holds container and video stream metadata extracted from a single ffprobe pass.
type ProbeResult struct {
	HDRType       string
	IMDbID        string
	PosterChecked bool
	HasMKVPoster  bool
}

var imdbIDPattern = regexp.MustCompile(`(?i)\b(tt\d{5,})\b`)

// ProbeMedia inspects the primary video stream and container tags with ffprobe.
func ProbeMedia(filePath string) ProbeResult {
	ctx, cancel := context.WithTimeout(context.Background(), ffprobeTimeout)
	defer cancel()

	cmd := exec.CommandContext(ctx, "ffprobe", "-v", "error", "-select_streams", "V:0", "-show_streams", "-show_format", filePath)
	var stdoutBuf bytes.Buffer
	cmd.Stdout = &stdoutBuf
	if err := cmd.Run(); err != nil {
		return ProbeResult{HDRType: "Scanning Error"}
	}
	res := ParseProbeOutput(stdoutBuf.String())
	if res.HDRType == "SDR" {
		if frameHDR := probeFirstFrameHDR(filePath); frameHDR != "" && frameHDR != "SDR" {
			res.HDRType = frameHDR
		}
	}
	return res
}

// probeFirstFrameHDR decodes the first video frame's color metadata and side data
// to detect HDR10/HLG/DV signaling that is present only in bitstream VUI/SEI.
func probeFirstFrameHDR(filePath string) string {
	ctx, cancel := context.WithTimeout(context.Background(), ffprobeTimeout)
	defer cancel()

	cmd := exec.CommandContext(
		ctx,
		"ffprobe",
		"-v", "error",
		"-select_streams", "V:0",
		"-read_intervals", "%+#1",
		"-show_frames",
		"-show_entries", "frame=color_transfer,color_primaries,color_space:frame_side_data",
		filePath,
	)
	var stdoutBuf bytes.Buffer
	cmd.Stdout = &stdoutBuf
	if err := cmd.Run(); err != nil {
		return ""
	}
	return ClassifyProbeOutput(stdoutBuf.String())
}

// DetectHDRType inspects the primary video stream with ffprobe and classifies its HDR format.
func DetectHDRType(filePath string) string {
	return ProbeMedia(filePath).HDRType
}

// ParseProbeOutput parses raw ffprobe output (containing stream and optional format sections)
// into HDR classification and an optional IMDb ID extracted from container/stream tags.
func ParseProbeOutput(raw string) ProbeResult {
	streamRaw := extractSection(raw, "[STREAM]", "[/STREAM]")
	if streamRaw == "" {
		streamRaw = raw
	}
	return ProbeResult{
		HDRType: ClassifyProbeOutput(streamRaw),
		IMDbID:  ExtractIMDbID(raw),
	}
}

// ExtractIMDbID scans ffprobe TAG: lines for an IMDb title identifier (tt<digits>).
// Format-level tags and tags whose key mentions "imdb" take precedence.
func ExtractIMDbID(raw string) string {
	var (
		formatIMDb string
		formatAny  string
		streamIMDb string
		streamAny  string
	)

	section := "format"
	for _, line := range strings.Split(raw, "\n") {
		trimmed := strings.TrimSpace(line)
		switch trimmed {
		case "[STREAM]":
			section = "stream"
			continue
		case "[/STREAM]":
			section = ""
			continue
		case "[FORMAT]":
			section = "format"
			continue
		case "[/FORMAT]":
			section = ""
			continue
		}

		if len(trimmed) < 4 || !strings.EqualFold(trimmed[:4], "TAG:") {
			continue
		}
		rest := trimmed[4:]
		eqIdx := strings.IndexByte(rest, '=')
		if eqIdx <= 0 {
			continue
		}
		key := strings.ToLower(strings.TrimSpace(rest[:eqIdx]))
		val := rest[eqIdx+1:]

		match := imdbIDPattern.FindStringSubmatch(val)
		if len(match) < 2 {
			continue
		}
		id := strings.ToLower(match[1])
		isIMDbKey := strings.Contains(key, "imdb")

		if section == "stream" {
			if isIMDbKey && streamIMDb == "" {
				streamIMDb = id
			} else if streamAny == "" {
				streamAny = id
			}
		} else {
			if isIMDbKey && formatIMDb == "" {
				formatIMDb = id
			} else if formatAny == "" {
				formatAny = id
			}
		}
	}

	for _, candidate := range []string{formatIMDb, formatAny, streamIMDb, streamAny} {
		if candidate != "" {
			return candidate
		}
	}
	return ""
}

func extractSection(raw, startMarker, endMarker string) string {
	start := strings.Index(raw, startMarker)
	if start == -1 {
		return ""
	}
	sub := raw[start+len(startMarker):]
	if end := strings.Index(sub, endMarker); end != -1 {
		return sub[:end]
	}
	return sub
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
		strings.Contains(probeOutput, "st2084") ||
		strings.Contains(probeOutput, "arib-std-b67") ||
		strings.Contains(probeOutput, "bt2020") ||
		strings.Contains(probeOutput, "smpte2094") ||
		strings.Contains(probeOutput, "mastering display metadata") ||
		strings.Contains(probeOutput, "content light level metadata") ||
		strings.Contains(probeOutput, "hdr dynamic metadata") {
		return "HDR10 / HLG"
	}

	return "SDR"
}
