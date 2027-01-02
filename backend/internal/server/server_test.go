package server

import (
	"bytes"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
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
	payload, _ := json.Marshal(config.AppConfig{TvIP: "192.168.1.99", ShowToasts: "no", PauseRemaining: "no"})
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
	if got.TvIP != "192.168.1.99" || got.ShowToasts != "no" || got.PauseRemaining != "no" {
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

func TestEditMetadataAndPosterEndpoints(t *testing.T) {
	pngBytes := []byte{
		0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a,
		0x00, 0x00, 0x00, 0x0d, 0x49, 0x48, 0x44, 0x52,
		0x00, 0x00, 0x00, 0x01, 0x00, 0x00, 0x00, 0x01,
		0x08, 0x06, 0x00, 0x00, 0x00, 0x1f, 0x15, 0xc4,
		0x89, 0x00, 0x00, 0x00, 0x0a, 0x49, 0x44, 0x41,
		0x54, 0x78, 0x9c, 0x63, 0x00, 0x01, 0x00, 0x00,
		0x05, 0x00, 0x01, 0x0d, 0x0a, 0x2d, 0xb4, 0x00,
		0x00, 0x00, 0x00, 0x49, 0x45, 0x4e, 0x44, 0xae,
		0x42, 0x60, 0x82,
	}

	var imdbSrv *httptest.Server
	imdbSrv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/suggestion/t/tt0133093.json":
			_, _ = w.Write([]byte(`{"d":[{"id":"tt0133093","l":"The Matrix","y":1999,"i":{"imageUrl":"` + imdbSrv.URL + `/matrix.png"}}]}`))
		case "/suggestion/m/matrix.json":
			_, _ = w.Write([]byte(`{"d":[{"id":"tt0133093","l":"The Matrix","y":1999,"q":"feature","s":"Keanu Reeves","i":{"imageUrl":"` + imdbSrv.URL + `/matrix.png"}}]}`))
		case "/matrix.png":
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(pngBytes)
		default:
			http.NotFound(w, r)
		}
	}))
	defer imdbSrv.Close()

	mediaDir := t.TempDir()
	dataDir := t.TempDir()
	publicDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(mediaDir, "Matrix.mkv"), []byte("video"), 0644); err != nil {
		t.Fatal(err)
	}

	cfgStore := config.NewStore(filepath.Join(dataDir, "config.json"))
	resolver := media.NewTitleResolver(filepath.Join(dataDir, "imdb-cache.json"))
	resolver.SetEndpoints(imdbSrv.URL, imdbSrv.URL+"/unused")
	metaStore := media.NewMetadataStore(filepath.Join(dataDir, "metadata.json"), filepath.Join(dataDir, "custom-posters"))
	scanner := media.NewScanner(mediaDir, "127.0.0.1", "8282", cfgStore)
	scanner.SetProbeFunc(func(string) string { return "SDR" })
	scanner.SetTitleResolver(resolver)
	scanner.SetMetadataStore(metaStore)
	scanner.BuildFileList()

	srv := New(Dependencies{
		ConfigStore:   cfgStore,
		Scanner:       scanner,
		MetadataStore: metaStore,
		TitleResolver: resolver,
		Broadcaster:   logging.NewBroadcasterWithWriter(&bytes.Buffer{}, 10),
		MediaDir:      mediaDir,
		PublicDir:     publicDir,
	})

	// 1. Index includes edit tab.
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `data-tab="edit-section"`) {
		t.Fatalf("expected edit tab in index.html, got code=%d", rec.Code)
	}

	// 2. IMDb lookup endpoint normalizes digits and returns title + poster_url.
	req = httptest.NewRequest(http.MethodGet, "/api/imdb/lookup?id=0133093", nil)
	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 for /api/imdb/lookup, got %d: %s", rec.Code, rec.Body.String())
	}
	var imdbInfo media.IMDbInfo
	if err := json.NewDecoder(rec.Body).Decode(&imdbInfo); err != nil {
		t.Fatal(err)
	}
	if imdbInfo.IMDbID != "tt0133093" || imdbInfo.Title != "The Matrix" || imdbInfo.PosterURL == "" {
		t.Fatalf("unexpected IMDb lookup response: %+v", imdbInfo)
	}

	// 2b. IMDb search endpoint returns matching titles with posters.
	req = httptest.NewRequest(http.MethodGet, "/api/imdb/search?q=matrix", nil)
	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 for /api/imdb/search, got %d: %s", rec.Code, rec.Body.String())
	}
	var searchResp struct {
		Results []media.IMDbSearchResult `json:"results"`
	}
	if err := json.NewDecoder(rec.Body).Decode(&searchResp); err != nil {
		t.Fatal(err)
	}
	if len(searchResp.Results) != 1 || searchResp.Results[0].IMDbID != "tt0133093" {
		t.Fatalf("unexpected IMDb search response: %+v", searchResp.Results)
	}

	// 3. Save metadata override (name + IMDb ID).
	req = httptest.NewRequest(http.MethodPost, "/api/files/metadata", strings.NewReader(`{"path":"Matrix.mkv","title":"The Matrix Reloaded Edit","imdb_id":"0133093"}`))
	req.Header.Set("Content-Type", "application/json")
	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 for /api/files/metadata, got %d: %s", rec.Code, rec.Body.String())
	}
	var metaResp struct {
		Status string         `json:"status"`
		File   media.FileItem `json:"file"`
	}
	if err := json.NewDecoder(rec.Body).Decode(&metaResp); err != nil {
		t.Fatal(err)
	}
	if metaResp.File.Title != "The Matrix Reloaded Edit" || metaResp.File.IMDbID != "tt0133093" {
		t.Fatalf("unexpected metadata update response: %+v", metaResp.File)
	}

	// 4. Upload clipboard poster image via multipart form.
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	_ = writer.WriteField("path", "Matrix.mkv")
	part, err := writer.CreateFormFile("file", "clipboard.png")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = part.Write(pngBytes)
	_ = writer.Close()

	req = httptest.NewRequest(http.MethodPost, "/api/files/poster", &body)
	req.Header.Set("Content-Type", writer.FormDataContentType())
	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 for multipart poster upload, got %d: %s", rec.Code, rec.Body.String())
	}
	var posterResp struct {
		File media.FileItem `json:"file"`
	}
	if err := json.NewDecoder(rec.Body).Decode(&posterResp); err != nil {
		t.Fatal(err)
	}
	if !posterResp.File.CustomPoster || !strings.Contains(posterResp.File.PosterURL, "/custom-poster/Matrix.mkv?v=") {
		t.Fatalf("unexpected poster upload file item: %+v", posterResp.File)
	}

	// 5. Serve custom poster via /custom-poster/ (unversioned and versioned).
	req = httptest.NewRequest(http.MethodGet, "/custom-poster/Matrix.mkv", nil)
	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "image/png" || !bytes.Equal(rec.Body.Bytes(), pngBytes) {
		t.Fatalf("unexpected /custom-poster/ response: code=%d ct=%q len=%d", rec.Code, rec.Header().Get("Content-Type"), rec.Body.Len())
	}
	if got := rec.Header().Get("Cache-Control"); got != "public, max-age=604800, immutable" {
		t.Fatalf("unexpected unversioned Cache-Control: %q", got)
	}
	etag := rec.Header().Get("ETag")
	if etag == "" {
		t.Fatalf("expected ETag header on /custom-poster/")
	}
	req = httptest.NewRequest(http.MethodGet, "/custom-poster/Matrix.mkv", nil)
	req.Header.Set("If-None-Match", etag)
	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusNotModified {
		t.Fatalf("expected 304 for matching ETag on /custom-poster/, got %d", rec.Code)
	}
	req = httptest.NewRequest(http.MethodGet, "/custom-poster/Matrix.mkv?v=123", nil)
	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 for versioned /custom-poster/, got %d", rec.Code)
	}
	if got := rec.Header().Get("Cache-Control"); got != "public, max-age=31536000, immutable" {
		t.Fatalf("unexpected versioned Cache-Control: %q", got)
	}

	// 6. Fetch poster from IMDb via JSON POST /api/files/poster.
	req = httptest.NewRequest(http.MethodPost, "/api/files/poster", strings.NewReader(`{"path":"Matrix.mkv","imdb_id":"tt0133093"}`))
	req.Header.Set("Content-Type", "application/json")
	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 for IMDb poster fetch, got %d: %s", rec.Code, rec.Body.String())
	}

	// 7. Delete custom poster.
	req = httptest.NewRequest(http.MethodDelete, "/api/files/poster?path=Matrix.mkv", nil)
	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 for DELETE /api/files/poster, got %d: %s", rec.Code, rec.Body.String())
	}
	req = httptest.NewRequest(http.MethodGet, "/custom-poster/Matrix.mkv", nil)
	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 after deleting custom poster, got %d", rec.Code)
	}

	// 8. Reject path traversal.
	req = httptest.NewRequest(http.MethodPost, "/api/files/metadata", strings.NewReader(`{"path":"../etc/passwd","title":"bad"}`))
	req.Header.Set("Content-Type", "application/json")
	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for traversal path, got %d", rec.Code)
	}
}

