package config

import (
	"path/filepath"
	"testing"
)

func TestStoreLoadDefaultsAndPersist(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "config.json")
	store := NewStore(cfgPath)

	got := store.Get()
	if got.ShowToasts != "yes" || got.PauseRemaining != "yes" || got.Fallback != "yes" || got.Tunneling != "no" || got.Subtitles != "always" || got.EncAudioNorm != "no" || got.EncAudioWorkers != "auto" || got.TvNormTarget != "-14" || got.TvNormLimiter != "yes" || got.ViewMode != "list" || got.SortMode != "recent" || got.MkvPoster != "no" || got.DemoMode != "no" || got.ShowAudioIcon != "yes" {
		t.Fatalf("unexpected defaults: %+v", got)
	}

	updated := got
	updated.TvIP = "192.168.1.50"
	updated.HideFolders = "Extras, Sample"
	updated.PauseRemaining = "no"
	updated.Tunneling = "yes"
	updated.EncAudioNorm = "client"
	updated.EncAudioWorkers = "2"
	updated.TvNormTarget = "-16"
	updated.TvNormLimiter = "no"
	updated.ViewMode = "poster"
	updated.SortMode = "release"
	updated.MkvPoster = "yes"
	updated.DemoMode = "yes"
	updated.ShowAudioIcon = "no"
	if err := store.Update(updated); err != nil {
		t.Fatalf("Update failed: %v", err)
	}

	reloaded := NewStore(cfgPath).Get()
	if reloaded.TvIP != "192.168.1.50" || reloaded.HideFolders != "Extras, Sample" || reloaded.PauseRemaining != "no" || reloaded.Tunneling != "yes" || reloaded.EncAudioNorm != "client" || reloaded.EncAudioWorkers != "2" || reloaded.TvNormTarget != "-16" || reloaded.TvNormLimiter != "no" || reloaded.ViewMode != "poster" || reloaded.SortMode != "release" || reloaded.MkvPoster != "yes" || reloaded.DemoMode != "yes" || reloaded.ShowAudioIcon != "no" {
		t.Fatalf("reloaded config mismatch: %+v", reloaded)
	}
}
