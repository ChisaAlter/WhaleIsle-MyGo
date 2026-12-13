package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"

	"github.com/egoist/mygo"

	desktopcomponents "whaleisle/internal/desktop/components"
	"whaleisle/internal/desktop/importer"
	"whaleisle/internal/desktop/taskcontrol"
	"whaleisle/internal/harness"
	"whaleisle/internal/paths"
	"whaleisle/internal/ui/i18n"
	"whaleisle/internal/ui/settings"
)

// installDir is the directory the running executable lives in. A data
// directory inside it would be removed by an uninstall or replaced by an
// update, so the location chooser refuses it.
func installDir() string {
	exe, err := os.Executable()
	if err != nil {
		return ""
	}
	return filepath.Dir(exe)
}

// dataLocationAccess builds the 数据位置 block for the General page from the
// state of this process. The block is rebuilt per frame, so every field is a
// snapshot rather than a draft.
func (s *mainState) dataLocationAccess(win *mygo.Window) *settings.DataLocationAccess {
	s.mu.Lock()
	errText, action := s.dataLocationErr, s.dataLocationAction
	sup := s.sup
	s.mu.Unlock()
	current := paths.UserDataDir()
	access := &settings.DataLocationAccess{
		Current:    current,
		Default:    paths.DefaultUserDataDir(),
		Err:        errText,
		LastAction: action,
		OnChange:   func() { s.chooseDataLocation(win, sup) },
		OnOpen:     func() { s.openDataLocation(current) },
		OnReset:    func() { s.resetDataLocation(win, sup) },
	}
	// A recorded location that is not in use is named, so the fallback to the
	// default is visible instead of silent; a record that cannot be read at
	// all is reported the same way.
	if issue, ok := paths.CachedDataLocationIssue(); ok && !strings.EqualFold(issue.Path, current) {
		access.Recorded = issue.Path
		access.RecordBroken = issue.Unreadable
	}
	// A run whose directory comes from the environment or from isolated mode
	// cannot change it: the override outranks any record. Importing stays
	// available, because it only writes into the fixed directory.
	if !s.dataLocationEditable() {
		access.ReadOnly = true
		access.ReadOnlyReason = i18n.T(i18n.KeyDataLocationReadOnly)
	}
	// Both offers come from a background pass; this frame never walks the
	// sources. While the pass runs, the block shows its placeholder row.
	offers, planning := s.dataLocationImportOffers(win)
	if offers.legacyOK {
		access.ImportAvailable = true
		access.OnImport = func() { s.importLegacyData(win, offers.legacy) }
	}
	if offers.previousOK {
		access.PreviousPath = offers.previous.Source
		access.OnImportPrevious = func() { s.importLegacyData(win, offers.previous) }
	}
	if offers.pendingPluginsOK && offers.pendingPlugins.Total() > 0 {
		handoff := offers.pendingPlugins
		access.PendingPluginNotice = formatPendingPluginNotice(handoff)
		access.OnReviewPlugins = func() { s.openImportPluginsHandoff(win, handoff.SourceDshHome) }
		access.OnDismissPluginHandoff = func() { s.dismissPluginHandoff(win) }
	}
	access.ImportChecking = planning
	return access
}

// dataLocationEditable reports whether this run may record a data location.
// WHALEISLE_USER_DATA and isolated mode outrank the record, so writing one
// there would be ignored on the next launch and would edit the installed
// application's record.
func (s *mainState) dataLocationEditable() bool {
	return strings.TrimSpace(os.Getenv(paths.EnvUserData)) == "" && !isolatedDesktopRun()
}

// dataLocationOffers is the pair of import sources the data-location block
// offers: the shell's own directory, the one this profile replaced, and any
// pending plugin handoff recorded by a previous quick copy.
type dataLocationOffers struct {
	legacy, previous     importer.FirstRunPlan
	legacyOK, previousOK bool
	pendingPlugins       importer.PendingPluginHandoff
	pendingPluginsOK     bool
}

// dataLocationOfferScan is the single-flight guard for the pass that plans
// both offers. request retires a pass whose sources changed while it ran, so
// one walk at a time still cannot republish what it started from.
type dataLocationOfferScan struct {
	running bool
	request uint64
}

