package harness

import (
	"os"
	"path/filepath"
	"testing"
)

func TestVerifiedScheduleBulkCleanupRejectsOtherLaunchersAndUnverifiedRuntime(t *testing.T) {
	root := t.TempDir()
	cli := filepath.Join(root, "apps", "cli", "lib", "bin.js")
	lib := filepath.Join(root, "packages", "schedule", "schedule", "lib")
	if err := os.MkdirAll(lib, 0700); err != nil {
		t.Fatal(err)
	}
	for _, artifact := range []string{"index.js", "typert.host.js"} {
		if err := os.WriteFile(filepath.Join(lib, artifact), []byte("unverified test fixture; not executable"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	for _, source := range []string{"", "npx dsh@0.2.2-rc.5", "PATH " + cli, "configured " + cli, "vendor " + cli, "vendor apps/cli/lib/bin.js"} {
		if VerifiedScheduleBulkCleanup(source) {
			t.Errorf("unverified launcher admitted cleanup: %q", source)
		}
	}
}
