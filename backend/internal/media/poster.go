package media

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
)

// EmbeddedPoster describes an image attachment found inside an MKV container.
type EmbeddedPoster struct {
	StreamIndex int
	MimeType    string
	Ext         string
}

type ffprobeStreamsOutput struct {
	Streams []struct {
		Index int               `json:"index"`
		Tags  map[string]string `json:"tags"`
	} `json:"streams"`
}

// FindEmbeddedPoster inspects MKV attachment streams with ffprobe and returns
// the best matching embedded poster image, if any.
func FindEmbeddedPoster(filePath string) (EmbeddedPoster, bool) {
	ctx, cancel := context.WithTimeout(context.Background(), ffprobeTimeout)
	defer cancel()

	cmd := exec.CommandContext(
		ctx,
		"ffprobe",
		"-v", "error",
		"-select_streams", "t",
		"-show_entries", "stream=index:stream_tags=filename,mimetype",
		"-of", "json",
		filePath,
	)
	var stdoutBuf bytes.Buffer
	cmd.Stdout = &stdoutBuf
	if err := cmd.Run(); err != nil {
		return EmbeddedPoster{}, false
	}
	return ParseEmbeddedPosterJSON(stdoutBuf.Bytes())
}

// ParseEmbeddedPosterJSON selects the best poster/cover image attachment from
// ffprobe JSON stream output.
func ParseEmbeddedPosterJSON(data []byte) (EmbeddedPoster, bool) {
	var parsed ffprobeStreamsOutput
	if err := json.Unmarshal(data, &parsed); err != nil {
		return EmbeddedPoster{}, false
	}

	var best EmbeddedPoster
	bestRank := -1

	for _, st := range parsed.Streams {
		var filename, mimetype string
		for k, v := range st.Tags {
			switch strings.ToLower(k) {
			case "filename":
				filename = strings.TrimSpace(v)
			case "mimetype":
				mimetype = strings.ToLower(strings.TrimSpace(v))
			}
		}

		canonicalMime, canonicalExt, ok := classifyImageAttachment(filename, mimetype)
		if !ok {
			continue
		}

		rank := posterFilenameRank(filename)
		if bestRank == -1 || rank > bestRank {
			bestRank = rank
			best = EmbeddedPoster{
				StreamIndex: st.Index,
				MimeType:    canonicalMime,
				Ext:         canonicalExt,
			}
		}
	}

	if bestRank == -1 {
		return EmbeddedPoster{}, false
	}
	return best, true
}

func classifyImageAttachment(filename, mimetype string) (mime, ext string, ok bool) {
	switch mimetype {
	case "image/jpeg", "image/jpg":
		return "image/jpeg", ".jpg", true
	case "image/png":
		return "image/png", ".png", true
	}

	switch strings.ToLower(filepath.Ext(filename)) {
	case ".jpg", ".jpeg":
		return "image/jpeg", ".jpg", true
	case ".png":
		return "image/png", ".png", true
	}
	return "", "", false
}

func posterFilenameRank(filename string) int {
	lower := strings.ToLower(filepath.Base(filename))
	stem := strings.TrimSuffix(lower, filepath.Ext(lower))

	switch stem {
	case "cover", "poster", "folder", "front":
		return 3
	}
	if strings.Contains(stem, "land") || strings.Contains(stem, "backdrop") ||
		strings.Contains(stem, "fanart") || strings.Contains(stem, "banner") ||
		strings.Contains(stem, "small_cover") || strings.Contains(stem, "small_poster") {
		return 0
	}
	if strings.Contains(stem, "cover") || strings.Contains(stem, "poster") {
		return 2
	}
	return 1
}

// ExtractEmbeddedPoster dumps an attachment stream from filePath into outPath using ffmpeg.
func ExtractEmbeddedPoster(filePath string, streamIndex int, outPath string) error {
	ctx, cancel := context.WithTimeout(context.Background(), ffprobeTimeout)
	defer cancel()

	// -dump_attachment is an input option and causes ffmpeg to exit non-zero when no
	// output muxer is specified, so validate success by checking the written file.
	spec := fmt.Sprintf("-dump_attachment:%s", strconv.Itoa(streamIndex))
	cmd := exec.CommandContext(ctx, "ffmpeg", "-v", "error", "-y", spec, outPath, "-i", filePath)
	err := cmd.Run()

	info, statErr := os.Stat(outPath)
	if statErr == nil && info.Size() > 0 {
		return nil
	}
	if err != nil {
		return fmt.Errorf("ffmpeg dump_attachment failed: %w", err)
	}
	return fmt.Errorf("attachment stream %d produced empty output", streamIndex)
}
