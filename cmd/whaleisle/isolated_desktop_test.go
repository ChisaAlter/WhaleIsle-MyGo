package main

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/egoist/mygo"

	launcherctl "whaleisle/internal/app/launcher"
	"whaleisle/internal/config"
	"whaleisle/internal/desktop/pet"
	"whaleisle/internal/paths"
	"whaleisle/internal/product"
)

func TestIsolatedDesktopDoesNotApplySystemIntegration(t *testing.T) {
	t.Setenv("WHALEISLE_ISOLATED", "1")
	calls := 0
	apply := func() error { calls++; return errors.New("sentinel") }
	if err := desktopSystemIntegration(apply); err != nil || calls != 0 {
		t.Fatalf("isolated run invoked system registration: calls=%d err=%v", calls, err)
	}
	t.Setenv("WHALEISLE_ISOLATED", "")
	if err := desktopSystemIntegration(apply); err == nil || calls != 1 {
		t.Fatalf("normal run lost system registration result: calls=%d err=%v", calls, err)
	}
}

func TestIsolatedDesktopRequiresExplicitNonInstalledData(t *testing.T) {
	t.Setenv("WHALEISLE_ISOLATED", "1")
	base, err := os.UserConfigDir()
	if err != nil {
		t.Fatal(err)
	}
	for _, data := range []string{"", "relative-data", paths.DefaultUserDataDirUnder(base)} {
		t.Setenv(paths.EnvUserData, data)
		if err := prepareIsolatedDesktop(); err == nil {
			t.Fatalf("accepted non-isolated data directory: %q", data)
		}
	}
}

func TestIsolatedDesktopSeparatesNativePathsLockNameAndComponentDiscovery(t *testing.T) {
	t.Setenv("WHALEISLE_ISOLATED", "1")
	data := t.TempDir()
	t.Cleanup(paths.ClearBoundIsolatedUserData)
	t.Setenv(paths.EnvUserData, data)
	originalApp := mygo.App
	mygo.App = &mygo.Application{}
	t.Cleanup(func() { mygo.App = originalApp })
	mygo.App.SetName(product.Name)
	if err := prepareIsolatedDesktop(); err != nil {
		t.Fatal(err)
	}
	firstName := mygo.App.Name()
	if firstName == product.Name || !strings.HasPrefix(firstName, product.Name+" Isolated ") {
		t.Fatalf("shared installed single-instance identity: %q", firstName)
	}
	for key, want := range map[mygo.PathName]string{
		mygo.PathUserData: filepath.Join(data, "native"),
		mygo.PathCache:    filepath.Join(data, "native", "cache"),
		mygo.PathLogs:     filepath.Join(data, "native", "logs"),
	} {
		got, err := mygo.App.Path(key)
		if err != nil || got != want {
			t.Fatalf("native %s escaped isolated directory: %q %v", key, got, err)
		}
	}
	if roots := desktopComponentRoots(); !reflect.DeepEqual(roots, []string{data}) {
		t.Fatalf("component discovery included installed data: %#v", roots)
	}
	t.Setenv(paths.EnvUserData, t.TempDir())
	if err := prepareIsolatedDesktop(); err != nil || mygo.App.Name() == firstName {
		t.Fatalf("separate isolated directories share a lock identity: %q %v", mygo.App.Name(), err)
	}
}

func TestIsolatedDesktopDoesNotConsumeSharedAcceptanceHook(t *testing.T) {
	t.Setenv("WHALEISLE_ISOLATED", "1")
	t.Setenv("TEMP", t.TempDir())
	t.Setenv("TMP", os.Getenv("TEMP"))
	hook := acceptOpenHookPath()
	if err := os.WriteFile(hook, []byte("settings"), 0o600); err != nil {
		t.Fatal(err)
	}
	var s mainState
	if s.pollAcceptOpenHook() {
		t.Fatal("isolated run accepted a shared hook")
	}
	if b, err := os.ReadFile(hook); err != nil || string(b) != "settings" {
		t.Fatalf("isolated run consumed a shared hook: %q %v", b, err)
	}
}

func TestPortableDesktopKeepsIsolationWithoutHidingWindow(t *testing.T) {
	portableTestEnvironment(t)
	t.Setenv("WHALEISLE_ISOLATED_VISIBLE", "")
	launcherctl.SetPortableDesktopRoot(t.TempDir())
	t.Setenv(paths.EnvUserData, filepath.Join(launcherctl.PortableDesktopRoot(), "data"))
	if !isolatedDesktopRun() || isolatedDesktopHidden() {
		t.Fatal("portable double-click must be isolated and visible")
	}
	called := false
	if err := desktopSystemIntegration(func() error { called = true; return nil }); err != nil || called {
		t.Fatal("portable run reached system registration")
	}
	if roots := desktopComponentRoots(); !reflect.DeepEqual(roots, []string{paths.UserDataDir()}) {
		t.Fatalf("portable component roots include installed data: %#v", roots)
	}
	t.Setenv("WHALEISLE_ISOLATED", "1")
	if !isolatedDesktopHidden() {
		t.Fatal("explicit QA isolation no longer hides the portable window")
	}
}

