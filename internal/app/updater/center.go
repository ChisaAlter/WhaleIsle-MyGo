package updater

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"whaleisle/internal/desktop/update"
	"whaleisle/internal/errcopy"
	"whaleisle/internal/paths"
	"whaleisle/internal/startuprec"
	"whaleisle/internal/state"
	"whaleisle/internal/ui/i18n"
)

func updaterFaultText(scope string, err error) string {
	if err == nil {
		return ""
	}
	log.Printf("[updater] %s: %v", scope, err)
	return state.FaultOf(err).SentenceText()
}

func localizedIncompatibility(kind update.IncompatibilityKind) string {
	if code := kind.ErrCopyCode(); code != "" {
		return errcopy.SentenceFor(code, "")
	}
	return ""
}

func trimVersionPrefix(version string) string {
	return strings.TrimPrefix(strings.TrimSpace(version), "v")
}

func displayReleaseErr(r ReleaseState) string {
	errText := strings.TrimSpace(r.Err)
	catalogErr := strings.TrimSpace(r.CatalogFault.SentenceText())
	switch {
	case errText == "":
		return catalogErr
	case catalogErr == "" || errText == catalogErr:
		return errText
	default:
		return errText + "\n" + catalogErr
	}
}

func hasPinnedTransfer(r ReleaseState) bool {
	return r.Busy || r.Installing || r.Paused || r.Staged.Path != "" || r.Active.Tag != ""
}

var errRouteSuperseded = errors.New("route changed before transfer pinned")

func catalogMatchesRouteGeneration(r ReleaseState, activeRoute string) bool {
	if r.CatalogRouteGeneration != r.RouteGeneration {
		return false
	}
	if activeRoute != "" && r.CatalogRoute != "" && r.CatalogRoute != activeRoute {
		return false
	}
	return true
}

func currentCatalogRows(r ReleaseState, activeRoute string) []update.NativeRelease {
	if !catalogMatchesRouteGeneration(r, activeRoute) {
		return nil
	}
	return r.Rows
}

func (c *Center) catalogRequireRuntimeLocked() bool {
	if c.attention.vendorReadySet {
		return !c.attention.vendorReady
	}
	return c.releases.RequireRuntime
}

func (c *Center) validateReleaseFnLocked() func(update.NativeRelease, bool) error {
	if c.validateRelease != nil {
		return c.validateRelease
	}
	return func(r update.NativeRelease, requireRuntime bool) error {
		return r.Validate(runtime.GOOS, runtime.GOARCH, requireRuntime)
	}
}

func prepareCatalogRows(rows []update.NativeRelease, buildVer, cacheDir string, validateFn func(update.NativeRelease, bool) error) []update.NativeRelease {
	rows = update.PrepareNativeReleases(rows, buildVer, cacheDir)
	for i := range rows {
		if rows[i].UnavailableKind != update.IncompatNone {
			log.Printf("[updater] release %s unavailable (%s): %s", rows[i].Tag, rows[i].UnavailableKind.ErrCopyCode(), rows[i].UnavailableReason)
			msg := localizedIncompatibility(rows[i].UnavailableKind)
			if msg == "" {
				msg = localizedIncompatibility(update.IncompatMetadata)
			}
			rows[i].UnavailableReason = msg
			continue
		}
		if rows[i].UnavailableReason != "" {
			log.Printf("[updater] release %s unavailable (%s): %s", rows[i].Tag, update.IncompatMetadata.ErrCopyCode(), rows[i].UnavailableReason)
			rows[i].UnavailableKind = update.IncompatMetadata
			rows[i].UnavailableReason = localizedIncompatibility(update.IncompatMetadata)
			continue
		}
		if verr := validateFn(rows[i], false); verr != nil {
			log.Printf("[updater] release %s validation failed: %v", rows[i].Tag, verr)
			kind := update.IncompatibilityOrDefault(verr, update.IncompatMetadata)
			rows[i].UnavailableKind = kind
			rows[i].UnavailableReason = localizedIncompatibility(kind)
		}
	}
	return rows
}

const (
	backgroundFirstCheck   = time.Minute
	backgroundInterval     = 6 * time.Hour
	backgroundNetworkRetry = 15 * time.Minute
)

// ReleaseState holds the updater's full native release download and staging state.
type ReleaseState struct {
	ModalOwner             WindowRef
	ModalParent            WindowRef
	ModalTemporary         bool
	ModalOff               func()
	ModalOpen              bool
	ReadyNotified          string
	ReadyNotice            NoticeHandle
	ReadyNoticeOff         func()
	Initialized            bool
	AttentionGeneration    uint64
	DesiredRoute           string
	DesiredRouteSet        bool
	RouteGeneration        uint64
	CatalogRouteGeneration uint64
	RouteRefreshPending    bool
	Route                  string
	CatalogRoute           string
	Rows                   []update.NativeRelease
	Selected               string
	Busy                   bool
	Installing             bool
	Refreshing             bool
	Phase                  string
	Cancel                 context.CancelFunc
	RefreshCancel          context.CancelFunc
	RefreshSequence        uint64
	Status                 string
	Err                    string
	CatalogFault           *state.Fault
	CatalogLookupFailed    bool
	CatalogRetry           bool
	Received, Total        int64
	Staged                 update.ApplyResult
	StagedTag              string
	StagedTitle            string
	CenterLoaded           bool
	CenterLoading          bool
	AutoDownload           bool
	Paused                 bool
	PauseRequested         bool
	CancelRequested        bool
	Active                 update.NativeRelease
	Staging                string
	RequireRuntime         bool
	BackgroundCancel       context.CancelFunc
	BackgroundSequence     uint64
	ExplicitVersion        bool
	InstallRequested       bool
}

// AboutSnapshot is a read-only view of updater status for Settings > About.
type AboutSnapshot struct {
	UpdateBusy         bool
	UpdateStatus       string
	UpdatePhase        string
	UpdateVersion      string
	IncompatibleReason string
	UpdatePercent      float64
	ActiveTag          string
	StagedPath         string
	StagedTag          string
	CenterLoaded       bool
	CenterLoading      bool
	AutoDownload       bool
	RequireRuntime     bool
	Checking           bool
	Installing         bool
}

// LauncherSnapshot is a read-only value copy consumed by launcher UI wiring.
type LauncherSnapshot struct {
	NeedsRefresh        bool
	Rows                []update.NativeRelease
	RouteUnavailable    map[string]string
	Busy                bool
	Refreshing          bool
	RefreshSequence     uint64
	CatalogLookupFailed bool
	CatalogRetry        bool
	VendorReady         bool
	Installing          bool
	Status              string
	Err                 string
	Selected            string
	Received, Total     int64
	Phase               string
	Paused              bool
	AutoDownload        bool
	StagedTag           string
	StagedTitle         string
	UpdateAvailable     bool
	UpdateStatus        string
	IncompatibleReason  string
	PendingConfirmation bool
}

