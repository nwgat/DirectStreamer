package stream

import (
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"directstreamer/internal/config"
	"directstreamer/internal/media"
)

const (
	defaultThrottleBytesPerSec = 50_000_000
	streamCopyBufferSize       = 64 * 1024
)

// Handler serves media files and sidecars over HTTP with Range support and throttling.
type Handler struct {
	mediaDir    string
	urlPrefix   string
	scanner     *media.Scanner
	cfgStore    *config.Store
	bytesPerSec int
}

// NewHandler creates a streaming HTTP handler rooted at mediaDir under /stream/.
func NewHandler(mediaDir string, scanner *media.Scanner, cfgStore *config.Store) *Handler {
	return NewHandlerWithPrefix(mediaDir, "/stream/", scanner, cfgStore)
}

// NewHandlerWithPrefix creates a streaming HTTP handler rooted at mediaDir under urlPrefix.
func NewHandlerWithPrefix(mediaDir, urlPrefix string, scanner *media.Scanner, cfgStore *config.Store) *Handler {
	absRoot, err := filepath.Abs(mediaDir)
	if err != nil {
		absRoot = filepath.Clean(mediaDir)
	}
	return &Handler{
		mediaDir:    absRoot,
		urlPrefix:   urlPrefix,
		scanner:     scanner,
		cfgStore:    cfgStore,
		bytesPerSec: defaultThrottleBytesPerSec,
	}
}

// ServeHTTP handles <urlPrefix><relPath> requests.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Access-Control-Allow-Origin", "*")
	w.Header().Set("Access-Control-Allow-Headers", "Range, Content-Type")
	w.Header().Set("Access-Control-Expose-Headers", "Content-Range, Content-Length, Accept-Ranges")

	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusNoContent)
		return
	}

	reqPath := strings.TrimPrefix(r.URL.Path, h.urlPrefix)
	targetFile, ok := h.resolveSafePath(reqPath)
	if !ok {
		http.Error(w, "Invalid path", http.StatusBadRequest)
		return
	}

	file, err := os.Open(targetFile)
	if err != nil {
		http.Error(w, "File not found", http.StatusNotFound)
		return
	}
	defer file.Close()

	stat, err := file.Stat()
	if err != nil || stat.IsDir() {
		http.Error(w, "File not found", http.StatusNotFound)
		return
	}

	rangeHeader := r.Header.Get("Range")
	if !media.IsPosterFile(reqPath) && (rangeHeader == "" || strings.HasPrefix(rangeHeader, "bytes=0-")) {
		h.logPlaybackStart(reqPath, r.RemoteAddr)
	}
	if media.IsPosterFile(reqPath) {
		etag := fmt.Sprintf(`"%x-%x"`, stat.Size(), stat.ModTime().UnixNano())
		modTime := stat.ModTime().UTC().Truncate(time.Second)
		w.Header().Set("Cache-Control", "public, max-age=604800, immutable")
		w.Header().Set("ETag", etag)
		w.Header().Set("Last-Modified", modTime.Format(http.TimeFormat))
		if r.Method == http.MethodGet || r.Method == http.MethodHead {
			if match := r.Header.Get("If-None-Match"); match != "" && etagMatches(match, etag) {
				w.WriteHeader(http.StatusNotModified)
				return
			}
			if ims := r.Header.Get("If-Modified-Since"); ims != "" && r.Header.Get("If-None-Match") == "" {
				if t, parseErr := http.ParseTime(ims); parseErr == nil && !modTime.After(t) {
					w.WriteHeader(http.StatusNotModified)
					return
				}
			}
		}
	}

	w.Header().Set("Accept-Ranges", "bytes")
	w.Header().Set("Content-Type", ContentTypeForPath(reqPath))

	fileSize := stat.Size()
	start, end, isPartial, err := ParseRange(rangeHeader, fileSize)
	if err != nil {
		w.Header().Set("Content-Range", fmt.Sprintf("bytes */%d", fileSize))
		http.Error(w, "Range Not Satisfiable", http.StatusRequestedRangeNotSatisfiable)
		return
	}

	limit := end - start + 1
	if isPartial {
		w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, fileSize))
		w.Header().Set("Content-Length", strconv.FormatInt(limit, 10))
		w.WriteHeader(http.StatusPartialContent)
	} else {
		w.Header().Set("Content-Length", strconv.FormatInt(fileSize, 10))
		w.WriteHeader(http.StatusOK)
	}

	if r.Method == http.MethodHead {
		return
	}

	if _, err := file.Seek(start, io.SeekStart); err != nil {
		return
	}

	reader := io.LimitReader(file, limit)
	if media.IsSidecarFile(reqPath) {
		_, _ = io.Copy(w, reader)
		return
	}

	throttled := NewThrottledReader(reader, h.bytesPerSec)
	buf := make([]byte, streamCopyBufferSize)
	_, _ = io.CopyBuffer(w, throttled, buf)
}