func TestIsolatedDesktopVisibilityEnvironmentCombinations(t *testing.T) {
	previousRoot := launcherctl.SetPortableDesktopRoot("")
	t.Cleanup(func() { launcherctl.SetPortableDesktopRoot(previousRoot) })
	for _, tc := range []struct {
		name, isolated, visible  string
		wantIsolated, wantHidden bool
	}{
		{"normal", "", "", false, false},
		{"normal-visible-ignored", "", "1", false, false},
		{"non-isolated-visible-ignored", "0", "1", false, false},
		{"QA-hidden-by-default", "1", "", true, true},
		{"QA-visible", "1", "1", true, false},
		{"QA-zero-stays-hidden", "1", "0", true, true},
		{"QA-other-value-stays-hidden", "1", "true", true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("WHALEISLE_ISOLATED", tc.isolated)
			t.Setenv("WHALEISLE_ISOLATED_VISIBLE", tc.visible)
			if isolatedDesktopRun() != tc.wantIsolated || isolatedDesktopHidden() != tc.wantHidden {
				t.Fatalf("isolation=%q visible=%q got isolated=%v hidden=%v", tc.isolated, tc.visible, isolatedDesktopRun(), isolatedDesktopHidden())
			}
			called := false
			if err := desktopSystemIntegration(func() error { called = true; return nil }); err != nil || called == tc.wantIsolated {
				t.Fatalf("visibility changed system integration isolation: called=%v err=%v", called, err)
			}
		})
	}
}

func TestIsolatedDesktopVisibleFlagKeepsPortableIsolation(t *testing.T) {
	portableTestEnvironment(t)
	launcherctl.SetPortableDesktopRoot(t.TempDir())
	for _, isolated := range []string{"", "1"} {
		t.Setenv("WHALEISLE_ISOLATED", isolated)
		t.Setenv("WHALEISLE_ISOLATED_VISIBLE", "1")
		if !isolatedDesktopRun() || isolatedDesktopHidden() {
			t.Fatal("visible flag changed portable isolation or forced hiding")
		}
		calls := 0
		if err := desktopSystemIntegration(func() error { calls++; return nil }); err != nil || calls != 0 {
			t.Fatal("visible portable run reached system integration")
		}
	}
}

func TestDesktopPetReadyForRunGateSwitch(t *testing.T) {
	previousRoot := launcherctl.SetPortableDesktopRoot("")
	t.Cleanup(func() { launcherctl.SetPortableDesktopRoot(previousRoot) })

	for _, tc := range []struct {
		name        string
		isolated    string
		exercisePet string
		wantReady   bool
	}{
		{"normal-run", "", "", true},
		{"isolated-default-suppressed", "1", "", false},
		{"isolated-zero-flag-suppressed", "1", "0", false},
		{"isolated-non-one-suppressed", "1", "true", false},
		{"isolated-gate-exercises-pet", "1", "1", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("WHALEISLE_ISOLATED", tc.isolated)
			t.Setenv(envGateExercisePet, tc.exercisePet)
			if got := desktopPetReadyForRun(); got != tc.wantReady {
				t.Fatalf("isolated=%q %s=%q: desktopPetReadyForRun() = %v, want %v", tc.isolated, envGateExercisePet, tc.exercisePet, got, tc.wantReady)
			}
		})
	}

	// Verify that with default config (DesktopPet.Enabled == false), arming the
	// companion under WHALEISLE_ISOLATED=1 + WHALEISLE_GATE_EXERCISE_PET=1 stays
	// disabled and does not attempt to create a pet WebView2 window.
	t.Setenv("WHALEISLE_ISOLATED", "1")
	t.Setenv(envGateExercisePet, "1")
	data := t.TempDir()
	t.Cleanup(paths.ClearBoundIsolatedUserData)
	t.Setenv(paths.EnvUserData, data)
	store, err := config.Open(data)
	if err != nil {
		t.Fatal(err)
	}
	companion := pet.New(store)
	t.Cleanup(companion.Close)
	companion.SetReady(desktopPetReadyForRun())
	if companion.Enabled {
		t.Fatal("default desktopPet config unexpectedly enabled")
	}
	if companion.Error != "" {
		t.Fatalf("unexpected desktopPet error on default-off SetReady(true): %q", companion.Error)
	}
}
