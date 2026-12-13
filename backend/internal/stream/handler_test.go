package stream

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"directstreamer/internal/config"
	"directstreamer/internal/media"
)

func TestHandlerRangeAndPathTraversal(t *testing.T) {
	mediaDir := t.TempDir()
	cfgStore := config.NewStore(filepath.Join(t.TempDir(), "config.json"))
	scanner := media.NewScanner(mediaDir, "127.0.0.1", "8282", cfgStore)

	content := []byte("0123456789abcdefghij")
	if err := os.WriteFile(filepath.Join(mediaDir, "clip.srt"), content, 0644); err != nil {
		t.Fatal(err)
	}

	h := NewHandler(mediaDir, scanner, cfgStore)

	// Path traversal must be rejected.
	req := httptest.NewRequest(http.MethodGet, "/stream/../../etc/passwd", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for path traversal, got %d", rec.Code)
	}

	// Partial range request.
	req = httptest.NewRequest(http.MethodGet, "/stream/clip.srt", nil)
	req.Header.Set("Range", "bytes=4-9")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusPartialContent {
		t.Fatalf("expected 206, got %d", rec.Code)
	}
	if rec.Body.String() != "456789" {
		t.Fatalf("expected body 456789, got %q", rec.Body.String())
	}
	if got := rec.Header().Get("Content-Range"); got != "bytes 4-9/20" {
		t.Fatalf("unexpected Content-Range: %q", got)
	}

	// Out-of-bounds range must return 416.
	req = httptest.NewRequest(http.MethodGet, "/stream/clip.srt", nil)
	req.Header.Set("Range", "bytes=100-200")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusRequestedRangeNotSatisfiable {
		t.Fatalf("expected 416, got %d", rec.Code)
	}

	// Poster image MIME types.
	if got := ContentTypeForPath("movie.jpeg"); got != "image/jpeg" {
		t.Fatalf("expected image/jpeg for .jpeg, got %q", got)
	}
	if got := ContentTypeForPath("movie.JPG"); got != "image/jpeg" {
		t.Fatalf("expected image/jpeg for .JPG, got %q", got)
	}
	if got := ContentTypeForPath("movie.png"); got != "image/png" {
		t.Fatalf("expected image/png for .png, got %q", got)
	}
}
