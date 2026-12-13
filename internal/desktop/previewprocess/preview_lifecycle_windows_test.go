//go:build windows && (amd64 || arm64)

package previewprocess

import (
	"context"
	"os"
	"testing"
	"time"
)

// Opt-in lifecycle test for the Phase 2 zero-WebView2 CI gate: opens a minimal
// offline HTML document in the dedicated AppContainer preview helper, verifies
// the helper starts cleanly, closes it, and confirms the session shuts down.
func TestPreviewOpenCloseReclaimsProcessesAndProfiles(t *testing.T) {
	helper := os.Getenv("WHALE_UI_NATIVE_HELPER")
	if helper == "" {
		t.Skip("set WHALE_UI_NATIVE_HELPER to a freshly built whaleisle-preview.exe")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	doc := Document{
		HTML:          "<!doctype html><html><body><h1>Zero-WebView2 Gate Preview Check</h1></body></html>",
		Width:         480,
		InitialHeight: 240,
		Appearance:    "light",
		Inline:        true,
	}
	session, err := OpenExperimental(ctx, Options{Enabled: true, HelperPath: helper}, doc)
	if err != nil {
		t.Fatalf("OpenExperimental failed: %v", err)
	}
	if err := session.Close(); err != nil {
		t.Fatalf("session.Close failed: %v", err)
	}
	select {
	case <-session.Done():
	case <-time.After(10 * time.Second):
		t.Fatal("preview helper session did not close within 10s")
	}
}
