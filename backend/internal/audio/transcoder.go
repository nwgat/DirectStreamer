package audio

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"

	"directstreamer/internal/config"
)

// Job represents a single audio transcoding or loudness-analysis request.
type Job struct {
	InputPath   string
	CleanPath   string
	CacheName   string
	Size        int64
	ModTimeUnix int64
	AnalyzeOnly bool
	Cfg         config.AppConfig
}

// Transcoder manages background ffmpeg audio transcoding with output verification.
type Transcoder struct {
	cacheDir      string
	onComplete    func()
	workers       int
	workersFunc   func() int
	loudnessCache *LoudnessCache

	encodeFunc  func(ctx context.Context, inputPath, outputPath string, cfg config.AppConfig) error
	verifyFunc  func(ctx context.Context, filePath string) error
	analyzeFunc func(ctx context.Context, inputPath string) (LoudnessInfo, error)

	mu       sync.Mutex
	inFlight map[string]struct{}
	queue    chan Job
}

// defaultWorkers returns numCPU - 1, clamped to at least 1 so one core stays free for the system.
func defaultWorkers(numCPU int) int {
	if numCPU <= 1 {
		return 1
	}
	return numCPU - 1
}

// ResolveWorkers parses a configured worker count string (e.g. "auto", "", "1", "4").
// Invalid or non-positive values fall back to defaultWorkers(numCPU).
func ResolveWorkers(raw string, numCPU int) int {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || strings.EqualFold(trimmed, "auto") {
		return defaultWorkers(numCPU)
	}
	if n, err := strconv.Atoi(trimmed); err == nil && n > 0 {
		return n
	}
	return defaultWorkers(numCPU)
}

// NewTranscoder creates a Transcoder storing verified outputs in cacheDir.
func NewTranscoder(cacheDir string, onComplete func()) *Transcoder {
	t := &Transcoder{
		cacheDir:    cacheDir,
		onComplete:  onComplete,
		workers:     defaultWorkers(runtime.NumCPU()),
		inFlight:    make(map[string]struct{}),
		queue:       make(chan Job, 256),
		verifyFunc:  VerifyAudioFile,
		analyzeFunc: AnalyzeLoudness,
	}
	return t
}

// SetLoudnessCache attaches a persistent LoudnessCache for EBU R128 metadata.
func (t *Transcoder) SetLoudnessCache(cache *LoudnessCache) {
	t.mu.Lock()
	t.loudnessCache = cache
	t.mu.Unlock()
}

// LookupLoudness returns cached EBU R128 loudness metadata for cleanPath if available.
func (t *Transcoder) LookupLoudness(cleanPath string, info os.FileInfo) (LoudnessInfo, bool) {
	t.mu.Lock()
	cache := t.loudnessCache
	t.mu.Unlock()
	if cache == nil {
		return LoudnessInfo{}, false
	}
	return cache.Get(cleanPath, info.Size(), info.ModTime().Unix())
}

// SetWorkersFunc configures a dynamic function that returns the maximum concurrent jobs.
func (t *Transcoder) SetWorkersFunc(fn func() int) {
	t.mu.Lock()
	t.workersFunc = fn
	t.mu.Unlock()
}

func (t *Transcoder) maxWorkers() int {
	t.mu.Lock()
	fn := t.workersFunc
	fallback := t.workers
	t.mu.Unlock()
	if fn != nil {
		if n := fn(); n > 0 {
			return n
		}
	}
	if fallback > 0 {
		return fallback
	}
	return defaultWorkers(runtime.NumCPU())
}

