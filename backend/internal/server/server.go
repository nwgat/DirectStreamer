package server

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strconv"
	"strings"
	"time"

	"directstreamer/internal/config"
	"directstreamer/internal/logging"
	"directstreamer/internal/media"
	"directstreamer/internal/relay"
	"directstreamer/internal/stream"
	"directstreamer/web"
)

// Dependencies groups the services required by the HTTP server.
type Dependencies struct {
	ConfigStore    *config.Store
	Scanner        *media.Scanner
	MetadataStore  *media.MetadataStore
	TitleResolver  *media.TitleResolver
	Broadcaster    *logging.Broadcaster
	Relay          *relay.Hub
	MediaDir       string
	AudioCacheDir  string
	PosterCacheDir string
	PublicDir      string
	GitCommit      string
	HTTPClient     *http.Client
	RestartADB     func()
}

// Server wires all HTTP endpoints for DirectStreamer.
type Server struct {
	deps          Dependencies
	mux           *http.ServeMux
	staticFS      fs.FS
	streamHandler *stream.Handler
	audioHandler  *stream.Handler
}

// New constructs a Server with all routes registered.
func New(deps Dependencies) *Server {
	if deps.HTTPClient == nil {
		deps.HTTPClient = &http.Client{Timeout: 5 * time.Second}
	}
	if deps.RestartADB == nil {
		deps.RestartADB = defaultRestartADB
	}

	s := &Server{
		deps:          deps,
		mux:           http.NewServeMux(),
		staticFS:      web.StaticFS(),
		streamHandler: stream.NewHandler(deps.MediaDir, deps.Scanner, deps.ConfigStore),
	}
	if deps.AudioCacheDir != "" {
		s.audioHandler = stream.NewHandlerWithPrefix(deps.AudioCacheDir, "/audio-cache/", deps.Scanner, deps.ConfigStore)
	}
	s.registerRoutes()
	return s
}

// Handler returns the root http.Handler for the server.
func (s *Server) Handler() http.Handler {
	return s.mux
}

func (s *Server) registerRoutes() {
	s.mux.HandleFunc("/", s.handleIndex)
	s.mux.Handle("/static/", http.StripPrefix("/static/", http.FileServer(http.FS(s.staticFS))))
	s.mux.HandleFunc("/api/logs", s.handleLogs)
	s.mux.HandleFunc("/api/files", s.handleFiles)
	s.mux.HandleFunc("/api/files/metadata", s.handleFileMetadata)
	s.mux.HandleFunc("/api/files/poster", s.handleFilePoster)
	s.mux.HandleFunc("/api/imdb/lookup", s.handleIMDbLookup)
	s.mux.HandleFunc("/api/imdb/search", s.handleIMDbSearch)
	s.mux.HandleFunc("/api/config", s.handleConfig)
	s.mux.HandleFunc("/api/about", s.handleAbout)
	s.mux.HandleFunc("/api/audio/encode", s.handleAudioEncode)
	s.mux.HandleFunc("/api/play_on_tv", s.handlePlayOnTV)
	s.mux.HandleFunc("/api/tv/register", s.handleTVRegister)
	s.mux.HandleFunc("/api/tv/log", s.handleTVLog)
	s.mux.HandleFunc("/api/tv/status", s.handleTVStatus)
	if s.deps.Relay != nil {
		s.mux.HandleFunc("/api/local-stream/ws", s.deps.Relay.HandleWS)
		s.mux.HandleFunc("/api/local-stream/push/", s.deps.Relay.HandlePush)
		s.mux.HandleFunc("/stream-local/", s.deps.Relay.HandleStream)
	}
	if s.audioHandler != nil {
		s.mux.Handle("/audio-cache/", s.audioHandler)
	}
	s.mux.HandleFunc("/custom-poster/", s.handleCustomPoster)
	s.mux.HandleFunc("/poster/", s.handleMKVPoster)
	s.mux.Handle("/stream/", s.streamHandler)
	s.mux.Handle("/download/", http.StripPrefix("/download/", http.FileServer(http.Dir(s.deps.PublicDir))))
}

