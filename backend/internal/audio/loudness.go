package audio

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
)

// LoudnessInfo stores EBU R128 integrated loudness (LUFS) and peak level (dBFS) for a media file.
type LoudnessInfo struct {
	LUFS float64 `json:"lufs"`
	Peak float64 `json:"peak"`
}

// LoudnessKey returns a deterministic cache key for a media file.
func LoudnessKey(cleanPath string, size int64, modTimeUnix int64) string {
	return fmt.Sprintf("%s|%d|%d", cleanPath, size, modTimeUnix)
}

// LoudnessCache persists EBU R128 loudness measurements keyed by file path, size, and mtime.
type LoudnessCache struct {
	path    string
	mu      sync.RWMutex
	entries map[string]LoudnessInfo
}

// NewLoudnessCache creates a LoudnessCache backed by path (if non-empty) and loads existing entries.
func NewLoudnessCache(path string) *LoudnessCache {
	c := &LoudnessCache{
		path:    path,
		entries: make(map[string]LoudnessInfo),
	}
	c.load()
	return c
}

func (c *LoudnessCache) load() {
	if c.path == "" {
		return
	}
	data, err := os.ReadFile(c.path)
	if err != nil {
		return
	}
	var loaded map[string]LoudnessInfo
	if err := json.Unmarshal(data, &loaded); err != nil {
		log.Printf("⚠️ Could not parse loudness cache %s: %v", c.path, err)
		return
	}
	if loaded != nil {
		c.entries = loaded
	}
}

func (c *LoudnessCache) saveLocked() {
	if c.path == "" {
		return
	}
	data, err := json.MarshalIndent(c.entries, "", "  ")
	if err != nil {
		return
	}
	dir := filepath.Dir(c.path)
	if dir != "" && dir != "." {
		_ = os.MkdirAll(dir, 0755)
	}
	tmpPath := c.path + ".tmp"
	if err := os.WriteFile(tmpPath, data, 0644); err != nil {
		return
	}
	_ = os.Rename(tmpPath, c.path)
}

// Get returns cached loudness metadata for the given media file if available.
func (c *LoudnessCache) Get(cleanPath string, size int64, modTimeUnix int64) (LoudnessInfo, bool) {
	if c == nil {
		return LoudnessInfo{}, false
	}
	key := LoudnessKey(cleanPath, size, modTimeUnix)
	c.mu.RLock()
	info, ok := c.entries[key]
	c.mu.RUnlock()
	return info, ok
}

// Set stores loudness metadata for the given media file and persists it to disk.
func (c *LoudnessCache) Set(cleanPath string, size int64, modTimeUnix int64, info LoudnessInfo) {
	if c == nil {
		return
	}
	key := LoudnessKey(cleanPath, size, modTimeUnix)
	c.mu.Lock()
	c.entries[key] = info
	c.saveLocked()
	c.mu.Unlock()
}

// ParseEBUR128Summary extracts Integrated Loudness (I) and Peak (Sample or True peak)
// from ffmpeg ebur128 filter stderr output.
func ParseEBUR128Summary(stderr string) (LoudnessInfo, bool) {
	section := stderr
	if idx := strings.LastIndex(stderr, "Summary:"); idx >= 0 {
		section = stderr[idx:]
	}

	var lufs float64
	var peak float64
	hasLUFS := false
	hasPeak := false

	for _, rawLine := range strings.Split(section, "\n") {
		line := strings.TrimSpace(rawLine)
		if strings.HasPrefix(line, "I:") && strings.HasSuffix(line, "LUFS") {
			fields := strings.Fields(line)
			if len(fields) >= 2 {
				if v, err := strconv.ParseFloat(fields[1], 64); err == nil && !math.IsNaN(v) && !math.IsInf(v, 0) && v > -70.0 && v <= 10.0 {
					lufs = v
					hasLUFS = true
				}
			}
		} else if strings.HasPrefix(line, "Peak:") && strings.HasSuffix(line, "dBFS") {
			fields := strings.Fields(line)
			if len(fields) >= 2 {
				if v, err := strconv.ParseFloat(fields[1], 64); err == nil && !math.IsNaN(v) && !math.IsInf(v, 0) && v > -120.0 && v <= 20.0 {
					peak = v
					hasPeak = true
				}
			}
		}
	}

	if !hasLUFS {
		return LoudnessInfo{}, false
	}
	if !hasPeak {
		peak = 0.0
	}
	return LoudnessInfo{
		LUFS: math.Round(lufs*10) / 10,
		Peak: math.Round(peak*10) / 10,
	}, true
}

// BuildAnalyzeLoudnessArgs builds ffmpeg arguments to measure EBU R128 loudness and sample peak
// without re-encoding audio.
func BuildAnalyzeLoudnessArgs(inputPath string) []string {
	return []string{
		"-hide_banner",
		"-nostats",
		"-v", "info",
		"-i", inputPath,
		"-map", "0:a:0",
		"-vn", "-sn", "-dn",
		"-af", "ebur128=peak=sample:framelog=quiet",
		"-f", "null", "-",
	}
}

// AnalyzeLoudness runs ffmpeg's ebur128 filter on inputPath and returns integrated LUFS and peak dBFS.
func AnalyzeLoudness(ctx context.Context, inputPath string) (LoudnessInfo, error) {
	cmd := lowPriorityCmd(ctx, "ffmpeg", BuildAnalyzeLoudnessArgs(inputPath)...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return LoudnessInfo{}, fmt.Errorf("ffmpeg ebur128 failed: %w: %s", err, tailLines(stderr.String(), 6))
	}
	info, ok := ParseEBUR128Summary(stderr.String())
	if !ok {
		return LoudnessInfo{}, fmt.Errorf("could not parse ebur128 summary from ffmpeg output")
	}
	return info, nil
}

func tailLines(s string, maxLines int) string {
	trimmed := strings.TrimSpace(s)
	if trimmed == "" {
		return ""
	}
	lines := strings.Split(trimmed, "\n")
	if len(lines) > maxLines {
		lines = lines[len(lines)-maxLines:]
	}
	return strings.TrimSpace(strings.Join(lines, "\n"))
}
