// Package dirpicker owns the directory picker dialog workflow, asynchronous
// directory scanning, path preview debouncing, folder creation, and native
// OS picker coordination.
package dirpicker

import (
	"context"
	"errors"
	"log"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"whaleisle/internal/config"
	"whaleisle/internal/directorypicker"
	"whaleisle/internal/dsh"
	"whaleisle/internal/dsh/api"
	"whaleisle/internal/errcopy"
	remotestore "whaleisle/internal/store/remote"
	"whaleisle/internal/store/session"
	"whaleisle/internal/ui/i18n"
)

// HostDeps supplies host shell capabilities to Controller without coupling
// dirpicker to mygo windowing or mainState internals.
type HostDeps struct {
	LifecycleContext    func() context.Context
	Config              func() *config.Store
	Client              func() *dsh.Client
	BootGeneration      func() int
	RemoteMachines      func() *remotestore.Store
	UpdateWindow        func(win any, fn func())
	WindowAlive         func(win any) bool
	OpenNativeDialog    func(win any, title, defaultPath string) ([]string, error)
	NativeModeSupported func() bool
}

// State is an immutable snapshot of the directory picker controller state.
type State struct {
	Open           bool
	Mode           string
	HostGeneration uint64
	Loading        bool
	Request        uint64
	HasCancel      bool
	Path           string
	Listing        api.DirectoryListing
	Err            string
	Browser        directorypicker.BrowserState
}

// ViewFrame captures a render frame snapshot and pre-wired directorypicker.Model for
// the shell view layer.
type ViewFrame struct {
	Browser       directorypicker.BrowserState
	Before        directorypicker.BrowserState
	HadFolder     bool
	Loading       bool
	Err           string
	Mode          string
	Request       uint64
	Host          uint64
	AttemptedPath string
	Remote        *remotestore.Store
	RemoteEnabled bool
	Model         directorypicker.Model
}

// Controller owns all directory picker workflow state and async orchestration.
//
// Lock ordering rule: mu is a strict leaf lock. Never hold mu while invoking
// HostDeps callbacks, store methods, RPC calls, or window updates.
type Controller struct {
	deps HostDeps

	openAtomic atomic.Bool

	mu             sync.Mutex
	open           bool
	browser        directorypicker.BrowserState
	loading        bool
	request        uint64
	cancel         context.CancelFunc
	hostGeneration uint64
	mode           string // "workspace" | "mention"
	path           string
	listing        api.DirectoryListing
	err            string
}

// NewController constructs a directory picker Controller backed by HostDeps.
func NewController(deps HostDeps) *Controller {
	return &Controller{deps: deps}
}

// IsOpen reports whether the directory picker dialog is currently open.
// Safe to call lock-free from any goroutine or surface-mask check.
func (c *Controller) IsOpen() bool {
	if c == nil {
		return false
	}
	return c.openAtomic.Load()
}

