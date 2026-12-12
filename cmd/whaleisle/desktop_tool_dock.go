package main

import (
	"runtime"

	"github.com/egoist/mygo"
	"whaleisle/internal/config"
	panel "whaleisle/internal/store/custompanel"
	"whaleisle/internal/store/session"
	"whaleisle/internal/ui/i18n"
)

type desktopToolDockRoute string

const (
	toolDockFiles     desktopToolDockRoute = "files"
	toolDockChanges   desktopToolDockRoute = "diff"
	toolDockBotPanels desktopToolDockRoute = "custom-panels"
)

type desktopToolDockOwner struct {
	bound session.WorkspaceToolDockOwner
	bot   panel.Scope
	store *panel.Store
	cfg   *config.Store
}

type desktopToolDockSnapshot struct {
	owner      desktopToolDockOwner
	botLabel   string
	readPanels func() []panel.Instance
	movePanel  func(string, int) error
	open       func(desktopToolDockRoute) bool
}

func desktopToolDockLabel() string     { return i18n.Pick("面板坞", "Panel dock") }
func desktopToolDockTrayLabel() string { return i18n.Pick("面板坞…", "Panel dock…") }

func (d *desktopToolDockSnapshot) allows(route desktopToolDockRoute) bool {
	if d == nil {
		return false
	}
	switch route {
	case toolDockFiles, toolDockChanges:
		return d.owner.bound.WorkspaceTools
	case toolDockBotPanels:
		return d.owner.bot.Bot != "" && d.owner.store != nil
	default:
		return false
	}
}

func (d *desktopToolDockSnapshot) savedPanels() []panel.Instance {
	if !d.allows(toolDockBotPanels) || d.readPanels == nil {
		return nil
	}
	return d.readPanels()
}

// The only registry is the existing native workbench: two workspace resources
// and, when an exact canonical Bot owns the local store, its saved data panels.
// No plugin discovery, execution, remote refresh, or draft callback is mounted.
func (s *mainState) desktopToolDockSnapshot() desktopCompanionSnapshot {
	host, endpoint := s.desktopCompanionHost()
	if host.sessions == nil {
		return desktopCompanionSnapshot{}
	}
	binding, ok := host.sessions.CaptureWorkspaceToolDock(host.client)
	if !ok {
		return desktopCompanionSnapshot{}
	}
	s.mu.Lock()
	cfg, store := s.cfgStore, s.customPanels.Store
	s.mu.Unlock()

	dock := &desktopToolDockSnapshot{owner: desktopToolDockOwner{bound: binding}}
	if cfg != nil && store != nil && cfg.Get().DshbotEnabled {
		if roster := s.assistantService().DshbotRoster(); roster != nil {
			scope, label := customPanelBotScope(binding.HostScope, endpoint.Origin, binding.SessionID, roster.Snapshot().Value)
			if scope.Bot != "" {
				dock.owner.bot, dock.owner.store, dock.owner.cfg = scope, store, cfg
				dock.botLabel = label
				// The library can contain other Bots' templates. The floating
				// seat renders only instance state belonging to this exact scope.
				workspace := binding.DockLayoutKey()
				dock.readPanels = func() []panel.Instance { return store.DockPanels(scope, workspace) }
				if workspace != "" {
					dock.movePanel = func(id string, step int) error {
						return store.MoveDockPanel(scope, workspace, id, step)
					}
				}
			}
		}
	}
	if !dock.allows(toolDockFiles) && !dock.allows(toolDockBotPanels) {
		return desktopCompanionSnapshot{}
	}
	if current, ok := host.sessions.CaptureWorkspaceToolDock(host.client); !ok || current != binding || !s.desktopCompanionHostCurrent(host, endpoint) {
		return desktopCompanionSnapshot{}
	}
	if dock.owner.bot.Bot != "" {
		s.mu.Lock()
		sameStore := s.customPanels.Store == store && s.cfgStore == cfg
		s.mu.Unlock()
		if !sameStore || !cfg.Get().DshbotEnabled {
			return desktopCompanionSnapshot{}
		}
	}
	host.workspace = dock.owner
	dock.open = func(route desktopToolDockRoute) bool { return s.openDesktopToolDockResource(host, route) }
	return desktopCompanionSnapshot{scope: host, current: binding.SessionID, dock: dock}
}

// A tray request opens only this window. Navigation in the main application is
// a separate gesture, never a side effect of reading or restoring the dock.
func (s *mainState) openDesktopToolDock() {
	if runtime.GOOS != "windows" || isolatedDesktopRun() {
		return
	}
	mygo.RunOnMain(func() {
		s.openDesktopCompanionWith(s.desktopToolDockSnapshot, makeDesktopCompanionSurface, nil)
	})
}

func (p *desktopCompanion) activateToolDock(route desktopToolDockRoute) {
	if p.closed || !p.toolDock || p.surface == nil || !p.surface.IsFocused() {
		return
	}
	view, ok := p.current()
	if !ok {
		p.dispose(true)
		return
	}
	if !view.dock.allows(route) || view.dock.open == nil {
		return
	}
	if view.dock.open(route) {
		p.dispose(true)
	}
}

func (s *mainState) openDesktopToolDockResource(expected desktopCompanionScope, route desktopToolDockRoute) bool {
	live := s.desktopToolDockSnapshot()
	if live.scope != expected || !live.dock.allows(route) {
		return false
	}
	s.revealMainConversation()
	live = s.desktopToolDockSnapshot()
	if live.scope != expected || !live.dock.allows(route) {
		return false
	}
	// These are the same registered right-pane routes used by the workspace.
	// They independently apply native file and Git authority; the dock grants
	// neither access to a filesystem nor authority to run a tool.
	s.dshMu.Lock()
	s.mu.Lock()
	if s.win != expected.main || s.sup != expected.supervisor || s.sessions != expected.sessions || s.dshClient != expected.client ||
		s.bootStatus.Generation != expected.generation || !s.desktopCompanionAllowedLocked() {
		s.mu.Unlock()
		s.dshMu.Unlock()
		return false
	}
	s.filesPaneOpen, s.rightPaneTab = true, string(route)
	s.mu.Unlock()
	s.dshMu.Unlock()
	expected.main.Invalidate()
	s.showMainWindow()
	return true
}
