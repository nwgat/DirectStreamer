package media

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// FileMetadata holds user-edited overrides for a media file keyed by clean relative path.
type FileMetadata struct {
	Title      string `json:"title,omitempty"`
	IMDbID     string `json:"imdb_id,omitempty"`
	PosterFile string `json:"poster_file,omitempty"`
	UpdatedAt  int64  `json:"updated_at,omitempty"`
}

// MetadataStore persists per-file title, IMDb ID, and custom poster overrides on disk.
type MetadataStore struct {
	path      string
	posterDir string

	mu    sync.RWMutex
	items map[string]FileMetadata
}

// NewMetadataStore loads any existing overrides from path and stores custom posters in posterDir.
func NewMetadataStore(path, posterDir string) *MetadataStore {
	s := &MetadataStore{
		path:      path,
		posterDir: posterDir,
		items:     make(map[string]FileMetadata),
	}
	s.load()
	return s
}

// DetectImageMIME returns a canonical image MIME type for supported poster formats,
// or "" if the bytes are not a supported image (JPEG, PNG, WebP, GIF).
func DetectImageMIME(data []byte, headerContentType string) string {
	detected := http.DetectContentType(data)
	if canonical, _, ok := canonicalImageType(detected); ok {
		return canonical
	}
	if headerContentType != "" {
		if mediaType, _, err := mime.ParseMediaType(headerContentType); err == nil {
			if canonical, _, ok := canonicalImageType(mediaType); ok {
				return canonical
			}
		}
	}
	return ""
}

func canonicalImageType(mimeType string) (canonical, ext string, ok bool) {
	switch strings.ToLower(strings.TrimSpace(mimeType)) {
	case "image/jpeg", "image/jpg":
		return "image/jpeg", ".jpg", true
	case "image/png":
		return "image/png", ".png", true
	case "image/webp":
		return "image/webp", ".webp", true
	case "image/gif":
		return "image/gif", ".gif", true
	default:
		return "", "", false
	}
}

func mimeForPosterExt(ext string) string {
	switch strings.ToLower(ext) {
	case ".jpg", ".jpeg":
		return "image/jpeg"
	case ".png":
		return "image/png"
	case ".webp":
		return "image/webp"
	case ".gif":
		return "image/gif"
	default:
		return "application/octet-stream"
	}
}

// Get returns the stored metadata override for cleanPath, if any.
func (s *MetadataStore) Get(cleanPath string) (FileMetadata, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	meta, ok := s.items[cleanPath]
	return meta, ok
}

// SetText updates the custom title and IMDb ID for cleanPath while preserving any custom poster.
func (s *MetadataStore) SetText(cleanPath, title, imdbID string) (FileMetadata, error) {
	title = strings.TrimSpace(title)
	imdbID = strings.TrimSpace(imdbID)
	if imdbID != "" {
		normalized := NormalizeIMDbID(imdbID)
		if normalized == "" {
			return FileMetadata{}, fmt.Errorf("invalid IMDb ID %q", imdbID)
		}
		imdbID = normalized
	}

	s.mu.Lock()
	meta := s.items[cleanPath]
	meta.Title = title
	meta.IMDbID = imdbID
	meta.UpdatedAt = time.Now().UnixMilli()

	if meta.Title == "" && meta.IMDbID == "" && meta.PosterFile == "" {
		delete(s.items, cleanPath)
		meta = FileMetadata{}
	} else {
		s.items[cleanPath] = meta
	}
	snapshot := s.cloneLocked()
	s.mu.Unlock()

	if err := s.save(snapshot); err != nil {
		return meta, err
	}
	return meta, nil
}

