package updater

import (
	"context"
	"errors"
	"strings"

	"whaleisle/internal/desktop/update"
	"whaleisle/internal/state"
	"whaleisle/internal/ui/i18n"
)

type catalogFetchOutcome uint8

const (
	catalogFetchNone catalogFetchOutcome = iota
	catalogFetchSucceeded
	catalogFetchFailed
)

type pausedTransferSnapshot struct {
	Active          update.NativeRelease
	Staging         string
	Received, Total int64
	Selected        string
	RequireRuntime  bool
	ExplicitVersion bool
	Route           string
	Status          string
}

func restorePausedSnapshot(r *ReleaseState, snap *pausedTransferSnapshot) {
	if snap == nil {
		return
	}
	r.Active = snap.Active
	r.Staging = snap.Staging
	r.Received = snap.Received
	r.Total = snap.Total
	r.Selected = snap.Selected
	r.RequireRuntime = snap.RequireRuntime
	r.ExplicitVersion = snap.ExplicitVersion
	r.Route = snap.Route
	r.Paused = true
	r.Phase = "paused"
}

// completeDownload commits one complete outcome before making the download idle.
// diskMu keeps other persistence calls from replacing the committed record with
// an older progress snapshot between the disk write and its publication. The
// UI mutex remains unlocked during I/O, so cancellation can still be accepted.
func (c *Center) completeDownload(userDataDir, buildVersion, route string, rows []update.NativeRelease, selected update.NativeRelease, staged update.ApplyResult, downloadErr error) update.JournalState {
	return c.completeDownloadResult(userDataDir, buildVersion, route, rows, 0, catalogFetchNone, nil, false, nil, selected, staged, downloadErr)
}

func (c *Center) completeDownloadResult(userDataDir, buildVersion, route string, rows []update.NativeRelease, routeGen uint64, fetchOutcome catalogFetchOutcome, fetchFault *state.Fault, unpinned bool, prevPaused *pausedTransferSnapshot, selected update.NativeRelease, staged update.ApplyResult, downloadErr error) update.JournalState {
	rolledBackPaused := prevPaused != nil && selected.Tag == ""
	isSuperseded := func(state ReleaseState) bool {
		if errors.Is(downloadErr, errRouteSuperseded) {
			return true
		}
		return unpinned && selected.Tag == "" && state.RouteGeneration != routeGen
	}
	finishSupersededLocked := func() {
		c.releases.Busy, c.releases.Cancel = false, nil
		c.releases.PauseRequested, c.releases.CancelRequested = false, false
		if rolledBackPaused {
			restorePausedSnapshot(&c.releases, prevPaused)
			c.releases.Status = prevPaused.Status
		} else if !hasPinnedTransfer(c.releases) && !c.releases.Refreshing {
			c.releases.Status = ""
			c.releases.Phase = settledNativeReleasePhaseWithRuntime(c.releases, buildVersion, c.catalogRequireRuntimeLocked())
		}
	}

	c.diskMu.Lock()
	defer c.diskMu.Unlock()
	for {
		c.mu.Lock()
		before := c.releases
		if isSuperseded(before) {
			finishSupersededLocked()
			c.mu.Unlock()
			return update.JournalState{}
		}
		c.mu.Unlock()

		next, journal := completedDownload(before, buildVersion, route, rows, routeGen, fetchOutcome, prevPaused, selected, staged, downloadErr)
		if !rolledBackPaused {
			if before.CancelRequested && before.Staging != "" {
				if err := DiscardNativePartial(userDataDir, before.Staging); err != nil {
					next.Err, next.Phase = updaterFaultText("download.discardPartial", err), "error"
				}
			}
			if err := writeNativeUpdateRecord(userDataDir, nativeUpdateRecord(next)); err != nil {
				// Keep the verified bytes available for a later resume, but never
				// advertise an installer whose recovery identity was not committed.
				next.Staged, next.StagedTag, next.StagedTitle = update.ApplyResult{}, "", ""
				next.Paused = next.Active.Tag != ""
				next.Phase = "error"
				next.Status = i18n.T(i18n.KeyCmdInstallationPreparationFailedTheCurren)
				next.Err = lifecycleText("保存更新状态失败：", "Could not save update state: ") + updaterFaultText("download.persist", err)
				journal = update.JournalState{Phase: update.JournalPhaseError, FailedOperation: "download", Message: next.Err}
			}
		}

		c.mu.Lock()
		if isSuperseded(c.releases) {
			finishSupersededLocked()
			c.mu.Unlock()
			return update.JournalState{}
		}
		if c.releases.CancelRequested != before.CancelRequested || c.releases.PauseRequested != before.PauseRequested {
			// A cancellation accepted during the write owns the outcome. Commit
			// it before exposing idle; these request flags only move toward true.
			c.mu.Unlock()
			continue
		}
		r := &c.releases
		// Publish only the fields owned by this download. Modal lifecycle,
		// background work and preferences may have changed while disk I/O ran.
		if fetchOutcome != catalogFetchNone && r.RouteGeneration == routeGen {
			switch fetchOutcome {
			case catalogFetchSucceeded:
				r.Initialized = true
				r.Route = route
				r.Rows = append([]update.NativeRelease(nil), rows...)
				r.CatalogRoute = route
				r.CatalogRouteGeneration = routeGen
				r.RouteRefreshPending = false
				r.CatalogFault = nil
				r.CatalogLookupFailed = false
				r.CatalogRetry = false
			case catalogFetchFailed:
				r.CatalogFault = fetchFault
				r.CatalogLookupFailed = true
				r.CatalogRetry = true
			}
		}
		r.Active, r.Staging = next.Active, next.Staging
		r.Staged, r.StagedTag, r.StagedTitle = next.Staged, next.StagedTag, next.StagedTitle
		r.Received, r.Total = next.Received, next.Total
		r.Err, r.Status, r.Phase, r.Paused = next.Err, next.Status, next.Phase, next.Paused
		if rolledBackPaused {
			r.Selected = next.Selected
			r.RequireRuntime = next.RequireRuntime
			r.ExplicitVersion = next.ExplicitVersion
			r.Route = next.Route
		}
		if fetchOutcome == catalogFetchFailed && r.RouteGeneration == routeGen && r.Err == "" && !r.Paused && r.Staged.Path == "" {
			r.Phase = "error"
		}
		r.Busy, r.Cancel = false, nil
		r.PauseRequested, r.CancelRequested = false, false
		c.mu.Unlock()
		return journal
	}
}