func (s *Server) handleIndex(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}
	data, err := fs.ReadFile(s.staticFS, "index.html")
	if err != nil {
		http.Error(w, "Dashboard unavailable", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write(data)
}

func (s *Server) handleLogs(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("Access-Control-Allow-Origin", "*")

	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "Streaming unsupported", http.StatusInternalServerError)
		return
	}

	ch := make(chan string, 100)
	s.deps.Broadcaster.Register(ch)
	defer s.deps.Broadcaster.Unregister(ch)

	if _, err := fmt.Fprintf(w, "data: [DirectStreamer] Connected to server log stream...\n\n"); err != nil {
		return
	}
	flusher.Flush()

	keepalive := time.NewTicker(30 * time.Second)
	defer keepalive.Stop()

	for {
		select {
		case <-r.Context().Done():
			return
		case <-keepalive.C:
			if _, err := fmt.Fprintf(w, ": keepalive\n\n"); err != nil {
				return
			}
			flusher.Flush()
		case msg, open := <-ch:
			if !open {
				return
			}
			msg = strings.TrimSpace(msg)
			for _, line := range strings.Split(msg, "\n") {
				if _, err := fmt.Fprintf(w, "data: %s\n", line); err != nil {
					return
				}
			}
			if _, err := fmt.Fprintf(w, "\n"); err != nil {
				return
			}
			flusher.Flush()
		}
	}
}

func (s *Server) handleFiles(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Access-Control-Allow-Origin", "*")
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(s.deps.Scanner.CachedFilesJSON())
}

func (s *Server) handleConfig(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Access-Control-Allow-Origin", "*")
	w.Header().Set("Access-Control-Allow-Headers", "Content-Type")
	w.Header().Set("Content-Type", "application/json")

	switch r.Method {
	case http.MethodOptions:
		w.WriteHeader(http.StatusNoContent)
	case http.MethodGet:
		_ = json.NewEncoder(w).Encode(s.deps.ConfigStore.Get())
	case http.MethodPost:
		var newConfig config.AppConfig
		if err := json.NewDecoder(r.Body).Decode(&newConfig); err != nil {
			http.Error(w, "Bad JSON", http.StatusBadRequest)
			return
		}
		if err := s.deps.ConfigStore.Update(newConfig); err != nil {
			log.Printf("❌ Failed to save config: %v", err)
			http.Error(w, "Failed to save config", http.StatusInternalServerError)
			return
		}

		s.deps.Scanner.TriggerRebuild()
		go s.deps.RestartADB()

		if newConfig.TvIP != "" && newConfig.TvIP != "0.0.0.0" {
			go s.pushConfigToTV(newConfig)
		}

		_, _ = w.Write([]byte(`{"status":"success"}`))
	default:
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
	}
}

func (s *Server) pushConfigToTV(cfg config.AppConfig) {
	q := url.Values{}
	q.Set("show_toasts", cfg.ShowToasts)
	if cfg.PauseRemaining != "" {
		q.Set("pause_remaining", cfg.PauseRemaining)
	}
	q.Set("fallback", cfg.Fallback)
	q.Set("dvforce", cfg.Dvforce)
	if cfg.Dv7To81 != "" {
		q.Set("dv7to81", cfg.Dv7To81)
	}
	q.Set("tunneling", cfg.Tunneling)
	q.Set("subtitles", cfg.Subtitles)
	if cfg.EncAudioNorm != "" {
		q.Set("enc_audio_norm", cfg.EncAudioNorm)
	}
	if cfg.TvNormTarget != "" {
		q.Set("tv_norm_target", cfg.TvNormTarget)
	}
	if cfg.TvNormLimiter != "" {
		q.Set("tv_norm_limiter", cfg.TvNormLimiter)
	}
	if cfg.ViewMode != "" {
		q.Set("view_mode", cfg.ViewMode)
	}
	if cfg.SortMode != "" {
		q.Set("sort_mode", media.NormalizeSortMode(cfg.SortMode))
	}
	if cfg.DemoMode != "" {
		q.Set("demo_mode", cfg.DemoMode)
	}
	if cfg.ShowAudioIcon != "" {
		q.Set("show_audio_icon", cfg.ShowAudioIcon)
	}

	endpoint := fmt.Sprintf("http://%s:8080/config?%s", cfg.TvIP, q.Encode())
	resp, err := s.deps.HTTPClient.Get(endpoint)
	if err != nil {
		return
	}
	resp.Body.Close()
}