// Start cleans stale temporary files and processes transcoding jobs concurrently
// up to the configured worker limit (defaulting to leaving one CPU core free).
func (t *Transcoder) Start(ctx context.Context) {
	if err := os.MkdirAll(t.cacheDir, 0755); err != nil {
		log.Printf("⚠️ Could not create audio cache dir %s: %v", t.cacheDir, err)
		return
	}
	t.cleanStaleTempFiles()

	log.Printf("🎵 Audio transcoder started with %d worker(s) (%d CPU core(s) detected)", t.maxWorkers(), runtime.NumCPU())

	doneCh := make(chan struct{}, 256)
	active := 0
	var wg sync.WaitGroup

	for {
		for active >= t.maxWorkers() {
			select {
			case <-ctx.Done():
				wg.Wait()
				return
			case <-doneCh:
				active--
			}
		}

		select {
		case <-ctx.Done():
			wg.Wait()
			return
		case <-doneCh:
			active--
		case job := <-t.queue:
			active++
			wg.Add(1)
			go func(j Job) {
				defer func() {
					doneCh <- struct{}{}
					wg.Done()
				}()
				t.processJob(ctx, j)
			}(job)
		}
	}
}

func (t *Transcoder) cleanStaleTempFiles() {
	entries, err := os.ReadDir(t.cacheDir)
	if err != nil {
		return
	}
	for _, entry := range entries {
		name := entry.Name()
		if strings.HasSuffix(name, ".tmp.mka") || strings.HasSuffix(name, ".tmp.flac") {
			_ = os.Remove(filepath.Join(t.cacheDir, name))
		}
	}
}

// CacheFileName builds a deterministic cache filename for a media file and encoding settings.
func CacheFileName(cleanPath string, size int64, modTimeUnix int64, cfg config.AppConfig) string {
	codec := normalizeCodec(cfg.EncAudioCodec)
	key := fmt.Sprintf("%s|%d|%d|%s|%s|%s|%s",
		cleanPath, size, modTimeUnix, codec,
		strings.TrimSpace(cfg.EncAudioBitrate),
		strings.TrimSpace(cfg.EncAudioBitdepth),
		strings.TrimSpace(cfg.EncAudioCh),
	)
	sumKey := key + "|sync=1"
	switch normalizeMode(cfg.EncAudioNorm) {
	case "loudnorm":
		sumKey += "|norm=yes"
		if codec == "flac" {
			sumKey += "|ar=48000"
		}
	case "dynaudnorm":
		sumKey += "|norm=dynaudnorm"
	}
	sum := sha256.Sum256([]byte(sumKey))
	if codec == "flac" {
		return hex.EncodeToString(sum[:8]) + ".flac"
	}
	return hex.EncodeToString(sum[:8]) + "." + codec + ".mka"
}

// Lookup returns the cached transcoded filename if a valid non-empty file already exists.
func (t *Transcoder) Lookup(cleanPath string, info os.FileInfo, cfg config.AppConfig) (string, bool) {
	name := CacheFileName(cleanPath, info.Size(), info.ModTime().Unix(), cfg)
	stat, err := os.Stat(filepath.Join(t.cacheDir, name))
	if err == nil && !stat.IsDir() && stat.Size() > 0 {
		return name, true
	}
	return name, false
}

// Enqueue schedules a file for background transcoding if not already cached or queued.
func (t *Transcoder) Enqueue(inputPath, cleanPath string, info os.FileInfo, cfg config.AppConfig) {
	cacheName, exists := t.Lookup(cleanPath, info, cfg)
	if exists {
		return
	}

	t.mu.Lock()
	if _, active := t.inFlight[cacheName]; active {
		t.mu.Unlock()
		return
	}
	t.inFlight[cacheName] = struct{}{}
	t.mu.Unlock()

	job := Job{
		InputPath:   inputPath,
		CleanPath:   cleanPath,
		CacheName:   cacheName,
		Size:        info.Size(),
		ModTimeUnix: info.ModTime().Unix(),
		Cfg:         cfg,
	}

	select {
	case t.queue <- job:
	default:
		t.mu.Lock()
		delete(t.inFlight, cacheName)
		t.mu.Unlock()
		log.Printf("⚠️ Audio transcode queue full, skipping: %s", cleanPath)
	}
}