func etagMatches(header, etag string) bool {
	for _, part := range strings.Split(header, ",") {
		candidate := strings.TrimSpace(part)
		if candidate == "*" || candidate == etag || strings.TrimPrefix(candidate, "W/") == etag {
			return true
		}
	}
	return false
}

func (h *Handler) resolveSafePath(reqPath string) (string, bool) {
	cleaned := filepath.Clean(reqPath)
	if cleaned == "." || cleaned == string(filepath.Separator) || strings.HasPrefix(cleaned, "..") {
		return "", false
	}
	fullPath := filepath.Join(h.mediaDir, cleaned)
	rel, err := filepath.Rel(h.mediaDir, fullPath)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", false
	}
	return fullPath, true
}

func (h *Handler) logPlaybackStart(reqPath, remoteAddr string) {
	hdrType, exists := h.scanner.HDRTypeFor(reqPath)
	if !exists {
		hdrType = "Scanning..."
	}

	cfg := h.cfgStore.Get()
	isProfile7 := strings.Contains(hdrType, "Profile 7")
	liveDv7To81 := isProfile7 && cfg.Dv7To81 == "yes"

	log.Printf("▶️ NOW PLAYING: %s | (%s)", reqPath, remoteAddr)
	if !media.IsSidecarFile(reqPath) {
		if liveDv7To81 {
			log.Printf("   [%s → ◗◖ Dolby Vision Profile 8.1 (libdovi real-time)]", hdrType)
		} else {
			log.Printf("   [%s]", hdrType)
		}
	}

	if isProfile7 {
		if liveDv7To81 {
			log.Printf("   ✨ [libdovi REAL-TIME] Profile 7 → 8.1 enabled on TV client (drops EL, rewrites RPU live).")
		} else if cfg.Fallback == "yes" {
			log.Printf("   ⚠️ [FALLBACK TRIGGERED] Dolby Vision Profile 7 detected. Instructing TV to fallback to HDR10.")
		}
	}
	if !media.IsSidecarFile(reqPath) && h.cfgStore.Get().EncAudio == "ondemand" {
		if _, ready, ok := h.scanner.EnqueueAudio(reqPath); ok && !ready {
			log.Printf("   🎵 [ON-DEMAND] Queued audio transcode for %s", reqPath)
		}
	}
}

// ContentTypeForPath returns the appropriate MIME type for a media or sidecar file.
func ContentTypeForPath(path string) string {
	lower := strings.ToLower(path)
	switch {
	case strings.HasSuffix(lower, ".srt"):
		return "application/x-subrip"
	case strings.HasSuffix(lower, ".ac3"):
		return "audio/ac3"
	case strings.HasSuffix(lower, ".eac3"):
		return "audio/eac3"
	case strings.HasSuffix(lower, ".flac"):
		return "audio/flac"
	case strings.HasSuffix(lower, ".mka"):
		return "audio/x-matroska"
	case strings.HasSuffix(lower, ".m4a"):
		return "audio/mp4"
	case strings.HasSuffix(lower, ".jpeg"), strings.HasSuffix(lower, ".jpg"):
		return "image/jpeg"
	case strings.HasSuffix(lower, ".png"):
		return "image/png"
	case strings.HasSuffix(lower, ".mp4"):
		return "video/mp4"
	default:
		return "video/x-matroska"
	}
}

// ParseRange parses an HTTP Range header against fileSize.
func ParseRange(rangeHeader string, fileSize int64) (start, end int64, isPartial bool, err error) {
	if fileSize <= 0 {
		return 0, -1, false, nil
	}
	if rangeHeader == "" {
		return 0, fileSize - 1, false, nil
	}
	if !strings.HasPrefix(rangeHeader, "bytes=") {
		return 0, 0, false, fmt.Errorf("unsupported range unit")
	}

	spec := strings.TrimPrefix(rangeHeader, "bytes=")
	if idx := strings.Index(spec, ","); idx != -1 {
		spec = spec[:idx]
	}
	parts := strings.SplitN(spec, "-", 2)
	if len(parts) != 2 {
		return 0, 0, false, fmt.Errorf("malformed range header")
	}

	start = 0
	end = fileSize - 1

	if parts[0] == "" {
		// Suffix range: bytes=-N
		suffixLen, parseErr := strconv.ParseInt(parts[1], 10, 64)
		if parseErr != nil || suffixLen <= 0 {
			return 0, 0, false, fmt.Errorf("invalid suffix range")
		}
		if suffixLen < fileSize {
			start = fileSize - suffixLen
		}
	} else {
		parsedStart, parseErr := strconv.ParseInt(parts[0], 10, 64)
		if parseErr != nil || parsedStart < 0 || parsedStart >= fileSize {
			return 0, 0, false, fmt.Errorf("start out of range")
		}
		start = parsedStart

		if parts[1] != "" {
			parsedEnd, parseErr := strconv.ParseInt(parts[1], 10, 64)
			if parseErr != nil || parsedEnd < start {
				return 0, 0, false, fmt.Errorf("end out of range")
			}
			if parsedEnd < fileSize {
				end = parsedEnd
			}
		}
	}

	return start, end, true, nil
}