// Snapshot returns a deep-cloned point-in-time snapshot of the controller state.
func (c *Controller) Snapshot() State {
	if c == nil {
		return State{}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return State{
		Open:           c.open,
		Mode:           c.mode,
		HostGeneration: c.hostGeneration,
		Loading:        c.loading,
		Request:        c.request,
		HasCancel:      c.cancel != nil,
		Path:           c.path,
		Listing:        c.listing,
		Err:            c.err,
		Browser:        c.browser.Clone(),
	}
}

// SetState replaces the controller state after cancelling any in-flight scan.
func (c *Controller) SetState(st State) {
	if c == nil {
		return
	}
	c.mu.Lock()
	c.cancelScanLocked()
	c.setOpenLocked(st.Open)
	c.mode = st.Mode
	c.hostGeneration = st.HostGeneration
	c.loading = st.Loading
	c.path = st.Path
	c.listing = st.Listing
	c.err = st.Err
	c.browser = st.Browser.Clone()
	c.mu.Unlock()
}

func (c *Controller) setOpenLocked(open bool) {
	c.open = open
	c.openAtomic.Store(open)
}

func (c *Controller) lifecycleContext() context.Context {
	if c != nil && c.deps.LifecycleContext != nil {
		if ctx := c.deps.LifecycleContext(); ctx != nil {
			return ctx
		}
	}
	return context.Background()
}

func (c *Controller) configStore() *config.Store {
	if c != nil && c.deps.Config != nil {
		return c.deps.Config()
	}
	return nil
}

func (c *Controller) client() *dsh.Client {
	if c != nil && c.deps.Client != nil {
		return c.deps.Client()
	}
	return nil
}

func (c *Controller) bootGeneration() int {
	if c != nil && c.deps.BootGeneration != nil {
		return c.deps.BootGeneration()
	}
	return 0
}

func (c *Controller) remoteMachines() *remotestore.Store {
	if c != nil && c.deps.RemoteMachines != nil {
		return c.deps.RemoteMachines()
	}
	return nil
}

func (c *Controller) nativeModeSupported() bool {
	if c != nil && c.deps.NativeModeSupported != nil {
		return c.deps.NativeModeSupported()
	}
	return runtime.GOOS == "windows"
}

func (c *Controller) windowAlive(win any) bool {
	if c != nil && c.deps.WindowAlive != nil {
		return c.deps.WindowAlive(win)
	}
	return win != nil
}

func (c *Controller) updateWindow(win any, fn func()) {
	if c != nil && c.deps.UpdateWindow != nil {
		c.deps.UpdateWindow(win, fn)
		return
	}
	if fn != nil {
		fn()
	}
}

// Open opens the directory picker for sessions in the requested mode ("workspace"
// or "mention"), honoring the persisted Windows native-dialog preference.
func (c *Controller) Open(sessions *session.Store, win any, mode string) {
	if c == nil || sessions == nil {
		return
	}
	if mode == "" {
		mode = "workspace"
	}
	host := sessions.ComposerHostGeneration()
	cfgStore := c.configStore()
	useNative := c.nativeModeSupported() && cfgStore != nil && cfgStore.Get().DirectoryPickerUseNative
	c.mu.Lock()
	c.cancelScanLocked()
	c.setOpenLocked(true)
	c.mode, c.hostGeneration = mode, host
	c.listing = api.DirectoryListing{}
	c.browser = directorypicker.BrowserState{UseNative: useNative}
	c.err = ""
	c.mu.Unlock()
	log.Printf("directory picker: open mode=%s native=%v hostGeneration=%d", mode, useNative, host)
	if useNative {
		c.updateWindow(win, nil)
	} else {
		c.Scan(sessions, win, "", "navigate")
	}
}

// SetNativeMode toggles the shared Windows native-picker preference. A failed
// save keeps the current mode so the UI never promises an unpersisted setting.
func (c *Controller) SetNativeMode(sessions *session.Store, win any, enabled bool) {
	if c == nil || !c.nativeModeSupported() {
		return
	}
	c.mu.Lock()
	request := c.request
	allowed := c.open && !c.browser.NativeBusy && c.browser.FolderDraft == nil
	c.mu.Unlock()
	if !allowed {
		return
	}
	cfgStore := c.configStore()
	var err error
	if cfgStore != nil {
		err = cfgStore.Merge(func(cfg *config.Config) { cfg.DirectoryPickerUseNative = enabled })
	}
	c.mu.Lock()
	if !c.open || c.request != request {
		c.mu.Unlock()
		return
	}
	if err != nil {
		c.err = FailureText(err)
		c.mu.Unlock()
		c.updateWindow(win, nil)
		return
	}
	c.cancelScanLocked()
	c.browser.UseNative, c.browser.NativeOpened = enabled, false
	c.browser.Revision++
	c.err = ""
	unopened := c.browser.Parent == nil
	c.mu.Unlock()
	if !enabled && unopened {
		c.Scan(sessions, win, "", "navigate")
	} else {
		c.updateWindow(win, nil)
	}
}

func (c *Controller) cancelScanLocked() {
	c.request++
	if c.cancel != nil {
		c.cancel()
		c.cancel = nil
	}
	c.loading = false
	c.browser.SlowScan = false
}

// Close closes the picker, cancels any in-flight scan or remote choice, and
// clears transient drafts and errors.
func (c *Controller) Close(win any) {
	if c == nil {
		return
	}
	c.mu.Lock()
	c.cancelScanLocked()
	c.setOpenLocked(false)
	c.err = ""
	c.browser.PathDraft, c.browser.FolderDraft = nil, nil
	c.browser.Creating = false
	c.browser.CreateError = ""
	c.browser.NativeBusy = false
	c.mu.Unlock()
	if remote := c.remoteMachines(); remote != nil {
		remote.CancelDirectoryChoice()
	}
	c.updateWindow(win, nil)
}

// SwitchRemote switches between the Local and Remote workspace picker tabs.
func (c *Controller) SwitchRemote(win any, remoteTab bool) {
	if c == nil {
		return
	}
	c.mu.Lock()
	c.cancelScanLocked()
	c.browser.Remote = remoteTab
	c.mu.Unlock()
	if !remoteTab {
		if remote := c.remoteMachines(); remote != nil {
			remote.CancelDirectoryChoice()
		}
	}
	c.updateWindow(win, nil)
}

// ConfirmRemoteChoice validates and commits a choice returned by the remote
// directory picker tab on the window owner goroutine.
func (c *Controller) ConfirmRemoteChoice(sessions *session.Store, win any, request, host uint64, mode string, choice remotestore.DirectoryChoice, onPick func(mode, path string)) {
	if c == nil || !c.windowAlive(win) {
		return
	}
	remote := c.remoteMachines()
	c.updateWindow(win, func() {
		c.mu.Lock()
		valid := c.open && c.browser.Remote && c.request == request && c.hostGeneration == host
		c.mu.Unlock()
		if valid && sessions != nil && sessions.ComposerHostGeneration() == host && remote != nil && remote.DirectoryChoiceCurrent(choice) && directorypicker.SelectablePath(choice.LocalMirror) {
			c.Close(win)
			if onPick != nil {
				onPick(mode, choice.LocalMirror)
			}
		}
	})
}

// One scan owns a captured transport, Host generation, cancellation and intent.
// This never resolves the Store again to issue a request on a replacement Host.
type directoryScan struct {
	ctl           *Controller
	sessions      *session.Store
	win           any
	client        *dsh.Client
	ctx           context.Context
	cancel        context.CancelFunc
	request, host uint64
	boot          int
}

func (c *Controller) beginScan(sessions *session.Store, win any) *directoryScan {
	return c.beginScanIf(sessions, win, nil)
}

func (c *Controller) beginScanIf(sessions *session.Store, win any, prepare func(*directorypicker.BrowserState) bool) *directoryScan {
	if c == nil || sessions == nil {
		return nil
	}
	host := sessions.ComposerHostGeneration()
	client := c.client()
	boot := c.bootGeneration()
	ctx, cancel := context.WithCancel(c.lifecycleContext())
	c.mu.Lock()
	if !c.open || c.hostGeneration != host {
		c.mu.Unlock()
		cancel()
		return nil
	}
	if prepare != nil && !prepare(&c.browser) {
		c.mu.Unlock()
		cancel()
		return nil
	}
	c.cancelScanLocked()
	c.cancel = cancel
	if prepare != nil {
		c.browser.Revision++
	}
	request := c.request
	c.mu.Unlock()
	return &directoryScan{c, sessions, win, client, ctx, cancel, request, host, boot}
}

func (op *directoryScan) current() bool {
	if op.ctx.Err() != nil || op.sessions.ComposerHostGeneration() != op.host {
		return false
	}
	boot := op.ctl.bootGeneration()
	client := op.ctl.client()
	op.ctl.mu.Lock()
	valid := op.ctl.open && op.ctl.request == op.request && op.ctl.hostGeneration == op.host && boot == op.boot && client == op.client
	op.ctl.mu.Unlock()
	return valid
}

func (op *directoryScan) commit(change func(*directorypicker.BrowserState)) bool {
	if !op.current() {
		return false
	}
	boot := op.ctl.bootGeneration()
	op.ctl.mu.Lock()
	valid := op.ctl.open && op.ctl.request == op.request && boot == op.boot
	if valid {
		change(&op.ctl.browser)
		op.ctl.browser.Revision++
		if current := op.ctl.browser.Current(); current != nil {
			op.ctl.listing = *current
		}
	}
	op.ctl.mu.Unlock()
	if valid {
		op.ctl.updateWindow(op.win, nil)
	}
	return valid
}

func (op *directoryScan) finish() {
	op.ctl.mu.Lock()
	if op.ctl.request == op.request {
		op.ctl.cancel = nil
	}
	op.ctl.mu.Unlock()
	op.cancel()
}

// Each leg has the source's 300ms silent window. Fast scans never shift rows.
func (op *directoryScan) list(path string) (api.DirectoryListing, error) {
	var window uint64
	op.commit(func(b *directorypicker.BrowserState) { b.SlowScan = false; b.ScanWindow++; window = b.ScanWindow })
	// First-run workspace choice runs before the Host: nothing else can
	// enumerate the disk yet, and refusing here left the browser with no level.
	if op.client == nil {
		listing, err := directorypicker.LocalList(path)
		log.Printf("directory picker: local list %q: %v", path, err)
		return listing, err
	}
	go func() {
		timer := time.NewTimer(300 * time.Millisecond)
		defer timer.Stop()
		select {
		case <-op.ctx.Done():
		case <-timer.C:
			op.commit(func(b *directorypicker.BrowserState) {
				if op.ctl.loading && b.ScanWindow == window {
					b.SlowScan = true
				}
			})
		}
	}()
	var listing api.DirectoryListing
	if !op.current() {
		return listing, context.Canceled
	}
	args := map[string]any{}
	// Source list(path?: string) forwards a nonblank submitted path verbatim.
	if path != "" {
		args["path"] = path
	}
	err := op.client.Call(op.ctx, "directoryPicker/list", args, &listing)
	return listing, err
}

// Request navigates to path, or creates createName under path when non-empty.
func (c *Controller) Request(sessions *session.Store, win any, path, createName string) {
	if createName != "" {
		c.Create(sessions, win, path, createName)
		return
	}
	c.Scan(sessions, win, path, "navigate")
}

// Scan starts an asynchronous directory scan of kind ("navigate", "select", or
// "preview"). Navigate and preview share landing behavior; select keeps the
// clicked left pane.
func (c *Controller) Scan(sessions *session.Store, win any, path, kind string) {
	op := c.beginScan(sessions, win)
	if op == nil {
		return
	}
	op.commit(func(b *directorypicker.BrowserState) {
		c.loading = true
		if kind != "preview" {
			c.err = ""
			c.path = path
		}
		if kind == "navigate" {
			b.RetrySelection = nil
		}
	})
	go func() {
		defer op.finish()
		target, err := op.list(path)
		if err != nil {
			op.commit(func(b *directorypicker.BrowserState) {
				c.loading = false
				b.SlowScan = false
				if kind != "preview" {
					c.err = FailureText(err)
				}
				if kind == "select" {
					b.Selected = nil
					b.Child = nil
					b.FocusEdit = true
				}
			})
			return
		}
		if kind == "select" {
			op.commit(func(b *directorypicker.BrowserState) { b.Child = &target; c.loading = false; b.SlowScan = false })
			return
		}
		settle := func(b *directorypicker.BrowserState) {
			c.loading = false
			b.SlowScan = false
			if kind == "preview" {
				b.ScannedDirectory = path
				b.ScannedPath = target.Path
				b.FocusPath = true
				c.err = ""
			} else {
				b.PathDraft = nil
				b.FocusEdit = true
			}
		}
		single := func() {
			op.commit(func(b *directorypicker.BrowserState) { b.Parent = &target; b.Selected = nil; b.Child = nil; settle(b) })
		}
		if len(target.Crumbs) < 2 {
			single()
			return
		}
		parentPath := target.Crumbs[len(target.Crumbs)-2].Path
		type parentReply struct {
			listing api.DirectoryListing
			err     error
		}
		result := make(chan parentReply, 1)
		go func() { listing, err := op.list(parentPath); result <- parentReply{listing, err} }()
		landParent := func(reply parentReply) {
			match := directorypicker.MatchEntry(reply.listing, target.Path)
			if reply.err != nil || match == nil {
				single()
				return
			}
			op.commit(func(b *directorypicker.BrowserState) {
				b.Parent = &reply.listing
				b.Selected = match
				b.Child = &target
				settle(b)
			})
		}
		if kind == "preview" {
			select {
			case reply := <-result:
				landParent(reply)
			case <-op.ctx.Done():
			}
			return
		}
		timer := time.NewTimer(200 * time.Millisecond)
		defer timer.Stop()
		select {
		case reply := <-result:
			landParent(reply)
		case <-timer.C:
			single()
			select {
			case reply := <-result:
				landParent(reply)
			case <-op.ctx.Done():
			}
		case <-op.ctx.Done():
		}
	}()
}

// Select selects an entry from either the left (parent) or right (child) Miller
// column and scans its children.
func (c *Controller) Select(sessions *session.Store, win any, entry api.DirectoryListingCrumbsItem, right bool) {
	if c == nil {
		return
	}
	c.mu.Lock()
	b := &c.browser
	if !c.open || b.FolderDraft != nil {
		c.mu.Unlock()
		return
	}
	if right {
		if b.Child == nil {
			c.mu.Unlock()
			return
		}
		b.Parent = b.Child
	}
	b.FocusSelection = b.PathDraft != nil
	b.PathDraft = nil
	b.Selected = &entry
	b.Child = nil
	b.RetrySelection = &entry
	c.mu.Unlock()
	c.Scan(sessions, win, entry.Path, "select")
}

// BeginPath opens the inline path editor seeded with the current target path.
func (c *Controller) BeginPath(sessions *session.Store, win any) {
	if c == nil {
		return
	}
	c.mu.Lock()
	c.cancelScanLocked()
	b := &c.browser
	base := b.TargetPath()
	if base != "" && !strings.HasSuffix(base, directorypicker.Separator(b.Parent)) {
		base += directorypicker.Separator(b.Parent)
	}
	b.PathDraft = &base
	b.PathHadFocus = false
	b.PreviewSuspended = false
	b.FocusPath = true
	c.mu.Unlock()
	c.updateWindow(win, nil)
}

// EditPath updates the path editor draft and schedules a debounced speculative
// preview scan bound to the lifecycle context.
func (c *Controller) EditPath(sessions *session.Store, win any, draft string) {
	if c == nil || sessions == nil {
		return
	}
	ctx, cancel := context.WithCancel(c.lifecycleContext())
	c.mu.Lock()
	if !c.open || c.browser.FolderDraft != nil {
		c.mu.Unlock()
		cancel()
		return
	}
	c.cancelScanLocked()
	c.browser.PathDraft = &draft
	c.browser.PreviewSuspended = false
	c.cancel = cancel
	request, host := c.request, c.hostGeneration
	c.mu.Unlock()
	c.updateWindow(win, nil)
	go func() {
		defer func() {
			c.mu.Lock()
			if c.request == request {
				c.cancel = nil
			}
			c.mu.Unlock()
			cancel()
		}()
		timer := time.NewTimer(250 * time.Millisecond)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}
		if sessions.ComposerHostGeneration() != host {
			return
		}
		c.mu.Lock()
		b := c.browser.Clone()
		valid := c.open && c.request == request && !b.PreviewSuspended && b.PathDraft != nil && *b.PathDraft == draft
		c.mu.Unlock()
		if !valid {
			return
		}
		directory := directorypicker.DirectoryPart(b.Current(), draft)
		_, answered := b.Prefix()
		if b.Current() != nil && directory != "" && !answered {
			c.Scan(sessions, win, directory, "preview")
		}
	}()
}

