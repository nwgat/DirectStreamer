package audio

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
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
	gotFlac := BuildFFmpegArgs("/media/movie.mkv", "/cache/out.tmp.mka", flacCfg)
	wantFlac := []string{
		"-y", "-v", "error",
		"-i", "/media/movie.mkv",
		"-map", "0:a:0",
		"-vn", "-sn", "-dn",
		"-c:a", "flac",
		"-sample_fmt", "s32",
		"-bits_per_raw_sample", "24",
		"-ac", "8",
		"-f", "matroska", "/cache/out.tmp.mka",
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
		"-af", "loudnorm=I=-14:TP=-1.5:LRA=11",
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
	gotSub := BuildFFmpegArgs("/media/movie.mkv", "/cache/out.tmp.mka", subCfg)
	wantSub := []string{
		"-y", "-v", "error",
		"-i", "/media/movie.mkv",
		"-map", "0:a:0",
		"-vn", "-sn", "-dn",
		"-c:a", "flac",
		"-af", "loudnorm=I=-14:TP=-1.5:LRA=11,aformat=channel_layouts=2.1",
		"-sample_fmt", "s16",
		"-f", "matroska", "/cache/out.tmp.mka",
	}
	if !reflect.DeepEqual(gotSub, wantSub) {
		t.Fatalf("2.1 loudnorm args mismatch:\ngot:  %v\nwant: %v", gotSub, wantSub)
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
