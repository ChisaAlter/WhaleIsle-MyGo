package launcherctl

import (
	"os"
	"path/filepath"
	"testing"
)

func TestProfileHandleMarkerAndRecoveryStore(t *testing.T) {
	dir := t.TempDir()
	profile := ProfileHandle{UserData: dir}

	if profile.HasMarker("welcome-shown") {
		t.Fatal("expected marker absent before write")
	}
	WriteProfileMarker(dir, "welcome-shown")
	if !profile.HasMarker("welcome-shown") {
		t.Fatal("expected marker present after write")
	}
	// Second write must be an idempotent no-op.
	WriteProfileMarker(dir, "welcome-shown")

	store, _, exists, err := profile.OpenRecoveryStore()
	if err != nil {
		t.Fatalf("OpenRecoveryStore: %v", err)
	}
	if store == nil || exists {
		t.Fatalf("store=%v exists=%v, want non-nil store and exists=false", store, exists)
	}
}

func TestAcceptOpenHookPathAndLaunchArgs(t *testing.T) {
	path := AcceptOpenHookPath()
	if filepath.Base(path) != "whaleisle-accept-open" {
		t.Fatalf("unexpected AcceptOpenHookPath: %q", path)
	}
	args := ParseLaunchArgs()
	if len(args.Args) != len(os.Args) {
		t.Fatalf("ParseLaunchArgs len=%d, want %d", len(args.Args), len(os.Args))
	}
}