func (s *Server) handleAudioEncode(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Access-Control-Allow-Origin", "*")
	w.Header().Set("Access-Control-Allow-Headers", "Content-Type")
	w.Header().Set("Content-Type", "application/json")

	switch r.Method {
	case http.MethodOptions:
		w.WriteHeader(http.StatusNoContent)
		return
	case http.MethodPost:
	default:
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	if s.deps.ConfigStore.Get().EncAudio == "no" {
		http.Error(w, "Audio transcoding is disabled (set enc_audio to ondemand or yes)", http.StatusBadRequest)
		return
	}

	relPath := strings.TrimSpace(r.URL.Query().Get("path"))
	if relPath == "" {
		rawURL := strings.TrimSpace(r.URL.Query().Get("url"))
		if rawURL != "" {
			if parsed, err := url.Parse(rawURL); err == nil {
				relPath = strings.TrimPrefix(parsed.Path, "/stream/")
			}
		}
	}
	if relPath == "" {
		http.Error(w, "Missing path or url parameter", http.StatusBadRequest)
		return
	}

	audioURL, ready, ok := s.deps.Scanner.EnqueueAudio(relPath)
	if !ok {
		http.Error(w, "File not found or transcoder unavailable", http.StatusNotFound)
		return
	}

	status := "queued"
	if ready {
		status = "ready"
	} else {
		log.Printf("🎵 [ON-DEMAND] Queued audio transcode for %s", relPath)
	}
	_ = json.NewEncoder(w).Encode(map[string]string{
		"status":    status,
		"audio_url": audioURL,
	})
}

func (s *Server) handlePlayOnTV(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Access-Control-Allow-Origin", "*")

	targetURL := r.URL.Query().Get("url")
	if targetURL == "" {
		http.Error(w, "Missing URL", http.StatusBadRequest)
		return
	}

	tvIP := s.deps.ConfigStore.Get().TvIP
	if tvIP == "" || tvIP == "0.0.0.0" {
		http.Error(w, "TV_IP not configured in settings", http.StatusInternalServerError)
		return
	}

	q := url.Values{}
	q.Set("url", targetURL)
	if sub := r.URL.Query().Get("sub"); sub != "" {
		q.Set("sub", sub)
	}
	if hdr := r.URL.Query().Get("hdr"); hdr != "" {
		q.Set("hdr", hdr)
	}
	if audio := r.URL.Query().Get("audio"); audio != "" {
		q.Set("audio", audio)
	}
	if lufs := r.URL.Query().Get("lufs"); lufs != "" {
		q.Set("lufs", lufs)
	}
	if peak := r.URL.Query().Get("peak"); peak != "" {
		q.Set("peak", peak)
	}

	tvEndpoint := fmt.Sprintf("http://%s:8080/play?%s", tvIP, q.Encode())
	resp, err := s.deps.HTTPClient.Get(tvEndpoint)
	if err != nil {
		log.Printf("❌ Play on TV failed (%s): %v", tvIP, err)
		http.Error(w, fmt.Sprintf("Failed to reach TV at %s:8080: %v", tvIP, err), http.StatusBadGateway)
		return
	}
	defer resp.Body.Close()

	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		detail := strings.TrimSpace(string(body))
		if detail != "" {
			log.Printf("❌ Play on TV returned HTTP %d (%s): %s", resp.StatusCode, tvIP, detail)
			http.Error(w, fmt.Sprintf("TV returned HTTP %d: %s", resp.StatusCode, detail), http.StatusBadGateway)
		} else {
			log.Printf("❌ Play on TV returned HTTP %d (%s)", resp.StatusCode, tvIP)
			http.Error(w, fmt.Sprintf("TV returned HTTP %d", resp.StatusCode), http.StatusBadGateway)
		}
		return
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(`{"status":"success"}`))
}