func completedDownload(r ReleaseState, buildVersion, route string, rows []update.NativeRelease, routeGen uint64, fetchOutcome catalogFetchOutcome, prevPaused *pausedTransferSnapshot, selected update.NativeRelease, staged update.ApplyResult, err error) (ReleaseState, update.JournalState) {
	if fetchOutcome == catalogFetchSucceeded && r.RouteGeneration == routeGen {
		r.Rows, r.CatalogRoute, r.CatalogRouteGeneration = rows, route, routeGen
	}
	rolledBackPaused := prevPaused != nil && selected.Tag == ""
	journal := update.JournalState{Phase: update.JournalPhaseDownloaded, Version: selected.Version}
	if r.CancelRequested || r.PauseRequested {
		err = context.Canceled
	}
	if err != nil {
		msg := updaterFaultText("download.complete", err)
		r.Err = msg
		r.Status = i18n.T(i18n.KeyCmdInstallationPreparationFailedTheCurren)
		if errors.Is(err, context.Canceled) {
			if r.PauseRequested {
				r.Paused = true
				r.Status = lifecycleText("下载已暂停，可继续。", "Download paused. You can resume it.")
			} else {
				r.Status = i18n.T(i18n.KeyCmdDownloadCancelledTheCurrentInstallatio)
			}
			r.Err = ""
			journal = update.JournalState{}
		} else {
			if selected.Tag != "" {
				r.Paused = true
			}
			journal = update.JournalState{Phase: update.JournalPhaseError, FailedOperation: "download", Message: msg}
		}
	} else {
		r.Staged, r.StagedTag, r.StagedTitle = staged, selected.Tag, nativeStagedTitle(selected)
		r.Status = i18n.T(i18n.KeyCmdInstallerDownloadedAndVerifiedChooseIn)
		if selected.Platform == "darwin" {
			r.Status = i18n.T(i18n.KeyCmdDiskImageDownloadedAndVerifiedChooseOp)
		}
		if selected.IsDelta() && !staged.UsedRange && staged.CopiedBlocks == 0 {
			r.Status += i18n.T(i18n.KeyCmdTheSourceDidNotSupportRangesTheComple)
		}
		if strings.Contains(staged.Message, "native base cache unavailable:") {
			r.Status += i18n.T(i18n.KeyCmdTheInstallerIsRetainedButCachingItFor)
		}
		r.Err = ""
	}
	if rolledBackPaused {
		restorePausedSnapshot(&r, prevPaused)
	} else if r.CancelRequested {
		r.Active, r.Staged = update.NativeRelease{}, update.ApplyResult{}
		r.Paused, r.Staging = false, ""
		r.Received, r.Total = 0, 0
		r.StagedTag, r.StagedTitle, r.Err = "", "", ""
	}
	if !r.Installing && !r.Paused && r.Staged.Path == "" {
		r.Active = update.NativeRelease{}
		r.Staging = ""
		r.Received, r.Total = 0, 0
	}
	r.Phase = settledNativeReleasePhase(r, buildVersion)
	return r, journal
}