// SubmitPath suspends speculative preview and navigates directly to path.
func (c *Controller) SubmitPath(sessions *session.Store, win any, path string) {
	if c == nil {
		return
	}
	c.mu.Lock()
	c.browser.PreviewSuspended = true
	c.mu.Unlock()
	c.Scan(sessions, win, path, "navigate")
}

// CancelPath exits the inline path editor while preserving already-landed panes.
func (c *Controller) CancelPath(sessions *session.Store, win any) {
	if c == nil {
		return
	}
	c.mu.Lock()
	c.cancelScanLocked()
	b := &c.browser
	b.PathDraft = nil
	b.FocusEdit = true
	if b.Child == nil {
		b.Selected = nil
	}
	c.err = ""
	unopened := b.Parent == nil
	c.mu.Unlock()
	if unopened {
		c.Scan(sessions, win, "", "navigate")
	} else {
		c.updateWindow(win, nil)
	}
}

// Create creates a new subdirectory under parent, then relists parent and
// selects the newly created folder.
func (c *Controller) Create(sessions *session.Store, win any, parent, name string) {
	if !directorypicker.SelectablePath(parent) || strings.TrimSpace(name) == "" {
		return
	}
	op := c.beginScanIf(sessions, win, func(b *directorypicker.BrowserState) bool {
		if b.Creating {
			return false
		}
		b.Creating = true
		b.CreateError = ""
		b.FolderDraft = &name
		return true
	})
	if op == nil {
		return
	}
	c.updateWindow(win, nil)
	go func() {
		defer op.finish()
		var created api.CreateDirectoryResult
		var err error
		if op.client == nil {
			created, err = directorypicker.LocalCreateDirectory(parent, name)
		} else if op.current() {
			// workspace-controller/src/directory-picker.ts validates the single
			// segment; DirectoryBrowser forwards its original whitespace.
			err = op.client.Call(op.ctx, "directoryPicker/createDirectory", map[string]any{"path": parent, "name": name}, &created)
		}
		if err != nil {
			op.commit(func(b *directorypicker.BrowserState) { b.Creating = false; b.CreateError = FailureText(err) })
			return
		}
		if !op.commit(func(b *directorypicker.BrowserState) {
			b.Creating = false
			b.FolderDraft = nil
			c.loading = true
			c.err = ""
			c.path = parent
			b.RetrySelection = nil
		}) {
			return
		}
		level, err := op.list(parent)
		if err != nil {
			op.commit(func(b *directorypicker.BrowserState) {
				c.loading = false
				b.SlowScan = false
				c.err = FailureText(err)
			})
			return
		}
		entry := api.DirectoryListingCrumbsItem{Name: name, Path: string(created), Hidden: false}
		if !op.commit(func(b *directorypicker.BrowserState) {
			b.Parent = &level
			b.Selected = &entry
			b.Child = nil
			b.RetrySelection = &entry
			c.path = entry.Path
		}) {
			return
		}
		child, err := op.list(entry.Path)
		op.commit(func(b *directorypicker.BrowserState) {
			c.loading = false
			b.SlowScan = false
			if err != nil {
				c.err = FailureText(err)
				b.Selected = nil
				b.Child = nil
			} else {
				b.Child = &child
			}
		})
	}()
}