func (s *Server) handleTVRegister(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Access-Control-Allow-Origin", "*")
	w.Header().Set("Content-Type", "application/json")

	switch r.Method {
	case http.MethodOptions:
		w.WriteHeader(http.StatusNoContent)
		return
	case http.MethodPost:
	default:
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	tvIP := clientIP(r)
	parsed := net.ParseIP(tvIP)
	if parsed == nil || parsed.IsLoopback() || parsed.IsUnspecified() {
		http.Error(w, "Could not determine valid TV IP", http.StatusBadRequest)
		return
	}

	cfg := s.deps.ConfigStore.Get()
	if cfg.TvIP != tvIP {
		oldIP := cfg.TvIP
		cfg.TvIP = tvIP
		if err := s.deps.ConfigStore.Update(cfg); err != nil {
			log.Printf("❌ Failed to save auto-discovered TV IP (%s): %v", tvIP, err)
			http.Error(w, "Failed to save TV IP", http.StatusInternalServerError)
			return
		}
		if oldIP != "" && oldIP != "0.0.0.0" {
			log.Printf("📺 Auto-discovered TV IP updated: %s -> %s", oldIP, tvIP)
		} else {
			log.Printf("📺 Auto-discovered TV IP: %s", tvIP)
		}
		go s.deps.RestartADB()
	}

	_ = json.NewEncoder(w).Encode(map[string]string{
		"status": "success",
		"tv_ip":  tvIP,
	})
}

type tvLogPayload struct {
	Event      string   `json:"event"`
	Message    string   `json:"message"`
	Active     bool     `json:"active"`
	Reason     string   `json:"reason"`
	Mode       string   `json:"mode"`
	File       string   `json:"file"`
	TrackLUFS  *float64 `json:"track_lufs"`
	TrackPeak  *float64 `json:"track_peak"`
	TargetLUFS *float64 `json:"target_lufs"`
	GainDB     *float64 `json:"gain_db"`
	Limiter    bool     `json:"limiter"`
	Tunneling  bool     `json:"tunneling"`
	Encoding   string   `json:"encoding"`
	SampleRate int      `json:"sample_rate"`
	Channels   int      `json:"channels"`
}

func (s *Server) handleTVLog(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Access-Control-Allow-Origin", "*")
	w.Header().Set("Access-Control-Allow-Headers", "Content-Type")
	w.Header().Set("Content-Type", "application/json")

	switch r.Method {
	case http.MethodOptions:
		w.WriteHeader(http.StatusNoContent)
		return
	case http.MethodPost:
	default:
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	var payload tvLogPayload
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&payload); err != nil {
		http.Error(w, "Bad JSON", http.StatusBadRequest)
		return
	}

	if payload.Event == "tv_norm" {
		fileLabel := strings.TrimSpace(payload.File)
		if fileLabel == "" {
			fileLabel = "stream"
		}
		if payload.Active {
			var trackLufs, trackPeak, targetLufs, gainDb float64
			if payload.TrackLUFS != nil {
				trackLufs = *payload.TrackLUFS
			}
			if payload.TrackPeak != nil {
				trackPeak = *payload.TrackPeak
			}
			if payload.TargetLUFS != nil {
				targetLufs = *payload.TargetLUFS
			}
			if payload.GainDB != nil {
				gainDb = *payload.GainDB
			}
			enc := payload.Encoding
			if enc == "" {
				enc = "PCM"
			}
			log.Printf("🔊 [TV-NORM] ACTIVE (%s): track=%.1f LUFS (peak=%.1f dBFS) -> target=%.1f LUFS, gain=%+.1f dB, limiter=%t, pcm=%s %dHz %dch",
				fileLabel, trackLufs, trackPeak, targetLufs, gainDb, payload.Limiter, enc, payload.SampleRate, payload.Channels)
		} else {
			reason := strings.TrimSpace(payload.Reason)
			if reason == "" {
				reason = "disabled"
			}
			mode := payload.Mode
			if mode == "" {
				mode = "unknown"
			}
			log.Printf("🔇 [TV-NORM] BYPASSED (%s): reason=%s (mode=%s, tunneling=%t)",
				fileLabel, reason, mode, payload.Tunneling)
		}
	} else if msg := strings.TrimSpace(payload.Message); msg != "" {
		log.Printf("📺 [TV] %s", msg)
	}

	_, _ = w.Write([]byte(`{"status":"ok"}`))
}

func (s *Server) handleTVStatus(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Access-Control-Allow-Origin", "*")
	w.Header().Set("Content-Type", "application/json")

	if r.Method != http.MethodGet {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	tvIP := s.deps.ConfigStore.Get().TvIP
	if tvIP == "" || tvIP == "0.0.0.0" {
		http.Error(w, "TV_IP not configured in settings", http.StatusInternalServerError)
		return
	}

	resp, err := s.deps.HTTPClient.Get(fmt.Sprintf("http://%s:8080/status", tvIP))
	if err != nil {
		http.Error(w, fmt.Sprintf("Failed to reach TV at %s:8080: %v", tvIP, err), http.StatusBadGateway)
		return
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 16384))
	if err != nil {
		http.Error(w, "Failed to read TV status", http.StatusBadGateway)
		return
	}
	w.WriteHeader(resp.StatusCode)
	_, _ = w.Write(body)
}

func (s *Server) handleMKVPoster(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Access-Control-Allow-Origin", "*")
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if s.deps.ConfigStore.Get().MkvPoster != "yes" {
		http.NotFound(w, r)
		return
	}

	relPath := strings.TrimPrefix(r.URL.Path, "/poster/")
	cleaned := filepath.Clean(filepath.FromSlash(relPath))
	if cleaned == "." || cleaned == string(filepath.Separator) || strings.HasPrefix(cleaned, "..") {
		http.NotFound(w, r)
		return
	}
	if strings.ToLower(filepath.Ext(cleaned)) != ".mkv" {
		http.NotFound(w, r)
		return
	}

	fullPath := filepath.Join(s.deps.MediaDir, cleaned)
	rel, err := filepath.Rel(s.deps.MediaDir, fullPath)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		http.NotFound(w, r)
		return
	}
	info, err := os.Stat(fullPath)
	if err != nil || info.IsDir() {
		http.NotFound(w, r)
		return
	}

	cacheKey := posterCacheKey(filepath.ToSlash(rel), info)
	if s.deps.PosterCacheDir != "" {
		for _, candidate := range []struct {
			ext  string
			mime string
		}{
			{".jpg", "image/jpeg"},
			{".png", "image/png"},
		} {
			cachePath := filepath.Join(s.deps.PosterCacheDir, cacheKey+candidate.ext)
			if st, err := os.Stat(cachePath); err == nil && st.Size() > 0 {
				s.servePosterImage(w, r, cachePath, candidate.mime, st)
				return
			}
		}
	}

	poster, ok := media.FindEmbeddedPoster(fullPath)
	if !ok {
		http.NotFound(w, r)
		return
	}

	tmpDir := s.deps.PosterCacheDir
	if tmpDir != "" {
		if err := os.MkdirAll(tmpDir, 0755); err != nil {
			log.Printf("❌ Failed to create poster cache dir: %v", err)
			http.Error(w, "Poster cache unavailable", http.StatusInternalServerError)
			return
		}
	}
	tmpFile, err := os.CreateTemp(tmpDir, "poster-*"+poster.Ext)
	if err != nil {
		log.Printf("❌ Failed to create temp poster file: %v", err)
		http.Error(w, "Failed to extract poster", http.StatusInternalServerError)
		return
	}
	tmpPath := tmpFile.Name()
	_ = tmpFile.Close()

	if err := media.ExtractEmbeddedPoster(fullPath, poster.StreamIndex, tmpPath); err != nil {
		_ = os.Remove(tmpPath)
		log.Printf("⚠️ Failed to extract MKV poster for %s: %v", rel, err)
		http.NotFound(w, r)
		return
	}

	servePath := tmpPath
	if s.deps.PosterCacheDir != "" {
		cachePath := filepath.Join(s.deps.PosterCacheDir, cacheKey+poster.Ext)
		if err := os.Rename(tmpPath, cachePath); err == nil {
			servePath = cachePath
		} else {
			defer os.Remove(tmpPath)
		}
	} else {
		defer os.Remove(tmpPath)
	}

	st, err := os.Stat(servePath)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	s.servePosterImage(w, r, servePath, poster.MimeType, st)
}