// EnqueueAnalyze schedules a standalone EBU R128 loudness scan for a file if not already cached or queued.
func (t *Transcoder) EnqueueAnalyze(inputPath, cleanPath string, info os.FileInfo) {
	if _, ok := t.LookupLoudness(cleanPath, info); ok {
		return
	}
	flightKey := "analyze:" + LoudnessKey(cleanPath, info.Size(), info.ModTime().Unix())
	t.mu.Lock()
	if _, active := t.inFlight[flightKey]; active {
		t.mu.Unlock()
		return
	}
	t.inFlight[flightKey] = struct{}{}
	t.mu.Unlock()

	job := Job{
		InputPath:   inputPath,
		CleanPath:   cleanPath,
		CacheName:   flightKey,
		Size:        info.Size(),
		ModTimeUnix: info.ModTime().Unix(),
		AnalyzeOnly: true,
	}

	select {
	case t.queue <- job:
	default:
		t.mu.Lock()
		delete(t.inFlight, flightKey)
		t.mu.Unlock()
		log.Printf("⚠️ Audio analysis queue full, skipping: %s", cleanPath)
	}
}

func (t *Transcoder) saveLoudness(job Job, info LoudnessInfo) {
	t.mu.Lock()
	cache := t.loudnessCache
	t.mu.Unlock()
	if cache != nil {
		cache.Set(job.CleanPath, job.Size, job.ModTimeUnix, info)
	}
}

func (t *Transcoder) processJob(ctx context.Context, job Job) {
	defer func() {
		t.mu.Lock()
		delete(t.inFlight, job.CacheName)
		t.mu.Unlock()
	}()

	if job.AnalyzeOnly {
		log.Printf("🔊 Analyzing audio loudness (ebur128): %s", job.CleanPath)
		info, err := t.analyzeFunc(ctx, job.InputPath)
		if err != nil {
			log.Printf("❌ Audio loudness analysis failed for %s: %v", job.CleanPath, err)
			return
		}
		t.saveLoudness(job, info)
		log.Printf("✅ Audio loudness analyzed: %s (I=%.1f LUFS, Peak=%.1f dBFS)", job.CleanPath, info.LUFS, info.Peak)
		if t.onComplete != nil {
			t.onComplete()
		}
		return
	}

	finalPath := filepath.Join(t.cacheDir, job.CacheName)
	if stat, err := os.Stat(finalPath); err == nil && stat.Size() > 0 {
		return
	}

	if err := os.MkdirAll(t.cacheDir, 0755); err != nil {
		log.Printf("❌ Audio transcode failed (mkdir): %v", err)
		return
	}

	ext := filepath.Ext(finalPath)
	tmpPath := strings.TrimSuffix(finalPath, ext) + ".tmp" + ext
	_ = os.Remove(tmpPath)

	log.Printf("🎵 Transcoding audio: %s (codec=%s, bitrate=%s, bitdepth=%s, ch=%s, norm=%s)",
		job.CleanPath,
		normalizeCodec(job.Cfg.EncAudioCodec),
		job.Cfg.EncAudioBitrate,
		job.Cfg.EncAudioBitdepth,
		job.Cfg.EncAudioCh,
		normalizeMode(job.Cfg.EncAudioNorm),
	)

	var measured *LoudnessInfo
	if t.encodeFunc != nil {
		if err := t.encodeFunc(ctx, job.InputPath, tmpPath, job.Cfg); err != nil {
			_ = os.Remove(tmpPath)
			log.Printf("❌ Audio transcode failed for %s: %v", job.CleanPath, err)
			return
		}
	} else {
		info, err := defaultEncodeWithLoudness(ctx, job.InputPath, tmpPath, job.Cfg)
		if err != nil {
			_ = os.Remove(tmpPath)
			log.Printf("❌ Audio transcode failed for %s: %v", job.CleanPath, err)
			return
		}
		measured = info
	}

	if err := t.verifyFunc(ctx, tmpPath); err != nil {
		_ = os.Remove(tmpPath)
		log.Printf("❌ Transcoded audio failed verification for %s: %v", job.CleanPath, err)
		return
	}

	if err := os.Rename(tmpPath, finalPath); err != nil {
		_ = os.Remove(tmpPath)
		log.Printf("❌ Could not finalize transcoded audio for %s: %v", job.CleanPath, err)
		return
	}

	if measured != nil {
		t.saveLoudness(job, *measured)
		log.Printf("✅ Audio transcoded & verified: %s -> %s (I=%.1f LUFS, Peak=%.1f dBFS)", job.CleanPath, job.CacheName, measured.LUFS, measured.Peak)
	} else {
		log.Printf("✅ Audio transcoded & verified: %s -> %s", job.CleanPath, job.CacheName)
	}
	if t.onComplete != nil {
		t.onComplete()
	}
}