func planImportSources(dest, previousSource, legacySource string) dataLocationOffers {
	var offers dataLocationOffers
	if legacySource != "" {
		offers.legacy, offers.legacyOK = importer.FirstRunOffer(dest, legacySource)
	}
	// The location this profile replaced is offered the same way, so a change
	// never strands the sessions it left behind.
	if previousSource != "" && importer.HasLegacyData(previousSource) {
		plan := importer.PlanFirstRun(dest, previousSource)
		if plan.Source != "" && plan.Dest != "" {
			offers.previous, offers.previousOK = plan, true
		}
	}
	if dest != "" {
		offers.pendingPlugins, offers.pendingPluginsOK = importer.ReadPendingPluginHandoff(dest)
	}
	return offers
}

// dataLocationImportOffers answers with the offers planned so far and starts
// the pass that plans the rest. Planning walks the legacy profile, which holds
// thousands of sessions, so it may not run inside the frame that draws the
// settings page: the page paints with a placeholder and the offer arrives as a
// row once its data exists.
func (s *mainState) dataLocationImportOffers(win *mygo.Window) (dataLocationOffers, bool) {
	s.mu.Lock()
	if s.legacyImportKnown {
		offers := dataLocationOffers{
			legacy: s.legacyImport, legacyOK: s.legacyImportOK,
			previous: s.previousImport, previousOK: s.previousImportOK,
			pendingPlugins: s.pendingPluginHandoff, pendingPluginsOK: s.pendingPluginHandoffOK,
		}
		s.mu.Unlock()
		return offers, false
	}
	start := !s.dataLocationOfferScan.running
	id := s.dataLocationOfferScan.request
	if start {
		s.dataLocationOfferScan.running = true
		s.dataLocationOfferScan.request++
		id = s.dataLocationOfferScan.request
	}
	s.mu.Unlock()
	if start {
		go s.planDataLocationOffersInBackground(win, id)
	}
	return dataLocationOffers{}, true
}

func (s *mainState) planDataLocationOffersInBackground(win *mygo.Window, id uint64) {
	offers := planImportSources(paths.UserDataDir(), paths.PreviousDataDir(), importer.ElectronUserDataDir())
	s.mu.Lock()
	stale := s.dataLocationOfferScan.request != id
	s.dataLocationOfferScan.running = false
	if !stale {
		s.legacyImport, s.legacyImportOK = offers.legacy, offers.legacyOK
		s.previousImport, s.previousImportOK = offers.previous, offers.previousOK
		s.pendingPluginHandoff, s.pendingPluginHandoffOK = offers.pendingPlugins, offers.pendingPluginsOK
		s.legacyImportKnown, s.previousImportKnown = true, true
	}
	s.mu.Unlock()
	if stale || win == nil {
		return
	}
	if !win.IsDestroyed() {
		win.Invalidate()
	}
}

// invalidateLegacyImport drops the planned offers after the directories they
// were built from changed. A pass already walking the old sources is retired
// with them, so it cannot republish what it started from.
func (s *mainState) invalidateLegacyImport() {
	s.mu.Lock()
	s.legacyImportKnown, s.legacyImport, s.legacyImportOK = false, importer.FirstRunPlan{}, false
	s.previousImportKnown, s.previousImport, s.previousImportOK = false, importer.FirstRunPlan{}, false
	s.pendingPluginHandoff, s.pendingPluginHandoffOK = importer.PendingPluginHandoff{}, false
	s.dataLocationOfferScan.request++
	s.mu.Unlock()
}

// openImportPluginsHandoff navigates to Launcher Data Import on the Plugins
// tab and starts scanning the migrated legacy dsh-home directory.
func (s *mainState) openImportPluginsHandoff(win *mygo.Window, sourceDshHome string) {
	s.mu.Lock()
	s.launcherImportCategory = "plugins"
	s.mu.Unlock()
	s.navigateMainRoute(routeImport)
	s.rescanImportCatalog(win, sourceDshHome)
}

// dismissPluginHandoff clears the pending plugin handoff record from
// first-run-import.json and refreshes the Settings data-location block.
func (s *mainState) dismissPluginHandoff(win *mygo.Window) {
	if err := importer.ClearPendingPluginHandoff(paths.UserDataDir()); err != nil {
		log.Printf("data location: clearing pending plugin handoff: %v", err)
	}
	s.invalidateLegacyImport()
	if win != nil && !win.IsDestroyed() {
		win.Invalidate()
	}
}

