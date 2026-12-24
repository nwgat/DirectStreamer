package server

import (
	"bytes"
	"encoding/json"
	"io"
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

type roundTripFunc func(*http.Request) (*http.Response, error)

func (fn roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return fn(req)
}

func TestHandlePlayOnTV(t *testing.T) {
	mediaDir := t.TempDir()
	publicDir := t.TempDir()
	cfgStore := config.NewStore(filepath.Join(t.TempDir(), "config.json"))
	scanner := media.NewScanner(mediaDir, "127.0.0.1", "8282", cfgStore)
	broadcaster := logging.NewBroadcasterWithWriter(&bytes.Buffer{}, 10)

	var tvStatus int
	var tvBody string
	var tvErr error
	var lastTVURL string

	client := &http.Client{
		Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			lastTVURL = req.URL.String()
			if tvErr != nil {
				return nil, tvErr
			}
			return &http.Response{
				StatusCode: tvStatus,
				Body:       io.NopCloser(strings.NewReader(tvBody)),
				Header:     make(http.Header),
			}, nil
		}),
	}

	srv := New(Dependencies{
		ConfigStore: cfgStore,
		Scanner:     scanner,
		Broadcaster: broadcaster,
		MediaDir:    mediaDir,
		PublicDir:   publicDir,
		HTTPClient:  client,
	})

	// Missing URL
	req := httptest.NewRequest(http.MethodGet, "/api/play_on_tv", nil)
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for missing url, got %d", rec.Code)
	}

	// Missing TV_IP
	req = httptest.NewRequest(http.MethodGet, "/api/play_on_tv?url=http://host/video.mkv", nil)
	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("expected 500 for missing TV_IP, got %d", rec.Code)
	}

	// Configure TV IP
	if err := cfgStore.Update(config.AppConfig{TvIP: "192.168.1.50"}); err != nil {
		t.Fatal(err)
	}

	// Success
	tvStatus = http.StatusOK
	tvBody = `{"status":"success"}`
	req = httptest.NewRequest(http.MethodGet, "/api/play_on_tv?url=http://host/a%20b.mkv&hdr=HDR10", nil)
	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 for success, got %d: %s", rec.Code, rec.Body.String())
	}
	if !strings.HasPrefix(lastTVURL, "http://192.168.1.50:8080/play?") {
		t.Fatalf("unexpected TV endpoint: %s", lastTVURL)
	}

	// TV returns non-2xx
	tvStatus = http.StatusInternalServerError
	tvBody = `{"error":"failed to start player"}`
	req = httptest.NewRequest(http.MethodGet, "/api/play_on_tv?url=http://host/video.mkv", nil)
	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusBadGateway {
		t.Fatalf("expected 502 for TV 500, got %d", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "TV returned HTTP 500") || !strings.Contains(rec.Body.String(), "failed to start player") {
		t.Fatalf("unexpected error body: %q", rec.Body.String())
	}

	// Network error reaching TV
	tvErr = http.ErrHandlerTimeout
	req = httptest.NewRequest(http.MethodGet, "/api/play_on_tv?url=http://host/video.mkv", nil)
	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusBadGateway {
		t.Fatalf("expected 502 for unreachable TV, got %d", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "Failed to reach TV at 192.168.1.50:8080") {
		t.Fatalf("unexpected error body: %q", rec.Body.String())
	}
}

func TestHandleTVRegister(t *testing.T) {
	mediaDir := t.TempDir()
	publicDir := t.TempDir()
	cfgStore := config.NewStore(filepath.Join(t.TempDir(), "config.json"))
	scanner := media.NewScanner(mediaDir, "127.0.0.1", "8282", cfgStore)
	broadcaster := logging.NewBroadcasterWithWriter(&bytes.Buffer{}, 10)

	restarts := make(chan struct{}, 4)
	srv := New(Dependencies{
		ConfigStore: cfgStore,
		Scanner:     scanner,
		Broadcaster: broadcaster,
		MediaDir:    mediaDir,
		PublicDir:   publicDir,
		RestartADB: func() {
			restarts <- struct{}{}
		},
	})

	// Reject GET
	req := httptest.NewRequest(http.MethodGet, "/api/tv/register", nil)
	req.RemoteAddr = "192.168.1.77:54321"
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("expected 405 for GET, got %d", rec.Code)
	}

	// Reject loopback
	req = httptest.NewRequest(http.MethodPost, "/api/tv/register", nil)
	req.RemoteAddr = "127.0.0.1:54321"
	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for loopback, got %d", rec.Code)
	}

	// Discover new IP
	req = httptest.NewRequest(http.MethodPost, "/api/tv/register", nil)
	req.RemoteAddr = "192.168.1.77:54321"
	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 for register, got %d: %s", rec.Code, rec.Body.String())
	}
	<-restarts
	if got := cfgStore.Get().TvIP; got != "192.168.1.77" {
		t.Fatalf("expected tv_ip 192.168.1.77, got %q", got)
	}

	// Re-registering same IP should not restart ADB again
	req = httptest.NewRequest(http.MethodPost, "/api/tv/register", nil)
	req.RemoteAddr = "192.168.1.77:54322"
	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 for repeat register, got %d", rec.Code)
	}
	select {
	case <-restarts:
		t.Fatal("expected no ADB restart when tv_ip is unchanged")
	default:
	}

	// Changed IP updates config and restarts ADB
	req = httptest.NewRequest(http.MethodPost, "/api/tv/register", nil)
	req.RemoteAddr = "192.168.1.88:44444"
	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 for updated register, got %d", rec.Code)
	}
	<-restarts
	if got := cfgStore.Get().TvIP; got != "192.168.1.88" {
		t.Fatalf("expected tv_ip 192.168.1.88, got %q", got)
	}
}
