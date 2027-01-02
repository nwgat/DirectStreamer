package audio

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"sync/atomic"
	"testing"
	"time"

	"directstreamer/internal/config"
)

func TestBuildFFmpegArgs(t *testing.T) {
	cfg := config.AppConfig{
		EncAudioCodec:    "eac3",
		EncAudioBitrate:  "640k",
		EncAudioBitdepth: "16",
		EncAudioCh:       "6",
	}
	got := BuildFFmpegArgs("/media/movie.mkv", "/cache/out.tmp.mka", cfg)
	want := []string{
		"-y", "-v", "error",
		"-i", "/media/movie.mkv",
		"-map", "0:a:0",
		"-vn", "-sn", "-dn",
		"-c:a", "eac3",
		"-af", "aresample=async=1:first_pts=0",
		"-b:a", "640k",
		"-ac", "6",
		"-f", "matroska", "/cache/out.tmp.mka",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("eac3 args mismatch:\ngot:  %v\nwant: %v", got, want)
	}

	flacCfg := config.AppConfig{
		EncAudioCodec:    "flac",
		EncAudioBitrate:  "640k",
		EncAudioBitdepth: "24",
		EncAudioCh:       "8",
	}
	gotFlac := BuildFFmpegArgs("/media/movie.mkv", "/cache/out.tmp.flac", flacCfg)
	wantFlac := []string{
		"-y", "-v", "error",
		"-i", "/media/movie.mkv",
		"-map", "0:a:0",
		"-vn", "-sn", "-dn",
		"-c:a", "flac",
		"-af", "aresample=async=1:first_pts=0",
		"-sample_fmt", "s32",
		"-bits_per_raw_sample", "24",
		"-ac", "8",
		"-f", "flac", "/cache/out.tmp.flac",
	}
	if !reflect.DeepEqual(gotFlac, wantFlac) {
		t.Fatalf("flac args mismatch:\ngot:  %v\nwant: %v", gotFlac, wantFlac)
	}

	normCfg := config.AppConfig{
		EncAudioCodec:    "eac3",
		EncAudioBitrate:  "640k",
		EncAudioBitdepth: "16",
		EncAudioCh:       "2",
		EncAudioNorm:     "yes",
	}
	gotNorm := BuildFFmpegArgs("/media/movie.mkv", "/cache/out.tmp.mka", normCfg)
	wantNorm := []string{
		"-y", "-v", "error",
		"-i", "/media/movie.mkv",
		"-map", "0:a:0",
		"-vn", "-sn", "-dn",
		"-c:a", "eac3",
		"-af", "loudnorm=I=-14:TP=-1.5:LRA=11,aresample=48000:async=1:first_pts=0",
		"-b:a", "640k",
		"-ac", "2",
		"-f", "matroska", "/cache/out.tmp.mka",
	}
	if !reflect.DeepEqual(gotNorm, wantNorm) {
		t.Fatalf("loudnorm args mismatch:\ngot:  %v\nwant: %v", gotNorm, wantNorm)
	}

	noNormCfg := normCfg
	noNormCfg.EncAudioNorm = "no"
	if CacheFileName("movie.mkv", 100, 200, normCfg) == CacheFileName("movie.mkv", 100, 200, noNormCfg) {
		t.Fatalf("expected distinct cache filename when enc_audio_norm is enabled")
	}

	subCfg := config.AppConfig{
		EncAudioCodec:    "flac",
		EncAudioBitrate:  "640k",
		EncAudioBitdepth: "16",
		EncAudioCh:       "2.1",
		EncAudioNorm:     "yes",
	}
	gotSub := BuildFFmpegArgs("/media/movie.mkv", "/cache/out.tmp.flac", subCfg)
	wantSub := []string{
		"-y", "-v", "error",
		"-i", "/media/movie.mkv",
		"-map", "0:a:0",
		"-vn", "-sn", "-dn",
		"-c:a", "flac",
		"-af", "loudnorm=I=-14:TP=-1.5:LRA=11,aresample=48000:async=1:first_pts=0,aformat=channel_layouts=2.1",
		"-sample_fmt", "s16",
		"-f", "flac", "/cache/out.tmp.flac",
	}
	if !reflect.DeepEqual(gotSub, wantSub) {
		t.Fatalf("2.1 loudnorm args mismatch:\ngot:  %v\nwant: %v", gotSub, wantSub)
	}
}

