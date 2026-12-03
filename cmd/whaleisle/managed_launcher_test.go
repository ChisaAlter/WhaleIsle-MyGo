package main

import (
	"os"
	"testing"
)

func TestManagedLauncherStopBindsExecutable(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if !managedLauncherStop([]string{"--managed-launcher-stop", exe}) {
		t.Fatal("matching installation rejected")
	}
	for _, args := range [][]string{nil, {"--managed-launcher-stop"}, {"--managed-launcher-stop", "relative.exe"}, {"--managed-launcher-stop", exe, "extra"}, {"--other", exe}} {
		if managedLauncherStop(args) {
			t.Fatalf("invalid command accepted: %v", args)
		}
	}
	if !isManagedLauncherStopRequest([]string{"--managed-launcher-stop", "C:\\other\\whaleisle.exe"}) {
		t.Fatal("non-matching managed-launcher-stop request must still be recognized to prevent window activation")
	}
	if isManagedLauncherStopRequest([]string{"--background"}) || isManagedLauncherStopRequest(nil) {
		t.Fatal("unrelated args flagged as managed-launcher-stop request")
	}
}