const maxPosterUploadBytes = 15 << 20 // 15 MiB

func (s *Server) handleIMDbLookup(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Access-Control-Allow-Origin", "*")
	w.Header().Set("Content-Type", "application/json")

	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if r.Method != http.MethodGet {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if s.deps.TitleResolver == nil {
		http.Error(w, "IMDb resolver unavailable", http.StatusServiceUnavailable)
		return
	}

	rawID := strings.TrimSpace(r.URL.Query().Get("id"))
	if media.NormalizeIMDbID(rawID) == "" {
		http.Error(w, "Invalid IMDb ID (expected e.g. tt0133093 or 0133093)", http.StatusBadRequest)
		return
	}

	info, err := s.deps.TitleResolver.LookupInfo(r.Context(), rawID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}
	_ = json.NewEncoder(w).Encode(info)
}

func (s *Server) handleIMDbSearch(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Access-Control-Allow-Origin", "*")
	w.Header().Set("Content-Type", "application/json")

	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if r.Method != http.MethodGet {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if s.deps.TitleResolver == nil {
		http.Error(w, "IMDb resolver unavailable", http.StatusServiceUnavailable)
		return
	}

	query := strings.TrimSpace(r.URL.Query().Get("q"))
	if query == "" {
		http.Error(w, "Missing search query (q)", http.StatusBadRequest)
		return
	}

	results, err := s.deps.TitleResolver.Search(r.Context(), query)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	if results == nil {
		results = []media.IMDbSearchResult{}
	}
	_ = json.NewEncoder(w).Encode(map[string]any{
		"results": results,
	})
}

type fileMetadataRequest struct {
	Path   string `json:"path"`
	Title  string `json:"title"`
	IMDbID string `json:"imdb_id"`
}

func (s *Server) handleFileMetadata(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Access-Control-Allow-Origin", "*")
	w.Header().Set("Access-Control-Allow-Methods", "POST, OPTIONS")
	w.Header().Set("Access-Control-Allow-Headers", "Content-Type")
	w.Header().Set("Content-Type", "application/json")

	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if s.deps.MetadataStore == nil || s.deps.Scanner == nil {
		http.Error(w, "Metadata editing unavailable", http.StatusServiceUnavailable)
		return
	}

	var req fileMetadataRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, 16384)).Decode(&req); err != nil {
		http.Error(w, "Bad JSON", http.StatusBadRequest)
		return
	}

	cleanPath, _, ok := s.deps.Scanner.ResolveMediaPath(req.Path)
	if !ok {
		http.Error(w, "Media file not found", http.StatusNotFound)
		return
	}

	if strings.TrimSpace(req.IMDbID) != "" && media.NormalizeIMDbID(req.IMDbID) == "" {
		http.Error(w, "Invalid IMDb ID (expected e.g. tt0133093 or 0133093)", http.StatusBadRequest)
		return
	}

	if _, err := s.deps.MetadataStore.SetText(cleanPath, req.Title, req.IMDbID); err != nil {
		log.Printf("❌ Failed to save metadata for %s: %v", cleanPath, err)
		http.Error(w, "Failed to save metadata", http.StatusInternalServerError)
		return
	}

	s.deps.Scanner.BuildFileList()
	item, _ := s.deps.Scanner.FileByPath(cleanPath)
	log.Printf("✏️ Updated metadata for %s (title=%q, imdb=%q)", cleanPath, item.Title, item.IMDbID)

	_ = json.NewEncoder(w).Encode(map[string]any{
		"status": "ok",
		"file":   item,
	})
}