func formatPendingPluginNotice(h importer.PendingPluginHandoff) string {
	switch {
	case h.Reinstallable > 0 && h.Manual > 0:
		return fmt.Sprintf(i18n.T(i18n.KeyDataLocationPluginHandoffNoticeBoth), h.Reinstallable, h.Manual)
	case h.Reinstallable > 0:
		return fmt.Sprintf(i18n.T(i18n.KeyDataLocationPluginHandoffNoticeReinstall), h.Reinstallable)
	case h.Manual > 0:
		return fmt.Sprintf(i18n.T(i18n.KeyDataLocationPluginHandoffNoticeManual), h.Manual)
	default:
		return ""
	}
}

func formatFirstRunImportSummary(result importer.FirstRunResult) string {
	switch {
	case result.OmittedReinstallablePlugins > 0 && result.OmittedManualPlugins > 0:
		return fmt.Sprintf(i18n.T(i18n.KeyDataLocationImportSummaryWithPluginsBoth),
			result.Copied, result.Skipped, result.Failed,
			result.OmittedReinstallablePlugins, result.OmittedManualPlugins)
	case result.OmittedReinstallablePlugins > 0:
		return fmt.Sprintf(i18n.T(i18n.KeyDataLocationImportSummaryWithPluginsReinstall),
			result.Copied, result.Skipped, result.Failed,
			result.OmittedReinstallablePlugins)
	case result.OmittedManualPlugins > 0:
		return fmt.Sprintf(i18n.T(i18n.KeyDataLocationImportSummaryWithPluginsManual),
			result.Copied, result.Skipped, result.Failed,
			result.OmittedManualPlugins)
	default:
		return fmt.Sprintf(i18n.T(i18n.KeyDataLocationImportSummary), result.Copied, result.Skipped, result.Failed)
	}
}

func (s *mainState) setDataLocationOutcome(errText, action string) {
	s.mu.Lock()
	if errText != s.dataLocationErr || action != s.dataLocationAction {
		s.dataLocationErr, s.dataLocationAction = errText, action
	}
	s.mu.Unlock()
}

// dataLocationMessage maps a refusal to the sentence the settings row shows.
// Every sentence carries its own %s slots, so a path reads as part of the
// sentence instead of being glued on after a full stop.
func dataLocationMessage(err error) string {
	var problem *paths.DataLocationError
	if !errors.As(err, &problem) {
		log.Printf("data location: %v", err)
		return i18n.T(i18n.KeyDataLocationRefusedGeneric)
	}
	// The raw cause of a refusal (an OS error, a probe file name) is for the
	// log; the row shows the reason and the paths a person can act on.
	if problem.Other != "" {
		log.Printf("data location: %q refused (%s): %s", problem.Path, problem.Problem, problem.Other)
	}
	switch problem.Problem {
	case paths.DataLocationEmpty:
		return i18n.T(i18n.KeyDataLocationRefusedEmpty)
	case paths.DataLocationRelative:
		return fmt.Sprintf(i18n.T(i18n.KeyDataLocationRefusedRelative), problem.Path)
	case paths.DataLocationInvalid:
		return fmt.Sprintf(i18n.T(i18n.KeyDataLocationRefusedInvalid), problem.Path)
	case paths.DataLocationNotDirectory:
		return fmt.Sprintf(i18n.T(i18n.KeyDataLocationRefusedNotDir), problem.Path)
	case paths.DataLocationNotWritable:
		return fmt.Sprintf(i18n.T(i18n.KeyDataLocationRefusedNotWritable), problem.Path)
	case paths.DataLocationRemoteVolume:
		return fmt.Sprintf(i18n.T(i18n.KeyDataLocationRefusedRemote), problem.Path)
	case paths.DataLocationNested:
		return fmt.Sprintf(i18n.T(i18n.KeyDataLocationRefusedNested), problem.Path, problem.Other)
	case paths.DataLocationInsideInstall:
		return fmt.Sprintf(i18n.T(i18n.KeyDataLocationRefusedInstall), problem.Path, problem.Other)
	case paths.DataLocationContainsRecord:
		return fmt.Sprintf(i18n.T(i18n.KeyDataLocationRefusedRecord), problem.Path)
	}
	return i18n.T(i18n.KeyDataLocationRefusedGeneric)
}

