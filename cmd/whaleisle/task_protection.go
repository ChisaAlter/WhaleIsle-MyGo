package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"sort"
	"strings"
	"whaleisle/internal/errcopy"
	"whaleisle/internal/ui/i18n"

	"github.com/egoist/mygo"
	"whaleisle/internal/desktop/taskcontrol"
	"whaleisle/internal/desktop/taskguard"
	desktopupdate "whaleisle/internal/desktop/update"
	"whaleisle/internal/harness"
)

func (s *mainState) taskProtectionError(win *mygo.Window, err error) {
	if err == nil || err == taskcontrol.ErrCancelled {
		return
	}
	// A sentence already written for a person is shown as it stands; anything
	// else (an OS error, a transport failure) goes to the log and the row keeps
	// the catalogue's own sentence.
	var shown *localizedError
	if errors.As(err, &shown) && shown != nil {
		s.notifyUser(win, shown.message)
		return
	}
	log.Printf("task protection: %v", err)
	s.notifyUser(win, i18n.T(i18n.KeyProtectedActionFailed))
}

// quitSkipsConfirmation reports whether a close request can proceed without an
// answer. A Host that cannot be inspected says nothing about running work, and
// a close that waits for a dialog the window may never show is the defect this
// path exists to avoid. Local sessions are still known, so they keep the warning.
func quitSkipsConfirmation(operation string, i taskcontrol.Inspection, localRunning int) bool {
	return operation == "quit" && !i.OK && localRunning == 0
}

func (s *mainState) confirmHostTasks(ctx context.Context, win *mygo.Window, operation string, i taskcontrol.Inspection) (bool, error) {
	if quitSkipsConfirmation(operation, i, s.localTaskRunningCount()) {
		log.Printf("quit: Host task inspection unavailable (%s); closing without confirmation", i.Unknown)
		return true, nil
	}
	s.mu.Lock()
	hasWindow := s.win != nil
	s.mu.Unlock()
	if win == nil || !hasWindow {
		return false, errors.New(i18n.T(i18n.KeyCmdTaskConfirmationWindowMissing))
	}
	label := i18n.T(i18n.KeyCmdQuit)
	if operation == "restart" {
		label = i18n.T(i18n.KeyCmdRestart)
	} else if operation == "update" {
		label = i18n.T(i18n.KeyCmdInstallUpdateAndQuit)
	} else if operation == "component" {
		label = i18n.T(i18n.KeyCmdChangeWhalebridgeComponent)
	} else if operation == "stop" {
		label = i18n.T(i18n.KeyCmdStopRuntime)
	}
	lines := []string{}
	if operation == "stop" {
		lines = append(lines, i18n.T(i18n.KeyCmdThisStopsTheHostRuntimeTheDesktopAppl))
	}
	if i.Unknown != "" {
		// The transport's own words stay in the log: a dialog body never shows a
		// raw technical string.
		log.Printf("task protection: %s", i.Unknown)
		lines = append(lines, i18n.T(i18n.KeyCmdHostTaskProtectionIsUnavailableBackgro))
	}
	lines = append(lines, taskInspectionSummary(i))
	missing := []string{}
	for key, value := range i.Coverage {
		if value != "ok" && value != "intentional-disabled" {
			missing = append(missing, key+": "+value)
		}
	}
	sort.Strings(missing)
	if len(missing) > 0 {
		lines = append(lines, i18n.T(i18n.KeyCmdTheseChecksAreUnknown)+strings.Join(missing, ", "))
	}
	for _, item := range append(append([]taskcontrol.Work(nil), i.ActiveWork...), i.ScheduledWork...) {
		lines = append(lines, taskWorkDescription(item))
	}
	lines = append(lines, i18n.T(i18n.KeyCmdContinuingMayInterruptWorkThisDoesNot)+label+"?")
	// Every caller reaches this through a background goroutine, so the in-app
	// confirmation can be awaited here; a UI-thread caller would deadlock.
	approved := s.askConfirmBlocking(confirmAskRequest{
		Context:      ctx,
		Owner:        win,
		Title:        label,
		Body:         strings.Join(lines, "\n\n"),
		ConfirmLabel: i18n.T(i18n.KeyCmdContinue) + label,
		CancelLabel:  i18n.T(i18n.KeyCmdCancel),
		Danger:       true,
	})
	return approved, nil
}

