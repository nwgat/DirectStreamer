package media

import (
	"context"
	"encoding/json"
	"log"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"directstreamer/internal/audio"
	"directstreamer/internal/config"
	"github.com/fsnotify/fsnotify"
)

// FileItem represents a playable media file and its optional sidecar tracks.
type FileItem struct {
	Name         string    `json:"name"`
	Path         string    `json:"path,omitempty"`
	Title        string    `json:"title,omitempty"`
	IMDbID       string    `json:"imdb_id,omitempty"`
	URL          string    `json:"url"`
	SubtitleURL  string    `json:"subtitle_url,omitempty"`
	AudioURL     string    `json:"audio_url,omitempty"`
	AudioLUFS    *float64  `json:"audio_lufs,omitempty"`
	AudioPeak    *float64  `json:"audio_peak,omitempty"`
	PosterURL    string    `json:"poster_url,omitempty"`
	CustomPoster bool      `json:"custom_poster,omitempty"`
	Type         string    `json:"type"`
	HDRType      string    `json:"hdr_type"`
	ModTime      time.Time `json:"-"`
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

// Scanner indexes a media directory, caches probe metadata, and watches for filesystem changes.
type Scanner struct {
	mediaDir        string
	hostIP          string
	hostPort        string
	cfgStore        *config.Store
	transcoder      *audio.Transcoder
	metadataStore   *MetadataStore
	probeFunc       func(string) ProbeResult
	posterProbeFunc func(string) (EmbeddedPoster, bool)
	titleLookup     func(context.Context, string) string
	debounceDur     time.Duration

	cacheMu     sync.RWMutex
	cachedJSON  []byte
	cachedItems []FileItem
	probeCache  map[string]ProbeResult
	scanMu      sync.Mutex
	rebuildMu   sync.Mutex
	rebuildTime *time.Timer
}

// NewScanner constructs a Scanner for mediaDir.
func NewScanner(mediaDir, hostIP, hostPort string, cfgStore *config.Store) *Scanner {
	resolver := NewTitleResolver("")
	return &Scanner{
		mediaDir:        mediaDir,
		hostIP:          hostIP,
		hostPort:        hostPort,
		cfgStore:        cfgStore,
		probeFunc:       ProbeMedia,
		posterProbeFunc: FindEmbeddedPoster,
		titleLookup:     resolver.Resolve,
		debounceDur:     2 * time.Second,
		probeCache:      make(map[string]ProbeResult),
	}
}

// SetTranscoder attaches an audio.Transcoder used when enc_audio is enabled.
func (s *Scanner) SetTranscoder(t *audio.Transcoder) {
	s.transcoder = t
}

// SetMetadataStore attaches a MetadataStore for per-file title, IMDb ID, and custom poster overrides.
func (s *Scanner) SetMetadataStore(m *MetadataStore) {
	s.metadataStore = m
}

// ResolveMediaPath validates that relPath refers to an existing .mkv or .mp4 file inside mediaDir.
func (s *Scanner) ResolveMediaPath(relPath string) (cleanPath string, fullPath string, ok bool) {
	cleaned := filepath.Clean(filepath.FromSlash(strings.TrimPrefix(strings.TrimSpace(relPath), "/")))
	if cleaned == "." || cleaned == string(filepath.Separator) || strings.HasPrefix(cleaned, "..") {
		return "", "", false
	}
	full := filepath.Join(s.mediaDir, cleaned)
	rel, err := filepath.Rel(s.mediaDir, full)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", "", false
	}
	info, err := os.Stat(full)
	if err != nil || info.IsDir() {
		return "", "", false
	}
	ext := strings.ToLower(filepath.Ext(info.Name()))
	if ext != ".mkv" && ext != ".mp4" {
		return "", "", false
	}
	return filepath.ToSlash(rel), full, true
}

// FileByPath returns the latest cached FileItem matching cleanPath, if present.
func (s *Scanner) FileByPath(cleanPath string) (FileItem, bool) {
	s.cacheMu.RLock()
	defer s.cacheMu.RUnlock()
	for _, item := range s.cachedItems {
		if item.Path == cleanPath {
			return item, true
		}
	}
	return FileItem{}, false
}

// EnqueueAudio checks cache or schedules a single media file for audio transcoding.
// It returns (audioURL, ready, ok). ok is false if transcoding is unavailable or the file is invalid.
func (s *Scanner) EnqueueAudio(relPath string) (string, bool, bool) {
	if s.transcoder == nil {
		return "", false, false
	}
	cleaned := filepath.Clean(relPath)
	if cleaned == "." || cleaned == string(filepath.Separator) || strings.HasPrefix(cleaned, "..") {
		return "", false, false
	}
	fullPath := filepath.Join(s.mediaDir, cleaned)
	rel, err := filepath.Rel(s.mediaDir, fullPath)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", false, false
	}
	info, err := os.Stat(fullPath)
	if err != nil || info.IsDir() {
		return "", false, false
	}
	cleanPath := filepath.ToSlash(rel)
	cfg := s.cfgStore.Get()
	if cacheName, ready := s.transcoder.Lookup(cleanPath, info, cfg); ready {
		if audio.NormalizeMode(cfg.EncAudioNorm) == "client" {
			if _, hasLoud := s.transcoder.LookupLoudness(cleanPath, info); !hasLoud {
				s.transcoder.EnqueueAnalyze(fullPath, cleanPath, info)
			}
		}
		return s.buildAudioCacheURL(cacheName), true, true
	}
	s.transcoder.Enqueue(fullPath, cleanPath, info, cfg)
	return "", false, true
}

