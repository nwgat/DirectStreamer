package media

import (
	"context"
	"encoding/json"
	"log"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"directstreamer/internal/audio"
	"directstreamer/internal/config"
	"github.com/fsnotify/fsnotify"
)

// FileItem represents a playable media file and its optional sidecar tracks.
type FileItem struct {
	Name        string    `json:"name"`
	URL         string    `json:"url"`
	SubtitleURL string    `json:"subtitle_url,omitempty"`
	AudioURL    string    `json:"audio_url,omitempty"`
	PosterURL   string    `json:"poster_url,omitempty"`
	Type        string    `json:"type"`
	HDRType     string    `json:"hdr_type"`
	ModTime     time.Time `json:"-"`
}

// ExternalAudioExtensions lists supported sidecar audio suffixes in priority order.
// Compound extensions (e.g. .eac3.mka) must be checked before single extensions.
var ExternalAudioExtensions = []string{
	".eac3.mka",
	".ac3.mka",
	".flac.mka",
	".ac3",
	".eac3",
	".flac",
	".mka",
	".m4a",
}

// PosterExtensions lists supported sidecar poster image suffixes in priority order.
var PosterExtensions = []string{
	".jpeg",
	".jpg",
	".png",
}

var posterLookupExtensions = []string{
	".jpeg",
	".jpg",
	".png",
	".JPEG",
	".JPG",
	".PNG",
}

// SidecarExtensions lists all non-video sidecar file suffixes (subtitles, external audio, and posters).
var SidecarExtensions = append(append([]string{".srt"}, ExternalAudioExtensions...), PosterExtensions...)

// IsPosterFile reports whether path ends with a recognized poster image extension.
func IsPosterFile(path string) bool {
	lower := strings.ToLower(path)
	for _, ext := range PosterExtensions {
		if strings.HasSuffix(lower, ext) {
			return true
		}
	}
	return false
}

// IsSidecarFile reports whether path ends with a recognized subtitle, external audio, or poster extension.
func IsSidecarFile(path string) bool {
	lower := strings.ToLower(path)
	for _, ext := range SidecarExtensions {
		if strings.HasSuffix(lower, ext) {
			return true
		}
	}
	return false
}

// IsFolderHidden reports whether folderName matches any entry in the comma-separated hiddenList.
func IsFolderHidden(folderName, hiddenList string) bool {
	if hiddenList == "" {
		return false
	}
	for _, entry := range strings.Split(hiddenList, ",") {
		entry = strings.TrimSpace(entry)
		if entry != "" && strings.EqualFold(folderName, entry) {
			return true
		}
	}
	return false
}

// Scanner indexes a media directory, caches HDR metadata, and watches for filesystem changes.
type Scanner struct {
	mediaDir    string
	hostIP      string
	hostPort    string
	cfgStore    *config.Store
	transcoder  *audio.Transcoder
	probeFunc   func(string) string
	debounceDur time.Duration

	cacheMu     sync.RWMutex
	cachedJSON  []byte
	hdrCache    map[string]string
	rebuildMu   sync.Mutex
	rebuildTime *time.Timer
}

// NewScanner constructs a Scanner for mediaDir.
func NewScanner(mediaDir, hostIP, hostPort string, cfgStore *config.Store) *Scanner {
	return &Scanner{
		mediaDir:    mediaDir,
		hostIP:      hostIP,
		hostPort:    hostPort,
		cfgStore:    cfgStore,
		probeFunc:   DetectHDRType,
		debounceDur: 2 * time.Second,
		hdrCache:    make(map[string]string),
	}
}

// SetTranscoder attaches an audio.Transcoder used when enc_audio is enabled.
func (s *Scanner) SetTranscoder(t *audio.Transcoder) {
	s.transcoder = t
}

// SetProbeFunc overrides the HDR probing function (useful for tests).
func (s *Scanner) SetProbeFunc(fn func(string) string) {
	s.probeFunc = fn
}

// CachedFilesJSON returns the latest serialized JSON list of media files.
func (s *Scanner) CachedFilesJSON() []byte {
	s.cacheMu.RLock()
	defer s.cacheMu.RUnlock()
	if len(s.cachedJSON) == 0 {
		return []byte("[]")
	}
	out := make([]byte, len(s.cachedJSON))
	copy(out, s.cachedJSON)
	return out
}

// HDRTypeFor returns the cached HDR label for a clean relative path, if known.
func (s *Scanner) HDRTypeFor(relPath string) (string, bool) {
	s.cacheMu.RLock()
	defer s.cacheMu.RUnlock()
	hdr, ok := s.hdrCache[relPath]
	return hdr, ok
}

// TriggerRebuild schedules a debounced rescan of the media directory.
func (s *Scanner) TriggerRebuild() {
	s.rebuildMu.Lock()
	defer s.rebuildMu.Unlock()
	if s.rebuildTime != nil {
		s.rebuildTime.Stop()
	}
	s.rebuildTime = time.AfterFunc(s.debounceDur, func() {
		s.BuildFileList()
	})
}