func taskInspectionSummary(i taskcontrol.Inspection) string {
	if i.Unknown != "" {
		return fmt.Sprintf(i18n.T(i18n.KeyCmdKnownLocalRunningWorkSessionsAndTermin), i.LocalRunning)
	}
	return fmt.Sprintf(lifecycleText(
		"本地运行工作（会话和终端）：%d；Host 活动工作：%d；计划工作：%d。",
		"Known local running work (sessions and terminals): %d; Host active work: %d; scheduled work: %d."),
		i.LocalRunning, len(i.ActiveWork), len(i.ScheduledWork))
}

func taskWorkDescription(item taskcontrol.Work) string {
	parts := []string{item.Kind}
	for _, value := range []string{item.Title, item.ID, item.Owner, item.Detail, item.SessionID, item.ScheduledAt} {
		value = strings.TrimSpace(value)
		if value != "" {
			parts = append(parts, value)
		}
	}
	if item.Count > 0 {
		parts = append(parts, fmt.Sprintf("× %d", item.Count))
	}
	if item.Due {
		parts = append(parts, lifecycleText("已到期", "Due"))
	}
	if item.Recurring {
		parts = append(parts, lifecycleText("重复任务", "Recurring"))
	}
	return strings.Join(parts, " · ")
}

func lifecycleText(zh, en string) string {
	return i18n.Pick(zh, en)
}

func (s *mainState) withTaskProtection(win *mygo.Window, sup *harness.Supervisor, operation string, commit func() error) bool {
	s.mu.Lock()
	busy := s.importBusyLocked()
	s.mu.Unlock()
	if busy {
		s.taskProtectionError(win, localized(i18n.T(i18n.KeyCmdImportIsStillRunningWaitForCompletion)))
		return false
	}
	did, err := s.protectTaskAction(context.Background(), win, sup, operation, commit)
	s.taskProtectionError(win, err)
	return did && err == nil
}

// Include shell-owned PTYs: the Host cannot inspect them, and hidden terminal
// panes continue running until an approved lifecycle commit closes them.
func (s *mainState) localTaskRunningCount() int {
	count := s.sessionRunningCount()
	s.mu.Lock()
	count += s.terminalSessions.RunningCount()
	s.mu.Unlock()
	if s.assistantService().ProactiveDeliveryRunning() {
		count++
	}
	return count
}

// Shared by approved Stop, Restart and import commits, matching the original
// desktop's PTY cleanup and revoking the old Host's authenticated view.
func (s *mainState) closeTaskProtectedResources() error {
	s.mu.Lock()
	if s.terminalVisible && s.layout.Bottom > terminalMinBottom {
		s.terminalSavedBottom = s.layout.Bottom
	}
	s.terminalVisible = false
	s.layout.Bottom = 0
	s.mu.Unlock()
	s.closeTerminal()
	// Independent browser/document previews retain their own lifetime.
	s.mu.Lock()
	runtimeView := s.webviewHost
	if runtimeView != nil && runtimeView.HasSession() {
		s.lastWebViewURL = runtimeView.URL()
		s.webviewHost = nil
		s.pluginViewResumeAfterRestart = s.currentRoute().IsWebView()
		s.webviewHostErr = ""
	} else {
		runtimeView = nil
	}
	s.mu.Unlock()
	if runtimeView != nil {
		return runtimeView.Close()
	}
	return nil
}

