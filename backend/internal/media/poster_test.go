package media

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"directstreamer/internal/config"
)

func TestParseEmbeddedPosterJSON(t *testing.T) {
	cases := []struct {
		name      string
		raw       string
		wantOK    bool
		wantIndex int
		wantMime  string
		wantExt   string
	}{
		{
			name: "prefers portrait cover.jpg over landscape and font",
			raw: `{
				"streams": [
					{"index": 3, "tags": {"filename": "font.ttf", "mimetype": "font/ttf"}},
					{"index": 4, "tags": {"filename": "cover_land.jpg", "mimetype": "image/jpeg"}},
					{"index": 5, "tags": {"filename": "cover.jpg", "mimetype": "image/jpeg"}}
				]
			}`,
			wantOK:    true,
			wantIndex: 5,
			wantMime:  "image/jpeg",
			wantExt:   ".jpg",
		},
		{
			name: "supports uppercase tags and png",
			raw: `{
				"streams": [
					{"index": 6, "tags": {"FILENAME": "POSTER.PNG", "MIMETYPE": "IMAGE/PNG"}}
				]
			}`,
			wantOK:    true,
			wantIndex: 6,
			wantMime:  "image/png",
			wantExt:   ".png",
		},
		{
			name: "falls back to filename extension when mimetype missing",
			raw: `{
				"streams": [
					{"index": 2, "tags": {"filename": "artwork.jpeg"}}
				]
			}`,
			wantOK:    true,
			wantIndex: 2,
			wantMime:  "image/jpeg",
			wantExt:   ".jpg",
		},
		{
			name: "ignores non-image attachments",
			raw: `{
				"streams": [
					{"index": 3, "tags": {"filename": "subs.ttf", "mimetype": "application/x-truetype-font"}}
				]
			}`,
			wantOK: false,
		},
		{
			name:   "invalid json",
			raw:    `{bad`,
			wantOK: false,
		},
	}

	for _, tc := range cases {
		got, ok := ParseEmbeddedPosterJSON([]byte(tc.raw))
		if ok != tc.wantOK {
			t.Errorf("%s: ok = %v, want %v", tc.name, ok, tc.wantOK)
			continue
		}
		if !ok {
			continue
		}
		if got.StreamIndex != tc.wantIndex || got.MimeType != tc.wantMime || got.Ext != tc.wantExt {
			t.Errorf("%s: got %+v, want index=%d mime=%s ext=%s", tc.name, got, tc.wantIndex, tc.wantMime, tc.wantExt)
		}
	}
}

func TestScannerEmbeddedMKVPosterOption(t *testing.T) {
	mediaDir := t.TempDir()
	cfgPath := filepath.Join(t.TempDir(), "config.json")
	store := config.NewStore(cfgPath)

	mustWrite := func(name string) {
		if err := os.WriteFile(filepath.Join(mediaDir, name), []byte("data"), 0644); err != nil {
			t.Fatal(err)
		}
	}
	mustWrite("embedded.mkv")
	mustWrite("sidecar.mkv")
	mustWrite("sidecar.jpg")
	mustWrite("video.mp4")

	probeCalls := make(map[string]int)
	scanner := NewScanner(mediaDir, "10.0.0.1", "8282", store)
	scanner.SetProbeFunc(func(string) string { return "SDR" })
	scanner.SetPosterProbeFunc(func(path string) (EmbeddedPoster, bool) {
		base := filepath.Base(path)
		probeCalls[base]++
		if base == "embedded.mkv" {
			return EmbeddedPoster{StreamIndex: 4, MimeType: "image/jpeg", Ext: ".jpg"}, true
		}
		return EmbeddedPoster{}, false
	})

	// Disabled by default: should not probe or set /poster/ URL.
	scanner.BuildFileList()
	if len(probeCalls) != 0 {
		t.Fatalf("expected 0 poster probes when mkv_poster=no, got %+v", probeCalls)
	}
	var items []FileItem
	if err := json.Unmarshal(scanner.CachedFilesJSON(), &items); err != nil {
		t.Fatal(err)
	}
	byName := make(map[string]FileItem, len(items))
	for _, it := range items {
		byName[it.Name] = it
	}
	if byName["embedded.mkv"].PosterURL != "" {
		t.Fatalf("expected empty poster_url when disabled, got %q", byName["embedded.mkv"].PosterURL)
	}

	// Enable mkv_poster: should probe only embedded.mkv (sidecar.mkv has sidecar, video.mp4 is not MKV).
	cfg := store.Get()
	cfg.MkvPoster = "yes"
	if err := store.Update(cfg); err != nil {
		t.Fatal(err)
	}
	scanner.BuildFileList()
	if probeCalls["embedded.mkv"] != 1 || probeCalls["sidecar.mkv"] != 0 || probeCalls["video.mp4"] != 0 {
		t.Fatalf("unexpected probe calls: %+v", probeCalls)
	}
	if err := json.Unmarshal(scanner.CachedFilesJSON(), &items); err != nil {
		t.Fatal(err)
	}
	byName = make(map[string]FileItem, len(items))
	for _, it := range items {
		byName[it.Name] = it
	}
	if got := byName["embedded.mkv"].PosterURL; got != "http://10.0.0.1:8282/poster/embedded.mkv" {
		t.Errorf("embedded.mkv poster = %q, want /poster/embedded.mkv URL", got)
	}
	if got := byName["sidecar.mkv"].PosterURL; got != "http://10.0.0.1:8282/stream/sidecar.jpg" {
		t.Errorf("sidecar.mkv poster = %q, want sidecar URL", got)
	}

	// Rescan should reuse cached PosterChecked result.
	scanner.BuildFileList()
	if probeCalls["embedded.mkv"] != 1 {
		t.Fatalf("expected cached poster probe, got %d calls", probeCalls["embedded.mkv"])
	}
}