func TestHandleAbout(t *testing.T) {
	mediaDir := t.TempDir()
	cfgStore := config.NewStore(filepath.Join(t.TempDir(), "config.json"))
	scanner := media.NewScanner(mediaDir, "127.0.0.1", "8282", cfgStore)
	broadcaster := logging.NewBroadcasterWithWriter(&bytes.Buffer{}, 10)

	srv := New(Dependencies{
		ConfigStore: cfgStore,
		Scanner:     scanner,
		Broadcaster: broadcaster,
		MediaDir:    mediaDir,
		PublicDir:   t.TempDir(),
		GitCommit:   "ecff8de1234567890abcdef",
	})

	req := httptest.NewRequest(http.MethodGet, "/api/about", nil)
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 for GET /api/about, got %d", rec.Code)
	}

	var got map[string]string
	if err := json.NewDecoder(rec.Body).Decode(&got); err != nil {
		t.Fatal(err)
	}
	if got["git_commit"] != "ecff8de1234567890abcdef" {
		t.Fatalf("unexpected git_commit: %q", got["git_commit"])
	}
	if got["git_commit_short"] != "ecff8de" {
		t.Fatalf("unexpected git_commit_short: %q", got["git_commit_short"])
	}
	if got["go_version"] == "" || got["os"] == "" || got["arch"] == "" {
		t.Fatalf("expected runtime fields to be populated, got %+v", got)
	}

	// Reject non-GET.
	req = httptest.NewRequest(http.MethodPost, "/api/about", nil)
	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("expected 405 for POST /api/about, got %d", rec.Code)
	}
}

