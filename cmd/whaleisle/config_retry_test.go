package main

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"whaleisle/internal/config"
	"whaleisle/internal/ui/i18n"
	"whaleisle/internal/ui/settings"
)

func TestAsyncPreferencesRetainedOnFailedSaveAndPersistedOnRetry(t *testing.T) {
	dir := t.TempDir()
	store, err := config.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	writer := newAsyncConfigWriter(store, time.Hour, func(error) {})
	defer writer.Close()
	settled := make(chan struct{}, 2)
	writer.SetOnSettled(func() { settled <- struct{}{} })
	waitSettled := func() {
		t.Helper()
		select {
		case <-settled:
		case <-time.After(3 * time.Second):
			t.Fatal("timed out waiting for preference write")
		}
	}
	path := filepath.Join(dir, "config.json")
	// A second writer committed a different configuration since this store
	// was opened. Ordinary Update must still refuse the stale baseline.
	if err := os.WriteFile(path, []byte(`{"locale":"zh","port":6789}`), 0600); err != nil {
		t.Fatal(err)
	}
	writer.EnqueueUpdate(func(c *config.Config) { c.Locale = "en" })
	if err := writer.Flush(); !errors.Is(err, config.ErrConflict) {
		t.Fatalf("wanted conflict, got %v", err)
	}
	waitSettled()
	pending, saveErr := writer.SaveStatus()
	if !pending || !errors.Is(saveErr, config.ErrConflict) || writer.Effective(store).Locale != "en" {
		t.Fatalf("lost pending change: pending=%v err=%v", pending, saveErr)
	}
	other, err := config.Open(dir)
	if err != nil || other.Get().Locale != "zh" || other.Get().Port != 6789 {
		t.Fatalf("external config was changed: %v", err)
	}
	// Return this isolated fixture to the originally authorized (absent)
	// baseline; retry now commits the exact retained update.
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	previous := i18n.Locale()
	t.Cleanup(func() { i18n.SetLocale(previous) })
	i18n.SetLocale("en")
	s := &mainState{cfgStore: store, configWriter: writer}
	tt := ui.NewTester(func(c *ui.Context) {
		desktop := &settings.DesktopAccess{}
		s.wirePreferencePersistence(desktop)
		settings.View(c, settings.Model{DesktopActive: true, ThemeID: "deepseek.light", Desktop: desktop})
	}, 1100, 1400)
	if err := tt.Click("Retry saving"); err != nil {
		t.Fatalf("unsaved preferences have no working Retry action: %v", err)
	}
	waitSettled()
	if pending, err := writer.SaveStatus(); pending || err != nil {
		t.Fatalf("still marked unsaved: pending=%v err=%v", pending, err)
	}
	reopened, err := config.Open(dir)
	if err != nil || reopened.Get().Locale != "en" {
		t.Fatalf("retry not durable: %v", err)
	}
	if err := writer.Close(); err != nil {
		t.Fatalf("close writer: %v", err)
	}
	// Triggering an async retry after Close must be a safe no-op.
	writer.FlushAsync()
}
