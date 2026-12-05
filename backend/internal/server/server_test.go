package server

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"directstreamer/internal/config"
	"directstreamer/internal/logging"
	"directstreamer/internal/media"
)

func TestServerRoutes(t *testing.T) {
	mediaDir := t.TempDir()
	publicDir := t.TempDir()
	cfgStore := config.NewStore(filepath.Join(t.TempDir(), "config.json"))
	scanner := media.NewScanner(mediaDir, "127.0.0.1", "8282", cfgStore)
	broadcaster := logging.NewBroadcasterWithWriter(&bytes.Buffer{}, 10)

	restarted := make(chan struct{}, 1)
	srv := New(Dependencies{
		ConfigStore: cfgStore,
		Scanner:     scanner,
		Broadcaster: broadcaster,
		MediaDir:    mediaDir,
		PublicDir:   publicDir,
		RestartADB: func() {
			select {
			case restarted <- struct{}{}:
			default:
			}
		},
	})

	// Index HTML
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "DirectStreamer Web Dashboard") {
		t.Fatalf("unexpected index response: code=%d", rec.Code)
	}

	// Static JS
	req = httptest.NewRequest(http.MethodGet, "/static/app.js", nil)
	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 for /static/app.js, got %d", rec.Code)
	}

	// Files API
	req = httptest.NewRequest(http.MethodGet, "/api/files", nil)
	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || strings.TrimSpace(rec.Body.String()) != "[]" {
		t.Fatalf("unexpected /api/files response: code=%d body=%q", rec.Code, rec.Body.String())
	}

	// Config POST + GET
	payload, _ := json.Marshal(config.AppConfig{TvIP: "192.168.1.99", ShowToasts: "no"})
	req = httptest.NewRequest(http.MethodPost, "/api/config", bytes.NewReader(payload))
	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 for POST /api/config, got %d", rec.Code)
	}

	<-restarted

	req = httptest.NewRequest(http.MethodGet, "/api/config", nil)
	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	var got config.AppConfig
	if err := json.NewDecoder(rec.Body).Decode(&got); err != nil {
		t.Fatal(err)
	}
	if got.TvIP != "192.168.1.99" || got.ShowToasts != "no" {
		t.Fatalf("unexpected config after POST: %+v", got)
	}
}
