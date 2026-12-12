package updater

import (
	"testing"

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