// TraySnapshot is a read-only summary for the desktop tray menu.
type TraySnapshot struct {
	UpdateReady bool
	Title       string
}

// FrameSnapshot summarizes updater progress for main-frame badges/status bars.
type FrameSnapshot struct {
	Installing bool
	Phase      string
	Detail     string
	Busy       bool
	Checking   bool
}

// ModalSnapshot describes whether the native update center modal is active.
type ModalSnapshot struct {
	Open  bool
	Owner WindowRef
}

// Center owns native release discovery, paused/resumed downloads, background
// checks, startup update attention, legacy feed checks, and disk persistence.
type Center struct {
	bridge       ShellBridge
	buildVersion string

	diskMu sync.Mutex // Acquired strictly before mu; never inside mu.
	mu     sync.Mutex

	releases        ReleaseState
	checkPending    bool
	progress        *ProgressState
	attention       attentionState
	notifyAt        atomic.Int64
	fallbackRoute   string
	listReleases    func(context.Context, string) ([]update.NativeRelease, error)
	validateRelease func(update.NativeRelease, bool) error

	journal journalBook
}

// NewCenter constructs an updater Center bound to an optional ShellBridge.
func NewCenter(bridge ShellBridge) *Center {
	return &Center{bridge: bridge}
}

// NewCenterForTest constructs an updater Center with explicit build version and route defaults.
func NewCenterForTest(bridge ShellBridge, buildVersion, defaultRoute string) *Center {
	return &Center{
		bridge:        bridge,
		buildVersion:  buildVersion,
		fallbackRoute: defaultRoute,
	}
}

// SetBuildVersion overrides the build version when no ShellBridge provides one.
func (c *Center) SetBuildVersion(version string) {
	c.mu.Lock()
	c.buildVersion = version
	c.mu.Unlock()
}

// SetFallbackRoute overrides the fallback download route when no ShellBridge is bound.
func (c *Center) SetFallbackRoute(route string) {
	c.mu.Lock()
	c.fallbackRoute = route
	c.mu.Unlock()
}

// RestoreReleaseState seeds initial release state (primarily for tests before EnsureLoaded).
func (c *Center) RestoreReleaseState(r ReleaseState) {
	c.mu.Lock()
	c.releases = r
	c.mu.Unlock()
}

// NextVendorReadySeq issues a strictly monotonic sequence token shared between
// asynchronous disk probes and direct SetVendorReady updates.
func (c *Center) NextVendorReadySeq() uint64 {
	if c == nil {
		return 0
	}
	c.mu.Lock()
	c.attention.vendorReadySeq++
	seq := c.attention.vendorReadySeq
	c.mu.Unlock()
	return seq
}

func (c *Center) applyVendorReadyLocked(ready bool, seq uint64, buildVer string) {
	c.attention.vendorReady = ready
	c.attention.vendorReadySet = true
	c.attention.vendorReadyApplied = seq
	if !hasPinnedTransfer(c.releases) {
		c.releases.RequireRuntime = !ready
	}
	if c.releases.Initialized && !hasPinnedTransfer(c.releases) && !c.releases.Refreshing {
		c.releases.Phase = settledNativeReleasePhaseWithRuntime(c.releases, buildVer, c.catalogRequireRuntimeLocked())
	}
}

// SetVendorReady updates whether the bundled DSH vendor runtime is present.
func (c *Center) SetVendorReady(ready bool) {
	buildVer := c.env().BuildVersion
	c.mu.Lock()
	c.attention.vendorReadySeq++
	c.applyVendorReadyLocked(ready, c.attention.vendorReadySeq, buildVer)
	c.mu.Unlock()
}

// SetVendorReadyObservation records a probe observation only if its monotonic
// sequence is newer than all previously applied observations. It returns
// whether the effective readiness state changed.
func (c *Center) SetVendorReadyObservation(ready bool, seq uint64) bool {
	if seq == 0 {
		return false
	}
	buildVer := c.env().BuildVersion
	c.mu.Lock()
	if seq > c.attention.vendorReadySeq {
		c.attention.vendorReadySeq = seq
	}
	changed := false
	if !c.attention.vendorReadySet || seq > c.attention.vendorReadyApplied {
		changed = !c.attention.vendorReadySet || c.attention.vendorReady != ready
		c.applyVendorReadyLocked(ready, seq, buildVer)
	}
	c.mu.Unlock()
	return changed
}

func (c *Center) effectiveRouteLocked(envRoute string) string {
	if c.releases.DesiredRouteSet {
		return c.releases.DesiredRoute
	}
	return envRoute
}

// SetDownloadRoute records a user download route preference change under c.mu,
// cancelling any in-flight refresh for the previous route and invalidating any
// in-flight automatic download or startup attention decision for that route.
func (c *Center) SetDownloadRoute(route string) {
	if c == nil {
		return
	}
	env := c.env()
	buildVer := env.BuildVersion
	c.mu.Lock()
	r := &c.releases
	prevRoute := c.effectiveRouteLocked(env.DownloadRoute)
	changed := prevRoute != route || (r.Initialized && r.Route != route)
	r.DesiredRoute = route
	r.DesiredRouteSet = true
	var refreshCancel, lookupCancel context.CancelFunc
	if changed {
		r.RouteGeneration++
		r.AttentionGeneration++
		r.RouteRefreshPending = true
		c.attention.tracker.Clear()
		if r.Refreshing {
			r.RefreshSequence++
			r.Refreshing = false
			refreshCancel = r.RefreshCancel
			r.RefreshCancel = nil
		}
		if r.Busy && r.Active.Tag == "" && r.Staged.Path == "" && !r.Installing {
			lookupCancel = r.Cancel
		}
		if !hasPinnedTransfer(*r) {
			r.Phase = settledNativeReleasePhaseWithRuntime(*r, buildVer, c.catalogRequireRuntimeLocked())
		}
	}
	c.mu.Unlock()
	if refreshCancel != nil {
		refreshCancel()
	}
	if lookupCancel != nil {
		lookupCancel()
	}
	if changed {
		c.ClearAttentionNotice()
	}
}

// Hold reports whether startup launcher auto-close is currently held by update review.
func (c *Center) Hold() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.attention.hold
}

// SetHold updates whether launcher closing is held for update confirmation/review.
func (c *Center) SetHold(hold bool) {
	c.mu.Lock()
	c.attention.hold = hold
	c.mu.Unlock()
}

// ReleaseSnapshot returns a consistent copy of the current native release state.
func (c *Center) ReleaseSnapshot() ReleaseState {
	c.mu.Lock()
	defer c.mu.Unlock()
	snap := c.releases
	snap.Rows = append([]update.NativeRelease(nil), snap.Rows...)
	return snap
}

// TraySnapshot returns tray-menu readiness summary under lock.
func (c *Center) TraySnapshot() TraySnapshot {
	c.mu.Lock()
	defer c.mu.Unlock()
	tag := c.releases.StagedTag
	title := c.releases.StagedTitle
	if title == "" {
		title = tag
	}
	return TraySnapshot{UpdateReady: tag != "", Title: title}
}