func TestFlacPipelineArgsAndThreads(t *testing.T) {
	cfg := config.AppConfig{
		EncAudioCodec:    "flac",
		EncAudioBitdepth: "24",
		EncAudioCh:       "6",
		EncAudioNorm:     "yes",
	}
	gotWav := BuildFFmpegWavArgs("/media/movie.mkv", cfg)
	wantWav := []string{
		"-y", "-v", "error",
		"-i", "/media/movie.mkv",
		"-map", "0:a:0",
		"-vn", "-sn", "-dn",
		"-af", "loudnorm=I=-14:TP=-1.5:LRA=11,aresample=48000:async=1:first_pts=0",
		"-c:a", "pcm_s24le",
		"-ac", "6",
		"-f", "wav", "-",
	}
	if !reflect.DeepEqual(gotWav, wantWav) {
		t.Fatalf("wav pipe args mismatch:\ngot:  %v\nwant: %v", gotWav, wantWav)
	}

	gotFlac := BuildFlacArgs("/cache/out.tmp.flac", 6)
	wantFlac := []string{
		"--silent", "--force", "--ignore-chunk-sizes",
		"-j", "6", "-5", "-", "-o", "/cache/out.tmp.flac",
	}
	if !reflect.DeepEqual(gotFlac, wantFlac) {
		t.Fatalf("flac cli args mismatch:\ngot:  %v\nwant: %v", gotFlac, wantFlac)
	}

	gotFlacST := buildFlacArgs("/cache/out.tmp.flac", 6, false)
	wantFlacST := []string{
		"--silent", "--force", "--ignore-chunk-sizes",
		"-5", "-", "-o", "/cache/out.tmp.flac",
	}
	if !reflect.DeepEqual(gotFlacST, wantFlacST) {
		t.Fatalf("single-threaded flac cli args mismatch:\ngot:  %v\nwant: %v", gotFlacST, wantFlacST)
	}

	if got := flacThreads(8, 1); got != 7 {
		t.Fatalf("flacThreads(8, 1) = %d, want 7", got)
	}
	if got := flacThreads(8, 2); got != 3 {
		t.Fatalf("flacThreads(8, 2) = %d, want 3", got)
	}
	if got := flacThreads(8, 7); got != 1 {
		t.Fatalf("flacThreads(8, 7) = %d, want 1", got)
	}
	if got := flacThreads(2, 4); got != 1 {
		t.Fatalf("flacThreads(2, 4) = %d, want 1", got)
	}

	flacName := CacheFileName("movie.mkv", 100, 200, cfg)
	if filepath.Ext(flacName) != ".flac" {
		t.Fatalf("expected .flac cache extension, got %q", flacName)
	}
	eac3Cfg := cfg
	eac3Cfg.EncAudioCodec = "eac3"
	eac3Name := CacheFileName("movie.mkv", 100, 200, eac3Cfg)
	if filepath.Ext(eac3Name) != ".mka" {
		t.Fatalf("expected .mka cache extension, got %q", eac3Name)
	}
}

func TestDynaudnormArgsAndCacheKey(t *testing.T) {
	cfg := config.AppConfig{
		EncAudioCodec:    "flac",
		EncAudioBitdepth: "16",
		EncAudioCh:       "2",
		EncAudioNorm:     "dynaudnorm",
	}
	gotWav := BuildFFmpegWavArgs("/media/movie.mkv", cfg)
	wantWav := []string{
		"-y", "-v", "error",
		"-i", "/media/movie.mkv",
		"-map", "0:a:0",
		"-vn", "-sn", "-dn",
		"-af", "dynaudnorm=f=150:g=15:m=5:p=0.9,aresample=async=1:first_pts=0",
		"-c:a", "pcm_s16le",
		"-ac", "2",
		"-f", "wav", "-",
	}
	if !reflect.DeepEqual(gotWav, wantWav) {
		t.Fatalf("dynaudnorm wav args mismatch:\ngot:  %v\nwant: %v", gotWav, wantWav)
	}

	dynName := CacheFileName("movie.mkv", 100, 200, cfg)
	yesCfg := cfg
	yesCfg.EncAudioNorm = "yes"
	loudCfg := cfg
	loudCfg.EncAudioNorm = "loudnorm"
	noCfg := cfg
	noCfg.EncAudioNorm = "no"
	clientCfg := cfg
	clientCfg.EncAudioNorm = "client"

	if CacheFileName("movie.mkv", 100, 200, yesCfg) != CacheFileName("movie.mkv", 100, 200, loudCfg) {
		t.Fatalf("expected yes and loudnorm to share the same cache key")
	}
	if CacheFileName("movie.mkv", 100, 200, clientCfg) != CacheFileName("movie.mkv", 100, 200, noCfg) {
		t.Fatalf("expected client and no to share the same untouched audio cache key")
	}
	if dynName == CacheFileName("movie.mkv", 100, 200, yesCfg) || dynName == CacheFileName("movie.mkv", 100, 200, noCfg) {
		t.Fatalf("expected dynaudnorm cache key to be distinct from loudnorm and no")
	}
}

