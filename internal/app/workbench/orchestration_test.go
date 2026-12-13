package workbench

import (
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"whaleisle/internal/config"
)

func TestAsyncConfigWriterCoalescesAndFlushes(t *testing.T) {
	dir := t.TempDir()
	store, err := config.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	w := NewAsyncConfigWriter(store, time.Hour, func(err error) {
		t.Errorf("unexpected async write error: %v", err)
	})
	defer w.Close()

	w.EnqueueUpdate(func(c *config.Config) { c.Locale = "en" })
	w.EnqueueMerge(func(c *config.Config) { c.Theme = "midnight" })

	if eff := w.Effective(store); eff.Locale != "en" || eff.Theme != "midnight" {
		t.Fatalf("Effective = %+v, want locale=en theme=midnight", eff)
	}
	if err := w.Flush(); err != nil {
		t.Fatalf("Flush: %v", err)
	}
	pending, saveErr := w.SaveStatus()
	if pending || saveErr != nil {
		t.Fatalf("SaveStatus = (%v, %v), want (false, nil)", pending, saveErr)
	}
	got := store.Get()
	if got.Locale != "en" || got.Theme != "midnight" {
		t.Fatalf("persisted config = %+v, want locale=en theme=midnight", got)
	}
}

func TestStoreRefreshCoalescerAndDispatcher(t *testing.T) {
	var flushes atomic.Int32
	c := NewStoreRefreshCoalescer(20*time.Millisecond, func() {
		flushes.Add(1)
	})
	defer c.Close()

	c.Notify(false)
	if flushes.Load() != 1 {
		t.Fatalf("leading flush = %d, want 1", flushes.Load())
	}
	c.Notify(false)
	c.Notify(true)
	if flushes.Load() != 2 {
		t.Fatalf("urgent flush = %d, want 2", flushes.Load())
	}

	var d StoreRefreshDispatcher
	doneQuiet := make(chan struct{}, 1)
	d.DispatchAsyncQuiet(false, func() {
		d.BeginWork(false)
		doneQuiet <- struct{}{}
	}, func() {
		t.Error("unexpected redraw")
	})
	select {
	case <-doneQuiet:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for async quiet dispatch")
	}
}

func TestWriteExportFileAsyncAndPeriodicPoll(t *testing.T) {
	path := filepath.Join(t.TempDir(), "export.txt")
	done := make(chan error, 1)
	WriteExportFileAsync(path, []byte("hello"), func(err error) {
		done <- err
	})
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("WriteExportFileAsync: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for export write")
	}
	raw, err := os.ReadFile(path)
	if err != nil || string(raw) != "hello" {
		t.Fatalf("read back = %q, err=%v", string(raw), err)
	}

	stop := make(chan struct{})
	var ticks atomic.Int32
	tickDone := make(chan struct{}, 1)
	StartPeriodicPoll(stop, 5*time.Millisecond, func() bool {
		if ticks.Add(1) >= 2 {
			select {
			case tickDone <- struct{}{}:
			default:
			}
			return false
		}
		return true
	})
	select {
	case <-tickDone:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for periodic poll")
	}
	close(stop)
}

func TestIsTunnelConnectedNilSafe(t *testing.T) {
	if IsTunnelConnected(nil) {
		t.Fatal("expected nil tunnel not connected")
	}
}