// Imports already own the import slot. Reuse the same task inspection, drain
// and confirmation without rejecting that owner as a competing operation.
func (s *mainState) protectTaskAction(ctx context.Context, win *mygo.Window, sup *harness.Supervisor, operation string, commit func() error) (bool, error) {
	defer s.assistantService().FreezeProactiveAdmissions()()
	var did bool
	var err error
	if sup != nil {
		did, err = sup.ProtectTaskAction(ctx, operation, s.localTaskRunningCount, func(i taskcontrol.Inspection) (bool, error) { return s.confirmHostTasks(ctx, win, operation, i) }, commit)
	} else {
		// No owned Host exists. Preserve the original local-session confirmation.
		label := i18n.T(i18n.KeyCmdQuit)
		if operation == "restart" {
			label = i18n.T(i18n.KeyCmdRestart)
		} else if operation == "update" {
			label = i18n.T(i18n.KeyCmdInstallUpdateAndQuit)
		} else if operation == "component" {
			label = i18n.T(i18n.KeyCmdChangeWhalebridgeComponent)
		} else if operation == "stop" {
			label = i18n.T(i18n.KeyCmdStopRuntime)
		}
		running := s.localTaskRunningCount()
		did, err = taskguard.ConfirmRunning(running, func() (bool, error) {
			return s.askConfirmBlocking(confirmAskRequest{Context: ctx, Owner: win, Title: label, Body: fmt.Sprintf(i18n.T(i18n.KeyCmdLocalWorkItemsSessionsAndTerminalsAre), running), ConfirmLabel: label, CancelLabel: i18n.T(i18n.KeyCmdCancel), Danger: true}), nil
		})
		if did && err == nil {
			err = commit()
			did = err == nil
		}
	}
	return did, err
}

func (s *mainState) quitProtected(win *mygo.Window, sup *harness.Supervisor) bool {
	s.mu.Lock()
	busy := s.importBusyLocked()
	s.mu.Unlock()
	if busy {
		s.taskProtectionError(win, localized(i18n.T(i18n.KeyCmdImportBeforeQuit)))
		return false
	}
	// Save before acquiring the Host admission lock: a disk-recovery dialog must
	// not leave a lock held indefinitely or let its TTL expire before shutdown.
	if !s.saveResumeBeforeClose(win) {
		return false
	}
	return s.withTaskProtection(win, sup, "quit", func() error {
		s.mu.Lock()
		busy := s.importBusyLocked()
		same := s.sup == sup
		s.mu.Unlock()
		if busy || !same {
			return localized(i18n.T(i18n.KeyCmdRuntimeChangedRetryQuit))
		}
		s.finalizeQuit(sup)
		return nil
	})
}

// stopProtected is the explicit Host Stop action. Keep the window and
// running Host intact until the same admission checks used by restart succeed.
func (s *mainState) stopProtected(win *mygo.Window, sup *harness.Supervisor) {
	if sup == nil {
		return
	}
	s.mu.Lock()
	if s.taskRestartPending || s.quitting {
		s.mu.Unlock()
		return
	}
	s.taskRestartPending = true
	s.mu.Unlock()
	go func() {
		defer func() {
			s.mu.Lock()
			s.taskRestartPending = false
			s.mu.Unlock()
			if win != nil {
				win.Update(func() {})
			}
		}()
		s.withTaskProtection(win, sup, "stop", func() error {
			s.mu.Lock()
			if s.importBusyLocked() || s.quitting || s.sup != sup {
				s.mu.Unlock()
				return localized(i18n.T(i18n.KeyCmdRuntimeChangedRetryStop))
			}
			s.mu.Unlock()
			if err := s.closeTaskProtectedResources(); err != nil {
				return err
			}
			sup.Stop()
			s.launcherController().SetStartError(false, false, "")
			return nil
		})
	}()
	if win != nil {
		win.Update(func() {})
	}
}

var (
	windowDestroyed = func(win *mygo.Window) bool {
		return win == nil || win.IsDestroyed()
	}
	invalidateWindow = func(win *mygo.Window) {
		if win != nil {
			win.Invalidate()
		}
	}
	showPostFinalizeFailureDialog = func(opts mygo.MessageOptions) {
		_, _ = mygo.Dialog.Message(opts)
	}
)

func (s *mainState) resolvePostFinalizeWindow(win *mygo.Window) *mygo.Window {
	if win != nil && !windowDestroyed(win) {
		return win
	}
	if s == nil {
		return nil
	}
	s.mu.Lock()
	mainWin := s.win
	s.mu.Unlock()
	if mainWin != nil && !windowDestroyed(mainWin) {
		return mainWin
	}
	return nil
}

func (s *mainState) clearClosingOverlay(win *mygo.Window) {
	s.mu.Lock()
	s.closingOverlay = false
	s.closingOverlayActive.Store(false)
	mainWin := s.win
	s.mu.Unlock()
	if mainWin != nil && !windowDestroyed(mainWin) {
		invalidateWindow(mainWin)
	}
	if win != nil && win != mainWin && !windowDestroyed(win) {
		invalidateWindow(win)
	}
}

