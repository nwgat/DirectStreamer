package main

import (
	"context"
	"errors"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"syscall"
	"time"

	"directstreamer/internal/audio"
	"directstreamer/internal/config"
	"directstreamer/internal/logging"
	"directstreamer/internal/media"
	"directstreamer/internal/relay"
	"directstreamer/internal/server"
	"directstreamer/internal/webos"
)

var gitCommit string

func main() {
	broadcaster := logging.NewBroadcaster()
	log.SetOutput(broadcaster)
	log.SetFlags(log.Ldate | log.Ltime)

	mediaDir := getEnv("MEDIA_DIR", "/media")
	hostIP := getEnv("BACKEND_IP", "127.0.0.1")
	port := getEnv("PORT", "8282")
	configPath := getEnv("CONFIG_PATH", "/ds-data/config.json")
	imdbCachePath := getEnv("IMDB_CACHE_PATH", filepath.Join(filepath.Dir(configPath), "imdb-cache.json"))
	metadataPath := getEnv("METADATA_PATH", filepath.Join(filepath.Dir(configPath), "metadata.json"))
	customPosterDir := getEnv("CUSTOM_POSTER_DIR", filepath.Join(filepath.Dir(configPath), "custom-posters"))
	loudnessCachePath := getEnv("LOUDNESS_CACHE_PATH", filepath.Join(filepath.Dir(configPath), "loudness-cache.json"))
	audioCacheDir := getEnv("AUDIO_CACHE_DIR", "/ds-data/audio-cache")
	posterCacheDir := getEnv("POSTER_CACHE_DIR", filepath.Join(filepath.Dir(configPath), "poster-cache"))
	publicDir := getEnv("PUBLIC_DIR", "/app/public")
	webosKeyFile := getEnv("WEBOS_KEY_FILE", "/ds-data/.lgtv_key")

	cfgStore := config.NewStore(configPath)
	titleResolver := media.NewTitleResolver(imdbCachePath)
	metadataStore := media.NewMetadataStore(metadataPath, customPosterDir)
	scanner := media.NewScanner(mediaDir, hostIP, port, cfgStore)
	scanner.SetTitleResolver(titleResolver)
	scanner.SetMetadataStore(metadataStore)
	transcoder := audio.NewTranscoder(audioCacheDir, scanner.TriggerRebuild)
	transcoder.SetLoudnessCache(audio.NewLoudnessCache(loudnessCachePath))
	transcoder.SetWorkersFunc(func() int {
		return audio.ResolveWorkers(cfgStore.Get().EncAudioWorkers, runtime.NumCPU())
	})
	scanner.SetTranscoder(transcoder)
	hdmiMonitor := webos.NewMonitor(cfgStore, webosKeyFile)
	relayHub := relay.NewHub(hostIP, port)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	go transcoder.Start(ctx)
	go scanner.Watch(ctx)
	go hdmiMonitor.Run(ctx)

	srv := server.New(server.Dependencies{
		ConfigStore:    cfgStore,
		Scanner:        scanner,
		MetadataStore:  metadataStore,
		TitleResolver:  titleResolver,
		Broadcaster:    broadcaster,
		Relay:          relayHub,
		MediaDir:       mediaDir,
		AudioCacheDir:  audioCacheDir,
		PosterCacheDir: posterCacheDir,
		PublicDir:      publicDir,
		GitCommit:      gitCommit,
	})

	httpServer := &http.Server{
		Addr:              ":" + port,
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       120 * time.Second,
	}

	go func() {
		<-ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = httpServer.Shutdown(shutdownCtx)
	}()

	log.Printf("Direct Play Backend server running on port %s", port)
	if err := httpServer.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Fatal(err)
	}
}

func getEnv(key, fallback string) string {
	if value, ok := os.LookupEnv(key); ok {
		return value
	}
	return fallback
}