type filePosterIMDbRequest struct {
	Path   string `json:"path"`
	IMDbID string `json:"imdb_id"`
}

func (s *Server) handleFilePoster(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Access-Control-Allow-Origin", "*")
	w.Header().Set("Access-Control-Allow-Methods", "POST, DELETE, OPTIONS")
	w.Header().Set("Access-Control-Allow-Headers", "Content-Type")
	w.Header().Set("Content-Type", "application/json")

	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if s.deps.MetadataStore == nil || s.deps.Scanner == nil {
		http.Error(w, "Poster editing unavailable", http.StatusServiceUnavailable)
		return
	}

	switch r.Method {
	case http.MethodDelete:
		relPath := strings.TrimSpace(r.URL.Query().Get("path"))
		cleanPath, _, ok := s.deps.Scanner.ResolveMediaPath(relPath)
		if !ok {
			http.Error(w, "Media file not found", http.StatusNotFound)
			return
		}
		if _, err := s.deps.MetadataStore.ClearPoster(cleanPath); err != nil {
			log.Printf("❌ Failed to clear custom poster for %s: %v", cleanPath, err)
			http.Error(w, "Failed to remove custom poster", http.StatusInternalServerError)
			return
		}
		s.deps.Scanner.BuildFileList()
		item, _ := s.deps.Scanner.FileByPath(cleanPath)
		log.Printf("🗑️ Removed custom poster for %s", cleanPath)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"status": "ok",
			"file":   item,
		})
		return

	case http.MethodPost:
	default:
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	ct := strings.ToLower(strings.TrimSpace(r.Header.Get("Content-Type")))
	if strings.HasPrefix(ct, "application/json") {
		if s.deps.TitleResolver == nil {
			http.Error(w, "IMDb resolver unavailable", http.StatusServiceUnavailable)
			return
		}
		var req filePosterIMDbRequest
		if err := json.NewDecoder(io.LimitReader(r.Body, 8192)).Decode(&req); err != nil {
			http.Error(w, "Bad JSON", http.StatusBadRequest)
			return
		}
		cleanPath, _, ok := s.deps.Scanner.ResolveMediaPath(req.Path)
		if !ok {
			http.Error(w, "Media file not found", http.StatusNotFound)
			return
		}
		if media.NormalizeIMDbID(req.IMDbID) == "" {
			http.Error(w, "Invalid IMDb ID (expected e.g. tt0133093 or 0133093)", http.StatusBadRequest)
			return
		}

		imgData, mimeType, info, err := s.deps.TitleResolver.DownloadPoster(r.Context(), req.IMDbID)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		if _, err := s.deps.MetadataStore.SavePoster(cleanPath, imgData, mimeType); err != nil {
			log.Printf("❌ Failed to save IMDb poster for %s: %v", cleanPath, err)
			http.Error(w, "Failed to save poster", http.StatusInternalServerError)
			return
		}
		s.deps.Scanner.BuildFileList()
		item, _ := s.deps.Scanner.FileByPath(cleanPath)
		log.Printf("🖼️ Saved IMDb poster (%s) for %s", info.IMDbID, cleanPath)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"status": "ok",
			"file":   item,
			"imdb":   info,
		})
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, maxPosterUploadBytes+1024*64)

	var relPath string
	var imgData []byte
	var mimeType string

	if strings.HasPrefix(ct, "multipart/form-data") {
		if err := r.ParseMultipartForm(maxPosterUploadBytes); err != nil {
			http.Error(w, "Failed to parse image upload (max 15MB)", http.StatusBadRequest)
			return
		}
		relPath = strings.TrimSpace(r.FormValue("path"))
		if relPath == "" {
			relPath = strings.TrimSpace(r.URL.Query().Get("path"))
		}
		f, hdr, err := r.FormFile("file")
		if err != nil {
			http.Error(w, "Missing image file", http.StatusBadRequest)
			return
		}
		defer f.Close()
		imgData, err = io.ReadAll(io.LimitReader(f, maxPosterUploadBytes+1))
		if err != nil {
			http.Error(w, "Failed to read image", http.StatusBadRequest)
			return
		}
		if hdr != nil {
			mimeType = hdr.Header.Get("Content-Type")
		}
	} else {
		relPath = strings.TrimSpace(r.URL.Query().Get("path"))
		var err error
		imgData, err = io.ReadAll(io.LimitReader(r.Body, maxPosterUploadBytes+1))
		if err != nil {
			http.Error(w, "Failed to read image", http.StatusBadRequest)
			return
		}
		mimeType = ct
	}

	cleanPath, _, ok := s.deps.Scanner.ResolveMediaPath(relPath)
	if !ok {
		http.Error(w, "Media file not found", http.StatusNotFound)
		return
	}
	if len(imgData) == 0 {
		http.Error(w, "Empty image upload", http.StatusBadRequest)
		return
	}
	if len(imgData) > maxPosterUploadBytes {
		http.Error(w, "Poster image exceeds 15MB limit", http.StatusRequestEntityTooLarge)
		return
	}

	if _, err := s.deps.MetadataStore.SavePoster(cleanPath, imgData, mimeType); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	s.deps.Scanner.BuildFileList()
	item, _ := s.deps.Scanner.FileByPath(cleanPath)
	log.Printf("🖼️ Saved custom poster for %s (%d bytes)", cleanPath, len(imgData))
	_ = json.NewEncoder(w).Encode(map[string]any{
		"status": "ok",
		"file":   item,
	})
}