// FrameSnapshot returns a lightweight status summary for frame/header consumers.
func (c *Center) FrameSnapshot() FrameSnapshot {
	env := c.env()
	ver := env.BuildVersion
	c.mu.Lock()
	defer c.mu.Unlock()
	route := c.effectiveRouteLocked(env.DownloadRoute)
	detail := strings.TrimSpace(strings.TrimSpace(c.releases.Status) + " " + displayReleaseErr(c.releases))
	if c.releases.Phase == "incompatible" {
		verdict := update.SummarizeNativeCatalog(currentCatalogRows(c.releases, route), ver, c.catalogRequireRuntimeLocked())
		if verdict.Kind == update.CatalogIncompatible {
			detail = fmt.Sprintf(i18n.T(i18n.KeyCmdMygoUpdateIncompatible), trimVersionPrefix(verdict.LatestPublished.Version), localizedIncompatibility(verdict.IncompatibleKind))
		}
	}
	return FrameSnapshot{
		Installing: c.releases.Installing,
		Phase:      c.releases.Phase,
		Detail:     detail,
		Busy:       c.releases.Busy || c.releases.Refreshing || c.checkPending,
		Checking:   c.checkPending,
	}
}

// ModalSnapshot returns the current modal open state and owning window.
func (c *Center) ModalSnapshot() ModalSnapshot {
	c.mu.Lock()
	defer c.mu.Unlock()
	return ModalSnapshot{Open: c.releases.ModalOpen, Owner: c.releases.ModalOwner}
}

// SetCatalogStatus updates catalog display status/error fields (used for testing).
func (c *Center) SetCatalogStatus(status, errMsg string) {
	c.mu.Lock()
	c.releases.Status = status
	c.releases.Err = errMsg
	c.mu.Unlock()
}

// AboutSnapshot returns the Settings > About state, initializing from disk first.
func (c *Center) AboutSnapshot(win WindowRef) AboutSnapshot {
	if win != nil && (c.bridge == nil || c.bridge.WindowAlive(win)) {
		c.EnsureLoadedAsync(win)
	} else {
		c.EnsureLoaded()
	}
	env := c.env()
	ver := env.BuildVersion
	c.mu.Lock()
	releases := c.releases
	route := c.effectiveRouteLocked(env.DownloadRoute)
	catalogReq := c.catalogRequireRuntimeLocked()
	catalogCurrent := catalogMatchesRouteGeneration(releases, route)
	rows := append([]update.NativeRelease(nil), currentCatalogRows(releases, route)...)
	checking := c.checkPending
	c.mu.Unlock()

	snap := AboutSnapshot{
		UpdateBusy:     releases.Busy || releases.Refreshing || checking || releases.CenterLoading,
		UpdateStatus:   strings.TrimSpace(releases.Status),
		UpdatePhase:    releases.Phase,
		ActiveTag:      releases.Active.Tag,
		StagedPath:     releases.Staged.Path,
		StagedTag:      releases.StagedTag,
		CenterLoaded:   releases.CenterLoaded,
		CenterLoading:  releases.CenterLoading,
		AutoDownload:   releases.AutoDownload,
		RequireRuntime: releases.RequireRuntime,
		Checking:       checking,
		Installing:     releases.Installing,
	}
	if message := displayReleaseErr(releases); message != "" && !strings.Contains(snap.UpdateStatus, message) {
		snap.UpdateStatus = strings.TrimSpace(snap.UpdateStatus + "\n" + message)
	}
	if (checking || releases.Refreshing) && (snap.UpdatePhase == "" || snap.UpdatePhase == "idle") {
		snap.UpdatePhase = "checking"
	}
	if releases.Installing {
		snap.UpdatePhase = "installing"
	}
	if releases.Active.Version != "" && (snap.UpdatePhase == "downloading" || snap.UpdatePhase == "paused" || snap.UpdatePhase == "verifying" || snap.UpdatePhase == "error") {
		snap.UpdateVersion = trimVersionPrefix(releases.Active.Version)
	} else if releases.StagedTag != "" && (snap.UpdatePhase == "ready" || snap.UpdatePhase == "installing") {
		snap.UpdateVersion = trimVersionPrefix(releases.StagedTag)
	} else if snap.UpdatePhase == "" || snap.UpdatePhase == "idle" || snap.UpdatePhase == "current" || snap.UpdatePhase == "available" || snap.UpdatePhase == "incompatible" {
		verdict := update.SummarizeNativeCatalog(rows, ver, catalogReq)
		switch verdict.Kind {
		case update.CatalogAvailable:
			snap.UpdateVersion = trimVersionPrefix(verdict.LatestInstallable.Version)
			if snap.UpdatePhase == "" || snap.UpdatePhase == "idle" || snap.UpdatePhase == "current" {
				snap.UpdatePhase = "available"
			}
		case update.CatalogIncompatible:
			snap.UpdateVersion = trimVersionPrefix(verdict.LatestPublished.Version)
			snap.IncompatibleReason = localizedIncompatibility(verdict.IncompatibleKind)
			if snap.UpdatePhase == "" || snap.UpdatePhase == "idle" || snap.UpdatePhase == "current" {
				snap.UpdatePhase = "incompatible"
			}
		case update.CatalogUpToDate:
			if releases.Initialized && catalogCurrent && (snap.UpdatePhase == "" || snap.UpdatePhase == "idle") {
				snap.UpdatePhase = "current"
			}
		}
	}
	if snap.UpdateVersion == "" && releases.StagedTag != "" {
		snap.UpdateVersion = trimVersionPrefix(releases.StagedTag)
	}
	if releases.Total > 0 && releases.Received >= 0 {
		snap.UpdatePercent = float64(releases.Received) * 100 / float64(releases.Total)
	}
	return snap
}

