package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"whaleisle/internal/desktop/importer"
	"whaleisle/internal/paths"
	"whaleisle/internal/ui/i18n"
)

func TestDataLocationBlockPaintsBeforeItPlansImportSources(t *testing.T) {
	// The legacy profile only has to look like one: what the walk costs is
	// covered by the importer's own tests, and this one is about where the
	// frame that draws the block is allowed to do it.
	userConfig := t.TempDir()
	t.Setenv("APPDATA", userConfig)
	legacy := importer.ElectronUserDataDir()
	session := filepath.Join(legacy, "dsh-home", "sessions", "ws", "s1", "session.v4.jsonl.zstd")
	if err := os.MkdirAll(filepath.Dir(session), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(session, []byte("packed"), 0o600); err != nil {
		t.Fatal(err)
	}

	state := &mainState{}
	first := state.dataLocationAccess(nil)
	if first.ImportAvailable {
		t.Fatal("the data-location block offered an import it had not planned yet")
	}
	if !first.ImportChecking {
		t.Fatal("the block neither offered the import nor said it was checking the sources")
	}

	// The offer arrives on a later frame, once the background pass has it.
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		if !state.dataLocationAccess(nil).ImportChecking {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("the background pass never reported its result")
}

func TestFormatFirstRunImportSummary(t *testing.T) {
	for _, locale := range []string{i18n.LocaleZH, i18n.LocaleEN} {
		t.Run(locale, func(t *testing.T) {
			previous := i18n.Locale()
			i18n.SetLocale(locale)
			t.Cleanup(func() { i18n.SetLocale(previous) })

			plain := formatFirstRunImportSummary(importer.FirstRunResult{Copied: 3, Skipped: 1, Failed: 0})
			wantPlain := fmt.Sprintf(i18n.T(i18n.KeyDataLocationImportSummary), 3, 1, 0)
			if plain != wantPlain {
				t.Fatalf("zero-plugin summary = %q, want %q", plain, wantPlain)
			}

			both := formatFirstRunImportSummary(importer.FirstRunResult{
				Copied: 3, Skipped: 1, Failed: 0,
				OmittedReinstallablePlugins: 2, OmittedManualPlugins: 1,
			})
			wantBoth := fmt.Sprintf(i18n.T(i18n.KeyDataLocationImportSummaryWithPluginsBoth), 3, 1, 0, 2, 1)
			if both != wantBoth {
				t.Fatalf("both-plugins summary = %q, want %q", both, wantBoth)
			}

			reinstallOnly := formatFirstRunImportSummary(importer.FirstRunResult{
				Copied: 1, OmittedReinstallablePlugins: 2,
			})
			if !strings.Contains(reinstallOnly, "2") || reinstallOnly == wantPlain {
				t.Fatalf("reinstallable-only summary unexpected: %q", reinstallOnly)
			}

			manualOnly := formatFirstRunImportSummary(importer.FirstRunResult{
				Copied: 1, OmittedManualPlugins: 3,
			})
			if !strings.Contains(manualOnly, "3") || manualOnly == wantPlain {
				t.Fatalf("manual-only summary unexpected: %q", manualOnly)
			}
		})
	}
}

func TestDataLocationPluginHandoffOpensPluginsTabAndScansSource(t *testing.T) {
	root := t.TempDir()
	dest := filepath.Join(root, "mygo-data")
	legacy := filepath.Join(root, "legacy-profile")
	t.Setenv(paths.EnvUserData, dest)

	manifest := filepath.Join(legacy, "dsh-home", "profiles", "web", "package.json")
	if err := os.MkdirAll(filepath.Dir(manifest), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(manifest, []byte(`{"dependencies":{"fixture-git":"github:fixture/plugin#v1","dshmarket":"1.0.0"}}`), 0o600); err != nil {
		t.Fatal(err)
	}

	if _, err := importer.RunFirstRun(context.Background(), importer.FirstRunPlan{Source: legacy, Dest: dest}); err != nil {
		t.Fatalf("RunFirstRun: %v", err)
	}

	state := &mainState{}
	// Trigger background planning pass and wait until handoff is populated.
	deadline := time.Now().Add(20 * time.Second)
	var access *settingsDataLocationSnapshot
	for time.Now().Before(deadline) {
		a := state.dataLocationAccess(nil)
		if !a.ImportChecking {
			access = &settingsDataLocationSnapshot{
				notice:    a.PendingPluginNotice,
				onReview:  a.OnReviewPlugins,
				onDismiss: a.OnDismissPluginHandoff,
			}
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if access == nil {
		t.Fatal("background data-location offer pass timed out")
	}
	if access.notice == "" || access.onReview == nil || access.onDismiss == nil {
		t.Fatalf("expected pending plugin handoff actions, got notice=%q review=%v dismiss=%v",
			access.notice, access.onReview != nil, access.onDismiss != nil)
	}

	// Clicking the handoff button routes to routeImport, activates "plugins",
	// and scans the migrated legacy dsh-home directory.
	access.onReview()
	wantDshHome := filepath.Clean(filepath.Join(legacy, "dsh-home"))
	scanDeadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(scanDeadline) {
		state.mu.Lock()
		cat := state.launcherImportCatalog
		catTab := state.launcherImportCategory
		busy := state.launcherImportScan.busy
		state.mu.Unlock()
		route := state.currentRoute()
		if !busy && cat != nil {
			if catTab != "plugins" {
				t.Fatalf("launcherImportCategory = %q, want plugins", catTab)
			}
			if route != routeImport {
				t.Fatalf("mainRoute = %v, want routeImport", route)
			}
			if filepath.Clean(cat.SourceHome) != wantDshHome {
				t.Fatalf("scanned SourceHome = %q, want %q", cat.SourceHome, wantDshHome)
			}
			if len(cat.Plugins) != 2 {
				t.Fatalf("scanned plugins = %+v, want 2", cat.Plugins)
			}
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	// Dismissing the handoff clears first-run-import.json's pendingPlugins
	// while preserving FirstRunDone.
	access.onDismiss()
	if _, ok := importer.ReadPendingPluginHandoff(dest); ok {
		t.Fatal("pending plugin handoff persisted after dismiss")
	}
	if got := importer.FirstRunStatus(dest); got != importer.FirstRunDone {
		t.Fatalf("FirstRunStatus = %q, want %q", got, importer.FirstRunDone)
	}
}

type settingsDataLocationSnapshot struct {
	notice    string
	onReview  func()
	onDismiss func()
}
