package main

import "whaleisle/internal/app/workbench"

type mainExclusiveSurfaceState struct {
	quitting        bool
	route           workbench.Route
	closingOverlay  bool
	confirmOpen     bool
	dirPickOpen     bool
	assistantOpen   bool
	embeddedSection bool
}

type mainExclusiveSurfaceExternal struct {
	assistantOpen bool
	dirPickOpen   bool
}

func (s *mainState) exclusiveSurfaceMaskLocked(ext ...mainExclusiveSurfaceExternal) mainExclusiveSurfaceState {
	var external mainExclusiveSurfaceExternal
	if len(ext) > 0 {
		external = ext[0]
	}
	return mainExclusiveSurfaceState{
		quitting:        s.quitting,
		route:           s.currentRoute(),
		closingOverlay:  s.closingOverlay,
		confirmOpen:     s.confirmAsk != nil,
		dirPickOpen:     external.dirPickOpen,
		assistantOpen:   external.assistantOpen,
		embeddedSection: s.settingsEmbeddedSection != "",
	}
}

func (s *mainState) exclusiveSurfaceMask() mainExclusiveSurfaceState {
	ext := mainExclusiveSurfaceExternal{
		assistantOpen: s.assistantService().Open(),
		dirPickOpen:   s.dirPickerOpen(),
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.exclusiveSurfaceMaskLocked(ext)
}

func (m mainExclusiveSurfaceState) modalMasked() bool {
	return m.quitting || m.route.IsMaintenance() || m.route.IsSettings() || m.closingOverlay || m.confirmOpen || m.dirPickOpen
}

func (m mainExclusiveSurfaceState) transientModalMasked() bool {
	return m.quitting || m.closingOverlay || m.confirmOpen || m.dirPickOpen
}

func (m mainExclusiveSurfaceState) shellOverlayMasked() bool {
	return m.modalMasked() || m.route.IsShellOverlay()
}

func (m mainExclusiveSurfaceState) nativeOverlayMasked() bool {
	return m.modalMasked() || m.route.IsMarket() || m.route.IsSchedule() || m.route.IsAssistant() || m.assistantOpen || m.route.IsUsage() || m.route.IsIM() || m.route.IsRemote() || m.embeddedSection
}
