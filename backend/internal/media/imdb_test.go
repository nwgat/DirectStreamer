package media

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync/atomic"
	"testing"
)

func TestParseProbeOutputAndExtractIMDbID(t *testing.T) {
	cases := []struct {
		name     string
		raw      string
		wantHDR  string
		wantIMDb string
	}{
		{
			name: "Format IMDB tag with SDR stream and misleading filename",
			raw: `[STREAM]
color_transfer=bt709
[/STREAM]
[FORMAT]
filename=/media/Movie.DoVi.HDR10.tt9999999.mkv
TAG:IMDB=tt0133093
[/FORMAT]`,
			wantHDR:  "SDR",
			wantIMDb: "tt0133093",
		},
		{
			name: "Arbitrary tag with IMDb URL",
			raw: `[STREAM]
color_transfer=smpte2084
[/STREAM]
[FORMAT]
TAG:COMMENT=More info at https://www.imdb.com/title/TT0245429/
[/FORMAT]`,
			wantHDR:  "HDR10 / HLG",
			wantIMDb: "tt0245429",
		},
		{
			name: "Format IMDB tag takes precedence over stream and other tags",
			raw: `[STREAM]
side_data_type=DOVI configuration record
dv_profile=8
TAG:IMDB=tt1111111
[/STREAM]
[FORMAT]
TAG:DESCRIPTION=Related to tt2222222
TAG:imdb_id=tt6751668
[/FORMAT]`,
			wantHDR:  "◗◖ Dolby Vision Profile 8",
			wantIMDb: "tt6751668",
		},
		{
			name: "Stream-only arbitrary tag fallback",
			raw: `[STREAM]
color_transfer=bt709
TAG:custom_note=imdb:tt0468569
[/STREAM]
[FORMAT]
filename=/media/dark_knight.mkv
[/FORMAT]`,
			wantHDR:  "SDR",
			wantIMDb: "tt0468569",
		},
		{
			name: "Underscore-delimited IMDb ID in tag",
			raw: `[STREAM]
color_transfer=bt709
[/STREAM]
[FORMAT]
TAG:note=imdb_tt0133093_remux
[/FORMAT]`,
			wantHDR:  "SDR",
			wantIMDb: "tt0133093",
		},
		{
			name: "Numeric-only IMDB tag value",
			raw: `[STREAM]
color_transfer=bt709
[/STREAM]
[FORMAT]
TAG:IMDB=0133093
[/FORMAT]`,
			wantHDR:  "SDR",
			wantIMDb: "tt0133093",
		},
		{
			name: "No IMDb tag ignores filename",
			raw: `[STREAM]
color_transfer=bt709
[/STREAM]
[FORMAT]
filename=/media/tt0133093.mkv
TAG:title=Local Title
[/FORMAT]`,
			wantHDR:  "SDR",
			wantIMDb: "",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := ParseProbeOutput(tc.raw)
			if got.HDRType != tc.wantHDR {
				t.Errorf("HDRType = %q, want %q", got.HDRType, tc.wantHDR)
			}
			if got.IMDbID != tc.wantIMDb {
				t.Errorf("IMDbID = %q, want %q", got.IMDbID, tc.wantIMDb)
			}
		})
	}
}

func TestTitleResolverIMDbAndCache(t *testing.T) {
	var hits atomic.Int32
	imdbSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if r.URL.Path != "/suggestion/t/tt0245429.json" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(`{"d":[{"id":"tt0245429","l":"Spirited Away","y":2001}]}`))
	}))
	defer imdbSrv.Close()

	cachePath := filepath.Join(t.TempDir(), "imdb-cache.json")
	resolver := NewTitleResolver(cachePath)
	resolver.imdbBaseURL = imdbSrv.URL
	resolver.wikidataURL = imdbSrv.URL + "/unused"

	got := resolver.Resolve(context.Background(), "TT0245429")
	if got != "Spirited Away" {
		t.Fatalf("Resolve() = %q, want %q", got, "Spirited Away")
	}
	if hits.Load() != 1 {
		t.Fatalf("expected 1 HTTP call, got %d", hits.Load())
	}

	// Second call should hit in-memory cache.
	if got2 := resolver.Resolve(context.Background(), "tt0245429"); got2 != "Spirited Away" {
		t.Fatalf("cached Resolve() = %q, want %q", got2, "Spirited Away")
	}
	if hits.Load() != 1 {
		t.Fatalf("expected in-memory cache hit, got %d HTTP calls", hits.Load())
	}

	// New resolver instance should load from persisted JSON cache without HTTP calls.
	reloaded := NewTitleResolver(cachePath)
	reloaded.imdbBaseURL = imdbSrv.URL
	reloaded.wikidataURL = imdbSrv.URL + "/unused"
	if got3 := reloaded.Resolve(context.Background(), "tt0245429"); got3 != "Spirited Away" {
		t.Fatalf("disk-cached Resolve() = %q, want %q", got3, "Spirited Away")
	}
	if hits.Load() != 1 {
		t.Fatalf("expected disk cache hit, got %d HTTP calls", hits.Load())
	}
}

func TestTitleResolverWikidataFallback(t *testing.T) {
	imdbSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "unavailable", http.StatusServiceUnavailable)
	}))
	defer imdbSrv.Close()

	wikiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"results":{"bindings":[{"label":{"type":"literal","xml:lang":"en","value":"Parasite"}}]}}`))
	}))
	defer wikiSrv.Close()

	resolver := NewTitleResolver("")
	resolver.imdbBaseURL = imdbSrv.URL
	resolver.wikidataURL = wikiSrv.URL

	got := resolver.Resolve(context.Background(), "tt6751668")
	if got != "Parasite" {
		t.Fatalf("Wikidata fallback Resolve() = %q, want %q", got, "Parasite")
	}
}
