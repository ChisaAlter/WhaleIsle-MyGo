package main

type mainExclusiveSurfaceState struct {
	quitting           bool
	maintenanceOpen    bool
	settingsOpen       bool
	closingOverlay     bool
	confirmOpen        bool
	dirPickOpen        bool
	webviewOpen        bool
	browserPreviewOpen bool
	marketOpen         bool
	scheduleOpen       bool
	assistantOpen      bool
	usageOpen          bool
	imOpen             bool
	remoteOpen         bool
	embeddedSection    bool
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
		quitting:           s.quitting,
		maintenanceOpen:    s.maintenanceOpen,
		settingsOpen:       s.settingsOpen,
		closingOverlay:     s.closingOverlay,
		confirmOpen:        s.confirmAsk != nil,
		dirPickOpen:        external.dirPickOpen,
		webviewOpen:        s.webviewOpen,
		browserPreviewOpen: s.browserPreviewOpen,
		marketOpen:         s.marketOpen,
		scheduleOpen:       s.scheduleOpen,
		assistantOpen:      external.assistantOpen,
		usageOpen:          s.usageOpen,
		imOpen:             s.imOpen,
		remoteOpen:         s.remoteOpen,
		embeddedSection:    s.settingsEmbeddedSection != "",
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
	return m.quitting || m.maintenanceOpen || m.settingsOpen || m.closingOverlay || m.confirmOpen || m.dirPickOpen
}

func (m mainExclusiveSurfaceState) transientModalMasked() bool {
	return m.quitting || m.closingOverlay || m.confirmOpen || m.dirPickOpen
}

func (m mainExclusiveSurfaceState) shellOverlayMasked() bool {
	return m.modalMasked() || m.webviewOpen || m.browserPreviewOpen
}

func (m mainExclusiveSurfaceState) nativeOverlayMasked() bool {
	return m.modalMasked() || m.marketOpen || m.scheduleOpen || m.assistantOpen || m.usageOpen || m.imOpen || m.remoteOpen || m.embeddedSection
}