// RetryCreate retries creating the active folder draft under the current target.
func (c *Controller) RetryCreate(sessions *session.Store, win any) {
	if c == nil {
		return
	}
	c.mu.Lock()
	b := c.browser.Clone()
	c.mu.Unlock()
	if b.FolderDraft != nil {
		c.Create(sessions, win, b.TargetPath(), *b.FolderDraft)
	}
}

// OpenNative opens the system directory dialog and verifies the returned path
// against this Host before invoking onPick.
func (c *Controller) OpenNative(sessions *session.Store, win any, onPick func(mode, path string)) {
	if c == nil || !c.windowAlive(win) {
		return
	}
	c.mu.Lock()
	busy := c.browser.NativeBusy || c.browser.FolderDraft != nil
	c.mu.Unlock()
	if busy {
		return
	}
	op := c.beginScan(sessions, win)
	if op == nil {
		return
	}
	c.mu.Lock()
	initial, mode := c.browser.TargetPath(), c.mode
	c.mu.Unlock()
	if !directorypicker.SelectablePath(initial) {
		initial = ""
	}
	if !op.commit(func(b *directorypicker.BrowserState) { b.NativeBusy = true; c.err = "" }) {
		op.finish()
		return
	}
	go func() {
		queued := false
		defer func() {
			if !queued {
				op.commit(func(b *directorypicker.BrowserState) { b.NativeBusy = false })
				op.finish()
			}
		}()
		var (
			result []string
			err    error
		)
		if c.deps.OpenNativeDialog != nil {
			result, err = c.deps.OpenNativeDialog(win, i18n.Pick("选择工作目录", "Select Workspace Directory"), initial)
		}
		log.Printf("directory picker: native dialog returned %v err=%v", result, err)
		if err != nil {
			op.commit(func(_ *directorypicker.BrowserState) { c.err = FailureText(err) })
			return
		}
		if len(result) == 0 {
			log.Printf("directory picker: native dialog cancelled")
			return
		}
		if !op.current() {
			log.Printf("directory picker: native result %q dropped: scan no longer current", result[0])
			return
		}
		listing, err := op.list(result[0])
		log.Printf("directory picker: native listing %q -> %q err=%v", result[0], listing.Path, err)
		if err != nil {
			op.commit(func(_ *directorypicker.BrowserState) { c.err = FailureText(err) })
			return
		}
		if !directorypicker.SelectablePath(listing.Path) {
			op.commit(func(_ *directorypicker.BrowserState) {
				c.err = i18n.Pick("无法选择该目录", "This directory cannot be selected")
			})
			return
		}
		if !c.windowAlive(win) {
			return
		}
		queued = true
		c.updateWindow(win, func() {
			defer op.finish()
			if c.windowAlive(win) && op.current() {
				c.Close(win)
				if onPick != nil {
					onPick(mode, listing.Path)
				}
				return
			}
			if !op.commit(func(b *directorypicker.BrowserState) { b.NativeBusy = false }) {
				boot := c.bootGeneration()
				c.mu.Lock()
				if c.open && c.request == op.request && boot == op.boot {
					c.browser.NativeBusy = false
					c.browser.Revision++
				}
				c.mu.Unlock()
			}
		})
	}()
}

