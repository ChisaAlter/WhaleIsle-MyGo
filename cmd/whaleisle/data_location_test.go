package main

import (
	"errors"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"whaleisle/internal/desktop/importer"
	"whaleisle/internal/paths"
	"whaleisle/internal/ui/i18n"
)

func TestImportLegacyDataNonBlockingAndRejectsConcurrentClick(t *testing.T) {
	i18n.SetLocale(i18n.LocaleEN)
	defer i18n.SetLocale(i18n.DefaultLocale)

	src := t.TempDir()
	dst := t.TempDir()
	plan := importer.FirstRunPlan{Source: src, Dest: dst}

	entered := make(chan confirmAskRequest, 1)
	release := make(chan struct{})
	var calls atomic.Int32

	s := &mainState{
		confirmDataLocation: func(req confirmAskRequest) bool {
			calls.Add(1)
			entered <- req
			<-release
			return false
		},
	}

	// Must return immediately on the UI thread instead of blocking on confirm.
	start := time.Now()
	s.importLegacyData(nil, plan)
	if elapsed := time.Since(start); elapsed > 500*time.Millisecond {
		t.Fatalf("importLegacyData blocked calling thread for %v", elapsed)
	}

	select {
	case req := <-entered:
		if req.Title != i18n.T(i18n.KeyFirstRunImportTitle) {
			t.Fatalf("unexpected confirm title %q", req.Title)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("confirmation was not dispatched in background")
	}

	// Second click while confirmation is still open must be rejected immediately
	// without dispatching a second prompt.
	s.importLegacyData(nil, plan)
	s.mu.Lock()
	errText := s.dataLocationErr
	importing := s.dataLocationImporting
	s.mu.Unlock()
	if errText != i18n.T(i18n.KeyDataLocationBusy) {
		t.Fatalf("double-click error = %q, want %q", errText, i18n.T(i18n.KeyDataLocationBusy))
	}
	if !importing {
		t.Fatal("dataLocationImporting cleared prematurely while confirmation was pending")
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("confirm calls = %d, want 1", got)
	}

	// Declining the prompt must release the pending flag cleanly.
	close(release)
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		s.mu.Lock()
		stillImporting := s.dataLocationImporting
		s.mu.Unlock()
		if !stillImporting {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("dataLocationImporting was not released after decline")
}

func TestImportLegacyDataConfirmRunsImportAndReleasesFlag(t *testing.T) {
	i18n.SetLocale(i18n.LocaleEN)
	defer i18n.SetLocale(i18n.DefaultLocale)

	src := t.TempDir()
	dst := t.TempDir()
	cfgPath := filepath.Join(src, "config.json")
	if err := os.WriteFile(cfgPath, []byte(`{"theme":"system"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	plan := importer.PlanFirstRun(dst, src)

	s := &mainState{
		legacyImportKnown: true,
		confirmDataLocation: func(confirmAskRequest) bool {
			return true
		},
	}

	s.importLegacyData(nil, plan)

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		s.mu.Lock()
		done := !s.dataLocationImporting && s.dataLocationAction != "" && s.dataLocationAction != i18n.T(i18n.KeyDataLocationImportRunning)
		s.mu.Unlock()
		if done {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	s.mu.Lock()
	importing := s.dataLocationImporting
	errText := s.dataLocationErr
	action := s.dataLocationAction
	known := s.legacyImportKnown
	s.mu.Unlock()
	if importing {
		t.Fatal("dataLocationImporting stayed true after import finished")
	}
	if errText != "" {
		t.Fatalf("unexpected import error: %q", errText)
	}
	if action == "" {
		t.Fatal("expected import summary action text")
	}
	if known {
		t.Fatal("legacyImportKnown was not invalidated after import")
	}
}

func TestImportLegacyDataDefaultConfirmWithoutWindowIsNonBlocking(t *testing.T) {
	plan := importer.FirstRunPlan{Source: t.TempDir(), Dest: t.TempDir()}
	s := &mainState{}

	start := time.Now()
	s.importLegacyData(nil, plan)
	if elapsed := time.Since(start); elapsed > 500*time.Millisecond {
		t.Fatalf("importLegacyData blocked calling thread for %v", elapsed)
	}

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		s.mu.Lock()
		stillImporting := s.dataLocationImporting
		s.mu.Unlock()
		if !stillImporting {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("dataLocationImporting was not released when no window owner existed")
}

func TestImportLegacyDataSurfacesWarningAndPartialStateOnCatalogScanError(t *testing.T) {
	i18n.SetLocale(i18n.LocaleEN)
	defer i18n.SetLocale(i18n.DefaultLocale)

	src := t.TempDir()
	dst := t.TempDir()
	if err := os.WriteFile(filepath.Join(src, "config.json"), []byte(`{"theme":"system"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	dshHome := filepath.Join(src, "dsh-home")
	if err := os.MkdirAll(dshHome, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dshHome, "settings.yaml"), []byte("not valid yaml\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	plan := importer.PlanFirstRun(dst, src)

	s := &mainState{
		legacyImportKnown: true,
		confirmDataLocation: func(confirmAskRequest) bool {
			return true
		},
	}

	s.importLegacyData(nil, plan)

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		s.mu.Lock()
		done := !s.dataLocationImporting && s.dataLocationErr != ""
		s.mu.Unlock()
		if done {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	s.mu.Lock()
	importing := s.dataLocationImporting
	errText := s.dataLocationErr
	action := s.dataLocationAction
	known := s.legacyImportKnown
	s.mu.Unlock()

	if importing {
		t.Fatal("dataLocationImporting stayed true after failed import")
	}
	if errText != i18n.T(i18n.KeyDataLocationImportFailed) {
		t.Fatalf("dataLocationErr = %q, want %q", errText, i18n.T(i18n.KeyDataLocationImportFailed))
	}
	if action != "" {
		t.Fatalf("unexpected success action text on scan failure: %q", action)
	}
	if known {
		t.Fatal("legacyImportKnown was not invalidated after catalog scan failure")
	}
	if got := importer.FirstRunStatus(dst); got != importer.FirstRunPartial {
		t.Fatalf("FirstRunStatus = %q, want %q", got, importer.FirstRunPartial)
	}
}

func useTempUserConfigDirForDataLocation(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", dir)
	t.Setenv("APPDATA", dir)
	t.Setenv("HOME", dir)
	t.Setenv(paths.EnvUserData, "")
	paths.InvalidateDataLocation()
	t.Cleanup(paths.InvalidateDataLocation)
	return dir
}

func TestValidateResetDataLocationFallbackAndNormalCases(t *testing.T) {
	t.Run("corrupt record skips nested check", func(t *testing.T) {
		useTempUserConfigDirForDataLocation(t)
		install := filepath.Join(t.TempDir(), "install")
		if err := os.MkdirAll(filepath.Dir(paths.LocationFile()), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(paths.LocationFile(), []byte("{not json"), 0o600); err != nil {
			t.Fatal(err)
		}
		paths.InvalidateDataLocation()

		if got, want := paths.UserDataDir(), paths.DefaultUserDataDir(); got != want {
			t.Fatalf("UserDataDir() = %q, want fallback default %q", got, want)
		}
		if issue, ok := paths.CachedDataLocationIssue(); !ok || !issue.Unreadable {
			t.Fatalf("CachedDataLocationIssue() = (%+v, %v), want unreadable issue", issue, ok)
		}
		if err := validateResetDataLocation(paths.DefaultUserDataDir(), install); err != nil {
			t.Fatalf("validateResetDataLocation refused corrupt-record fallback: %v", err)
		}
	})

	t.Run("missing recorded dir skips nested check", func(t *testing.T) {
		useTempUserConfigDirForDataLocation(t)
		install := filepath.Join(t.TempDir(), "install")
		missing := filepath.Join(t.TempDir(), "missing-custom-data")
		if err := paths.RecordDataDir(missing, ""); err != nil {
			t.Fatalf("RecordDataDir: %v", err)
		}
		if err := os.RemoveAll(missing); err != nil {
			t.Fatal(err)
		}
		paths.InvalidateDataLocation()

		if got, want := paths.UserDataDir(), paths.DefaultUserDataDir(); got != want {
			t.Fatalf("UserDataDir() = %q, want fallback default %q", got, want)
		}
		if issue, ok := paths.CachedDataLocationIssue(); !ok || issue.Unreadable {
			t.Fatalf("CachedDataLocationIssue() = (%+v, %v), want missing-dir issue", issue, ok)
		}
		if err := validateResetDataLocation(paths.DefaultUserDataDir(), install); err != nil {
			t.Fatalf("validateResetDataLocation refused missing-dir fallback: %v", err)
		}
	})

	t.Run("normal custom dir accepts unrelated default", func(t *testing.T) {
		useTempUserConfigDirForDataLocation(t)
		install := filepath.Join(t.TempDir(), "install")
		custom := filepath.Join(t.TempDir(), "custom-data")
		if err := paths.SetStoredDataDir(custom); err != nil {
			t.Fatalf("SetStoredDataDir: %v", err)
		}
		if _, hasIssue := paths.CachedDataLocationIssue(); hasIssue {
			t.Fatal("unexpected CachedDataLocationIssue for healthy custom dir")
		}
		if err := validateResetDataLocation(paths.DefaultUserDataDir(), install); err != nil {
			t.Fatalf("validateResetDataLocation refused reset from healthy custom dir: %v", err)
		}
	})

	t.Run("normal nested custom dir still refuses DataLocationNested", func(t *testing.T) {
		useTempUserConfigDirForDataLocation(t)
		install := filepath.Join(t.TempDir(), "install")
		nested := filepath.Join(paths.DefaultUserDataDir(), "nested-custom")
		if err := paths.SetStoredDataDir(nested); err != nil {
			t.Fatalf("SetStoredDataDir: %v", err)
		}
		if _, hasIssue := paths.CachedDataLocationIssue(); hasIssue {
			t.Fatal("unexpected CachedDataLocationIssue for healthy nested custom dir")
		}
		err := validateResetDataLocation(paths.DefaultUserDataDir(), install)
		var problem *paths.DataLocationError
		if !errors.As(err, &problem) || problem.Problem != paths.DataLocationNested {
			t.Fatalf("validateResetDataLocation err = %v, want DataLocationNested", err)
		}
	})

	t.Run("normal default without issue still refuses DataLocationNested", func(t *testing.T) {
		useTempUserConfigDirForDataLocation(t)
		install := filepath.Join(t.TempDir(), "install")
		if _, hasIssue := paths.CachedDataLocationIssue(); hasIssue {
			t.Fatal("unexpected CachedDataLocationIssue with no record")
		}
		err := validateResetDataLocation(paths.DefaultUserDataDir(), install)
		var problem *paths.DataLocationError
		if !errors.As(err, &problem) || problem.Problem != paths.DataLocationNested {
			t.Fatalf("validateResetDataLocation err = %v, want DataLocationNested", err)
		}
	})
}

func TestResetDataLocationFlowRespectsFallbackNestedAndReadOnly(t *testing.T) {
	i18n.SetLocale(i18n.LocaleEN)
	defer i18n.SetLocale(i18n.DefaultLocale)

	t.Run("read-only mode blocks reset before validation", func(t *testing.T) {
		useTempUserConfigDirForDataLocation(t)
		t.Setenv(paths.EnvUserData, filepath.Join(t.TempDir(), "override"))
		paths.InvalidateDataLocation()

		s := &mainState{launcherImportBusy: true}
		s.resetDataLocation(nil, nil)

		s.mu.Lock()
		gotErr := s.dataLocationErr
		s.mu.Unlock()
		if gotErr != i18n.T(i18n.KeyDataLocationReadOnly) {
			t.Fatalf("dataLocationErr = %q, want %q", gotErr, i18n.T(i18n.KeyDataLocationReadOnly))
		}
	})

	t.Run("corrupt record reaches applyDataLocation instead of nested error", func(t *testing.T) {
		useTempUserConfigDirForDataLocation(t)
		if err := os.MkdirAll(filepath.Dir(paths.LocationFile()), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(paths.LocationFile(), []byte("{corrupt"), 0o600); err != nil {
			t.Fatal(err)
		}
		paths.InvalidateDataLocation()

		// launcherImportBusy stops applyDataLocation synchronously with
		// KeyDataLocationBusy, proving validation passed without restarting.
		s := &mainState{launcherImportBusy: true}
		s.resetDataLocation(nil, nil)

		s.mu.Lock()
		gotErr := s.dataLocationErr
		s.mu.Unlock()
		if gotErr != i18n.T(i18n.KeyDataLocationBusy) {
			t.Fatalf("dataLocationErr = %q, want %q", gotErr, i18n.T(i18n.KeyDataLocationBusy))
		}
	})

	t.Run("missing recorded dir reaches applyDataLocation instead of nested error", func(t *testing.T) {
		useTempUserConfigDirForDataLocation(t)
		missing := filepath.Join(t.TempDir(), "gone")
		if err := paths.RecordDataDir(missing, ""); err != nil {
			t.Fatalf("RecordDataDir: %v", err)
		}
		if err := os.RemoveAll(missing); err != nil {
			t.Fatal(err)
		}
		paths.InvalidateDataLocation()

		s := &mainState{launcherImportBusy: true}
		s.resetDataLocation(nil, nil)

		s.mu.Lock()
		gotErr := s.dataLocationErr
		s.mu.Unlock()
		if gotErr != i18n.T(i18n.KeyDataLocationBusy) {
			t.Fatalf("dataLocationErr = %q, want %q", gotErr, i18n.T(i18n.KeyDataLocationBusy))
		}
	})

	t.Run("normal nested custom dir fails validation before applyDataLocation", func(t *testing.T) {
		useTempUserConfigDirForDataLocation(t)
		nested := filepath.Join(paths.DefaultUserDataDir(), "child")
		if err := paths.SetStoredDataDir(nested); err != nil {
			t.Fatalf("SetStoredDataDir: %v", err)
		}

		s := &mainState{launcherImportBusy: true}
		s.resetDataLocation(nil, nil)

		s.mu.Lock()
		gotErr := s.dataLocationErr
		s.mu.Unlock()
		if gotErr == "" || gotErr == i18n.T(i18n.KeyDataLocationBusy) {
			t.Fatalf("dataLocationErr = %q, expected DataLocationNested refusal before applyDataLocation", gotErr)
		}
	})
}