func TestClientEBUR128AndLoudnessCache(t *testing.T) {
	cfg := config.AppConfig{
		EncAudioCodec:    "flac",
		EncAudioBitdepth: "16",
		EncAudioCh:       "2",
		EncAudioNorm:     "client",
	}
	gotWav := BuildFFmpegWavArgs("/media/movie.mkv", cfg)
	wantWav := []string{
		"-y", "-hide_banner", "-nostats", "-v", "info",
		"-i", "/media/movie.mkv",
		"-map", "0:a:0",
		"-vn", "-sn", "-dn",
		"-af", "ebur128=peak=sample:framelog=quiet,aresample=async=1:first_pts=0",
		"-c:a", "pcm_s16le",
		"-ac", "2",
		"-f", "wav", "-",
	}
	if !reflect.DeepEqual(gotWav, wantWav) {
		t.Fatalf("client ebur128 wav args mismatch:\ngot:  %v\nwant: %v", gotWav, wantWav)
	}

	sampleStderr := `
[Parsed_ebur128_0 @ 0x55] Summary:

  Integrated loudness:
    I:         -23.4 LUFS
    Threshold: -33.7 LUFS

  Loudness range:
    LRA:        11.2 LU

  Sample peak:
    Peak:       -1.2 dBFS
`
	info, ok := ParseEBUR128Summary(sampleStderr)
	if !ok || info.LUFS != -23.4 || info.Peak != -1.2 {
		t.Fatalf("ParseEBUR128Summary got (%+v, %v), want (-23.4, -1.2, true)", info, ok)
	}

	silentStderr := `
Summary:
  Integrated loudness:
    I:         -70.0 LUFS
`
	if _, ok := ParseEBUR128Summary(silentStderr); ok {
		t.Fatalf("expected -70.0 LUFS silent track to be rejected")
	}

	cachePath := filepath.Join(t.TempDir(), "loudness-cache.json")
	cache := NewLoudnessCache(cachePath)
	cache.Set("movies/film.mkv", 1000, 2000, info)

	reloaded := NewLoudnessCache(cachePath)
	gotInfo, ok := reloaded.Get("movies/film.mkv", 1000, 2000)
	if !ok || gotInfo != info {
		t.Fatalf("reloaded LoudnessCache got (%+v, %v), want (%+v, true)", gotInfo, ok, info)
	}

	// Verify standalone EnqueueAnalyze populates cache and fires onComplete.
	mediaFile := filepath.Join(t.TempDir(), "film.mkv")
	if err := os.WriteFile(mediaFile, []byte("video"), 0644); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(mediaFile)
	if err != nil {
		t.Fatal(err)
	}

	done := make(chan struct{}, 1)
	tr := NewTranscoder(t.TempDir(), func() {
		select {
		case done <- struct{}{}:
		default:
		}
	})
	tr.SetLoudnessCache(cache)
	tr.analyzeFunc = func(ctx context.Context, inputPath string) (LoudnessInfo, error) {
		return LoudnessInfo{LUFS: -21.5, Peak: -0.8}, nil
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go tr.Start(ctx)
	tr.EnqueueAnalyze(mediaFile, "film.mkv", fi)

	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for loudness analysis")
	}

	gotAnalyzed, ok := tr.LookupLoudness("film.mkv", fi)
	if !ok || gotAnalyzed.LUFS != -21.5 || gotAnalyzed.Peak != -0.8 {
		t.Fatalf("LookupLoudness got (%+v, %v), want (-21.5, -0.8, true)", gotAnalyzed, ok)
	}
}

func TestTranscoderVerifySuccessAndRejectCorrupt(t *testing.T) {
	cacheDir := t.TempDir()
	mediaFile := filepath.Join(t.TempDir(), "movie.mkv")
	if err := os.WriteFile(mediaFile, []byte("video"), 0644); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(mediaFile)
	if err != nil {
		t.Fatal(err)
	}

	cfg := config.Default()
	cfg.EncAudio = "yes"

	// 1. Corrupt output must be deleted and not finalized.
	trBad := NewTranscoder(cacheDir, func() { t.Error("onComplete should not run on corrupt output") })
	trBad.encodeFunc = func(ctx context.Context, in, out string, c config.AppConfig) error {
		return os.WriteFile(out, []byte("corrupt"), 0644)
	}
	trBad.verifyFunc = func(ctx context.Context, filePath string) error {
		return errors.New("corrupt frame")
	}

	ctx, cancel := context.WithCancel(context.Background())
	go trBad.Start(ctx)
	trBad.Enqueue(mediaFile, "movie.mkv", info, cfg)
	time.Sleep(100 * time.Millisecond)
	cancel()

	if _, ok := trBad.Lookup("movie.mkv", info, cfg); ok {
		t.Fatalf("corrupt audio file should not be cached")
	}

	// 2. Valid output must be finalized and trigger onComplete.
	done := make(chan struct{}, 1)
	trGood := NewTranscoder(cacheDir, func() {
		select {
		case done <- struct{}{}:
		default:
		}
	})
	trGood.encodeFunc = func(ctx context.Context, in, out string, c config.AppConfig) error {
		return os.WriteFile(out, []byte("valid-mka-bytes"), 0644)
	}
	trGood.verifyFunc = func(ctx context.Context, filePath string) error {
		return nil
	}

	ctx2, cancel2 := context.WithCancel(context.Background())
	defer cancel2()
	go trGood.Start(ctx2)
	trGood.Enqueue(mediaFile, "movie.mkv", info, cfg)

	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for transcoder completion")
	}

	if name, ok := trGood.Lookup("movie.mkv", info, cfg); !ok || name == "" {
		t.Fatalf("expected verified audio file to be cached")
	}
}