// SetTitleResolver attaches a TitleResolver used to look up English titles for IMDb IDs.
func (s *Scanner) SetTitleResolver(r *TitleResolver) {
	if r == nil {
		s.titleLookup = nil
		return
	}
	s.titleLookup = r.Resolve
}

// SetTitleLookupFunc overrides the IMDb title lookup function (useful for tests).
func (s *Scanner) SetTitleLookupFunc(fn func(context.Context, string) string) {
	s.titleLookup = fn
}

// SetProbeFunc overrides the HDR probing function (useful for tests).
func (s *Scanner) SetProbeFunc(fn func(string) string) {
	s.probeFunc = func(path string) ProbeResult {
		return ProbeResult{HDRType: fn(path)}
	}
}

// SetMediaProbeFunc overrides the full media probing function (useful for tests).
func (s *Scanner) SetMediaProbeFunc(fn func(string) ProbeResult) {
	s.probeFunc = fn
}

// SetPosterProbeFunc overrides the MKV embedded poster probing function (useful for tests).
func (s *Scanner) SetPosterProbeFunc(fn func(string) (EmbeddedPoster, bool)) {
	s.posterProbeFunc = fn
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
	res, ok := s.probeCache[relPath]
	return res.HDRType, ok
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

// BuildFileList walks mediaDir, detects sidecars, HDR metadata, and IMDb titles, and refreshes the cache.
func (s *Scanner) BuildFileList() {
	s.scanMu.Lock()
	defer s.scanMu.Unlock()

	var files []FileItem
	localProbe := make(map[string]ProbeResult)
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

		enqueuedTranscode := false
		if audioURL == "" && (cfg.EncAudio == "yes" || cfg.EncAudio == "ondemand") && s.transcoder != nil {
			if cacheName, ready := s.transcoder.Lookup(cleanPath, info, cfg); ready {
				audioURL = s.buildAudioCacheURL(cacheName)
			} else if cfg.EncAudio == "yes" {
				s.transcoder.Enqueue(path, cleanPath, info, cfg)
				enqueuedTranscode = true
			}
		}

		var audioLUFS, audioPeak *float64
		if s.transcoder != nil && audio.NormalizeMode(cfg.EncAudioNorm) == "client" {
			if loud, ok := s.transcoder.LookupLoudness(cleanPath, info); ok {
				lufs := loud.LUFS
				peak := loud.Peak
				audioLUFS = &lufs
				audioPeak = &peak
			} else if !enqueuedTranscode && (cfg.EncAudio != "ondemand" || audioURL != "") {
				s.transcoder.EnqueueAnalyze(path, cleanPath, info)
			}
		}

		probe := s.resolveProbe(cleanPath, path)
		var meta FileMetadata
		var hasMeta bool
		if s.metadataStore != nil {
			meta, hasMeta = s.metadataStore.Get(cleanPath)
		}

		customPoster := false
		if hasMeta && meta.PosterFile != "" {
			if _, _, ok := s.metadataStore.PosterFilePath(cleanPath); ok {
				posterURL = s.buildCustomPosterURL(cleanPath, meta.UpdatedAt)
				customPoster = true
			}
		}

		if posterURL == "" && cfg.MkvPoster == "yes" && ext == ".mkv" {
			if !probe.PosterChecked && s.posterProbeFunc != nil {
				if _, ok := s.posterProbeFunc(path); ok {
					probe.HasMKVPoster = true
				}
				probe.PosterChecked = true
			}
			if probe.HasMKVPoster {
				posterURL = s.buildPosterURL(cleanPath)
			}
		}
		localProbe[cleanPath] = probe

		imdbID := probe.IMDbID
		if hasMeta && meta.IMDbID != "" {
			imdbID = meta.IMDbID
		}

		var title string
		if hasMeta && meta.Title != "" {
			title = meta.Title
		} else if imdbID != "" && s.titleLookup != nil {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			title = s.titleLookup(ctx, imdbID)
			cancel()
		}

		files = append(files, FileItem{
			Name:         info.Name(),
			Path:         cleanPath,
			Title:        title,
			IMDbID:       imdbID,
			URL:          streamURL,
			SubtitleURL:  subURL,
			AudioURL:     audioURL,
			AudioLUFS:    audioLUFS,
			AudioPeak:    audioPeak,
			PosterURL:    posterURL,
			CustomPoster: customPoster,
			Type:         "video",
			HDRType:      probe.HDRType,
			ModTime:      info.ModTime(),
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
	s.cachedItems = files
	s.probeCache = localProbe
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

func (s *Scanner) buildPosterURL(cleanPath string) string {
	u := url.URL{
		Scheme: "http",
		Host:   s.hostIP + ":" + s.hostPort,
		Path:   "/poster/" + cleanPath,
	}
	return u.String()
}

func (s *Scanner) buildCustomPosterURL(cleanPath string, updatedAt int64) string {
	u := url.URL{
		Scheme: "http",
		Host:   s.hostIP + ":" + s.hostPort,
		Path:   "/custom-poster/" + cleanPath,
	}
	if updatedAt > 0 {
		u.RawQuery = "v=" + strconv.FormatInt(updatedAt, 10)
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

func (s *Scanner) resolveProbe(cleanPath, fullPath string) ProbeResult {
	s.cacheMu.RLock()
	existing, exists := s.probeCache[cleanPath]
	s.cacheMu.RUnlock()

	if exists && existing.HDRType != "Scanning Error" {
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
