package media

import (
	"bytes"
	"log"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
)

// ProbeResult holds container and video stream metadata extracted from a single ffprobe pass.
type ProbeResult struct {
	HDRType string
	IMDbID  string
	TagKeys []string
}

var (
	imdbIDPattern        = regexp.MustCompile(`(?i)(?:^|[^a-z0-9])(tt\d{5,})(?:$|[^0-9])`)
	imdbDigitsOnlyRegexp = regexp.MustCompile(`^\d{5,10}$`)
)

// ProbeMedia inspects the primary video stream and container tags with ffprobe.
func ProbeMedia(filePath string) ProbeResult {
	cmd := exec.Command("ffprobe", "-v", "error", "-select_streams", "v:0", "-show_streams", "-show_format", filePath)
	var stdoutBuf, stderrBuf bytes.Buffer
	cmd.Stdout = &stdoutBuf
	cmd.Stderr = &stderrBuf
	if err := cmd.Run(); err != nil {
		errMsg := strings.TrimSpace(stderrBuf.String())
		if errMsg != "" {
			log.Printf("⚠️ ffprobe failed for %s: %v (%s)", filepath.Base(filePath), err, errMsg)
		} else {
			log.Printf("⚠️ ffprobe failed for %s: %v", filepath.Base(filePath), err)
		}
		return ProbeResult{HDRType: "Scanning Error"}
	}
	return ParseProbeOutput(stdoutBuf.String())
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
	imdbID, tagKeys := extractIMDbAndTagKeys(raw)
	return ProbeResult{
		HDRType: ClassifyProbeOutput(streamRaw),
		IMDbID:  imdbID,
		TagKeys: tagKeys,
	}
}

// ExtractIMDbID scans ffprobe TAG: lines for an IMDb title identifier (tt<digits>).
// Format-level tags and tags whose key mentions "imdb" take precedence.
func ExtractIMDbID(raw string) string {
	id, _ := extractIMDbAndTagKeys(raw)
	return id
}

func extractIMDbAndTagKeys(raw string) (string, []string) {
	var (
		formatIMDb string
		formatAny  string
		streamIMDb string
		streamAny  string
		tagKeys    []string
	)
	seenKeys := make(map[string]struct{})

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
		rawKey := strings.TrimSpace(rest[:eqIdx])
		key := strings.ToLower(rawKey)
		val := strings.TrimSpace(rest[eqIdx+1:])

		if _, seen := seenKeys[key]; !seen {
			seenKeys[key] = struct{}{}
			tagKeys = append(tagKeys, rawKey)
		}

		isIMDbKey := strings.Contains(key, "imdb")
		var id string
		if match := imdbIDPattern.FindStringSubmatch(val); len(match) >= 2 {
			id = strings.ToLower(match[1])
		} else if isIMDbKey && imdbDigitsOnlyRegexp.MatchString(val) {
			id = "tt" + val
		}
		if id == "" {
			continue
		}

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
			return candidate, tagKeys
		}
	}
	return "", tagKeys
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
		strings.Contains(probeOutput, "arib-std-b67") ||
		strings.Contains(probeOutput, "bt2020") ||
		strings.Contains(probeOutput, "smpte2094") {
		return "HDR10 / HLG"
	}

	return "SDR"
}