func normalizeCodec(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "ac3":
		return "ac3"
	case "flac":
		return "flac"
	case "aac":
		return "aac"
	case "opus":
		return "opus"
	default:
		return "eac3"
	}
}

// NormalizeMode maps configured enc_audio_norm values to canonical mode names:
// "no", "loudnorm", "dynaudnorm", or "client".
func NormalizeMode(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "yes", "loudnorm":
		return "loudnorm"
	case "dynaudnorm":
		return "dynaudnorm"
	case "client", "ebur128":
		return "client"
	default:
		return "no"
	}
}

func normalizeMode(raw string) string {
	return NormalizeMode(raw)
}

func buildAudioFilters(cfg config.AppConfig) ([]string, bool) {
	var filters []string
	switch normalizeMode(cfg.EncAudioNorm) {
	case "loudnorm":
		// loudnorm outputs 192 kHz by default; resample to 48 kHz because FLAC keeps
		// 192 kHz which can hang Android TV audio HAL / S/PDIF PCM output.
		// async=1:first_pts=0 keeps audio locked to t=0 and compensates for gaps/delays.
		filters = append(filters, "loudnorm=I=-14:TP=-1.5:LRA=11", "aresample=48000:async=1:first_pts=0")
	case "dynaudnorm":
		filters = append(filters, "dynaudnorm=f=150:g=15:m=5:p=0.9", "aresample=async=1:first_pts=0")
	case "client":
		// Pass-through EBU R128 loudness & sample-peak measurement in the same decode pass
		// without altering audio samples; gain/limiting is applied on the Android TV player.
		filters = append(filters, "ebur128=peak=sample:framelog=quiet", "aresample=async=1:first_pts=0")
	default:
		// Align extracted audio to t=0 (padding initial delay or filling timestamp gaps)
		// so standalone .mka/.flac tracks stay in sync with video in MergingMediaSource.
		filters = append(filters, "aresample=async=1:first_pts=0")
	}

	ch := strings.TrimSpace(cfg.EncAudioCh)
	is21 := strings.EqualFold(ch, "2.1")
	if is21 {
		filters = append(filters, "aformat=channel_layouts=2.1")
	}
	return filters, is21
}

func ffmpegLogArgs(cfg config.AppConfig) []string {
	if normalizeMode(cfg.EncAudioNorm) == "client" {
		return []string{"-hide_banner", "-nostats", "-v", "info"}
	}
	return []string{"-v", "error"}
}