// refuseDataLocationEdit reports whether this run may record a location at all
// and explains why not; every write below goes through it.
func (s *mainState) refuseDataLocationEdit(win *mygo.Window) bool {
	if s.dataLocationEditable() {
		return false
	}
	s.setDataLocationOutcome(i18n.T(i18n.KeyDataLocationReadOnly), "")
	return true
}

// chooseDataLocation asks for a directory with the native picker, refuses an
// unusable choice with the reason, and otherwise applies it.
func (s *mainState) chooseDataLocation(win *mygo.Window, sup *harness.Supervisor) {
	if s.refuseDataLocationEdit(win) {
		return
	}
	current := paths.UserDataDir()
	picked, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
		Parent:      win,
		Title:       i18n.T(i18n.KeyDataLocationTitle),
		DefaultPath: current,
		Directory:   true,
	})
	if err != nil || len(picked) == 0 {
		return
	}
	chosen := strings.TrimSpace(picked[0])
	if err := paths.ValidateDataLocationChoice(chosen, current, installDir()); err != nil {
		s.setDataLocationOutcome(dataLocationMessage(err), "")
		return
	}
	s.applyDataLocation(win, sup, chosen, false)
}

// validateResetDataLocation checks that def is a safe target when resetting to
// the default data directory. When the process has already fallen back to the
// default because of a broken or unusable data-location record, current equals
// def; clearing current skips only the DataLocationNested check so the user can
// clear the bad record while still verifying that def is local, writable, and
// outside the install directory.
func validateResetDataLocation(def, install string) error {
	current := paths.UserDataDir()
	if _, hasIssue := paths.CachedDataLocationIssue(); hasIssue {
		current = ""
	}
	return paths.ValidateDataLocationChoice(def, current, install)
}

// resetDataLocation returns to this build's default directory through the same
// protected path: the record is cleared only after the task confirmation.
func (s *mainState) resetDataLocation(win *mygo.Window, sup *harness.Supervisor) {
	if s.refuseDataLocationEdit(win) {
		return
	}
	def := paths.DefaultUserDataDir()
	if err := validateResetDataLocation(def, installDir()); err != nil {
		s.setDataLocationOutcome(dataLocationMessage(err), "")
		return
	}
	s.applyDataLocation(win, sup, def, true)
}

// applyDataLocation records dir and relaunches. The record is written inside
// the task-protected commit, so a running task blocks the change exactly as it
// blocks a restart, and nothing is written when the user declines. restore
// clears the record instead, which returns the next launch to the default.
func (s *mainState) applyDataLocation(win *mygo.Window, sup *harness.Supervisor, dir string, restore bool) {
	if s.refuseDataLocationEdit(win) {
		return
	}
	s.mu.Lock()
	blocked := s.taskRestartPending || s.quitting || s.importBusyLocked()
	if blocked {
		s.mu.Unlock()
		s.setDataLocationOutcome(i18n.T(i18n.KeyDataLocationBusy), "")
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
		if !restore {
			// Name both directories before the restart: the new one starts
			// empty, and the old one is not carried over or deleted.
			if !s.askConfirmBlocking(confirmAskRequest{
				Owner:        win,
				Title:        i18n.T(i18n.KeyDataLocationTitle),
				Body:         fmt.Sprintf(i18n.T(i18n.KeyDataLocationConfirmBody), paths.UserDataDir(), dir),
				ConfirmLabel: i18n.T(i18n.KeyDataLocationConfirmAction),
				CancelLabel:  i18n.T(i18n.KeyCmdCancel),
				Danger:       true,
			}) {
				return
			}
		}
		if !s.saveResumeBeforeClose(win) {
			return
		}
		did := s.withTaskProtection(win, sup, "restart", func() error {
			s.mu.Lock()
			changed := s.importBusyLocked() || s.quitting || s.sup != sup
			s.mu.Unlock()
			if changed {
				return localized(i18n.T(i18n.KeyCmdRuntimeChangedRetryRestart))
			}
			if restore {
				if err := paths.ClearRecordedDataDir(); err != nil {
					log.Printf("data location: clearing the record: %v", err)
					return localized(i18n.T(i18n.KeyDataLocationWriteFailed))
				}
			} else {
				// RecordDataDir creates the directory as well: the record must
				// never name a directory that is not there, because the next
				// launch would fall back to the default instead of opening it.
				if err := paths.RecordDataDir(dir, paths.UserDataDir()); err != nil {
					log.Printf("data location: recording %q: %v", dir, err)
					return localized(i18n.T(i18n.KeyDataLocationWriteFailed))
				}
			}
			s.mu.Lock()
			s.relaunchPending = true
			s.dataLocationErr = ""
			s.dataLocationAction = i18n.T(i18n.KeyDataLocationApplying)
			s.mu.Unlock()
			s.finalizeQuit(sup)
			return nil
		})
		if did {
			s.quitAfterCleanup()
			return
		}
		s.setDataLocationOutcome("", "")
	}()
}