// MergeUI merges UI-only control mutations from a render frame without
// overwriting concurrent Host commits or superseded requests.
func (c *Controller) MergeUI(request uint64, before, edited directorypicker.BrowserState) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.open && c.request == request {
		c.browser.MergeUI(before, edited)
	}
}

// DismissError clears the browse error if it still matches the rendered request.
func (c *Controller) DismissError(win any, request uint64, errorText string) {
	if c == nil {
		return
	}
	c.mu.Lock()
	if c.request == request && c.err == errorText {
		c.err = ""
	}
	c.mu.Unlock()
	c.updateWindow(win, nil)
}

// DismissCreateError clears the folder creation error for the rendered request.
func (c *Controller) DismissCreateError(win any, request uint64) {
	if c == nil {
		return
	}
	c.mu.Lock()
	if c.request == request {
		c.browser.CreateError = ""
	}
	c.mu.Unlock()
	c.updateWindow(win, nil)
}

// ConfirmPick validates that the rendered request is still idle and current,
// then closes the picker and invokes onPick.
func (c *Controller) ConfirmPick(sessions *session.Store, win any, request, host uint64, mode, path string, onPick func(mode, path string)) {
	if c == nil || sessions == nil || !directorypicker.SelectablePath(path) || sessions.ComposerHostGeneration() != host {
		return
	}
	c.mu.Lock()
	valid := c.open && !c.loading && c.request == request && c.browser.PathDraft == nil && c.browser.FolderDraft == nil
	c.mu.Unlock()
	if valid {
		c.Close(win)
		if onPick != nil {
			onPick(mode, path)
		}
	}
}

