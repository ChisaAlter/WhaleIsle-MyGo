package main

import (
	"net"
	"net/url"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"whaleisle/internal/dsh"
	"whaleisle/internal/harness"
	"whaleisle/internal/store/session"
)

type desktopCompanionScope struct {
	main       *mygo.Window
	supervisor *harness.Supervisor
	client     *dsh.Client
	sessions   *session.Store
	generation int
	workspace  any // comparable key from the live WorkspaceSessionTabs receipt
}

type desktopCompanionSnapshot struct {
	scope          desktopCompanionScope
	current, title string
	tabs           []session.WorkspaceSessionTab
	selectTab      func(string) bool
	dock           *desktopToolDockSnapshot
}

// The separate surface has its own focus, not the main window's. There is no
// WebView, invisible desktop, global input, or access to screen contents.
type desktopCompanionSurface interface {
	Show()
	Restore()
	Focus()
	IsFocused() bool
	IsDestroyed() bool
	Destroy()
	Update(func())
	OnClosed(func()) func()
}

// Window operations and the local tab choice run on the UI thread. A refresh
// posted by an existing Host/store notification can only revalidate this
// instance, never open, raise, or replace it.
type desktopCompanion struct {
	scope    desktopCompanionScope
	surface  desktopCompanionSurface
	read     func() desktopCompanionSnapshot
	reveal   func(selectConversation bool)
	forget   func()
	choice   string
	toolDock bool
	arrange  toolDockArrangement
	closed   bool
	queued   atomic.Bool
}

func desktopCompanionLabel() string {
	return lifecycleText("工作区面板…", "Workspace panel…")
}

// Both tray surfaces derive authority from the same locally supervised
// process and exact attached client. A loopback URL alone could be a tunnel.
func (s *mainState) desktopCompanionHost() (desktopCompanionScope, harness.Endpoint) {
	s.dshMu.Lock()
	s.mu.Lock()
	win, sup, sessions, client := s.win, s.sup, s.sessions, s.dshClient
	status := s.bootStatus
	usable := s.desktopCompanionAllowedLocked()
	s.mu.Unlock()
	s.dshMu.Unlock()
	if !usable || win == nil || win.IsDestroyed() || sup == nil || sessions == nil || client == nil ||
		status.State != harness.Ready || status.Generation == 0 {
		return desktopCompanionScope{}, harness.Endpoint{}
	}
	live := sup.Status()
	u, err := url.Parse(live.Endpoint.Origin)
	if live.State != harness.Ready || live.Generation != status.Generation || live.Endpoint != status.Endpoint ||
		client.Endpoint.Origin != live.Endpoint.Origin || client.Endpoint.Cookie != live.Endpoint.Cookie ||
		err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil ||
		(u.Hostname() != "localhost" && !net.ParseIP(u.Hostname()).IsLoopback()) {
		return desktopCompanionScope{}, harness.Endpoint{}
	}
	return desktopCompanionScope{main: win, supervisor: sup, client: client, sessions: sessions, generation: live.Generation}, live.Endpoint
}

func (s *mainState) desktopCompanionHostCurrent(scope desktopCompanionScope, endpoint harness.Endpoint) bool {
	live := scope.supervisor.Status()
	if live.State != harness.Ready || live.Generation != scope.generation || live.Endpoint != endpoint {
		return false
	}
	s.dshMu.Lock()
	defer s.dshMu.Unlock()
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.desktopCompanionAllowedLocked() && s.win == scope.main && s.sup == scope.supervisor &&
		s.sessions == scope.sessions && s.dshClient == scope.client && s.bootStatus.State == harness.Ready &&
		s.bootStatus.Generation == scope.generation && s.bootStatus.Endpoint == endpoint
}

func (s *mainState) desktopCompanionSnapshot() desktopCompanionSnapshot {
	host, endpoint := s.desktopCompanionHost()
	if host.sessions == nil {
		return desktopCompanionSnapshot{}
	}
	selected, ok := host.sessions.SelectionSummaryForClient(host.client)
	if !ok || !selected.SelectedListed {
		return desktopCompanionSnapshot{}
	}
	tabs := host.sessions.CaptureWorkspaceSessionTabs(selected.SelectedID, selected.WorkspaceHostGeneration)
	if tabs == nil || tabs.Draft || !s.desktopCompanionHostCurrent(host, endpoint) {
		return desktopCompanionSnapshot{}
	}
	host.workspace = tabs.ViewKey()
	return desktopCompanionSnapshot{
		scope: host, current: tabs.Selected, title: selected.SelectedTitle, tabs: tabs.Items, selectTab: tabs.Select,
	}
}

func (s *mainState) desktopCompanionAllowedLocked() bool {
	return s.dshMuxReady && !s.quitting && !s.quitRequestPending && !s.taskRestartPending && !s.launcherImportBusy
}