func TestDefaultWorkers(t *testing.T) {
	cases := []struct {
		cpus int
		want int
	}{
		{0, 1},
		{1, 1},
		{2, 1},
		{4, 3},
		{8, 7},
	}
	for _, tc := range cases {
		if got := defaultWorkers(tc.cpus); got != tc.want {
			t.Fatalf("defaultWorkers(%d) = %d, want %d", tc.cpus, got, tc.want)
		}
	}
}

func TestTranscoderRunsJobsConcurrently(t *testing.T) {
	cacheDir := t.TempDir()
	mediaDir := t.TempDir()
	cfg := config.Default()
	cfg.EncAudio = "yes"

	var active int32
	var maxActive int32
	done := make(chan struct{}, 2)

	tr := NewTranscoder(cacheDir, func() {
		done <- struct{}{}
	})
	tr.workers = 2
	tr.encodeFunc = func(ctx context.Context, in, out string, c config.AppConfig) error {
		cur := atomic.AddInt32(&active, 1)
		for {
			prev := atomic.LoadInt32(&maxActive)
			if cur <= prev || atomic.CompareAndSwapInt32(&maxActive, prev, cur) {
				break
			}
		}
		time.Sleep(80 * time.Millisecond)
		atomic.AddInt32(&active, -1)
		return os.WriteFile(out, []byte("ok"), 0644)
	}
	tr.verifyFunc = func(ctx context.Context, filePath string) error {
		return nil
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go tr.Start(ctx)

	for _, name := range []string{"a.mkv", "b.mkv"} {
		p := filepath.Join(mediaDir, name)
		if err := os.WriteFile(p, []byte("video"), 0644); err != nil {
			t.Fatal(err)
		}
		info, err := os.Stat(p)
		if err != nil {
			t.Fatal(err)
		}
		tr.Enqueue(p, name, info, cfg)
	}

	for i := 0; i < 2; i++ {
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for concurrent transcode jobs")
		}
	}

	if got := atomic.LoadInt32(&maxActive); got < 2 {
		t.Fatalf("expected at least 2 concurrent jobs, got maxActive=%d", got)
	}
}

func TestLowPriorityCmd(t *testing.T) {
	cmd := lowPriorityCmd(context.Background(), "ffmpeg", "-v", "error", "-i", "in.mkv", "out.mka")
	if filepath.Base(cmd.Path) == "nice" {
		wantArgs := []string{cmd.Path, "-n", "19", "ffmpeg", "-v", "error", "-i", "in.mkv", "out.mka"}
		if !reflect.DeepEqual(cmd.Args, wantArgs) {
			t.Fatalf("nice args mismatch:\ngot:  %v\nwant: %v", cmd.Args, wantArgs)
		}
		return
	}
	wantArgs := []string{"ffmpeg", "-v", "error", "-i", "in.mkv", "out.mka"}
	if !reflect.DeepEqual(cmd.Args, wantArgs) {
		t.Fatalf("fallback args mismatch:\ngot:  %v\nwant: %v", cmd.Args, wantArgs)
	}
}

func TestResolveWorkers(t *testing.T) {
	cases := []struct {
		raw  string
		cpus int
		want int
	}{
		{"", 4, 3},
		{"auto", 8, 7},
		{"AUTO", 2, 1},
		{"0", 4, 3},
		{"-2", 4, 3},
		{"abc", 4, 3},
		{"1", 8, 1},
		{"4", 8, 4},
		{" 6 ", 8, 6},
	}
	for _, tc := range cases {
		if got := ResolveWorkers(tc.raw, tc.cpus); got != tc.want {
			t.Fatalf("ResolveWorkers(%q, %d) = %d, want %d", tc.raw, tc.cpus, got, tc.want)
		}
	}
}

