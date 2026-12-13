package updater

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	desktopupdate "whaleisle/internal/desktop/update"
	"whaleisle/internal/paths"
)

func TestVersionOneCannotRestoreUnsignedUpdate(t *testing.T) {
	dir := t.TempDir()
	t.Setenv(paths.EnvUserData, dir)
	rec := NativeUpdateRecord{Version: 1, Route: "github", Phase: "paused", AutoDownload: true, Active: updateCenterFixture()}
	if err := writeNativeUpdateRecord(dir, rec); err != nil {
		t.Fatal(err)
	}
	c := NewCenterForTest(nil, "1.2.2", "github")
	c.EnsureLoaded()
	state := c.ReleaseSnapshot()
	if !state.AutoDownload || state.Paused || state.Active.Tag != "" || state.Staged.Path != "" {
		t.Fatalf("legacy signed-catalog migration retained update payload: %+v", state)
	}
}

func TestVersionOneMigrationDiscardsPartialAndPersistsV2(t *testing.T) {
	dir := t.TempDir()
	t.Setenv(paths.EnvUserData, dir)
	active := updateCenterFixture()
	rec := NativeUpdateRecord{Version: 1, Route: "github", Phase: "paused", AutoDownload: true, Active: active}
	if err := writeNativeUpdateRecord(dir, rec); err != nil {
		t.Fatal(err)
	}
	activeStaging := nativeReleaseStagingDir(dir, active)
	if err := os.MkdirAll(activeStaging, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(activeStaging, "fixture.exe.part"), []byte("partial"), 0o600); err != nil {
		t.Fatal(err)
	}
	orphanStaging := filepath.Join(dir, "updates", "native-partials", "orphan-legacy")
	if err := os.MkdirAll(orphanStaging, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(orphanStaging, "old.part"), []byte("orphan"), 0o600); err != nil {
		t.Fatal(err)
	}

	cacheDir := desktopupdate.NativeInstallerCacheDir(filepath.Join(dir, "updates"))
	if err := os.MkdirAll(cacheDir, 0o700); err != nil {
		t.Fatal(err)
	}
	seedCache := func(version, digest string) {
		payload := []byte("installer-" + version)
		meta := desktopupdate.NativeRelease{
			Feed:        desktopupdate.Feed{Version: version, SHA256: digest, Size: int64(len(payload))},
			Tag:         "v" + version,
			Format:      "nsis",
			PackageKind: "full",
		}
		raw, err := json.Marshal(meta)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(cacheDir, digest+".exe"), payload, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(cacheDir, digest+".json"), raw, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	staleDigest := strings.Repeat("1", 64)
	currentDigest := strings.Repeat("2", 64)
	seedCache("1.0.0", staleDigest)
	seedCache("1.2.2", currentDigest)

	c := NewCenterForTest(nil, "1.2.2", "github")
	c.EnsureLoaded()

	if _, err := os.Stat(activeStaging); !os.IsNotExist(err) {
		t.Fatalf("expected v1 active staging dir to be removed, stat err=%v", err)
	}
	if _, err := os.Stat(orphanStaging); !os.IsNotExist(err) {
		t.Fatalf("expected orphan staging dir to be removed, stat err=%v", err)
	}
	persisted, err := c.ReadRecord()
	if err != nil {
		t.Fatalf("ReadRecord after v1 migration: %v", err)
	}
	if persisted.Version != nativeUpdateRecordVersion || !persisted.AutoDownload || persisted.Active.Tag != "" || persisted.Staged.Path != "" {
		t.Fatalf("expected blank v2 record preserving AutoDownload, got %+v", persisted)
	}
	if _, err := os.Stat(filepath.Join(cacheDir, staleDigest+".exe")); !os.IsNotExist(err) {
		t.Fatalf("expected stale cached installer to be pruned, stat err=%v", err)
	}
	if _, err := os.Stat(filepath.Join(cacheDir, currentDigest+".exe")); err != nil {
		t.Fatalf("expected current version cached installer to be retained, stat err=%v", err)
	}
}