func (s *Server) handleCustomPoster(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Access-Control-Allow-Origin", "*")
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if s.deps.MetadataStore == nil || s.deps.Scanner == nil {
		http.NotFound(w, r)
		return
	}

	relPath := strings.TrimPrefix(r.URL.Path, "/custom-poster/")
	cleanPath, _, ok := s.deps.Scanner.ResolveMediaPath(relPath)
	if !ok {
		http.NotFound(w, r)
		return
	}

	posterPath, mimeType, found := s.deps.MetadataStore.PosterFilePath(cleanPath)
	if !found {
		http.NotFound(w, r)
		return
	}

	st, err := os.Stat(posterPath)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	s.servePosterImage(w, r, posterPath, mimeType, st)
}

const (
	minThumbWidth = 64
	maxThumbWidth = 1280
)

// servePosterImage serves srcPath, or a cached downscaled JPEG when the
// request carries ?w=<width>. Falls back to the original on any failure.
func (s *Server) servePosterImage(w http.ResponseWriter, r *http.Request, srcPath, mimeType string, info os.FileInfo) {
	if r.URL.Query().Get("v") != "" {
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	} else {
		w.Header().Set("Cache-Control", "public, max-age=604800, immutable")
	}
	servePath := srcPath
	serveInfo := info
	serveMIME := mimeType
	if width, err := strconv.Atoi(r.URL.Query().Get("w")); err == nil && width > 0 && s.deps.PosterCacheDir != "" {
		if width < minThumbWidth {
			width = minThumbWidth
		} else if width > maxThumbWidth {
			width = maxThumbWidth
		}
		if thumb, err := s.posterThumb(srcPath, info, width); err == nil {
			if st, statErr := os.Stat(thumb); statErr == nil {
				servePath = thumb
				serveInfo = st
				serveMIME = "image/jpeg"
			}
		} else {
			log.Printf("⚠️ Poster thumbnail failed for %s: %v", filepath.Base(srcPath), err)
		}
	}
	w.Header().Set("ETag", fmt.Sprintf(`"%x-%x"`, serveInfo.Size(), serveInfo.ModTime().UnixNano()))
	w.Header().Set("Content-Type", serveMIME)
	http.ServeFile(w, r, servePath)
}

