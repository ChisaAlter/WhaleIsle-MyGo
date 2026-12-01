package openui

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWriteDownloadExportRefusesRelativeAndOverwrite(t *testing.T) {
	if err := WriteDownloadExport("relative.html", []byte("x")); err == nil {
		t.Fatal("relative export path was accepted")
	}
	dest := filepath.Join(t.TempDir(), "export.html")
	if err := WriteDownloadExport(dest, []byte("first")); err != nil {
		t.Fatalf("first export failed: %v", err)
	}
	if err := WriteDownloadExport(dest, []byte("second")); err == nil {
		t.Fatal("existing export file was overwritten")
	}
	raw, err := os.ReadFile(dest)
	if err != nil || string(raw) != "first" {
		t.Fatalf("existing export altered: %q %v", raw, err)
	}
}

func TestPanelCachePersistReloadAndBarrier(t *testing.T) {
	cache := NewPanelCache()
	root := t.TempDir()
	p := cache.Get(root, "local", "sess-1", nil)
	first := json.RawMessage(`{"append":false,"spec":{"title":"T","items":[{"type":"text","content":"One"}]}}`)
	second := json.RawMessage(`{"append":true,"spec":{"items":[{"type":"text","content":"Two"}]}}`)
	if err := p.Publish("a", [3]float64{1, 0, 0}, first); err != nil {
		t.Fatal(err)
	}
	if err := p.Publish("b", [3]float64{2, 0, 0}, second); err != nil {
		t.Fatal(err)
	}
	if err := p.Flush(); err != nil {
		t.Fatal(err)
	}
	v1 := p.View()
	if !strings.Contains(string(v1.Snapshot), "One") || !strings.Contains(string(v1.Snapshot), "Two") {
		t.Fatalf("unexpected merged snapshot: %s", v1.Snapshot)
	}
	cache.Delete(v1.Path)
	reopened := cache.Get(root, "local", "sess-1", nil)
	reopened.WaitLoaded()
	if string(reopened.View().Snapshot) != string(v1.Snapshot) {
		t.Fatalf("reloaded snapshot mismatch: got %s want %s", reopened.View().Snapshot, v1.Snapshot)
	}
	if err := reopened.Clear(); err != nil {
		t.Fatal(err)
	}
	if err := reopened.Flush(); err != nil {
		t.Fatal(err)
	}
	if reopened.Current() {
		t.Fatal("clear left panel current")
	}
}