// openDataLocation reveals the directory in the file manager. The directory is
// created first so a fresh profile opens instead of failing.
func (s *mainState) openDataLocation(dir string) {
	if strings.TrimSpace(dir) == "" {
		return
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		log.Printf("data location: creating %q to open it: %v", dir, err)
		s.setDataLocationOutcome(i18n.T(i18n.KeyDataLocationOpenFailed), "")
		return
	}
	if err := desktopcomponents.OpenInFileManager(dir); err != nil {
		log.Printf("data location: opening %q: %v", dir, err)
		s.setDataLocationOutcome(i18n.T(i18n.KeyDataLocationOpenFailed), "")
		return
	}
	s.setDataLocationOutcome("", "")
}

// legacyImportTestHooks overrides side-effecting steps of importLegacyData in
// unit tests; in production s.legacyImportHooks is always nil.
type legacyImportTestHooks struct {
	protectTaskAction func(context.Context, *mygo.Window, *harness.Supervisor, string, func() error) (bool, error)
	flushConfig       func() error
	closeResources    func() error
	stopSupervisor    func(*harness.Supervisor) bool
	runFirstRun       func(context.Context, importer.FirstRunPlan) (importer.FirstRunResult, error)
}

func (s *mainState) importBusyLocked() bool {
	return s.launcherImportBusy || s.dataLocationImporting
}

func (s *mainState) beginImportTransactionLocked() (chan struct{}, bool) {
	if s.quitting {
		return nil, false
	}
	done := make(chan struct{})
	s.importTxDone = done
	return done, true
}

func (s *mainState) finishImportTransaction(done chan struct{}) {
	if done == nil {
		return
	}
	s.mu.Lock()
	if s.importTxDone == done {
		s.importTxDone = nil
	}
	s.mu.Unlock()
	close(done)
}