func (s *mainState) reportPostFinalizeStartFailure(win *mygo.Window, title string, err error) {
	log.Printf("post-quit handoff failed (%s): %v", title, err)
	showPostFinalizeFailureDialog(mygo.MessageOptions{
		Parent:  s.resolvePostFinalizeWindow(win),
		Type:    mygo.MessageError,
		Title:   title,
		Message: errcopy.Under(title, err),
	})
}

type externalHandoff struct {
	protect       func(commit func() error) bool
	finalize      func()
	clearOverlay  func()
	reportFailure func(error)
	quit          func()
	preflight     func() error
	start         func() error
}

func runExternalHandoff(h externalHandoff) bool {
	finalized := false
	var startErr error
	did := h.protect(func() error {
		if h.preflight != nil {
			if err := h.preflight(); err != nil {
				return err
			}
		}
		finalized = true
		if h.finalize != nil {
			h.finalize()
		}
		if h.start != nil {
			if err := h.start(); err != nil {
				startErr = err
				if h.clearOverlay != nil {
					h.clearOverlay()
				}
				if h.reportFailure != nil {
					h.reportFailure(err)
				}
				return nil
			}
		}
		return nil
	})
	if finalized && h.quit != nil {
		h.quit()
	}
	return did && startErr == nil
}

func (s *mainState) quitAndStartExternal(win *mygo.Window, sup *harness.Supervisor, operation, failTitle, changedMsg string, preflight, start func() error) bool {
	return runExternalHandoff(externalHandoff{
		protect: func(commit func() error) bool {
			return s.withTaskProtection(win, sup, operation, func() error {
				s.mu.Lock()
				changed := s.importBusyLocked() || s.quitting || s.sup != sup
				s.mu.Unlock()
				if changed {
					return localized(changedMsg)
				}
				return commit()
			})
		},
		finalize:      func() { s.finalizeQuit(sup) },
		clearOverlay:  func() { s.clearClosingOverlay(win) },
		reportFailure: func(err error) { s.reportPostFinalizeStartFailure(win, failTitle, err) },
		quit:          func() { s.quitAfterCleanup() },
		preflight:     preflight,
		start:         start,
	})
}

// confirmedByInstallButton is used only by the explicit, verified Versions
// install action. Task interruption and resume-save protections still apply.
func (s *mainState) installStagedUpdateWithConsent(win *mygo.Window, staged desktopupdate.ApplyResult, confirmedByInstallButton bool) bool {
	s.mu.Lock()
	if s.taskRestartPending || s.quitting || s.importBusyLocked() {
		s.mu.Unlock()
		return false
	}
	s.taskRestartPending = true
	sup := s.sup
	s.mu.Unlock()
	defer func() { s.mu.Lock(); s.taskRestartPending = false; s.mu.Unlock() }()
	if !confirmedByInstallButton {
		if !s.askConfirmBlocking(confirmAskRequest{Owner: win, Title: i18n.T(i18n.KeyCmdInstallUpdate), Body: i18n.T(i18n.KeyCmdTheUpdateHasBeenDownloadedAndVerified), ConfirmLabel: i18n.T(i18n.KeyCmdInstallAndQuit), CancelLabel: i18n.T(i18n.KeyCmdLater)}) {
			return false
		}
	}
	if !s.saveResumeBeforeClose(win) {
		return false
	}
	// The install answer is the milestone worth keeping: the journal never
	// records consent that was not given (update-journal.js install-confirmed).
	s.recordUpdateAction(desktopupdate.JournalActionInstallConfirmed)
	return s.quitAndStartExternal(
		win,
		sup,
		"update",
		i18n.T(i18n.KeyCmdInstallUpdate),
		i18n.T(i18n.KeyCmdRuntimeChangedRetryUpdate),
		func() error { return desktopupdate.VerifyStaged(staged) },
		func() error {
			if _, err := desktopupdate.StartStaged(staged); err != nil {
				return err
			}
			s.markNativeInstallerLaunched(staged)
			return nil
		},
	)
}
