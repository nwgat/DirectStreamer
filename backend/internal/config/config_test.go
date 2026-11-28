package config

import (
	"path/filepath"
	"testing"
)

func TestStoreLoadDefaultsAndPersist(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "config.json")
	store := NewStore(cfgPath)

	got := store.Get()
	if got.ShowToasts != "yes" || got.Fallback != "yes" || got.Subtitles != "always" {
		t.Fatalf("unexpected defaults: %+v", got)
	}

	updated := got
	updated.TvIP = "192.168.1.50"
	updated.HideFolders = "Extras, Sample"
	if err := store.Update(updated); err != nil {
		t.Fatalf("Update failed: %v", err)
	}

	reloaded := NewStore(cfgPath).Get()
	if reloaded.TvIP != "192.168.1.50" || reloaded.HideFolders != "Extras, Sample" {
		t.Fatalf("reloaded config mismatch: %+v", reloaded)
	}
}