// PrepareFrame validates the Host generation for the active dialog, triggers
// initial native dialog opening when configured, and returns a ViewFrame with
// pre-wired callbacks for dirpick.View.
func (c *Controller) PrepareFrame(sessions *session.Store, win any, themeID string, systemDark bool, onPick func(mode, path string)) (*ViewFrame, bool) {
	if c == nil {
		return nil, false
	}
	c.mu.Lock()
	open, host := c.open, c.hostGeneration
	c.mu.Unlock()
	if !open {
		return nil, false
	}
	if sessions == nil || sessions.ComposerHostGeneration() != host {
		c.Close(win)
		return nil, false
	}
	winAlive := c.windowAlive(win)
	c.mu.Lock()
	if !c.open {
		c.mu.Unlock()
		return nil, false
	}
	if c.browser.UseNative && !c.browser.Remote && !c.browser.NativeOpened && winAlive {
		c.browser.NativeOpened = true
		c.mu.Unlock()
		c.OpenNative(sessions, win, onPick)
		c.mu.Lock()
		if !c.open {
			c.mu.Unlock()
			return nil, false
		}
	}
	browser := c.browser.Clone()
	before := browser.Clone()
	hadFolder := browser.FolderDraft != nil
	loading, errorText, mode, request, attemptedPath := c.loading, c.err, c.mode, c.request, c.path
	c.mu.Unlock()

	remote := c.remoteMachines()
	cfgStore := c.configStore()
	remoteEnabled := cfgStore != nil && cfgStore.Get().RemoteWorkspaceEnabled

	frame := &ViewFrame{
		Browser:       browser,
		Before:        before,
		HadFolder:     hadFolder,
		Loading:       loading,
		Err:           errorText,
		Mode:          mode,
		Request:       request,
		Host:          host,
		AttemptedPath: attemptedPath,
		Remote:        remote,
		RemoteEnabled: remoteEnabled,
	}

	var onNativeMode func(bool)
	var onNativePick func()
	if c.nativeModeSupported() {
		onNativeMode = func(enabled bool) { c.SetNativeMode(sessions, win, enabled) }
		onNativePick = func() { c.OpenNative(sessions, win, onPick) }
	}
	frame.Model = directorypicker.Model{
		State:          &frame.Browser,
		ThemeID:        themeID,
		SystemDark:     systemDark,
		Loading:        loading,
		Err:            errorText,
		OnNativePicker: onNativePick,
		OnNativeMode:   onNativeMode,
		OnNavigate:     func(path string) { c.Scan(sessions, win, path, "navigate") },
		OnSelect:       func(entry api.DirectoryListingCrumbsItem, right bool) { c.Select(sessions, win, entry, right) },
		OnRetry: func() {
			if frame.Browser.UseNative {
				c.OpenNative(sessions, win, onPick)
			} else if frame.Browser.RetrySelection != nil {
				c.Select(sessions, win, *frame.Browser.RetrySelection, false)
			} else {
				c.Scan(sessions, win, attemptedPath, "navigate")
			}
		},
		OnBeginPath:          func() { c.BeginPath(sessions, win) },
		OnEditPath:           func(draft string) { c.EditPath(sessions, win, draft) },
		OnSubmitPath:         func(path string) { c.SubmitPath(sessions, win, path) },
		OnCancelPath:         func() { c.CancelPath(sessions, win) },
		OnDismissError:       func() { c.DismissError(win, request, errorText) },
		OnDismissCreateError: func() { c.DismissCreateError(win, request) },
		OnCreate:             func(parent, name string) { c.Create(sessions, win, parent, name) },
		OnRetryCreate:        func() { c.RetryCreate(sessions, win) },
		OnPick:               func(path string) { c.ConfirmPick(sessions, win, request, host, mode, path, onPick) },
		OnClose: func() {
			if frame.Browser.FolderDraft == nil && !frame.Browser.NativeBusy {
				c.Close(win)
			}
		},
	}
	return frame, true
}

// FailureText logs the raw failure at the boundary and returns user-facing
// copy without leaking transport or filesystem error strings.
func FailureText(err error) string {
	log.Printf("directory picker: %v", err)
	var browse *directorypicker.Error
	if errors.As(err, &browse) {
		switch browse.Kind {
		case directorypicker.KindExists:
			return i18n.Pick("同名文件夹已存在，请换一个名称。", "A folder with that name already exists. Choose another name.")
		case directorypicker.KindCreateFailed:
			return i18n.Pick("无法创建文件夹，请换一个位置或名称后重试。", "The folder could not be created. Try another location or name.")
		default:
			return i18n.Pick("无法读取该文件夹，请换一个位置，或检查它是否仍然存在。", "That folder cannot be read. Choose another one, or check that it still exists.")
		}
	}
	return errcopy.Sentence(err)
}