// SavePoster writes custom poster image bytes for cleanPath and persists the metadata reference.
func (s *MetadataStore) SavePoster(cleanPath string, data []byte, mimeType string) (FileMetadata, error) {
	if s.posterDir == "" {
		return FileMetadata{}, errors.New("custom poster directory is not configured")
	}
	if len(data) == 0 {
		return FileMetadata{}, errors.New("poster image is empty")
	}
	detected := DetectImageMIME(data, mimeType)
	_, ext, ok := canonicalImageType(detected)
	if !ok {
		return FileMetadata{}, errors.New("unsupported image format (use JPEG, PNG, WebP, or GIF)")
	}

	if err := os.MkdirAll(s.posterDir, 0755); err != nil {
		return FileMetadata{}, fmt.Errorf("create custom poster dir: %w", err)
	}

	sum := sha256.Sum256([]byte(cleanPath))
	fileName := hex.EncodeToString(sum[:16]) + ext
	destPath := filepath.Join(s.posterDir, fileName)

	tmpFile, err := os.CreateTemp(s.posterDir, "poster-*.tmp")
	if err != nil {
		return FileMetadata{}, fmt.Errorf("create temp poster: %w", err)
	}
	tmpPath := tmpFile.Name()
	if _, err := tmpFile.Write(data); err != nil {
		_ = tmpFile.Close()
		_ = os.Remove(tmpPath)
		return FileMetadata{}, fmt.Errorf("write poster: %w", err)
	}
	if err := tmpFile.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return FileMetadata{}, fmt.Errorf("close poster: %w", err)
	}
	if err := os.Rename(tmpPath, destPath); err != nil {
		_ = os.Remove(tmpPath)
		return FileMetadata{}, fmt.Errorf("move poster into place: %w", err)
	}

	s.mu.Lock()
	meta := s.items[cleanPath]
	oldFile := meta.PosterFile
	meta.PosterFile = fileName
	meta.UpdatedAt = time.Now().UnixMilli()
	s.items[cleanPath] = meta
	snapshot := s.cloneLocked()
	s.mu.Unlock()

	if oldFile != "" && oldFile != fileName {
		_ = os.Remove(filepath.Join(s.posterDir, filepath.Base(oldFile)))
	}
	if err := s.save(snapshot); err != nil {
		return meta, err
	}
	return meta, nil
}

// ClearPoster removes any custom poster saved for cleanPath.
func (s *MetadataStore) ClearPoster(cleanPath string) (FileMetadata, error) {
	s.mu.Lock()
	meta, exists := s.items[cleanPath]
	if !exists || meta.PosterFile == "" {
		s.mu.Unlock()
		return meta, nil
	}
	oldFile := meta.PosterFile
	meta.PosterFile = ""
	meta.UpdatedAt = time.Now().UnixMilli()
	if meta.Title == "" && meta.IMDbID == "" {
		delete(s.items, cleanPath)
		meta = FileMetadata{}
	} else {
		s.items[cleanPath] = meta
	}
	snapshot := s.cloneLocked()
	s.mu.Unlock()

	if s.posterDir != "" && oldFile != "" {
		_ = os.Remove(filepath.Join(s.posterDir, filepath.Base(oldFile)))
	}
	if err := s.save(snapshot); err != nil {
		return meta, err
	}
	return meta, nil
}

// PosterFilePath resolves the on-disk path and MIME type of a custom poster for cleanPath.
func (s *MetadataStore) PosterFilePath(cleanPath string) (fullPath string, mimeType string, ok bool) {
	if s.posterDir == "" {
		return "", "", false
	}
	s.mu.RLock()
	meta, exists := s.items[cleanPath]
	s.mu.RUnlock()
	if !exists || meta.PosterFile == "" {
		return "", "", false
	}
	base := filepath.Base(meta.PosterFile)
	candidate := filepath.Join(s.posterDir, base)
	info, err := os.Stat(candidate)
	if err != nil || info.IsDir() || info.Size() == 0 {
		return "", "", false
	}
	return candidate, mimeForPosterExt(filepath.Ext(base)), true
}

func (s *MetadataStore) cloneLocked() map[string]FileMetadata {
	out := make(map[string]FileMetadata, len(s.items))
	for k, v := range s.items {
		out[k] = v
	}
	return out
}

func (s *MetadataStore) load() {
	if s.path == "" {
		return
	}
	data, err := os.ReadFile(s.path)
	if err != nil {
		return
	}
	var loaded map[string]FileMetadata
	if err := json.Unmarshal(data, &loaded); err != nil {
		log.Printf("⚠️ Could not parse metadata store %s: %v", s.path, err)
		return
	}
	s.mu.Lock()
	for k, v := range loaded {
		clean := filepath.ToSlash(filepath.Clean(k))
		if clean == "." || clean == "" || strings.HasPrefix(clean, "..") {
			continue
		}
		v.Title = strings.TrimSpace(v.Title)
		if v.IMDbID != "" {
			v.IMDbID = NormalizeIMDbID(v.IMDbID)
		}
		if v.PosterFile != "" {
			v.PosterFile = filepath.Base(v.PosterFile)
		}
		if v.Title != "" || v.IMDbID != "" || v.PosterFile != "" {
			s.items[clean] = v
		}
	}
	s.mu.Unlock()
}

func (s *MetadataStore) save(snapshot map[string]FileMetadata) error {
	if s.path == "" {
		return nil
	}
	data, err := json.MarshalIndent(snapshot, "", "  ")
	if err != nil {
		return err
	}
	if dir := filepath.Dir(s.path); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0755); err != nil {
			return err
		}
	}
	return os.WriteFile(s.path, data, 0644)
}