// posterThumb returns a cached JPEG scaled to width (never upscaled), generating it with ffmpeg if needed.
func (s *Server) posterThumb(srcPath string, info os.FileInfo, width int) (string, error) {
	dir := filepath.Join(s.deps.PosterCacheDir, "thumbs")
	key := posterCacheKey(srcPath+"|w"+strconv.Itoa(width), info)
	out := filepath.Join(dir, key+".jpg")
	if st, err := os.Stat(out); err == nil && st.Size() > 0 {
		return out, nil
	}
	if err := os.MkdirAll(dir, 0755); err != nil {
		return "", err
	}
	tmp, err := os.CreateTemp(dir, "thumb-*.jpg")
	if err != nil {
		return "", err
	}
	tmpPath := tmp.Name()
	_ = tmp.Close()
	defer os.Remove(tmpPath)

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	vf := fmt.Sprintf("scale='min(%d,iw)':-2:flags=lanczos", width)
	cmd := exec.CommandContext(ctx, "ffmpeg", "-v", "error", "-y", "-i", srcPath,
		"-vf", vf, "-frames:v", "1", "-q:v", "4", "-f", "image2", "-c:v", "mjpeg", tmpPath)
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("ffmpeg scale: %w", err)
	}
	if st, err := os.Stat(tmpPath); err != nil || st.Size() == 0 {
		return "", fmt.Errorf("empty thumbnail")
	}
	if err := os.Rename(tmpPath, out); err != nil {
		return "", err
	}
	return out, nil
}

func posterCacheKey(cleanPath string, info os.FileInfo) string {
	h := sha256.New()
	_, _ = h.Write([]byte(cleanPath))
	_, _ = h.Write([]byte("|"))
	_, _ = h.Write([]byte(strconv.FormatInt(info.Size(), 10)))
	_, _ = h.Write([]byte("|"))
	_, _ = h.Write([]byte(strconv.FormatInt(info.ModTime().UnixNano(), 10)))
	return hex.EncodeToString(h.Sum(nil))
}

func clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return strings.TrimSpace(r.RemoteAddr)
	}
	return strings.TrimSpace(host)
}

func (s *Server) handleAbout(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	commit := strings.TrimSpace(s.deps.GitCommit)
	if commit == "" || commit == "unknown" {
		if info, ok := debug.ReadBuildInfo(); ok {
			var modified bool
			for _, setting := range info.Settings {
				switch setting.Key {
				case "vcs.revision":
					commit = setting.Value
				case "vcs.modified":
					modified = setting.Value == "true"
				}
			}
			if commit != "" && modified {
				commit += "-dirty"
			}
		}
	}
	if commit == "" {
		commit = "unknown"
	}
	shortCommit := commit
	if len(shortCommit) > 7 && shortCommit != "unknown" {
		if strings.HasSuffix(commit, "-dirty") {
			base := strings.TrimSuffix(commit, "-dirty")
			if len(base) > 7 {
				base = base[:7]
			}
			shortCommit = base + "-dirty"
		} else {
			shortCommit = shortCommit[:7]
		}
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]string{
		"git_commit":       commit,
		"git_commit_short": shortCommit,
		"go_version":       runtime.Version(),
		"os":               runtime.GOOS,
		"arch":             runtime.GOARCH,
	})
}

func defaultRestartADB() {
	log.Println("🔄 Settings saved. Restarting ADB Manager...")
	_ = exec.Command("killall", "adb").Run()
	_ = exec.Command("killall", "tail").Run()
}