// Called only from a user gesture in the app's Windows tray menu.
func (s *mainState) openDesktopCompanion() {
	if runtime.GOOS != "windows" || isolatedDesktopRun() {
		return
	}
	mygo.RunOnMain(func() {
		s.openDesktopCompanionWith(s.desktopCompanionSnapshot, makeDesktopCompanionSurface, func(selectConversation bool) {
			if selectConversation {
				s.revealMainConversation()
			}
			s.showMainWindow()
		})
	})
}

func (s *mainState) openDesktopCompanionWith(read func() desktopCompanionSnapshot, create func(*desktopCompanion) desktopCompanionSurface, reveal func(bool)) {
	view := read()
	s.mu.Lock()
	current, quitting := s.desktopCompanionPanel, s.quitting
	s.mu.Unlock()
	if view.scope.workspace == nil || quitting {
		if current != nil {
			current.dispose(true)
		}
		return
	}
	if current != nil {
		if !current.closed && current.scope == view.scope && current.toolDock == (view.dock != nil) && !current.surface.IsDestroyed() {
			current.raise()
			return
		}
		current.dispose(true)
	}
	panel := &desktopCompanion{scope: view.scope, read: read, reveal: reveal, toolDock: view.dock != nil}
	panel.forget = func() {
		s.mu.Lock()
		if s.desktopCompanionPanel == panel {
			s.desktopCompanionPanel = nil
		}
		s.mu.Unlock()
	}
	panel.surface = create(panel)
	if panel.surface == nil || panel.surface.IsDestroyed() {
		return
	}
	panel.surface.OnClosed(func() { panel.dispose(false) })
	s.mu.Lock()
	if s.quitting {
		s.mu.Unlock()
		panel.dispose(true)
		return
	}
	s.desktopCompanionPanel = panel
	s.mu.Unlock()
	if _, ok := panel.current(); !ok {
		panel.dispose(true)
		return
	}
	panel.raise()
}

func makeDesktopCompanionSurface(p *desktopCompanion) desktopCompanionSurface {
	title := lifecycleText("工作区面板", "Workspace panel")
	if p.toolDock {
		title = desktopToolDockLabel()
	}
	win := mygo.NewWindow(mygo.WindowOptions{
		Title: title,
		Width: 490, Height: 500, MinWidth: 380, MinHeight: 340,
		Hidden: true, DisableMaximize: true, DisableFullScreen: true,
		AutoHideMenuBar: true, Content: ui.View(p.view),
	})
	if win == nil || win.IsDestroyed() {
		return nil
	}
	applyWindowIcon(win)
	// Display only titles (not transcripts), and hide even those on blur. We
	// do not query system sessions or claim a lock-screen/security boundary.
	win.OnBlur(win.Invalidate)
	win.OnFocus(win.Invalidate)
	win.OnHide(win.Invalidate)
	win.OnMinimize(win.Invalidate)
	return win
}

func (p *desktopCompanion) raise() {
	p.surface.Show()
	p.surface.Restore()
	p.surface.Focus()
}

func (p *desktopCompanion) current() (desktopCompanionSnapshot, bool) {
	if p.closed {
		return desktopCompanionSnapshot{}, false
	}
	view := p.read()
	return view, view.scope.workspace != nil && view.scope == p.scope && p.toolDock == (view.dock != nil)
}

func (p *desktopCompanion) dispose(destroy bool) {
	if p.closed {
		return
	}
	p.closed = true
	p.forget()
	if destroy && p.surface != nil && !p.surface.IsDestroyed() {
		p.surface.Destroy()
	}
}

// Choosing a tab in the panel is local UI state. Opening it in the main
// workbench uses a fresh store receipt, never a fallback to some other tab.
func (p *desktopCompanion) navigate(id string) {
	if p.closed || p.toolDock || p.surface == nil || !p.surface.IsFocused() {
		return
	}
	view, ok := p.current()
	if !ok {
		p.dispose(true)
		return
	}
	selectConversation := id != ""
	if selectConversation && id != view.current {
		available := slices.ContainsFunc(view.tabs, func(tab session.WorkspaceSessionTab) bool { return tab.ID == id })
		if !available || view.selectTab == nil || !view.selectTab(id) {
			return
		}
	}
	if _, ok := p.current(); !ok {
		p.dispose(true)
		return
	}
	p.dispose(true)
	p.reveal(selectConversation)
}

func (s *mainState) refreshDesktopCompanion() {
	s.mu.Lock()
	p := s.desktopCompanionPanel
	s.mu.Unlock()
	if p == nil || !p.queued.CompareAndSwap(false, true) {
		return
	}
	p.surface.Update(func() {
		p.queued.Store(false)
		if _, ok := p.current(); !ok {
			p.dispose(true)
		}
	})
}

func (s *mainState) closeDesktopCompanion() {
	s.mu.Lock()
	p := s.desktopCompanionPanel
	s.mu.Unlock()
	if p != nil {
		mygo.RunOnMain(func() { p.dispose(true) })
	}
}

func desktopCompanionTabTitle(title string) string {
	if clean := strings.Join(strings.Fields(title), " "); clean != "" {
		return clean
	}
	return lifecycleText("未命名会话", "Untitled conversation")
}