// PrepareLauncherModel triggers lazy catalog loading/attention and builds a snapshot
// matching what launcher/modal views need.
func (c *Center) PrepareLauncherModel(win WindowRef, vendorReady bool) LauncherSnapshot {
	c.EnsureLoadedAsync(win)
	env := c.env()

	c.mu.Lock()
	route := c.effectiveRouteLocked(env.DownloadRoute)
	requireRuntime := !vendorReady
	if c.attention.vendorReadySet {
		requireRuntime = !c.attention.vendorReady
	}
	if !hasPinnedTransfer(c.releases) {
		c.releases.RequireRuntime = requireRuntime
	}
	if c.releases.Initialized && !hasPinnedTransfer(c.releases) && !c.releases.Refreshing {
		c.releases.Phase = settledNativeReleasePhaseWithRuntime(c.releases, env.BuildVersion, requireRuntime)
	}
	refresh := c.releases.CenterLoaded && !c.releases.Busy && !c.releases.Refreshing &&
		(!c.releases.Initialized || c.releases.Route != route || c.releases.RouteRefreshPending)
	snapshot := c.releases
	snapshot.Rows = append([]update.NativeRelease(nil), snapshot.Rows...)
	c.mu.Unlock()

	refreshSeq := snapshot.RefreshSequence
	startedRefresh := false
	if refresh {
		if started, seq := c.refreshOwnedWithSequence(win, c.lifecycleContext(), nil, true); started {
			startedRefresh = true
			refreshSeq = seq
		}
	}

	visibleRows := append([]update.NativeRelease(nil), currentCatalogRows(snapshot, route)...)
	out := LauncherSnapshot{
		NeedsRefresh:        startedRefresh,
		Rows:                visibleRows,
		RouteUnavailable:    c.RouteAvailability(),
		Busy:                snapshot.Busy,
		Refreshing:          snapshot.Refreshing || startedRefresh,
		RefreshSequence:     refreshSeq,
		CatalogLookupFailed: snapshot.CatalogLookupFailed || snapshot.CatalogFault != nil,
		CatalogRetry:        snapshot.CatalogRetry || (snapshot.CatalogFault != nil && snapshot.Err == ""),
		VendorReady:         !requireRuntime,
		Installing:          snapshot.Installing,
		Status:              snapshot.Status,
		Err:                 displayReleaseErr(snapshot),
		Selected:            snapshot.Selected,
		Received:            snapshot.Received,
		Total:               snapshot.Total,
		Phase:               snapshot.Phase,
		Paused:              snapshot.Paused,
		AutoDownload:        snapshot.AutoDownload,
		StagedTag:           snapshot.StagedTag,
		StagedTitle:         snapshot.StagedTitle,
	}
	if out.StagedTitle == "" {
		out.StagedTitle = snapshot.StagedTag
	}
	verdict := update.SummarizeNativeCatalog(visibleRows, env.BuildVersion, requireRuntime)
	switch verdict.Kind {
	case update.CatalogAvailable:
		out.UpdateAvailable = true
		out.UpdateStatus = fmt.Sprintf(i18n.T(i18n.KeyCmdMygoIsAvailable), verdict.LatestInstallable.Version)
	case update.CatalogIncompatible:
		out.IncompatibleReason = localizedIncompatibility(verdict.IncompatibleKind)
	}
	c.maybeAskStartupUpdate(win, snapshot)
	c.mu.Lock()
	pendingUpdate := c.attention.tracker.Pending()
	c.mu.Unlock()
	out.PendingConfirmation = pendingUpdate
	if pendingUpdate && out.UpdateAvailable {
		out.UpdateStatus += i18n.T(i18n.KeyCmdAwaitingConfirmationChooseLaterOrDownl)
	}
	return out
}

// SelectRelease sets the active selected package key when idle.
func (c *Center) SelectRelease(win WindowRef, packageID string) {
	c.mu.Lock()
	if !c.releases.Busy && !c.releases.Refreshing {
		c.releases.Selected = packageID
	}
	c.mu.Unlock()
	if c.bridge != nil && win != nil {
		c.bridge.UpdateWindow(win, func() {})
	}
}

// DismissRelease clears transient status/error banner text and recomputes phase.
func (c *Center) DismissRelease(win WindowRef) {
	ver := c.env().BuildVersion
	c.mu.Lock()
	r := &c.releases
	r.Err = ""
	r.CatalogFault = nil
	r.CatalogRetry = false
	r.Status = ""
	if !r.Busy && !r.Installing && !r.Paused && r.Staged.Path == "" {
		r.Active = update.NativeRelease{}
		r.Staging = ""
		r.Received, r.Total = 0, 0
	}
	if !r.Busy && !r.Installing && !r.Refreshing {
		r.Phase = settledNativeReleasePhaseWithRuntime(*r, ver, c.catalogRequireRuntimeLocked())
	}
	c.mu.Unlock()
	c.Notify(win)
}

