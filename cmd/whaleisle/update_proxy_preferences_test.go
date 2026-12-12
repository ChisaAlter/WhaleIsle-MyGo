package main

import (
	"bytes"
	"os"
	"testing"

	"github.com/egoist/mygo/ui"
	"whaleisle/internal/config"
	"whaleisle/internal/ui/i18n"
	"whaleisle/internal/ui/launcher"
)

func TestNativeUpdateProxyPreferencesEntry(t *testing.T) {
	i18n.SetLocale("en")
	defer i18n.SetLocale(i18n.DefaultLocale)
	dir := t.TempDir()
	store, err := config.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Update(func(cfg *config.Config) { cfg.DownloadRoute = "github" }); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(store.Path())
	if err != nil {
		t.Fatal(err)
	}
	state := &mainState{cfgStore: store}
	tt := ui.NewTester(func(c *ui.Context) {
		launcher.Maintenance(c, launcher.MaintenancePreferences, launcher.Model{UpdateProxy: state.updateProxyModel(store)})
	}, 760, 700)
	click := func(label string) {
		t.Helper()
		if err := tt.Click(label); err != nil {
			t.Fatal(err)
		}
	}
	if !tt.HasText("Update proxy") {
		t.Fatal("native update preferences did not expose the proxy")
	}
	click("Manual proxy")
	click("Update proxy address")
	tt.Type("http://user:fixture-only@proxy.example:8080/?token=fixture")
	click("Save proxy")
	if !tt.HasText("Enter an HTTP host and port without credentials, a path, or a query.") {
		t.Fatal("unsafe address not rejected inline")
	}
	after, err := os.ReadFile(store.Path())
	if err != nil || !bytes.Equal(before, after) || store.Get().UpdateProxy != "" {
		t.Fatal("rejected input changed the settings file")
	}

	click("System / environment")
	click("Manual proxy")
	click("Update proxy address")
	tt.Type("proxy.example:8080")
	click("Save proxy")
	reopened, err := config.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if cfg := reopened.Get(); cfg.UpdateProxy != "http://proxy.example:8080" || cfg.DownloadRoute != "github" {
		t.Fatal("canonical proxy not saved, or existing release route overwritten")
	}

	click("System / environment")
	if store.Get().UpdateProxy == "" {
		t.Fatal("mode selection saved without confirmation")
	}
	click("Save proxy")
	if store.Get().UpdateProxy != "" || store.Get().DownloadRoute != "github" {
		t.Fatal("return to system route did not preserve unrelated settings")
	}
}
