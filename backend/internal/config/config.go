package config

import (
	"encoding/json"
	"log"
	"os"
	"path/filepath"
	"sync"
)

// AppConfig holds all persistent runtime settings for DirectStreamer.
type AppConfig struct {
	TvIP             string `json:"tv_ip"`
	AdbInstall       string `json:"adb_install"`
	Logcat           string `json:"logcat"`
	LogcatMedia      string `json:"logcat_media"`
	LogcatHdmi       string `json:"logcat_hdmi"`
	LogcatFull       string `json:"logcat_full"`
	ShowToasts       string `json:"show_toasts"`
	PauseRemaining   string `json:"pause_remaining"`
	Fallback         string `json:"fallback"`
	Dvforce          string `json:"dvforce"`
	Dv7To81          string `json:"dv7to81"`
	Tunneling        string `json:"tunneling"`
	Subtitles        string `json:"subtitles"`
	HdmiCheck        string `json:"hdmi_check"`
	HdmiCheckIp      string `json:"hdmi_check_ip"`
	HideFolders      string `json:"hide_folders"`
	EncAudio         string `json:"enc_audio"`
	EncAudioCodec    string `json:"enc_audio_codec"`
	EncAudioBitrate  string `json:"enc_audio_bitrate"`
	EncAudioBitdepth string `json:"enc_audio_bitdepth"`
	EncAudioCh       string `json:"enc_audio_ch"`
	EncAudioNorm     string `json:"enc_audio_norm"`
	EncAudioWorkers  string `json:"enc_audio_workers"`
	TvNormTarget     string `json:"tv_norm_target"`
	TvNormLimiter    string `json:"tv_norm_limiter"`
	ViewMode         string `json:"view_mode"`
	SortMode         string `json:"sort_mode"`
	MkvPoster        string `json:"mkv_poster"`
	// Poster thumbnail widths in px ("0" = original image).
	ThumbPosterWidth string `json:"thumb_poster_width"`
	ThumbListWidth   string `json:"thumb_list_width"`
	ThumbTvWidth     string `json:"thumb_tv_width"`
	DemoMode         string `json:"demo_mode"`
	ShowAudioIcon    string `json:"show_audio_icon"`
}

// Default returns an AppConfig populated with safe fallback defaults.
func Default() AppConfig {
	return AppConfig{
		AdbInstall:       "no",
		Logcat:           "no",
		LogcatMedia:      "no",
		LogcatHdmi:       "no",
		LogcatFull:       "no",
		ShowToasts:       "yes",
		PauseRemaining:   "yes",
		Fallback:         "yes",
		Dvforce:          "yes",
		Dv7To81:          "no",
		Tunneling:        "no",
		Subtitles:        "always",
		HdmiCheck:        "no",
		EncAudio:         "no",
		EncAudioCodec:    "eac3",
		EncAudioBitrate:  "640k",
		EncAudioBitdepth: "16",
		EncAudioCh:       "6",
		EncAudioNorm:     "no",
		EncAudioWorkers:  "auto",
		TvNormTarget:     "-14",
		TvNormLimiter:    "yes",
		ViewMode:         "list",
		SortMode:         "recent",
		MkvPoster:        "no",
		ThumbPosterWidth: "400",
		ThumbListWidth:   "120",
		ThumbTvWidth:     "600",
		DemoMode:         "no",
		ShowAudioIcon:    "yes",
	}
}

// Store provides thread-safe access and persistence for AppConfig.
type Store struct {
	path string
	mu   sync.RWMutex
	cfg  AppConfig
}

// NewStore creates a Store backed by the JSON file at path and loads initial values.
func NewStore(path string) *Store {
	s := &Store{
		path: path,
		cfg:  Default(),
	}
	s.Load()
	return s
}

// Load reads configuration from disk. If the file cannot be read or parsed, defaults are kept.
func (s *Store) Load() {
	data, err := os.ReadFile(s.path)
	if err != nil {
		log.Printf("⚠️ Could not read %s, using fallback defaults", s.path)
		return
	}
	cfg := Default()
	if err := json.Unmarshal(data, &cfg); err != nil {
		log.Printf("⚠️ Could not parse %s: %v, using fallback defaults", s.path, err)
		return
	}
	s.mu.Lock()
	s.cfg = cfg
	s.mu.Unlock()
}

// Get returns a copy of the current configuration.
func (s *Store) Get() AppConfig {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.cfg
}

// Update replaces the in-memory configuration and persists it to disk.
func (s *Store) Update(cfg AppConfig) error {
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	if dir := filepath.Dir(s.path); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0755); err != nil {
			return err
		}
	}
	if err := os.WriteFile(s.path, data, 0644); err != nil {
		return err
	}
	s.mu.Lock()
	s.cfg = cfg
	s.mu.Unlock()
	return nil
}