// BuildFFmpegArgs constructs the ffmpeg command arguments for transcoding the primary audio track.
func BuildFFmpegArgs(inputPath, outputPath string, cfg config.AppConfig) []string {
	codec := normalizeCodec(cfg.EncAudioCodec)
	args := []string{"-y"}
	args = append(args, ffmpegLogArgs(cfg)...)
	args = append(args,
		"-i", inputPath,
		"-map", "0:a:0",
		"-vn", "-sn", "-dn",
		"-c:a", codec,
	)

	if codec == "opus" {
		args = append(args, "-strict", "-2")
	}

	filters, is21 := buildAudioFilters(cfg)
	if len(filters) > 0 {
		args = append(args, "-af", strings.Join(filters, ","))
	}

	bitrate := strings.TrimSpace(cfg.EncAudioBitrate)
	if bitrate != "" && codec != "flac" {
		args = append(args, "-b:a", bitrate)
	}

	bitdepth := strings.TrimSpace(cfg.EncAudioBitdepth)
	if codec == "flac" {
		switch bitdepth {
		case "16":
			args = append(args, "-sample_fmt", "s16")
		case "24":
			args = append(args, "-sample_fmt", "s32", "-bits_per_raw_sample", "24")
		case "32":
			args = append(args, "-sample_fmt", "s32")
		}
	}

	ch := strings.TrimSpace(cfg.EncAudioCh)
	if ch != "" && !strings.EqualFold(ch, "auto") && !is21 {
		if n, err := strconv.Atoi(ch); err == nil && n > 0 {
			args = append(args, "-ac", strconv.Itoa(n))
		}
	}

	format := "matroska"
	if codec == "flac" {
		format = "flac"
	}
	args = append(args, "-f", format, outputPath)
	return args
}

// BuildFFmpegWavArgs constructs ffmpeg arguments that decode the primary audio track
// to a WAV stream on stdout for piping into the multithreaded flac encoder.
func BuildFFmpegWavArgs(inputPath string, cfg config.AppConfig) []string {
	args := []string{"-y"}
	args = append(args, ffmpegLogArgs(cfg)...)
	args = append(args,
		"-i", inputPath,
		"-map", "0:a:0",
		"-vn", "-sn", "-dn",
	)

	filters, is21 := buildAudioFilters(cfg)
	if len(filters) > 0 {
		args = append(args, "-af", strings.Join(filters, ","))
	}

	switch strings.TrimSpace(cfg.EncAudioBitdepth) {
	case "16":
		args = append(args, "-c:a", "pcm_s16le")
	case "24":
		args = append(args, "-c:a", "pcm_s24le")
	case "32":
		args = append(args, "-c:a", "pcm_s32le")
	}

	ch := strings.TrimSpace(cfg.EncAudioCh)
	if ch != "" && !strings.EqualFold(ch, "auto") && !is21 {
		if n, err := strconv.Atoi(ch); err == nil && n > 0 {
			args = append(args, "-ac", strconv.Itoa(n))
		}
	}

	args = append(args, "-f", "wav", "-")
	return args
}

// BuildFlacArgs constructs arguments for the external flac CLI reading WAV from stdin.
func BuildFlacArgs(outputPath string, threads int) []string {
	return buildFlacArgs(outputPath, threads, true)
}

func buildFlacArgs(outputPath string, threads int, multithreaded bool) []string {
	args := []string{
		"--silent",
		"--force",
		"--ignore-chunk-sizes",
	}
	if multithreaded {
		if threads < 1 {
			threads = 1
		}
		args = append(args, "-j", strconv.Itoa(threads))
	}
	args = append(args, "-5", "-", "-o", outputPath)
	return args
}

var (
	flacThreadsCheckOnce sync.Once
	flacThreadsSupported bool
)

// flacSupportsThreads reports whether the installed flac binary supports -j/--threads (added in flac 1.5.0).
func flacSupportsThreads() bool {
	flacThreadsCheckOnce.Do(func() {
		out, err := exec.Command("flac", "--help").CombinedOutput()
		if err != nil && len(out) == 0 {
			return
		}
		flacThreadsSupported = strings.Contains(string(out), "--threads")
	})
	return flacThreadsSupported
}

// flacThreads divides available CPU cores (leaving one free) across concurrent workers.
func flacThreads(numCPU, workers int) int {
	avail := defaultWorkers(numCPU)
	if workers <= 1 {
		return avail
	}
	t := avail / workers
	if t < 1 {
		return 1
	}
	return t
}

