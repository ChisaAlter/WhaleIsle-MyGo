package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo"

	"whaleisle/internal/config"
	desktopcomponents "whaleisle/internal/desktop/components"
	"whaleisle/internal/desktop/importer"
	"whaleisle/internal/desktop/taskcontrol"
	"whaleisle/internal/harness"
	"whaleisle/internal/paths"
	"whaleisle/internal/store/session"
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

func waitUntil(t *testing.T, timeout time.Duration, desc string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", desc)
}

func TestImportLegacyDataRunsProtectedStopOrderBeforeRunFirstRun(t *testing.T) {
	i18n.SetLocale(i18n.LocaleEN)
	defer i18n.SetLocale(i18n.DefaultLocale)

	src := t.TempDir()
	dst := t.TempDir()
	if err := os.WriteFile(filepath.Join(src, "config.json"), []byte(`{"theme":"system"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	plan := importer.PlanFirstRun(dst, src)

	sup := harness.New(harness.Options{})
	var mu sync.Mutex
	var order []string
	record := func(step string) {
		mu.Lock()
		order = append(order, step)
		mu.Unlock()
	}

	s := &mainState{
		sup:               sup,
		legacyImportKnown: true,
		confirmDataLocation: func(confirmAskRequest) bool {
			return true
		},
		legacyImportHooks: &legacyImportTestHooks{
			protectTaskAction: func(ctx context.Context, win *mygo.Window, gotSup *harness.Supervisor, op string, commit func() error) (bool, error) {
				if gotSup != sup {
					t.Errorf("protectTaskAction supervisor mismatch")
				}
				record("protect:" + op)
				if err := commit(); err != nil {
					return false, err
				}
				return true, nil
			},
			flushConfig: func() error {
				record("flush")
				return nil
			},
			closeResources: func() error {
				record("close_resources")
				return nil
			},
			stopSupervisor: func(gotSup *harness.Supervisor) bool {
				if gotSup != sup {
					t.Errorf("stopSupervisor supervisor mismatch")
				}
				record("stop_sup")
				return true
			},
			runFirstRun: func(ctx context.Context, p importer.FirstRunPlan) (importer.FirstRunResult, error) {
				record("run_first_run")
				return importer.RunFirstRun(ctx, p)
			},
		},
	}

	s.importLegacyData(nil, plan)

	waitUntil(t, 5*time.Second, "importLegacyData completion", func() bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		return !s.dataLocationImporting && !s.launcherImportBusy
	})

	mu.Lock()
	gotOrder := append([]string(nil), order...)
	mu.Unlock()
	wantOrder := []string{"protect:stop", "flush", "close_resources", "stop_sup", "run_first_run"}
	if !reflect.DeepEqual(gotOrder, wantOrder) {
		t.Fatalf("execution order = %v, want %v", gotOrder, wantOrder)
	}

	s.mu.Lock()
	errText := s.dataLocationErr
	action := s.dataLocationAction
	known := s.legacyImportKnown
	s.mu.Unlock()
	if errText != "" {
		t.Fatalf("unexpected import error: %q", errText)
	}
	if !strings.Contains(action, i18n.T(i18n.KeyCmdTheRuntimeRemainsStoppedStartItManuall)) {
		t.Fatalf("action = %q, want stopped-runtime notice %q", action, i18n.T(i18n.KeyCmdTheRuntimeRemainsStoppedStartItManuall))
	}
	if known {
		t.Fatal("legacyImportKnown was not invalidated after import")
	}
}

func TestImportLegacyDataBlocksConcurrentLifecycleActionsDuringConfirmAndRun(t *testing.T) {
	i18n.SetLocale(i18n.LocaleEN)
	defer i18n.SetLocale(i18n.DefaultLocale)
	// Ensure dataLocationEditable() is true so applyDataLocation reaches the busy check.
	t.Setenv("WHALEISLE_USER_DATA", "")
	t.Setenv("WHALEISLE_ISOLATED", "")

	src := t.TempDir()
	dst := t.TempDir()
	plan := importer.FirstRunPlan{Source: src, Dest: dst}

	confirmEntered := make(chan struct{})
	confirmRelease := make(chan struct{})
	runEntered := make(chan struct{})
	runRelease := make(chan struct{})

	sup := harness.New(harness.Options{})
	sessions := session.New()
	s := &mainState{
		sup:      sup,
		sessions: sessions,
		confirmDataLocation: func(confirmAskRequest) bool {
			close(confirmEntered)
			<-confirmRelease
			return true
		},
		legacyImportHooks: &legacyImportTestHooks{
			protectTaskAction: func(ctx context.Context, win *mygo.Window, gotSup *harness.Supervisor, op string, commit func() error) (bool, error) {
				if err := commit(); err != nil {
					return false, err
				}
				return true, nil
			},
			flushConfig:    func() error { return nil },
			closeResources: func() error { return nil },
			stopSupervisor: func(*harness.Supervisor) bool { return false },
			runFirstRun: func(ctx context.Context, p importer.FirstRunPlan) (importer.FirstRunResult, error) {
				close(runEntered)
				<-runRelease
				return importer.FirstRunResult{}, nil
			},
		},
	}

	assertAllBlocked := func(phase string) {
		t.Helper()
		s.mu.Lock()
		if !s.launcherImportBusy || !s.dataLocationImporting {
			s.mu.Unlock()
			t.Fatalf("%s: expected both launcherImportBusy and dataLocationImporting to be true", phase)
		}
		s.launcherImport = ""
		s.dataLocationErr = ""
		s.mu.Unlock()

		// 1. startImport
		s.startImport(nil)
		s.mu.Lock()
		gotLauncherImport := s.launcherImport
		s.mu.Unlock()
		if gotLauncherImport != i18n.T(i18n.KeyCmdImportBusy) {
			t.Fatalf("%s: startImport message = %q, want %q", phase, gotLauncherImport, i18n.T(i18n.KeyCmdImportBusy))
		}

		// 2. restartUnlessImportWithResult
		if ok := s.restartUnlessImportWithResult(sup, false, nil); ok {
			t.Fatalf("%s: restartUnlessImportWithResult unexpectedly succeeded", phase)
		}
		s.mu.Lock()
		gotRestartMsg := s.launcherImport
		s.mu.Unlock()
		if gotRestartMsg != i18n.T(i18n.KeyCmdImportRestartBlocked) {
			t.Fatalf("%s: restartUnlessImportWithResult message = %q, want %q", phase, gotRestartMsg, i18n.T(i18n.KeyCmdImportRestartBlocked))
		}

		// 3. applyDataLocation
		s.applyDataLocation(nil, sup, t.TempDir(), false)
		s.mu.Lock()
		gotDataLocErr := s.dataLocationErr
		s.mu.Unlock()
		if gotDataLocErr != i18n.T(i18n.KeyDataLocationBusy) {
			t.Fatalf("%s: applyDataLocation error = %q, want %q", phase, gotDataLocErr, i18n.T(i18n.KeyDataLocationBusy))
		}

		// 4. quitProtected
		if ok := s.quitProtected(nil, sup); ok {
			t.Fatalf("%s: quitProtected unexpectedly succeeded", phase)
		}
		if got := sessions.Snapshot().LastAction; got != i18n.T(i18n.KeyCmdImportBeforeQuit) {
			t.Fatalf("%s: quitProtected LastAction = %q, want %q", phase, got, i18n.T(i18n.KeyCmdImportBeforeQuit))
		}

		// 5. selectHostBundle
		if ok, err := s.selectHostBundle(nil, desktopcomponents.HostBundle{}); ok || err == nil || !strings.Contains(err.Error(), i18n.T(i18n.KeyCmdHostSelectionBusy)) {
			t.Fatalf("%s: selectHostBundle = (%v, %v), want busy error %q", phase, ok, err, i18n.T(i18n.KeyCmdHostSelectionBusy))
		}

		// 6. uninstallCurrentApplication
		sessions.SetLastAction("")
		s.uninstallCurrentApplication(nil)
		s.mu.Lock()
		restartPending := s.taskRestartPending
		s.mu.Unlock()
		if restartPending {
			t.Fatalf("%s: uninstallCurrentApplication claimed taskRestartPending while import busy", phase)
		}
		if got := sessions.Snapshot().LastAction; got != i18n.T(i18n.KeyCmdImportIsStillRunningWaitForCompletion) {
			t.Fatalf("%s: uninstallCurrentApplication LastAction = %q, want %q", phase, got, i18n.T(i18n.KeyCmdImportIsStillRunningWaitForCompletion))
		}

		// 7. startHarness (uses package global state; mirror busy slot briefly and restore)
		state.mu.Lock()
		prevImportBusy := state.launcherImportBusy
		prevDataLocImporting := state.dataLocationImporting
		prevLauncherImport := state.launcherImport
		prevQuitting := state.quitting
		state.launcherImportBusy = true
		state.dataLocationImporting = true
		state.launcherImport = ""
		state.quitting = false
		state.mu.Unlock()

		startHarness(config.Config{})

		state.mu.Lock()
		gotStartHarnessMsg := state.launcherImport
		state.launcherImportBusy = prevImportBusy
		state.dataLocationImporting = prevDataLocImporting
		state.launcherImport = prevLauncherImport
		state.quitting = prevQuitting
		state.mu.Unlock()
		if gotStartHarnessMsg != i18n.T(i18n.KeyCmdImportStartBlocked) {
			t.Fatalf("%s: startHarness message = %q, want %q", phase, gotStartHarnessMsg, i18n.T(i18n.KeyCmdImportStartBlocked))
		}
	}

	s.importLegacyData(nil, plan)

	select {
	case <-confirmEntered:
	case <-time.After(2 * time.Second):
		t.Fatal("confirmDataLocation was not entered")
	}
	assertAllBlocked("during-confirm")

	close(confirmRelease)
	select {
	case <-runEntered:
	case <-time.After(2 * time.Second):
		t.Fatal("runFirstRun was not entered")
	}
	assertAllBlocked("during-run")

	close(runRelease)
	waitUntil(t, 5*time.Second, "import slot release", func() bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		return !s.dataLocationImporting && !s.launcherImportBusy
	})
}

func TestImportLegacyDataReleasesSlotsOnTaskProtectionCancelAndRunError(t *testing.T) {
	i18n.SetLocale(i18n.LocaleEN)
	defer i18n.SetLocale(i18n.DefaultLocale)

	t.Run("task protection cancel keeps host untouched and releases both flags", func(t *testing.T) {
		var flushCalls, closeCalls, stopCalls, runCalls atomic.Int32
		sup := harness.New(harness.Options{})
		s := &mainState{
			sup:               sup,
			legacyImportKnown: true,
			confirmDataLocation: func(confirmAskRequest) bool {
				return true
			},
			legacyImportHooks: &legacyImportTestHooks{
				protectTaskAction: func(context.Context, *mygo.Window, *harness.Supervisor, string, func() error) (bool, error) {
					return false, taskcontrol.ErrCancelled
				},
				flushConfig:    func() error { flushCalls.Add(1); return nil },
				closeResources: func() error { closeCalls.Add(1); return nil },
				stopSupervisor: func(*harness.Supervisor) bool { stopCalls.Add(1); return true },
				runFirstRun: func(context.Context, importer.FirstRunPlan) (importer.FirstRunResult, error) {
					runCalls.Add(1)
					return importer.FirstRunResult{}, nil
				},
			},
		}

		s.importLegacyData(nil, importer.FirstRunPlan{Source: t.TempDir(), Dest: t.TempDir()})
		waitUntil(t, 5*time.Second, "slot release after task protection cancel", func() bool {
			s.mu.Lock()
			defer s.mu.Unlock()
			return !s.dataLocationImporting && !s.launcherImportBusy
		})

		if flushCalls.Load() != 0 || closeCalls.Load() != 0 || stopCalls.Load() != 0 || runCalls.Load() != 0 {
			t.Fatalf("side effects ran despite task protection cancel: flush=%d close=%d stop=%d run=%d",
				flushCalls.Load(), closeCalls.Load(), stopCalls.Load(), runCalls.Load())
		}
		s.mu.Lock()
		known := s.legacyImportKnown
		s.mu.Unlock()
		if !known {
			t.Fatal("legacyImportKnown should remain cached when task protection cancelled before disk writes")
		}

		// Subsequent import must be accepted immediately.
		var secondEntered atomic.Bool
		s.confirmDataLocation = func(confirmAskRequest) bool {
			secondEntered.Store(true)
			return false
		}
		s.importLegacyData(nil, importer.FirstRunPlan{Source: t.TempDir(), Dest: t.TempDir()})
		waitUntil(t, 2*time.Second, "second import confirmation", func() bool {
			s.mu.Lock()
			defer s.mu.Unlock()
			return secondEntered.Load() && !s.dataLocationImporting && !s.launcherImportBusy
		})
	})

	t.Run("RunFirstRun error after host stop surfaces stopped notice and releases both flags", func(t *testing.T) {
		sup := harness.New(harness.Options{})
		s := &mainState{
			sup:               sup,
			legacyImportKnown: true,
			confirmDataLocation: func(confirmAskRequest) bool {
				return true
			},
			legacyImportHooks: &legacyImportTestHooks{
				protectTaskAction: func(ctx context.Context, win *mygo.Window, gotSup *harness.Supervisor, op string, commit func() error) (bool, error) {
					if err := commit(); err != nil {
						return false, err
					}
					return true, nil
				},
				flushConfig:    func() error { return nil },
				closeResources: func() error { return nil },
				stopSupervisor: func(*harness.Supervisor) bool { return true },
				runFirstRun: func(context.Context, importer.FirstRunPlan) (importer.FirstRunResult, error) {
					return importer.FirstRunResult{}, errors.New("simulated copy failure")
				},
			},
		}

		s.importLegacyData(nil, importer.FirstRunPlan{Source: t.TempDir(), Dest: t.TempDir()})
		waitUntil(t, 5*time.Second, "slot release after RunFirstRun error", func() bool {
			s.mu.Lock()
			defer s.mu.Unlock()
			return !s.dataLocationImporting && !s.launcherImportBusy
		})

		s.mu.Lock()
		errText := s.dataLocationErr
		action := s.dataLocationAction
		known := s.legacyImportKnown
		s.mu.Unlock()
		wantErr := i18n.T(i18n.KeyDataLocationImportFailed) + i18n.T(i18n.KeyCmdTheRuntimeRemainsStoppedStartItManuall)
		if errText != wantErr {
			t.Fatalf("dataLocationErr = %q, want %q", errText, wantErr)
		}
		if action != "" {
			t.Fatalf("expected empty action on error, got %q", action)
		}
		if known {
			t.Fatal("legacyImportKnown was not invalidated after RunFirstRun error")
		}
	})
}

func TestImportLegacyDataIsolatesContextAndFinalizeQuitWaitsForTransaction(t *testing.T) {
	i18n.SetLocale(i18n.LocaleEN)
	defer i18n.SetLocale(i18n.DefaultLocale)
	t.Setenv("WHALEISLE_USER_DATA", t.TempDir())

	src := t.TempDir()
	dst := t.TempDir()
	if err := os.WriteFile(filepath.Join(src, "config.json"), []byte(`{"theme":"system"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	srcDsh := filepath.Join(src, "dsh-home")
	if err := os.MkdirAll(filepath.Join(srcDsh, "sessions"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srcDsh, "sessions", "s1.json"), []byte(`{"id":"s1"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	plan := importer.PlanFirstRun(dst, src)

	runEntered := make(chan struct{})
	runRelease := make(chan struct{})
	var importCtxErrDuringQuit atomic.Value

	s := &mainState{
		confirmDataLocation: func(confirmAskRequest) bool {
			return true
		},
		legacyImportHooks: &legacyImportTestHooks{
			protectTaskAction: func(ctx context.Context, win *mygo.Window, gotSup *harness.Supervisor, op string, commit func() error) (bool, error) {
				if err := commit(); err != nil {
					return false, err
				}
				return true, nil
			},
			flushConfig:    func() error { return nil },
			closeResources: func() error { return nil },
			stopSupervisor: func(*harness.Supervisor) bool { return false },
			runFirstRun: func(ctx context.Context, p importer.FirstRunPlan) (importer.FirstRunResult, error) {
				close(runEntered)
				<-runRelease
				if err := ctx.Err(); err != nil {
					importCtxErrDuringQuit.Store(err)
				}
				return importer.RunFirstRun(ctx, p)
			},
		},
	}

	s.importLegacyData(nil, plan)
	select {
	case <-runEntered:
	case <-time.After(2 * time.Second):
		t.Fatal("runFirstRun did not start")
	}

	// Trigger finalizeQuit directly while RunFirstRun is in flight.
	quitDone := make(chan struct{})
	go func() {
		defer close(quitDone)
		s.finalizeQuit(nil)
	}()

	// Wait for finalizeQuit to cancel s.lifecycleContext().
	waitUntil(t, 2*time.Second, "lifecycle context cancellation by finalizeQuit", func() bool {
		return s.lifecycleContext().Err() == context.Canceled
	})

	// finalizeQuit must wait for the active import transaction instead of
	// completing teardown concurrently.
	select {
	case <-quitDone:
		t.Fatal("finalizeQuit completed while RunFirstRun was still active")
	case <-time.After(50 * time.Millisecond):
	}
	s.mu.Lock()
	finishedEarly := s.quitCleanupFinished
	s.mu.Unlock()
	if finishedEarly {
		t.Fatal("quitCleanupFinished set before active import transaction finished")
	}

	// Let RunFirstRun execute and finish.
	close(runRelease)

	select {
	case <-quitDone:
	case <-time.After(5 * time.Second):
		t.Fatal("finalizeQuit did not finish after RunFirstRun completed")
	}
	waitUntil(t, 5*time.Second, "import slot release", func() bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		return !s.dataLocationImporting && !s.launcherImportBusy
	})

	if got := importCtxErrDuringQuit.Load(); got != nil {
		t.Fatalf("RunFirstRun context was cancelled by finalizeQuit: %v", got)
	}
	if _, err := os.Stat(filepath.Join(dst, "dsh-home", ".mygo-import", "journal.json")); !os.IsNotExist(err) {
		t.Fatalf("expected no unresolved import journal after completion, stat err = %v", err)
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
