package media

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"directstreamer/internal/config"
)

// Minimal valid 1x1 PNG bytes.
var testPNGBytes = []byte{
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

func TestNormalizeIMDbID(t *testing.T) {
	cases := map[string]string{
		"tt0133093":                              "tt0133093",
		"TT0133093":                              "tt0133093",
		"0133093":                                "tt0133093",
		"https://www.imdb.com/title/tt0133093/":  "tt0133093",
		"  imdb: TT6751668  ":                    "tt6751668",
		"1234":                                   "",
		"not-an-id":                              "",
		"":                                       "",
	}
	for in, want := range cases {
		if got := NormalizeIMDbID(in); got != want {
			t.Errorf("NormalizeIMDbID(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestTitleResolverLookupInfoAndDownloadPoster(t *testing.T) {
	var posterSrv *httptest.Server
	posterSrv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/suggestion/t/tt0133093.json":
			_, _ = w.Write([]byte(`{"d":[{"id":"tt0133093","l":"The Matrix","y":1999,"i":{"imageUrl":"` + posterSrv.URL + `/poster.png"}}]}`))
		case "/poster.png":
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(testPNGBytes)
		default:
			http.NotFound(w, r)
		}
	}))
	defer posterSrv.Close()

	resolver := NewTitleResolver(filepath.Join(t.TempDir(), "imdb-cache.json"))
	resolver.imdbBaseURL = posterSrv.URL
	resolver.wikidataURL = posterSrv.URL + "/unused"

	info, err := resolver.LookupInfo(context.Background(), "0133093")
	if err != nil {
		t.Fatalf("LookupInfo failed: %v", err)
	}
	if info.IMDbID != "tt0133093" || info.Title != "The Matrix" || info.Year != 1999 || info.PosterURL == "" {
		t.Fatalf("unexpected IMDbInfo: %+v", info)
	}

	data, mimeType, dlInfo, err := resolver.DownloadPoster(context.Background(), "0133093")
	if err != nil {
		t.Fatalf("DownloadPoster failed: %v", err)
	}
	if mimeType != "image/png" || len(data) != len(testPNGBytes) || dlInfo.IMDbID != "tt0133093" {
		t.Fatalf("unexpected DownloadPoster result: mime=%q len=%d info=%+v", mimeType, len(data), dlInfo)
	}
}

func TestTitleResolverSearch(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/suggestion/t/the matrix.json" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(`{"d":[
			{"id":"nm0000206","l":"Keanu Reeves"},
			{"id":"tt0133093","l":"The Matrix","y":1999,"q":"feature","s":"Keanu Reeves, Laurence Fishburne","i":{"imageUrl":"https://img.example/matrix.jpg"}},
			{"id":"tt0234215","l":"The Matrix Reloaded","y":2003,"q":"feature"}
		]}`))
	}))
	defer srv.Close()

	resolver := NewTitleResolver("")
	resolver.SetEndpoints(srv.URL, srv.URL+"/unused")

	results, err := resolver.Search(context.Background(), "  The   Matrix  ")
	if err != nil {
		t.Fatalf("Search failed: %v", err)
	}
	if len(results) != 2 {
		t.Fatalf("expected 2 title results (skipping nm person), got %d: %+v", len(results), results)
	}
	if results[0].IMDbID != "tt0133093" || results[0].Title != "The Matrix" || results[0].Year != 1999 || results[0].PosterURL != "https://img.example/matrix.jpg" {
		t.Fatalf("unexpected first search result: %+v", results[0])
	}
}

func TestTitleResolverSearchApostropheEncodingAndFallback(t *testing.T) {
	var requested []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rawPath := r.URL.EscapedPath()
		requested = append(requested, rawPath)
		switch rawPath {
		case "/suggestion/s/schindler%27s%20list.json":
			_, _ = w.Write([]byte(`{"d":[]}`))
		case "/suggestion/s/schindlers%20list.json":
			_, _ = w.Write([]byte(`{"d":[{"id":"tt0108052","l":"Schindler's List","y":1993,"q":"feature"}]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	resolver := NewTitleResolver("")
	resolver.SetEndpoints(srv.URL, srv.URL+"/unused")

	results, err := resolver.Search(context.Background(), "Schindler\u2019s List")
	if err != nil {
		t.Fatalf("Search failed: %v", err)
	}
	if len(results) != 1 || results[0].IMDbID != "tt0108052" {
		t.Fatalf("unexpected search results: %+v (requested %v)", results, requested)
	}
	if len(requested) != 2 || requested[0] != "/suggestion/s/schindler%27s%20list.json" || requested[1] != "/suggestion/s/schindlers%20list.json" {
		t.Fatalf("unexpected request sequence: %v", requested)
	}
}

