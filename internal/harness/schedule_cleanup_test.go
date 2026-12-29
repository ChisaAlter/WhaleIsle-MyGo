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

func TestScheduleBulkCleanupRequiresBothArtifactsFromOneRelease(t *testing.T) {
	rc5 := [2]string{"f06a57f6fd5d7b0d2666b4d1b1a27d96aa3035a66de40ad2fc9cef3eba580040", "2ae54ae911cf1e454873f15c95c7e4162f21588703acdc6c7275847e5667f831"}
	alpha := [2]string{"4b0dd6d5374c536f6c4a8914835dc26c3fa42add8a62a2deea01fcf9b8e32435", "6ad9f89cbb74b45739766cb69212f3cc8470a6057db726d41ff70bd70254cce0"}
	if !verifiedSchedulePair(rc5) || !verifiedSchedulePair(alpha) {
		t.Fatal("verified schedule assembly rejected")
	}
	if verifiedSchedulePair([2]string{rc5[0], alpha[1]}) || verifiedSchedulePair([2]string{alpha[0], rc5[1]}) {
		t.Fatal("mixed schedule service and registration accepted")
	}
}
