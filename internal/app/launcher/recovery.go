package launcherctl

import (
	"os"
	"strings"

	"whaleisle/internal/config"
	"whaleisle/internal/harness"
	"whaleisle/internal/startuprec"
	"whaleisle/internal/store/storelocale"
	"whaleisle/internal/ui/i18n"
)

// RecoveryState tracks persistent cold-start recovery state and deduplicated status writes.
type RecoveryState struct {
	Store              *startuprec.Store
	LoadError          string
	SaveError          string
	RecordedGeneration int
	RecordedState      harness.State
	Recorded           bool
}

// OpenStartupRecovery opens startup recovery state and reconciles plugin recovery against buildVersion.
func (c *Controller) OpenStartupRecovery(dir string, cfg *config.Store, buildVersion string) {
	c.OpenStartupRecoveryInRoot(dir, nil, cfg, buildVersion)
}

// OpenStartupRecoveryInRoot opens startup recovery state strictly inside root when provided.
func (c *Controller) OpenStartupRecoveryInRoot(dir string, root *os.Root, cfg *config.Store, buildVersion string) {
	var (
		store *startuprec.Store
		err   error
	)
	if root != nil {
		store, err = startuprec.OpenInRoot(dir, root)
	} else {
		store, err = startuprec.Open(dir)
	}
	if err == nil && cfg != nil {
		err = cfg.ReconcilePluginRecovery(buildVersion)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.recovery.Store = store
	if err != nil {
		c.recovery.LoadError = launcherFaultText("recovery.open", err)
	}
}

// ColdStartupAllowed returns whether cold auto-start should proceed without user intervention.
func (c *Controller) ColdStartupAllowed(cfg config.Config, importReady bool) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	r := &c.recovery
	failed := r.LoadError != "" || r.Store == nil
	if r.Store != nil {
		failed = failed || r.Store.Last().Failed()
	}
	if failed || cfg.SkipUserPlugins {
		c.startFailed = failed
		c.startErr = i18n.T(i18n.KeyCmdThePreviousStartDidNotFullyRecoverAut)
		if r.LoadError != "" {
			c.startErr = r.LoadError + "\n" + i18n.T(i18n.KeyCmdTheRecoveryFileWasPreservedRepairItAn)
		}
		if cfg.SkipUserPlugins {
			c.note = i18n.T(i18n.KeyCmdSkipUserPluginsRecoveryIsSavedStartIn)
			// The skip is the whole reason here: the recovery sentence would
			// claim a failure that did not happen.
			if !failed {
				c.startErr = c.note
			}
		}
	}
	return startuprec.ShouldAutoStart(cfg.AutoStartDesktop, importReady, failed, cfg.SkipUserPlugins)
}

// RecordStartupStatus persists the settled boot status for the current supervisor
// generation once. Disk I/O executes with c.mu unlocked under recoveryDiskMu.
func (c *Controller) RecordStartupStatus(st harness.Status, logs []string, buildVersion string) bool {
	if st.State != harness.Ready && st.State != harness.Failed {
		c.mu.Lock()
		failed := c.recovery.LoadError != "" || c.recovery.SaveError != ""
		c.mu.Unlock()
		return failed
	}

	c.recoveryDiskMu.Lock()
	defer c.recoveryDiskMu.Unlock()

	c.mu.Lock()
	r := &c.recovery
	if r.Recorded && r.RecordedGeneration == st.Generation && r.RecordedState == st.State {
		failed := r.LoadError != "" || r.SaveError != ""
		c.mu.Unlock()
		return failed
	}
	r.Recorded = true
	r.RecordedGeneration = st.Generation
	r.RecordedState = st.State
	store := r.Store
	c.mu.Unlock()

	reason := ""
	if st.Err != nil {
		reason = startuprec.ErrorReason(st.Err)
	}
	fullReady := st.State == harness.Ready && !st.Recovery
	if st.Recovery && reason == "" {
		reason = i18n.T(i18n.KeyCmdRecoveryModeIsReadyUserPluginsRemainS)
	}
	var err error
	if store == nil {
		err = storelocale.Authored(i18n.T(i18n.KeyCmdStartupRecoveryUnavailable))
	} else {
		err = store.Record(fullReady, reason, logs, buildVersion)
	}

	c.mu.Lock()
	r.SaveError = ""
	if err != nil {
		r.SaveError = launcherFaultText("recovery.record", err)
		c.note = i18n.T(i18n.KeyCmdCouldNotSaveStartupOutcome) + r.SaveError
	}
	if st.Recovery {
		c.note = i18n.T(i18n.KeyCmdRecoveryModeIsReadyUserPluginsAreStil)
	}
	failed := r.LoadError != "" || r.SaveError != ""
	c.mu.Unlock()
	return failed
}

// RecoveryStore returns the active startup recovery store handle, if opened.
func (c *Controller) RecoveryStore() *startuprec.Store {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.recovery.Store
}

// ResetRecoveryRecording resets recorded-once status before starting a fresh supervisor.
func (c *Controller) ResetRecoveryRecording() {
	if c == nil {
		return
	}
	c.mu.Lock()
	c.recovery.Recorded = false
	c.mu.Unlock()
}

// RedactRecoveryReason strips sensitive strings from startup failure reasons.
func RedactRecoveryReason(reason string) string {
	return startuprec.RedactLine(strings.TrimSpace(reason))
}