func TestMetadataStoreAndScannerOverrides(t *testing.T) {
	mediaDir := t.TempDir()
	dataDir := t.TempDir()
	cfgStore := config.NewStore(filepath.Join(dataDir, "config.json"))
	metaStore := NewMetadataStore(filepath.Join(dataDir, "metadata.json"), filepath.Join(dataDir, "custom-posters"))

	if err := os.MkdirAll(filepath.Join(mediaDir, "Movies"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(mediaDir, "Movies", "Matrix.mkv"), []byte("video"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(mediaDir, "Movies", "Matrix.jpg"), []byte("sidecar"), 0644); err != nil {
		t.Fatal(err)
	}

	scanner := NewScanner(mediaDir, "10.0.0.1", "8282", cfgStore)
	scanner.SetProbeFunc(func(string) string { return "HDR10 / HLG" })
	scanner.SetMetadataStore(metaStore)
	scanner.SetTitleLookupFunc(func(_ context.Context, imdbID string) string {
		if imdbID == "tt0133093" {
			return "The Matrix"
		}
		return ""
	})

	// Set IMDb ID only -> title resolves from IMDb lookup.
	if _, err := metaStore.SetText("Movies/Matrix.mkv", "", "0133093"); err != nil {
		t.Fatalf("SetText failed: %v", err)
	}
	scanner.BuildFileList()

	var items []FileItem
	if err := json.Unmarshal(scanner.CachedFilesJSON(), &items); err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 {
		t.Fatalf("expected 1 file, got %d", len(items))
	}
	if items[0].Path != "Movies/Matrix.mkv" || items[0].IMDbID != "tt0133093" || items[0].Title != "The Matrix" {
		t.Fatalf("unexpected item after IMDb override: %+v", items[0])
	}
	if items[0].CustomPoster || !strings.Contains(items[0].PosterURL, "/stream/Movies/Matrix.jpg") {
		t.Fatalf("expected sidecar poster before custom upload: %+v", items[0])
	}

	// Custom title + custom poster override sidecar poster.
	if _, err := metaStore.SetText("Movies/Matrix.mkv", "The Matrix (4K)", "tt0133093"); err != nil {
		t.Fatal(err)
	}
	if _, err := metaStore.SavePoster("Movies/Matrix.mkv", testPNGBytes, "image/png"); err != nil {
		t.Fatal(err)
	}
	scanner.BuildFileList()

	item, ok := scanner.FileByPath("Movies/Matrix.mkv")
	if !ok {
		t.Fatal("FileByPath returned false")
	}
	if item.Title != "The Matrix (4K)" || !item.CustomPoster || !strings.Contains(item.PosterURL, "/custom-poster/Movies/Matrix.mkv?v=") {
		t.Fatalf("unexpected item after custom overrides: %+v", item)
	}

	// Persistence across reload.
	reloaded := NewMetadataStore(filepath.Join(dataDir, "metadata.json"), filepath.Join(dataDir, "custom-posters"))
	if pPath, mimeType, found := reloaded.PosterFilePath("Movies/Matrix.mkv"); !found || mimeType != "image/png" || pPath == "" {
		t.Fatalf("expected persisted custom poster, got path=%q mime=%q found=%v", pPath, mimeType, found)
	}

	// Clear custom poster falls back to sidecar.
	if _, err := metaStore.ClearPoster("Movies/Matrix.mkv"); err != nil {
		t.Fatal(err)
	}
	scanner.BuildFileList()
	item, _ = scanner.FileByPath("Movies/Matrix.mkv")
	if item.CustomPoster || !strings.Contains(item.PosterURL, "/stream/Movies/Matrix.jpg") {
		t.Fatalf("expected sidecar fallback after ClearPoster: %+v", item)
	}
}
