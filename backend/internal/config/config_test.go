package config

import (
	"path/filepath"
	"testing"
)

func TestStoreLoadDefaultsAndPersist(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "config.json")
	store := NewStore(cfgPath)

	got := store.Get()
	if got.ShowToasts != "yes" || got.Fallback != "yes" || got.Tunneling != "no" || got.Subtitles != "always" || got.EncAudioNorm != "no" || got.EncAudioWorkers != "auto" || got.ViewMode != "list" {
		t.Fatalf("unexpected defaults: %+v", got)
	}

	updated := got
	updated.TvIP = "192.168.1.50"
	updated.HideFolders = "Extras, Sample"
	updated.Tunneling = "yes"
	updated.EncAudioNorm = "yes"
	updated.EncAudioWorkers = "2"
	updated.ViewMode = "poster"
	if err := store.Update(updated); err != nil {
		t.Fatalf("Update failed: %v", err)
	}

	reloaded := NewStore(cfgPath).Get()
	if reloaded.TvIP != "192.168.1.50" || reloaded.HideFolders != "Extras, Sample" || reloaded.Tunneling != "yes" || reloaded.EncAudioNorm != "yes" || reloaded.EncAudioWorkers != "2" || reloaded.ViewMode != "poster" {
		t.Fatalf("reloaded config mismatch: %+v", reloaded)
	}
}