const encodeNiceLevel = 19

// lowPriorityCmd wraps name with `nice -n 19` when available so background audio
// transcoding yields CPU time to playback, streaming, and other system tasks.
func lowPriorityCmd(ctx context.Context, name string, args ...string) *exec.Cmd {
	if nicePath, err := exec.LookPath("nice"); err == nil {
		niceArgs := append([]string{"-n", strconv.Itoa(encodeNiceLevel), name}, args...)
		return exec.CommandContext(ctx, nicePath, niceArgs...)
	}
	return exec.CommandContext(ctx, name, args...)
}

func encodeFlacPipeline(ctx context.Context, inputPath, outputPath string, cfg config.AppConfig, threads int) (*LoudnessInfo, error) {
	pipeCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	pr, pw, err := os.Pipe()
	if err != nil {
		return nil, fmt.Errorf("pipe failed: %w", err)
	}

	ffmpegCmd := lowPriorityCmd(pipeCtx, "ffmpeg", BuildFFmpegWavArgs(inputPath, cfg)...)
	flacCmd := lowPriorityCmd(pipeCtx, "flac", buildFlacArgs(outputPath, threads, flacSupportsThreads())...)

	var ffmpegStderr, flacStderr bytes.Buffer
	ffmpegCmd.Stdout = pw
	ffmpegCmd.Stderr = &ffmpegStderr
	flacCmd.Stdin = pr
	flacCmd.Stderr = &flacStderr

	if err := ffmpegCmd.Start(); err != nil {
		_ = pr.Close()
		_ = pw.Close()
		return nil, fmt.Errorf("ffmpeg start failed: %w", err)
	}
	_ = pw.Close()

	if err := flacCmd.Start(); err != nil {
		_ = pr.Close()
		cancel()
		_ = ffmpegCmd.Wait()
		return nil, fmt.Errorf("flac start failed: %w", err)
	}
	_ = pr.Close()

	ffmpegErr := ffmpegCmd.Wait()
	flacErr := flacCmd.Wait()

	if flacErr != nil {
		msg := strings.TrimSpace(flacStderr.String())
		if ffmpegErr != nil {
			ffMsg := tailLines(ffmpegStderr.String(), 4)
			if msg != "" && ffMsg != "" {
				return nil, fmt.Errorf("flac encode failed: %w: %s (ffmpeg: %v: %s)", flacErr, msg, ffmpegErr, ffMsg)
			}
			if msg != "" {
				return nil, fmt.Errorf("flac encode failed: %w: %s (ffmpeg: %v)", flacErr, msg, ffmpegErr)
			}
			return nil, fmt.Errorf("flac encode failed: %w (ffmpeg: %v)", flacErr, ffmpegErr)
		}
		if msg != "" {
			return nil, fmt.Errorf("flac encode failed: %w: %s", flacErr, msg)
		}
		return nil, fmt.Errorf("flac encode failed: %w", flacErr)
	}
	if ffmpegErr != nil {
		msg := tailLines(ffmpegStderr.String(), 8)
		if msg != "" {
			return nil, fmt.Errorf("ffmpeg pipe failed: %w: %s", ffmpegErr, msg)
		}
		return nil, fmt.Errorf("ffmpeg pipe failed: %w", ffmpegErr)
	}

	if normalizeMode(cfg.EncAudioNorm) == "client" {
		if info, ok := ParseEBUR128Summary(ffmpegStderr.String()); ok {
			return &info, nil
		}
		log.Printf("⚠️ Could not parse ebur128 loudness summary for %s (stderr tail: %s)", filepath.Base(inputPath), tailLines(ffmpegStderr.String(), 4))
	}
	return nil, nil
}

