package harness

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"whaleisle/internal/paths"
)

func TestLaunchPatchesRefreshAcrossOwnedAttempts(t *testing.T) {
	enabled := false
	calls := 0
	base := LaunchOptions{PatchFiles: []string{"base"}}
	read := func(context.Context) ([]string, error) {
		calls++
		if enabled {
			return []string{"project"}, nil
		}
		return nil, nil
	}
	first, err := readLaunchPatches(context.Background(), base, read)
	if err != nil || !reflect.DeepEqual(first.PatchFiles, []string{"base"}) {
		t.Fatal(first, err)
	}
	enabled = true
	second, err := readLaunchPatches(context.Background(), base, read)
	if err != nil || !reflect.DeepEqual(second.PatchFiles, []string{"base", "project"}) {
		t.Fatal(second, err)
	}
	enabled = false
	third, err := readLaunchPatches(context.Background(), base, read)
	if err != nil || !reflect.DeepEqual(third.PatchFiles, []string{"base"}) || calls != 3 {
		t.Fatal(third, err, calls)
	}
	second.PatchFiles[0] = "changed"
	if base.PatchFiles[0] != "base" || first.PatchFiles[0] != "base" {
		t.Fatal("attempt shares mutable patches")
	}
	base.SkipUserPlugins = true
	if _, err = readLaunchPatches(context.Background(), base, read); err != nil || calls != 3 {
		t.Fatal("recovery mounted Project")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	base.SkipUserPlugins = false
	if _, err = readLaunchPatches(ctx, base, read); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestProjectRestartWaitsForExactRuntimeGeneration(t *testing.T) {
	s := New(Options{})
	s.mu.Lock()
	s.gen = 4
	s.setLocked(Status{State: Starting})
	s.mu.Unlock()
	if ticket, issued := s.startOwned(); issued || ticket != 0 {
		t.Fatal("idempotent Start adopted another owner's generation")
	}
	done := make(chan error, 1)
	go func() { done <- s.waitReady(context.Background(), 4) }()
	s.set(4, Status{State: Ready})
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	s.gen = 5
	s.setLocked(Status{State: Starting})
	s.mu.Unlock()
	go func() { done <- s.waitReady(context.Background(), 5) }()
	s.mu.Lock()
	s.gen = 6
	s.setLocked(Status{State: Ready})
	s.mu.Unlock()
	if err := <-done; err == nil {
		t.Fatal("replacement runtime satisfied old Project switch")
	}
}

func TestPlanStartNormalizesRelativeLaunchPatchesFromCallback(t *testing.T) {
	base := t.TempDir()
	t.Setenv(paths.EnvUserData, filepath.Join(base, "user-data"))
	vendor := filepath.Join(base, "vendor")
	profile := filepath.Join(base, "profile")
	harnessRoot := filepath.Join(vendor, "deepseek-harness")
	writeSessionRuntimeRegistry(t, harnessRoot, desktopSessionEventTypes)
	for _, rel := range []string{"apps/cli/lib/bin.js", "apps/web/dist/index.html"} {
		full := filepath.Join(harnessRoot, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte("// fixture"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"dsh-task-control", "dsh-platform-session", "dsh-usage-panel", "dsh-im"} {
		dir := filepath.Join(vendor, name)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "package.json"), []byte(`{"name":"`+name+`"}`), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	dshBin := filepath.Join(base, "dsh.exe")
	if err := os.WriteFile(dshBin, []byte("stub"), 0600); err != nil {
		t.Fatal(err)
	}
	relPatch := filepath.Join("relative-overlays", "project.patch.yml")
	wantAbs, err := filepath.Abs(relPatch)
	if err != nil {
		t.Fatal(err)
	}
	read := func(context.Context) ([]string, error) {
		return []string{relPatch}, nil
	}
	start, err := planStartWithLaunchPatches(
		context.Background(),
		LaunchOptions{DshBin: dshBin, Home: filepath.Join(base, "dsh-home"), VendorDir: vendor, HarnessRoot: harnessRoot},
		PrepareOptions{VendorDir: vendor, ProfileDir: profile, DshHome: filepath.Join(base, "dsh-home"), HarnessRoot: harnessRoot, RemoteSet: true, Remote: false},
		3180,
		read,
	)
	if err != nil {
		t.Fatal(err)
	}
	if len(start.PatchFiles) == 0 || start.PatchFiles[0] != wantAbs {
		t.Fatalf("PatchFiles[0] = %v, want %q", start.PatchFiles, wantAbs)
	}
	found := false
	for i := 0; i+1 < len(start.Args); i++ {
		if start.Args[i] == "--patch" && start.Args[i+1] == wantAbs {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("args missing normalized --patch %q: %v", wantAbs, start.Args)
	}
}