// BackgroundActive reports whether background polling goroutine currently holds a cancel handle.
func (c *Center) BackgroundActive() bool {
	if c == nil {
		return false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.releases.BackgroundCancel != nil
}

// StartBackground binds scheduled native release polling to the application lifecycle.
func (c *Center) StartBackground(win WindowRef) {
	if c == nil || AutoUpdateDisabled() {
		return
	}
	c.EnsureLoadedAsync(win)
	env := c.env()
	if env.Quitting {
		return
	}
	c.mu.Lock()
	r := &c.releases
	if r.BackgroundCancel != nil {
		c.mu.Unlock()
		return
	}
	ctx, cancel := context.WithCancel(c.lifecycleContext())
	r.BackgroundSequence++
	sequence := r.BackgroundSequence
	r.BackgroundCancel = cancel
	c.mu.Unlock()
	go func() {
		defer cancel()
		defer func() {
			c.mu.Lock()
			if c.releases.BackgroundSequence == sequence {
				c.releases.BackgroundCancel = nil
			}
			c.mu.Unlock()
		}()
		delay := backgroundFirstCheck
		for {
			timer := time.NewTimer(delay)
			select {
			case <-ctx.Done():
				timer.Stop()
				return
			case <-timer.C:
			}
			delay = backgroundInterval
			settled := make(chan error, 1)
			if !c.RefreshOwned(win, ctx, func(err error) { settled <- err }) {
				continue
			}
			select {
			case <-ctx.Done():
				return
			case err := <-settled:
				if nativeUpdateNetworkError(err) {
					delay = backgroundNetworkRetry
				}
			}
		}
	}()
}

// StopBackground cancels scheduled checks and pauses an active download while
// leaving an in-progress installer hand-off intact.
func (c *Center) StopBackground() {
	if c == nil {
		return
	}
	c.ClearReadyNotice()
	c.CloseModal(nil)
	c.mu.Lock()
	r := &c.releases
	r.BackgroundSequence++
	r.RefreshSequence++
	background, active, refreshCancel := r.BackgroundCancel, r.Cancel, r.RefreshCancel
	r.BackgroundCancel = nil
	r.Refreshing = false
	r.RefreshCancel = nil
	if r.Busy && !r.Installing && r.Phase == "downloading" {
		r.PauseRequested = true
	}
	if r.Installing {
		active = nil
	}
	c.mu.Unlock()
	if background != nil {
		background()
	}
	if refreshCancel != nil {
		refreshCancel()
	}
	if active != nil {
		active()
	}
}

// Refresh starts an asynchronous native release catalog check if idle.
func (c *Center) Refresh(win WindowRef) {
	c.RefreshOwned(win, c.lifecycleContext(), nil)
}

// RefreshOwned starts a catalog lookup under parent context if admissible.
func (c *Center) RefreshOwned(win WindowRef, parent context.Context, settled func(error)) bool {
	ok, _ := c.refreshOwnedWithSequence(win, parent, settled, false)
	return ok
}

func (c *Center) refreshOwnedWithSequence(win WindowRef, parent context.Context, settled func(error), onlyIfLazy bool) (bool, uint64) {
	if c == nil {
		return false, 0
	}
	c.EnsureLoaded()
	env := c.env()
	c.mu.Lock()
	route := c.effectiveRouteLocked(env.DownloadRoute)
	if onlyIfLazy && c.releases.Initialized && c.releases.Route == route && !c.releases.RouteRefreshPending {
		seq := c.releases.RefreshSequence
		c.mu.Unlock()
		return false, seq
	}
	if c.releases.Busy || c.releases.Refreshing || env.Quitting || env.LauncherImportBusy || env.LauncherStartBusy || env.TaskRestartPending || parent.Err() != nil {
		c.mu.Unlock()
		return false, 0
	}
	ctx, cancel := context.WithCancel(update.WithUpdateProxy(parent, env.UpdateProxy))
	transferActive := hasPinnedTransfer(c.releases)
	savedStatus := c.releases.Status
	listFn := c.listReleases
	if listFn == nil {
		listFn = update.ListNativeReleases
	}
	validateFn := c.validateReleaseFnLocked()
	c.releases.AttentionGeneration++
	c.releases.Initialized = true
	c.releases.Route = route
	c.releases.RouteRefreshPending = false
	routeGen := c.releases.RouteGeneration
	c.releases.RefreshSequence++
	seq := c.releases.RefreshSequence
	c.releases.Refreshing, c.releases.RefreshCancel = true, cancel
	if !transferActive {
		c.releases.Status = i18n.T(i18n.KeyCmdLoadingMygoReleaseCatalog)
		c.releases.Phase = "checking"
		c.releases.Err = ""
		c.releases.CatalogFault = nil
		c.releases.CatalogRetry = false
		c.releases.Received, c.releases.Total = 0, 0
	}
	c.mu.Unlock()

	userDataDir := c.userDataDir()
	buildVer := env.BuildVersion
	go func() {
		defer cancel()
		rows, err := listFn(ctx, route)
		var lookupFault *state.Fault
		if err != nil {
			log.Printf("[updater] releases.list: %v", err)
			lookupFault = state.FaultOf(err)
		} else {
			rows = prepareCatalogRows(rows, buildVer, update.NativeInstallerCacheDir(filepath.Join(userDataDir, "updates")), validateFn)
		}
		c.mu.Lock()
		r := &c.releases
		if r.RefreshSequence != seq || r.RouteGeneration != routeGen || c.effectiveRouteLocked(route) != route {
			c.mu.Unlock()
			if settled != nil {
				settled(err)
			}
			return
		}
		r.Refreshing, r.RefreshCancel = false, nil
		if err != nil {
			if !errors.Is(err, context.Canceled) {
				r.CatalogLookupFailed = true
			}
			if transferActive {
				r.Status = savedStatus
				if !errors.Is(err, context.Canceled) {
					r.CatalogFault = lookupFault
				}
			} else {
				r.Err = ""
				r.CatalogFault = lookupFault
				r.CatalogRetry = true
				r.Status = i18n.T(i18n.KeyCmdCatalogLookupFailedThePreviousListAnd)
				if errors.Is(err, context.Canceled) {
					r.Status = i18n.T(i18n.KeyCmdReleaseLookupCancelled)
				}
			}
		} else {
			requireRuntime := c.catalogRequireRuntimeLocked()
			if !hasPinnedTransfer(*r) {
				r.RequireRuntime = requireRuntime
			}
			r.Rows = rows
			r.CatalogRoute = route
			r.CatalogRouteGeneration = routeGen
			r.CatalogFault = nil
			r.CatalogLookupFailed = false
			r.CatalogRetry = false
			if transferActive {
				r.Status = savedStatus
			} else if len(rows) == 0 {
				r.Status = i18n.T(i18n.KeyCmdNoCompatibleMygoInstallerHasBeenPublis)
			} else {
				r.Status = fmt.Sprintf(i18n.T(i18n.KeyCmdLoadedMygoReleases), len(rows))
			}
			found := false
			for _, row := range rows {
				if row.PackageKey() == r.Selected && row.IsAvailable() && (!requireRuntime || row.RuntimeIncluded) {
					found = true
					break
				}
			}
			if !found {
				r.Selected = ""
				for _, row := range rows {
					if row.IsAvailable() && (!requireRuntime || row.RuntimeIncluded) {
						r.Selected = row.PackageKey()
						break
					}
				}
				if r.Selected == "" {
					for _, row := range rows {
						if row.IsAvailable() {
							r.Selected = row.PackageKey()
							break
						}
					}
				}
			}
		}
		if !transferActive && !hasPinnedTransfer(*r) {
			r.Phase = settledNativeReleasePhaseWithRuntime(*r, buildVer, c.catalogRequireRuntimeLocked())
		}
		c.mu.Unlock()
		c.Notify(win)
		c.MaybeAutoDownload(win)
		if settled != nil {
			settled(err)
		}
	}()
	c.Notify(win)
	return true, seq
}

type autoDownloadGuard struct {
	attentionGen   uint64
	routeGen       uint64
	route          string
	requireRuntime bool
}

// Download begins downloading, verifying, and staging the selected or newest compatible release.
func (c *Center) Download(win WindowRef, tag string, requireRuntime bool, expected ...startuprec.UpdateAttentionScope) {
	c.download(win, tag, requireRuntime, expected, nil)
}

func (c *Center) download(win WindowRef, tag string, requireRuntime bool, expected []startuprec.UpdateAttentionScope, autoGuard *autoDownloadGuard) {
	if c == nil {
		return
	}
	c.EnsureLoaded()
	env := c.env()
	ownedWin, winKey := c.windowContext(win)
	userDataDir := c.userDataDir()
	buildVer := env.BuildVersion

	c.mu.Lock()
	r := &c.releases
	route := c.effectiveRouteLocked(env.DownloadRoute)
	var pinned *update.NativeRelease
	if r.Paused && tag == r.Active.PackageKey() && r.Active.Tag != "" {
		cp := r.Active
		pinned = &cp
	}
	if pinned != nil {
		requireRuntime = r.RequireRuntime
	} else if autoGuard == nil && c.attention.vendorReadySet && !c.attention.vendorReady {
		requireRuntime = true
	}
	if len(expected) > 0 {
		scope, _ := c.startupUpdateScopeLocked(env, ownedWin, win, winKey, *r, !requireRuntime)
		if scope != expected[0] || route != expected[0].Route || tag != expected[0].Tag || !env.AskOnUpdate {
			c.mu.Unlock()
			return
		}
		c.attention.hold = true
	}
	if autoGuard != nil {
		if !r.AutoDownload || r.Busy || r.Refreshing || r.Paused || r.Err != "" || r.CatalogFault != nil || r.CatalogLookupFailed || r.RouteRefreshPending ||
			r.CatalogRoute != route || r.CatalogRouteGeneration != r.RouteGeneration || r.Route != route || route != autoGuard.route || r.Staged.Path != "" ||
			r.RouteGeneration != autoGuard.routeGen || r.AttentionGeneration != autoGuard.attentionGen ||
			c.catalogRequireRuntimeLocked() != autoGuard.requireRuntime ||
			env.Quitting || env.LauncherImportBusy || env.LauncherStartBusy || env.TaskRestartPending {
			c.mu.Unlock()
			return
		}
	}
	if r.Busy || env.Quitting || env.LauncherImportBusy || env.LauncherStartBusy || env.TaskRestartPending {
		c.mu.Unlock()
		return
	}
	if requireRuntime && strings.TrimSpace(os.Getenv(paths.EnvVendor)) != "" {
		r.Err = i18n.T(i18n.KeyCmdWhaleisleVendorOverridesTheRuntimePath)
		r.Phase = "error"
		c.mu.Unlock()
		c.Notify(win)
		return
	}
	unpinned := pinned == nil
	var prevPaused *pausedTransferSnapshot
	if unpinned && r.Paused && r.Active.Tag != "" {
		prevPaused = &pausedTransferSnapshot{
			Active:          r.Active,
			Staging:         r.Staging,
			Received:        r.Received,
			Total:           r.Total,
			Selected:        r.Selected,
			RequireRuntime:  r.RequireRuntime,
			ExplicitVersion: r.ExplicitVersion,
			Route:           r.Route,
			Status:          r.Status,
		}
	}
	rows := append([]update.NativeRelease(nil), r.Rows...)
	if unpinned && !catalogMatchesRouteGeneration(*r, route) {
		rows = nil
	}
	routeGen := r.RouteGeneration
	validateFn := c.validateReleaseFnLocked()
	catalogListFn := c.listReleases
	if catalogListFn == nil {
		catalogListFn = update.ListNativeReleases
	}
	var refreshCancel context.CancelFunc
	if r.Refreshing {
		r.RefreshSequence++
		r.Refreshing = false
		refreshCancel = r.RefreshCancel
		r.RefreshCancel = nil
	}
	ctx, cancel := context.WithCancel(update.WithUpdateProxy(context.Background(), env.UpdateProxy))
	r.AttentionGeneration++
	c.attention.tracker.DismissCurrent()
	if unpinned {
		r.Initialized, r.Route = true, route
	}
	r.Busy, r.Cancel = true, cancel
	r.Status, r.Err, r.CatalogFault, r.CatalogRetry = i18n.T(i18n.KeyCmdSelectingAndVerifyingAMygoInstaller), "", nil, false
	r.Paused, r.PauseRequested, r.CancelRequested = false, false, false
	r.Phase = ""
	if len(rows) == 0 {
		r.Phase = "checking"
	}
	r.Received, r.Total = 0, 0
	c.mu.Unlock()
	if refreshCancel != nil {
		refreshCancel()
	}

	go func() {
		defer cancel()
		var selected update.NativeRelease
		var staged update.ApplyResult
		var staging string
		fetchOutcome := catalogFetchNone
		var fetchFault *state.Fault
		err := func() error {
			if len(rows) == 0 && pinned == nil {
				var err error
				rows, err = catalogListFn(ctx, route)
				if err != nil {
					if !errors.Is(err, context.Canceled) {
						log.Printf("[updater] download.listReleases: %v", err)
						fetchOutcome = catalogFetchFailed
						fetchFault = state.FaultOf(err)
					}
					return err
				}
				fetchOutcome = catalogFetchSucceeded
			}
			cacheDir := update.NativeInstallerCacheDir(filepath.Join(userDataDir, "updates"))
			rows = prepareCatalogRows(rows, buildVer, cacheDir, validateFn)
			var selectErr error
			if pinned != nil {
				selected = *pinned
				selectErr = selected.Validate(runtime.GOOS, runtime.GOARCH, requireRuntime)
			} else {
				selected, selectErr = update.SelectNativeRelease(rows, tag, runtime.GOOS, runtime.GOARCH, requireRuntime)
			}
			if selectErr != nil {
				return selectErr
			}
			c.mu.Lock()
			if unpinned && (c.releases.RouteGeneration != routeGen || c.effectiveRouteLocked(route) != route) {
				c.mu.Unlock()
				selected = update.NativeRelease{}
				return errRouteSuperseded
			}
			c.releases.Selected = selected.PackageKey()
			c.releases.Active = selected
			c.releases.RequireRuntime = requireRuntime
			if pinned == nil {
				c.releases.ExplicitVersion = tag != ""
			}
			c.releases.InstallRequested = false
			c.releases.Staged, c.releases.StagedTag, c.releases.StagedTitle = update.ApplyResult{}, "", ""
			c.releases.Status = i18n.T(i18n.KeyCmdDownloadingAndVerifyingFullInstaller) + selected.Tag
			if selected.IsDelta() {
				c.releases.Status = i18n.T(i18n.KeyCmdReusingCachedInstallerAndDownloadingCh) + selected.Tag
			}
			c.mu.Unlock()

			c.RecordAction(update.JournalActionDownloadRequested)
			startPercent := 0.0
			c.RecordState(update.JournalState{Phase: update.JournalPhaseDownloading, Version: selected.Version, Percent: &startPercent})
			base := filepath.Join(userDataDir, "updates")
			if err := os.MkdirAll(base, 0755); err != nil {
				return err
			}
			staging = nativeReleaseStagingDir(userDataDir, selected)
			if err := os.MkdirAll(staging, 0755); err != nil {
				return err
			}
			c.mu.Lock()
			prevStaging := c.releases.Staging
			c.releases.Staging = staging
			c.mu.Unlock()
			if prevStaging != "" && filepath.Clean(prevStaging) != filepath.Clean(staging) {
				c.diskMu.Lock()
				discardErr := DiscardNativePartial(userDataDir, prevStaging)
				c.diskMu.Unlock()
				if discardErr != nil {
					log.Printf("[updater] download.discardPrevPartial: %v", discardErr)
				}
			}
			c.Persist()
			var err error
			staged, err = update.StageNativeReleaseWithOptions(ctx, selected, update.NativeStageOptions{
				Resume:         true,
				CurrentVersion: buildVer,
				CacheDir:       cacheDir,
				RequireRuntime: requireRuntime,
				DestDir:        staging,
				OnPhase: func(phase update.StagePhase) {
					if phase == update.StageReady {
						// The returned ApplyResult must be durably committed with
						// ready; a progress phase alone has no installer identity.
						return
					}
					c.mu.Lock()
					c.releases.Phase = string(phase)
					c.mu.Unlock()
					c.Persist()
					c.Notify(win)
				},
				OnProgress: func(received, total int64) {
					c.mu.Lock()
					previous := DownloadPercent(c.releases.Received, c.releases.Total)
					c.releases.Received, c.releases.Total = received, total
					c.mu.Unlock()
					percent := DownloadPercent(received, total)
					if int(previous) != int(percent) {
						c.Persist()
					}
					c.RecordState(update.JournalState{Phase: update.JournalPhaseDownloading, Version: selected.Version, Percent: &percent})
					c.NotifyProgress(win)
				},
			})
			if err != nil {
				return err
			}
			return ctx.Err()
		}()

		journal := c.completeDownloadResult(userDataDir, buildVer, route, rows, routeGen, fetchOutcome, fetchFault, unpinned, prevPaused, selected, staged, err)
		if journal.Phase != "" {
			c.RecordState(journal)
		}
		c.Notify(win)
	}()
	c.Notify(win)
}

// Pause requests cancellation of an active download while marking it resumable.
func (c *Center) Pause(win WindowRef) {
	if c == nil {
		return
	}
	c.mu.Lock()
	r := &c.releases
	if r.Phase != "downloading" || !r.Busy {
		c.mu.Unlock()
		return
	}
	r.PauseRequested = true
	cancel := r.Cancel
	c.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	c.Notify(win)
}

// Resume restarts a previously paused native update download.
func (c *Center) Resume(win WindowRef) {
	if c == nil {
		return
	}
	c.EnsureLoaded()
	c.mu.Lock()
	r := &c.releases
	if r.Busy || r.Active.Tag == "" {
		c.mu.Unlock()
		return
	}
	r.Paused = true
	key, requireRuntime := r.Active.PackageKey(), r.RequireRuntime
	c.mu.Unlock()
	c.Download(win, key, requireRuntime)
}

// CancelRefresh aborts only the in-flight catalog lookup matching sequence.
// Superseded or already-finished lookup tokens never affect active transfers or staged installers.
func (c *Center) CancelRefresh(win WindowRef, sequence uint64) {
	if c == nil || sequence == 0 {
		return
	}
	ver := c.env().BuildVersion
	c.mu.Lock()
	r := &c.releases
	if !r.Refreshing || r.RefreshSequence != sequence {
		c.mu.Unlock()
		return
	}
	r.RefreshSequence++
	r.Refreshing = false
	refreshCancel := r.RefreshCancel
	r.RefreshCancel = nil
	if !hasPinnedTransfer(*r) {
		r.Err = ""
		r.CatalogFault = nil
		r.CatalogRetry = true
		r.Status = i18n.T(i18n.KeyCmdReleaseLookupCancelled)
		r.RequireRuntime = c.catalogRequireRuntimeLocked()
		r.Phase = settledNativeReleasePhaseWithRuntime(*r, ver, r.RequireRuntime)
	}
	c.mu.Unlock()
	if refreshCancel != nil {
		refreshCancel()
	}
	c.Notify(win)
}

// Cancel aborts a download or clears staged installer state unless installation is in progress.
func (c *Center) Cancel(win WindowRef) {
	if c == nil {
		return
	}
	ver := c.env().BuildVersion
	c.mu.Lock()
	r := &c.releases
	if r.Installing {
		c.mu.Unlock()
		return
	}
	if r.Busy {
		r.CancelRequested = true
		r.PauseRequested = false
		cancel := r.Cancel
		c.mu.Unlock()
		if cancel != nil {
			cancel()
		}
		return
	}
	hadTransfer := hasPinnedTransfer(*r)
	var refreshCancel context.CancelFunc
	if r.Refreshing {
		r.RefreshSequence++
		r.Refreshing = false
		refreshCancel = r.RefreshCancel
		r.RefreshCancel = nil
	}
	dir := r.Staging
	r.Active = update.NativeRelease{}
	r.Staged, r.StagedTag, r.StagedTitle = update.ApplyResult{}, "", ""
	r.Staging = ""
	r.Paused = false
	r.Received, r.Total = 0, 0
	r.Err = ""
	r.CatalogFault = nil
	if !hadTransfer && refreshCancel != nil {
		r.CatalogRetry = true
		r.Status = i18n.T(i18n.KeyCmdReleaseLookupCancelled)
	} else {
		r.CatalogRetry = false
		r.Status = lifecycleText("下载已取消。", "Download cancelled.")
	}
	r.RequireRuntime = c.catalogRequireRuntimeLocked()
	r.Phase = settledNativeReleasePhaseWithRuntime(*r, ver, r.RequireRuntime)
	c.mu.Unlock()
	if refreshCancel != nil {
		refreshCancel()
	}
	if !hadTransfer && refreshCancel != nil {
		c.Notify(win)
		return
	}
	if dir != "" {
		c.diskMu.Lock()
		discardErr := DiscardNativePartial(c.userDataDir(), dir)
		c.diskMu.Unlock()
		if discardErr != nil {
			faultText := updaterFaultText("releases.discardPartial", discardErr)
			c.mu.Lock()
			if !c.releases.Busy && c.releases.Active.Tag == "" && c.releases.Staged.Path == "" {
				c.releases.Err = faultText
				c.releases.Phase = "error"
			}
			c.mu.Unlock()
		}
	}
	c.Persist()
	c.Notify(win)
}

// SetAutoDownload updates the persistent automatic download preference.
func (c *Center) SetAutoDownload(win WindowRef, enabled bool) {
	if c == nil {
		return
	}
	c.EnsureLoaded()
	if c.bridge != nil {
		if err := c.bridge.SetAutoDownloadPref(enabled); err != nil {
			faultText := updaterFaultText("releases.autoDownloadPref", err)
			c.mu.Lock()
			c.releases.Err = lifecycleText("保存自动下载偏好失败：", "Could not save automatic download preference: ") + faultText
			c.mu.Unlock()
			c.Notify(win)
			return
		}
	}
	c.mu.Lock()
	c.releases.AutoDownload = enabled
	c.mu.Unlock()
	c.Persist()
	if enabled {
		c.MaybeAutoDownload(win)
	}
	c.Notify(win)
}

// MaybeAutoDownload starts downloading the newest eligible release when enabled and idle.
func (c *Center) MaybeAutoDownload(win WindowRef) {
	if c == nil || AutoUpdateDisabled() {
		return
	}
	env := c.env()
	c.mu.Lock()
	r := c.releases
	route := c.effectiveRouteLocked(env.DownloadRoute)
	requireRuntime := c.catalogRequireRuntimeLocked()
	allowed := r.AutoDownload && !r.Busy && !r.Refreshing && !r.Paused && r.Err == "" && r.CatalogFault == nil && !r.CatalogLookupFailed && !r.RouteRefreshPending && r.CatalogRoute == r.Route && r.CatalogRouteGeneration == r.RouteGeneration && r.Route == route && r.Staged.Path == "" && !env.Quitting && !env.LauncherImportBusy && !env.LauncherStartBusy && !env.TaskRestartPending
	available := false
	var guard autoDownloadGuard
	if allowed {
		verdict := update.SummarizeNativeCatalog(r.Rows, env.BuildVersion, requireRuntime)
		available = verdict.Kind == update.CatalogAvailable
		if available {
			guard = autoDownloadGuard{
				attentionGen:   r.AttentionGeneration,
				routeGen:       r.RouteGeneration,
				route:          route,
				requireRuntime: requireRuntime,
			}
		}
	}
	c.mu.Unlock()
	if available {
		c.download(win, "", requireRuntime, nil, &guard)
	}
}

// StartStaged validates the staged installer and triggers protected installation with user consent.
func (c *Center) StartStaged(win WindowRef) {
	if c == nil {
		return
	}
	env := c.env()
	c.mu.Lock()
	staged, busy := c.releases.Staged, c.releases.Busy
	c.mu.Unlock()
	if busy || staged.Path == "" {
		return
	}
	if !update.CanStartStaged(staged) {
		c.mu.Lock()
		c.releases.Phase = "error"
		c.releases.Err = i18n.T(i18n.KeyCmdThisPlatformCannotStartTheInstaller)
		c.mu.Unlock()
		c.Notify(win)
		return
	}
	c.mu.Lock()
	if c.releases.Busy || c.releases.Staged != staged || c.releases.Staged.Path == "" || env.TaskRestartPending || env.Quitting || env.LauncherImportBusy {
		c.mu.Unlock()
		return
	}
	var refreshCancel context.CancelFunc
	if c.releases.Refreshing {
		c.releases.RefreshSequence++
		c.releases.Refreshing = false
		refreshCancel = c.releases.RefreshCancel
		c.releases.RefreshCancel = nil
	}
	c.releases.Busy = true
	c.releases.Installing = true
	c.releases.Phase = "installing"
	c.mu.Unlock()
	if refreshCancel != nil {
		refreshCancel()
	}

	buildVer := env.BuildVersion
	go func() {
		defer func() {
			c.mu.Lock()
			c.releases.Busy = false
			c.releases.Installing = false
			c.releases.Phase = settledNativeReleasePhase(c.releases, buildVer)
			c.mu.Unlock()
			c.Notify(win)
		}()
		if c.bridge == nil || !c.bridge.InstallStagedWithConsent(win, staged, true) {
			c.mu.Lock()
			c.releases.Status = i18n.T(i18n.KeyCmdVerifiedInstallerRetainedForRetryTheCu)
			c.mu.Unlock()
			c.Persist()
			c.Notify(win)
		}
	}()
	c.Notify(win)
}

// MarkInstallerLaunched records that the OS installer process was actually launched.
func (c *Center) MarkInstallerLaunched(staged update.ApplyResult) {
	if c == nil {
		return
	}
	c.mu.Lock()
	r := &c.releases
	owned := r.Staged.Path == staged.Path && staged.Path != "" && r.Staged.SHA256 == staged.SHA256 && r.Staged.Size == staged.Size
	if owned {
		r.InstallRequested = true
	}
	c.mu.Unlock()
	if owned {
		c.Persist()
	}
}

// NotifyProgress throttles window repaints during fast byte streaming.
func (c *Center) NotifyProgress(win WindowRef) {
	if c == nil {
		return
	}
	now := time.Now().UnixNano()
	last := c.notifyAt.Load()
	if now-last < int64(120*time.Millisecond) {
		return
	}
	if !c.notifyAt.CompareAndSwap(last, now) {
		return
	}
	c.Notify(win)
}

// LastProgressNotifyAt returns the UnixNano timestamp of the most recent throttled repaint.
func (c *Center) LastProgressNotifyAt() int64 {
	if c == nil {
		return 0
	}
	return c.notifyAt.Load()
}

// Notify refreshes tray status and updates owning windows on the UI thread.
func (c *Center) Notify(win WindowRef) {
	if c == nil || c.bridge == nil {
		return
	}
	c.bridge.RefreshTray()
	mainWin, lwWin := c.bridge.PrimaryWindows()
	target := win
	if target == nil || !c.bridge.WindowAlive(target) {
		target = mainWin
		if lwWin != nil && c.bridge.WindowAlive(lwWin) {
			target = lwWin
		}
	}
	if target == nil || !c.bridge.WindowAlive(target) {
		return
	}
	c.bridge.UpdateWindow(target, func() {
		owner := c.bridge.DialogOwner(win)
		if owner == nil {
			mWin, lWin := c.bridge.PrimaryWindows()
			owner = mWin
			if lWin != nil && c.bridge.WindowAlive(lWin) {
				owner = lWin
			}
		}
		if owner != nil && c.bridge.WindowAlive(owner) {
			c.RefreshAttention(owner)
			c.NotifyReady(owner)
		}
		mWin, lWin := c.bridge.PrimaryWindows()
		if mWin != nil && mWin != target && c.bridge.WindowAlive(mWin) {
			c.bridge.InvalidateWindow(mWin)
		}
		if lWin != nil && c.bridge.WindowAlive(lWin) && lWin != target {
			c.bridge.InvalidateWindow(lWin)
		}
	})
}

func nativeUpdateNetworkError(err error) bool {
	if err == nil || errors.Is(err, context.Canceled) {
		return false
	}
	var network net.Error
	var status *update.CatalogHTTPError
	return errors.As(err, &network) || errors.Is(err, context.DeadlineExceeded) || errors.As(err, &status) && status.StatusCode >= 500
}

func settledNativeReleasePhase(r ReleaseState, buildVersion string) string {
	return settledNativeReleasePhaseWithRuntime(r, buildVersion, r.RequireRuntime)
}

func settledNativeReleasePhaseWithRuntime(r ReleaseState, buildVersion string, requireRuntime bool) string {
	if r.Paused {
		return "paused"
	}
	if r.Staged.Path != "" {
		return "ready"
	}
	if r.Err != "" || r.CatalogFault != nil {
		return "error"
	}
	if !catalogMatchesRouteGeneration(r, r.Route) {
		return ""
	}
	verdict := update.SummarizeNativeCatalog(r.Rows, buildVersion, requireRuntime)
	switch verdict.Kind {
	case update.CatalogAvailable:
		return "available"
	case update.CatalogIncompatible:
		return "incompatible"
	case update.CatalogUpToDate:
		if r.Initialized {
			return "current"
		}
	}
	return ""
}

func nativeStagedTitle(release update.NativeRelease) string {
	variant := i18n.T(i18n.KeyCmdDesktopOnly)
	if release.RuntimeIncluded {
		variant = i18n.T(i18n.KeyCmdIncludesRuntime)
	}
	kind := i18n.T(i18n.KeyCmdFullPackage)
	if release.IsDelta() {
		kind = i18n.T(i18n.KeyCmdDeltaReconstruction)
	}
	return release.Tag + " · " + kind + " · " + variant
}

// RouteAvailability explains why a download source cannot be selected.
func (c *Center) RouteAvailability() map[string]string {
	unavailable := make(map[string]string)
	if _, err := update.NativeCatalogURL("cnb"); err != nil {
		unavailable["cnb"] = lifecycleText("CNB 尚未配置 鲸屿 MyGo 原生发布源，请使用 GitHub。", "CNB has no configured Whale Isle MyGo native release source. Use GitHub.")
	}
	return unavailable
}