func defaultEncodeWithLoudness(ctx context.Context, inputPath, outputPath string, cfg config.AppConfig) (*LoudnessInfo, error) {
	if normalizeCodec(cfg.EncAudioCodec) == "flac" {
		if _, err := exec.LookPath("flac"); err == nil {
			numCPU := runtime.NumCPU()
			threads := flacThreads(numCPU, ResolveWorkers(cfg.EncAudioWorkers, numCPU))
			return encodeFlacPipeline(ctx, inputPath, outputPath, cfg, threads)
		}
	}
	args := BuildFFmpegArgs(inputPath, outputPath, cfg)
	cmd := lowPriorityCmd(ctx, "ffmpeg", args...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := tailLines(stderr.String(), 8)
		if msg != "" {
			return nil, fmt.Errorf("%w: %s", err, msg)
		}
		return nil, err
	}
	if normalizeMode(cfg.EncAudioNorm) == "client" {
		if info, ok := ParseEBUR128Summary(stderr.String()); ok {
			return &info, nil
		}
		log.Printf("⚠️ Could not parse ebur128 loudness summary for %s (stderr tail: %s)", filepath.Base(inputPath), tailLines(stderr.String(), 4))
	}
	return nil, nil
}

type ffprobeResult struct {
	Streams []struct {
		CodecName string `json:"codec_name"`
		Channels  int    `json:"channels"`
		Duration  string `json:"duration"`
	} `json:"streams"`
	Format struct {
		Duration string `json:"duration"`
	} `json:"format"`
}

// VerifyAudioFile validates that filePath is a non-empty, valid, non-corrupt audio file
// by inspecting its stream metadata with ffprobe and decoding every frame with ffmpeg.
func VerifyAudioFile(ctx context.Context, filePath string) error {
	stat, err := os.Stat(filePath)
	if err != nil {
		return fmt.Errorf("stat failed: %w", err)
	}
	if stat.Size() == 0 {
		return fmt.Errorf("output file is empty")
	}

	// Stage 1: Verify stream metadata via ffprobe.
	probeCmd := exec.CommandContext(ctx,
		"ffprobe", "-v", "error",
		"-select_streams", "a:0",
		"-show_entries", "stream=codec_name,channels,duration",
		"-show_entries", "format=duration",
		"-of", "json",
		filePath,
	)
	var probeOut, probeErr bytes.Buffer
	probeCmd.Stdout = &probeOut
	probeCmd.Stderr = &probeErr
	if err := probeCmd.Run(); err != nil {
		return fmt.Errorf("ffprobe failed: %v (%s)", err, strings.TrimSpace(probeErr.String()))
	}

	var parsed ffprobeResult
	if err := json.Unmarshal(probeOut.Bytes(), &parsed); err != nil {
		return fmt.Errorf("ffprobe JSON parse failed: %w", err)
	}
	if len(parsed.Streams) == 0 {
		return fmt.Errorf("no audio stream found in output")
	}
	st := parsed.Streams[0]
	if st.CodecName == "" || st.Channels <= 0 {
		return fmt.Errorf("invalid audio stream metadata (codec=%q, channels=%d)", st.CodecName, st.Channels)
	}

	durStr := st.Duration
	if durStr == "" || durStr == "N/A" {
		durStr = parsed.Format.Duration
	}
	dur, err := strconv.ParseFloat(durStr, 64)
	if err != nil || dur <= 0 {
		return fmt.Errorf("invalid audio duration %q", durStr)
	}

	// Stage 2: Decode the entire audio file to null to catch truncated or corrupt frames.
	decodeCmd := lowPriorityCmd(ctx, "ffmpeg", "-v", "error", "-i", filePath, "-f", "null", "-")
	var decodeErr bytes.Buffer
	decodeCmd.Stderr = &decodeErr
	if err := decodeCmd.Run(); err != nil {
		return fmt.Errorf("ffmpeg decode check failed: %v (%s)", err, strings.TrimSpace(decodeErr.String()))
	}
	if msg := strings.TrimSpace(decodeErr.String()); msg != "" {
		return fmt.Errorf("corrupt audio detected during decode: %s", msg)
	}

	return nil
}