// BuildFileList walks mediaDir, detects sidecars and HDR metadata, and refreshes the cache.
func (s *Scanner) BuildFileList() {
	var files []FileItem
	localHDR := make(map[string]string)
	cfg := s.cfgStore.Get()
	hideFolders := cfg.HideFolders

	err := filepath.Walk(s.mediaDir, func(path string, info os.FileInfo, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}

		if info.IsDir() && path != s.mediaDir {
			if IsFolderHidden(info.Name(), hideFolders) {
				return filepath.SkipDir
			}
			return nil
		}

		if info.IsDir() {
			return nil
		}

		ext := strings.ToLower(filepath.Ext(info.Name()))
		if ext != ".mkv" && ext != ".mp4" {
			return nil
		}

		relPath, err := filepath.Rel(s.mediaDir, path)
		if err != nil {
			return nil
		}
		cleanPath := filepath.ToSlash(relPath)
		streamURL := s.buildStreamURL(cleanPath)

		basePathNoExt := strings.TrimSuffix(path, filepath.Ext(path))
		subURL := s.findSidecarURL(relPath, basePathNoExt, []string{".srt"})
		audioURL := s.findSidecarURL(relPath, basePathNoExt, ExternalAudioExtensions)
		posterURL := s.findSidecarURL(relPath, basePathNoExt, posterLookupExtensions)

		if audioURL == "" && cfg.EncAudio == "yes" && s.transcoder != nil {
			if cacheName, ready := s.transcoder.Lookup(cleanPath, info, cfg); ready {
				audioURL = s.buildAudioCacheURL(cacheName)
			} else {
				s.transcoder.Enqueue(path, cleanPath, info, cfg)
			}
		}

		hdr := s.resolveHDR(cleanPath, path)
		localHDR[cleanPath] = hdr

		files = append(files, FileItem{
			Name:        info.Name(),
			URL:         streamURL,
			SubtitleURL: subURL,
			AudioURL:    audioURL,
			PosterURL:   posterURL,
			Type:        "video",
			HDRType:     hdr,
			ModTime:     info.ModTime(),
		})
		return nil
	})

	if err != nil {
		log.Printf("❌ Error scanning media directory: %v", err)
		return
	}

	sort.Slice(files, func(i, j int) bool {
		return files[i].ModTime.After(files[j].ModTime)
	})

	jsonBytes, err := json.Marshal(files)
	if err != nil {
		log.Printf("❌ Error marshaling file list: %v", err)
		return
	}

	s.cacheMu.Lock()
	s.cachedJSON = jsonBytes
	s.hdrCache = localHDR
	s.cacheMu.Unlock()

	log.Println("✅ File list updated successfully.")
}

func (s *Scanner) buildStreamURL(cleanPath string) string {
	u := url.URL{
		Scheme: "http",
		Host:   s.hostIP + ":" + s.hostPort,
		Path:   "/stream/" + cleanPath,
	}
	return u.String()
}

func (s *Scanner) buildAudioCacheURL(fileName string) string {
	u := url.URL{
		Scheme: "http",
		Host:   s.hostIP + ":" + s.hostPort,
		Path:   "/audio-cache/" + fileName,
	}
	return u.String()
}

func (s *Scanner) findSidecarURL(relPath, basePathNoExt string, extensions []string) string {
	dir := filepath.Dir(relPath)
	for _, ext := range extensions {
		candidate := basePathNoExt + ext
		if _, err := os.Stat(candidate); err == nil {
			clean := filepath.ToSlash(filepath.Join(dir, filepath.Base(candidate)))
			return s.buildStreamURL(clean)
		}
	}
	return ""
}

func (s *Scanner) resolveHDR(cleanPath, fullPath string) string {
	s.cacheMu.RLock()
	existing, exists := s.hdrCache[cleanPath]
	s.cacheMu.RUnlock()

	if exists && existing != "Scanning Error" {
		return existing
	}
	return s.probeFunc(fullPath)
}

// Watch performs an initial scan and monitors mediaDir for changes until ctx is canceled.
func (s *Scanner) Watch(ctx context.Context) {
	s.BuildFileList()

	watcher, err := fsnotify.NewWatcher()
	if err != nil {
		log.Printf("⚠️ fsnotify unavailable (%v), falling back to 5-minute polling", err)
		ticker := time.NewTicker(5 * time.Minute)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				s.BuildFileList()
			}
		}
	}
	defer watcher.Close()

	addDirs := func(root string) {
		hideFolders := s.cfgStore.Get().HideFolders
		_ = filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
			if err != nil || info == nil || !info.IsDir() {
				return nil
			}
			if path != root && IsFolderHidden(info.Name(), hideFolders) {
				return filepath.SkipDir
			}
			_ = watcher.Add(path)
			return nil
		})
	}
	addDirs(s.mediaDir)

	for {
		select {
		case <-ctx.Done():
			return
		case event, ok := <-watcher.Events:
			if !ok {
				return
			}
			if event.Has(fsnotify.Create) || event.Has(fsnotify.Remove) ||
				event.Has(fsnotify.Rename) || event.Has(fsnotify.Write) {
				if info, err := os.Stat(event.Name); err == nil && info.IsDir() {
					if !IsFolderHidden(info.Name(), s.cfgStore.Get().HideFolders) {
						addDirs(event.Name)
					}
				}
				s.TriggerRebuild()
			}
		case <-watcher.Errors:
		}
	}
}
