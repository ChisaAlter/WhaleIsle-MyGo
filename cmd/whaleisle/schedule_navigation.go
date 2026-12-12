package main

import (
	"context"
	"strings"

	"github.com/egoist/mygo"
	schedstore "whaleisle/internal/store/schedule"
	"whaleisle/internal/store/session"
	scheduleui "whaleisle/internal/ui/schedule"
)

// Tasks prefill the normal workspace conversation composer. Starting here
// does not submit the prompt or call a schedule mutation.
func (s *mainState) startScheduleTask(win *mygo.Window, sessions *session.Store, prompt string) {
	s.openGlobalWorkspaceSessionWithPrompt(win, sessions, prompt)
}

func scheduleSessionLinkState(snap session.ViewState, id string) string {
	if snap.WorkspaceError != nil || snap.ListErr != nil {
		return "unavailable"
	}
	if !snap.ClientReady || snap.ListLoading || !snap.WorkspaceReady {
		return "loading"
	}
	for _, archived := range snap.ArchivedSessionIDs {
		if archived == id {
			return "archived"
		}
	}
	for _, item := range snap.Items {
		if item.SessionID == id && id != "" {
			return "available"
		}
	}
	return "unavailable"
}

// scheduleSessionLinks mirrors the original task manager's live-list/archive
// gate. Looking at a task or its receipts never restores an archived session.
func scheduleSessionLinks(snap session.ViewState) map[string]string {
	out := map[string]string{}
	if !snap.ClientReady || snap.ListLoading || snap.ListErr != nil || !snap.WorkspaceReady || snap.WorkspaceError != nil {
		return out
	}
	archived := map[string]bool{}
	for _, id := range snap.ArchivedSessionIDs {
		archived[id] = true
	}
	for _, item := range snap.Items {
		if item.SessionID == "" || archived[item.SessionID] {
			continue
		}
		label := strings.TrimSpace(item.Title)
		if label == "" {
			label = item.SessionID
		}
		out[item.SessionID] = label
	}
	return out
}

func scheduleDeliveryLocations(snap session.ViewState) []scheduleui.DeliveryLocation {
	if !snap.ClientReady || !snap.WorkspaceReady || snap.WorkspaceError != nil {
		return nil
	}
	var out []scheduleui.DeliveryLocation
	for _, w := range snap.Workspaces {
		if w.WorkspaceID != "" && strings.TrimSpace(w.Path) != "" {
			label := strings.TrimSpace(w.Title)
			if label == "" {
				label = w.Path
			}
			out = append(out, scheduleui.DeliveryLocation{ID: w.WorkspaceID, Path: w.Path, Title: label})
		}
	}
	return out
}

func scheduleDeliveryLocationValidator(store *session.Store, shown session.ViewState) func(id, path string) bool {
	return func(id, path string) bool {
		return store != nil && scheduleDeliveryLocationCurrent(shown, store.Published().Value, id, path)
	}
}

func scheduleDeliveryLocationCurrent(shown, current session.ViewState, id, path string) bool {
	if shown.ComposerHostGeneration != current.ComposerHostGeneration {
		return false
	}
	for _, w := range scheduleDeliveryLocations(current) {
		if w.ID == id && w.Path == path {
			return true
		}
	}
	return false
}

func (s *mainState) openScheduleSession(row schedstore.Entry) {
	s.mu.Lock()
	sessions, win := s.sessions, s.win
	origin := s.bootStatus.Endpoint.Origin
	s.mu.Unlock()
	if sessions == nil || row.Origin == "" || row.Origin != origin {
		return
	}
	if _, available := scheduleSessionLinks(sessions.Published().Value)[row.SessionID]; !available {
		return
	}
	sessions.Select(row.SessionID)
	sessions.FollowSelected(context.Background())
	s.navigateMainRoute(routeConversation)
	if win != nil {
		win.Update(func() {})
	}
}
