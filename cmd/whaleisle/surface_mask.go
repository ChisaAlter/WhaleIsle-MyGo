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

func (m mainExclusiveSurfaceState) modalMasked() bool {
	return m.quitting || m.route.IsMaintenance() || m.route.IsSettings() || m.closingOverlay || m.confirmOpen || m.dirPickOpen
}

func (m mainExclusiveSurfaceState) transientModalMasked() bool {
	return m.quitting || m.closingOverlay || m.confirmOpen || m.dirPickOpen
}
