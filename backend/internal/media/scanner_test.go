package media

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"directstreamer/internal/config"
)

func TestClassifyProbeOutput(t *testing.T) {
	cases := []struct {
		name string
		raw  string
		want string
	}{
		{"DV Profile 7", "side_data_type=DOVI configuration record\ndv_profile=7\n", "◗◖ Dolby Vision Profile 7"},
		{"DV Profile 8", "codec_tag_string=dvh1\nprofile=8\n", "◗◖ Dolby Vision Profile 8"},
		{"DV Profile 5 via dvhe", "codec_tag_string=dvhe\ndv_profile=5\n", "◗◖ Dolby Vision Profile 5"},
		{"DV dv_profile precedence", "TAG:note=profile=7\nside_data_type=DOVI configuration record\ndv_profile=8\n", "◗◖ Dolby Vision Profile 8"},
		{"HDR10", "color_transfer=smpte2084\ncolor_primaries=bt2020\n", "HDR10 / HLG"},
		{"HDR10 via mastering display metadata", "color_transfer=unknown\ncolor_primaries=unknown\n[SIDE_DATA]\nside_data_type=Mastering display metadata\n[/SIDE_DATA]\n", "HDR10 / HLG"},
		{"HDR10 via content light level metadata", "color_transfer=unknown\n[SIDE_DATA]\nside_data_type=Content light level metadata\nmax_content=1000\n[/SIDE_DATA]\n", "HDR10 / HLG"},
		{"HDR10+ via dynamic metadata", "color_transfer=unknown\n[SIDE_DATA]\nside_data_type=HDR Dynamic Metadata SMPTE2094-40\n[/SIDE_DATA]\n", "HDR10 / HLG"},
		{"SDR", "color_transfer=bt709\n", "SDR"},
	}
	for _, tc := range cases {
		if got := ClassifyProbeOutput(tc.raw); got != tc.want {
			t.Errorf("%s: got %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestScannerSidecarsAndHiddenFolders(t *testing.T) {
	mediaDir := t.TempDir()
	cfgPath := filepath.Join(t.TempDir(), "config.json")
	store := config.NewStore(cfgPath)
	cfg := store.Get()
	cfg.HideFolders = "Extras, Sample"
	if err := store.Update(cfg); err != nil {
		t.Fatal(err)
	}

	mustWrite := func(rel string) {
		full := filepath.Join(mediaDir, rel)
		if err := os.MkdirAll(filepath.Dir(full), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte("test"), 0644); err != nil {
			t.Fatal(err)
		}
	}

	mustWrite("Movies/Test's Movie.mkv")
	mustWrite("Movies/Test's Movie.srt")
	mustWrite("Movies/Test's Movie.eac3.mka")
	mustWrite("Extras/Bonus.mkv")

	scanner := NewScanner(mediaDir, "10.0.0.1", "8282", store)
	scanner.SetProbeFunc(func(string) string { return "HDR10 / HLG" })
	scanner.BuildFileList()

	var items []FileItem
	if err := json.Unmarshal(scanner.CachedFilesJSON(), &items); err != nil {
		t.Fatalf("unmarshal failed: %v", err)
	}
	if len(items) != 1 {
		t.Fatalf("expected 1 visible file, got %d: %+v", len(items), items)
	}
	if items[0].Name != "Test's Movie.mkv" {
		t.Fatalf("unexpected name: %q", items[0].Name)
	}
	if items[0].SubtitleURL == "" || items[0].AudioURL == "" {
		t.Fatalf("expected sidecar URLs to be populated: %+v", items[0])
	}
	if !IsSidecarFile("foo.eac3.mka") || !IsSidecarFile("bar.srt") || !IsSidecarFile("poster.jpg") || IsSidecarFile("movie.mkv") {
		t.Fatalf("IsSidecarFile returned unexpected result")
	}
	if !IsPosterFile("a.jpeg") || !IsPosterFile("b.JPG") || !IsPosterFile("c.png") || IsPosterFile("d.mkv") {
		t.Fatalf("IsPosterFile returned unexpected result")
	}
}

func TestScannerPosterSidecars(t *testing.T) {
	mediaDir := t.TempDir()
	cfgPath := filepath.Join(t.TempDir(), "config.json")
	store := config.NewStore(cfgPath)

	mustWrite := func(rel string) {
		full := filepath.Join(mediaDir, rel)
		if err := os.MkdirAll(filepath.Dir(full), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte("test"), 0644); err != nil {
			t.Fatal(err)
		}
	}

	mustWrite("a_jpeg.mkv")
	mustWrite("a_jpeg.jpeg")
	mustWrite("b_jpg.mkv")
	mustWrite("b_jpg.jpg")
	mustWrite("c_png.mp4")
	mustWrite("c_png.png")
	mustWrite("d_none.mkv")

	scanner := NewScanner(mediaDir, "10.0.0.1", "8282", store)
	scanner.SetProbeFunc(func(string) string { return "SDR" })
	scanner.BuildFileList()

	var items []FileItem
	if err := json.Unmarshal(scanner.CachedFilesJSON(), &items); err != nil {
		t.Fatalf("unmarshal failed: %v", err)
	}
	byName := make(map[string]FileItem, len(items))
	for _, it := range items {
		byName[it.Name] = it
	}

	if got := byName["a_jpeg.mkv"].PosterURL; got != "http://10.0.0.1:8282/stream/a_jpeg.jpeg" {
		t.Errorf("a_jpeg.mkv poster = %q, want .jpeg URL", got)
	}
	if got := byName["b_jpg.mkv"].PosterURL; got != "http://10.0.0.1:8282/stream/b_jpg.jpg" {
		t.Errorf("b_jpg.mkv poster = %q, want .jpg URL", got)
	}
	if got := byName["c_png.mp4"].PosterURL; got != "http://10.0.0.1:8282/stream/c_png.png" {
		t.Errorf("c_png.mp4 poster = %q, want .png URL", got)
	}
	if got := byName["d_none.mkv"].PosterURL; got != "" {
		t.Errorf("d_none.mkv poster = %q, want empty", got)
	}
}

func TestScannerPopulatesIMDbTitleAndFallsBack(t *testing.T) {
	mediaDir := t.TempDir()
	cfgPath := filepath.Join(t.TempDir(), "config.json")
	store := config.NewStore(cfgPath)

	for _, name := range []string{"sen_to_chihiro.mkv", "home_video.mkv"} {
		if err := os.WriteFile(filepath.Join(mediaDir, name), []byte("data"), 0644); err != nil {
			t.Fatal(err)
		}
	}

	scanner := NewScanner(mediaDir, "10.0.0.1", "8282", store)
	scanner.SetMediaProbeFunc(func(path string) ProbeResult {
		if filepath.Base(path) == "sen_to_chihiro.mkv" {
			return ProbeResult{HDRType: "HDR10 / HLG", IMDbID: "tt0245429"}
		}
		return ProbeResult{HDRType: "SDR"}
	})
	scanner.SetTitleLookupFunc(func(_ context.Context, imdbID string) string {
		if imdbID == "tt0245429" {
			return "Spirited Away"
		}
		return ""
	})
	scanner.BuildFileList()

	var items []FileItem
	if err := json.Unmarshal(scanner.CachedFilesJSON(), &items); err != nil {
		t.Fatalf("unmarshal failed: %v", err)
	}
	byName := make(map[string]FileItem, len(items))
	for _, it := range items {
		byName[it.Name] = it
	}

	if got := byName["sen_to_chihiro.mkv"]; got.Title != "Spirited Away" || got.IMDbID != "tt0245429" {
		t.Errorf("sen_to_chihiro.mkv = %+v, want Title=Spirited Away, IMDbID=tt0245429", got)
	}
	if got := byName["home_video.mkv"]; got.Title != "" || got.IMDbID != "" {
		t.Errorf("home_video.mkv = %+v, want empty Title and IMDbID", got)
	}
}
