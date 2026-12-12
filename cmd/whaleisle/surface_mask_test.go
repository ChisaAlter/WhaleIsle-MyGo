package main

import (
	"testing"

	"whaleisle/internal/app/dirpicker"
)

func TestExclusiveSurfaceMaskHidesOverlappingSurfaces(t *testing.T) {
	for _, r := range []mainRoute{routeSettings, routeComponents, routeImport, routeStartupDiagnostics, routeUpdatePreferences} {
		s := &mainState{}
		s.workbenchRouter().Set(r)
		mask := s.exclusiveSurfaceMaskLocked()
		if !mask.modalMasked() || !mask.shellOverlayMasked() || !mask.nativeOverlayMasked() {
			t.Fatalf("route %v did not mask overlapping surfaces: %+v", r, mask)
		}
	}

	for _, r := range []mainRoute{routeWebView, routeBrowser} {
		s := &mainState{}
		s.workbenchRouter().Set(r)
		mask := s.exclusiveSurfaceMaskLocked()
		if !mask.shellOverlayMasked() {
			t.Fatalf("route %v did not mask shell overlays: %+v", r, mask)
		}
		if mask.nativeOverlayMasked() {
			t.Fatalf("route %v alone must not trigger native overlay hiding: %+v", r, mask)
		}
	}

	s := &mainState{confirmAsk: &confirmAskRequest{}}
	mask := s.exclusiveSurfaceMaskLocked()
	if !mask.nativeOverlayMasked() || !mask.shellOverlayMasked() {
		t.Fatalf("confirmAsk did not mask native and shell surfaces: %+v", mask)
	}

	for _, r := range []mainRoute{routeMarket, routePlugins, routeSchedule, routeAssistant, routeUsage, routeIM, routeRemote} {
		s = &mainState{}
		s.workbenchRouter().Set(r)
		mask = s.exclusiveSurfaceMaskLocked()
		if !mask.nativeOverlayMasked() {
			t.Fatalf("route %v did not mask native surfaces: %+v", r, mask)
		}
		if mask.shellOverlayMasked() {
			t.Fatalf("route %v alone must not mask shell overlays: %+v", r, mask)
		}
	}

	s = &mainState{}
	s.dirPickerController().SetState(dirpicker.State{Open: true})
	mask = s.exclusiveSurfaceMask()
	if !mask.modalMasked() || !mask.transientModalMasked() || !mask.shellOverlayMasked() || !mask.nativeOverlayMasked() {
		t.Fatalf("dirPicker Open did not mask overlapping surfaces: %+v", mask)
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

func (m mainExclusiveSurfaceState) shellOverlayMasked() bool {
	return m.modalMasked() || m.route.IsShellOverlay()
}

func (m mainExclusiveSurfaceState) nativeOverlayMasked() bool {
	return m.modalMasked() || m.route.IsMarket() || m.route.IsSchedule() || m.route.IsAssistant() || m.assistantOpen || m.route.IsUsage() || m.route.IsIM() || m.route.IsRemote() || m.embeddedSection
}