// importLegacyData copies the original Whale Isle profile into this data
// directory through the same migration a first run uses. Nothing is moved or
// deleted, and an existing file is kept.
func (s *mainState) importLegacyData(win *mygo.Window, plan importer.FirstRunPlan) {
	marketBusy := s.marketCoordinator().IsBusy()
	startBusy := s.launcherController().StartBusy()
	s.mu.Lock()
	busy := s.importBusyLocked() || s.taskRestartPending || s.quitting || startBusy || marketBusy
	if busy {
		s.mu.Unlock()
		s.setDataLocationOutcome(i18n.T(i18n.KeyDataLocationBusy), "")
		return
	}
	s.dataLocationImporting = true
	s.launcherImportBusy = true
	sup := s.sup
	confirmFn := s.confirmDataLocation
	hooks := s.legacyImportHooks
	s.mu.Unlock()
	s.cancelImportCatalogScan()
	if confirmFn == nil {
		confirmFn = s.askConfirmBlocking
	}
	protectFn := s.protectTaskAction
	flushFn := s.flushPendingConfigWrites
	closeResFn := s.closeTaskProtectedResources
	stopSupFn := func(sup *harness.Supervisor) bool {
		if sup == nil {
			return false
		}
		wasRunning := sup.Status().State != harness.Stopped
		sup.Stop()
		return wasRunning
	}
	runFirstRunFn := importer.RunFirstRun
	if hooks != nil {
		if hooks.protectTaskAction != nil {
			protectFn = hooks.protectTaskAction
		}
		if hooks.flushConfig != nil {
			flushFn = hooks.flushConfig
		}
		if hooks.closeResources != nil {
			closeResFn = hooks.closeResources
		}
		if hooks.stopSupervisor != nil {
			stopSupFn = hooks.stopSupervisor
		}
		if hooks.runFirstRun != nil {
			runFirstRunFn = hooks.runFirstRun
		}
	}
	go func() {
		defer func() {
			s.mu.Lock()
			s.dataLocationImporting = false
			s.launcherImportBusy = false
			s.mu.Unlock()
			if win != nil {
				win.Update(func() {})
			}
		}()
		confirmCtx := s.lifecycleContext()
		if !confirmFn(confirmAskRequest{
			Context:      confirmCtx,
			Owner:        win,
			Title:        i18n.T(i18n.KeyFirstRunImportTitle),
			Body:         fmt.Sprintf(i18n.T(i18n.KeyFirstRunImportBody), plan.Source, plan.Dest),
			ConfirmLabel: i18n.T(i18n.KeyFirstRunImportAccept),
			CancelLabel:  i18n.T(i18n.KeyFirstRunImportSkip),
		}) {
			return
		}
		s.mu.Lock()
		quitting := s.quitting
		s.mu.Unlock()
		if quitting {
			return
		}
		// Keep the protected stop and directory replacement transaction
		// independent of s.lifecycleContext() so a concurrent quit cannot
		// cancel RunFirstRun mid-journal.
		importCtx := context.Background()
		var result importer.FirstRunResult
		var runErr error
		kernelStopped := false
		did, protectErr := protectFn(importCtx, win, sup, "stop", func() error {
			if err := importCtx.Err(); err != nil {
				return err
			}
			curStartBusy := s.launcherController().StartBusy()
			s.mu.Lock()
			changed := s.sup != sup || s.quitting || curStartBusy
			var txDone chan struct{}
			if !changed {
				var ok bool
				txDone, ok = s.beginImportTransactionLocked()
				if !ok {
					changed = true
				}
			}
			s.mu.Unlock()
			if changed {
				return localized(i18n.T(i18n.KeyCmdTheRuntimeChangedConfirmTheImportAgain))
			}
			defer s.finishImportTransaction(txDone)
			if err := flushFn(); err != nil {
				log.Println("config flush before legacy import:", err)
			}
			if err := closeResFn(); err != nil {
				return err
			}
			if sup != nil {
				kernelStopped = stopSupFn(sup)
			}
			s.launcherController().SetStartError(false, false, "")
			s.setDataLocationOutcome("", i18n.T(i18n.KeyDataLocationImportRunning))
			if win != nil {
				win.Update(func() {})
			}
			result, runErr = runFirstRunFn(importCtx, plan)
			// The protected stop committed even if RunFirstRun returned an error.
			// Keep the import result separate from task-protection admission.
			return nil
		})
		if !did || protectErr != nil {
			if errors.Is(protectErr, taskcontrol.ErrCancelled) || errors.Is(protectErr, context.Canceled) || (!did && protectErr == nil) {
				return
			}
			log.Printf("legacy import: task protection failed: %v", protectErr)
			var shown *localizedError
			if errors.As(protectErr, &shown) && shown != nil {
				s.setDataLocationOutcome(shown.message, "")
			} else {
				s.setDataLocationOutcome(i18n.T(i18n.KeyDataLocationImportFailed), "")
			}
			return
		}
		for _, line := range result.Journal {
			log.Println("legacy import:", line)
		}
		// The destination changed, so the planned copy is stale.
		s.invalidateLegacyImport()
		if runErr != nil {
			log.Printf("legacy import: %v", runErr)
			errMsg := i18n.T(i18n.KeyDataLocationImportFailed)
			if kernelStopped {
				errMsg += i18n.T(i18n.KeyCmdTheRuntimeRemainsStoppedStartItManuall)
			}
			s.setDataLocationOutcome(errMsg, "")
			return
		}
		summary := formatFirstRunImportSummary(result)
		if kernelStopped {
			summary += i18n.T(i18n.KeyCmdTheRuntimeRemainsStoppedStartItManuall)
		}
		s.setDataLocationOutcome("", summary)
	}()
}
