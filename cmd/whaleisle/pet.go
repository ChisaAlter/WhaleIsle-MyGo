package main

import (
	"context"
	"fmt"
	"whaleisle/internal/desktop/pet"
	"whaleisle/internal/harness"
	"whaleisle/internal/paths"
	"whaleisle/internal/store/session"
	"whaleisle/internal/ui/i18n"
	"whaleisle/internal/ui/theme"
)

func init() {
	pet.RegisterPresentationResolver(func(themeID string) pet.PresentationTheme {
		t := theme.Resolve(themeID)
		return pet.PresentationTheme{
			Scheme: t.Scheme,
			Font:   theme.RenderPreferences().Interface.Family,
			Light:  t.Light,
			Dark:   t.Dark,
		}
	})
}

// refreshPetTask uses the same current connection and session roster as chat.
// The separate notification reader uses only the running Host's owned data home;
// selected-session status remains derived from the authenticated chat snapshot.
func (s *mainState) refreshPetTask() {
	s.syncPetEvents()
	s.syncPetPersonality()
	s.dshMu.Lock()
	careClient := s.dshClient
	s.dshMu.Unlock()
	s.mu.Lock()
	p, sessions, careStore := s.desktopPet, s.sessions, s.cfgStore
	careGeneration := s.bootStatus.Generation
	careOwner := fmt.Sprintf("%p/%p", s.sup, careClient)
	online := s.bootStatus.State == harness.Ready && s.dshMuxReady
	s.mu.Unlock()
	if p == nil {
		return
	}
	p.SetCareRuntime(careOwner, careGeneration)
	if careStore != nil {
		growthOwner := fmt.Sprintf("%s/%q/%q", careOwner, careStore.Get().NodeBin, paths.DshHome())
		p.SetGrowthRuntime(growthOwner, careGeneration)
	}
	p.UpdateTask(pet.TaskFromSelection(online, petTaskView(sessions)))
}

func (s *mainState) openPetSession(id string) {
	s.mu.Lock()
	sessions := s.sessions
	online := s.bootStatus.State == harness.Ready && s.dshMuxReady
	if sessions == nil || !online {
		s.mu.Unlock()
		s.refreshPetTask()
		return
	}
	task := pet.TaskFromSelection(online, petTaskView(sessions))
	// Recheck the live source: an old pet link cannot open a different workspace,
	// a deleted session, or whichever conversation happens to be selected now.
	if id == "" || task.SessionID != id {
		s.mu.Unlock()
		s.refreshPetTask()
		return
	}
	s.mu.Unlock()
	s.activatePetConversation(sessions, id)
}

// The callers validate either the displayed task identity or the current
// authenticated Whale ensure result before changing the visible conversation.
func (s *mainState) activatePetConversation(sessions *session.Store, id string) {
	s.mu.Lock()
	s.setMainRouteLocked(routeConversation)
	s.chatPaneTab = "chat"
	win := s.win
	s.mu.Unlock()
	s.syncMainRouteResources()
	sessions.Select(id)
	s.showMainWindow()
	if win != nil {
		win.Update(func() {})
	}
}

// openPetChat is an explicit entry into Whale's own persistent conversation,
// distinct from openPetSession (which returns to the displayed task).
func (s *mainState) openPetChat() {
	s.mu.Lock()
	p, sessions, cfg, win, host := s.desktopPet, s.sessions, s.cfgStore, s.win, s.bootStatus
	ready := !s.quitting && s.dshMuxReady && host.State == harness.Ready
	s.mu.Unlock()
	if p == nil {
		return
	}
	ctx, finish := p.StartChat()
	if ctx == nil {
		return
	}
	if cfg == nil || !cfg.Get().WhaleAssistantEnabled {
		finish(i18n.T(i18n.KeyCmdWhaleAssistantIsDisabled))
		return
	}
	if !ready || sessions == nil || !petTaskView(sessions).ClientReady || win == nil {
		finish(i18n.T(i18n.KeyCmdHostOffline2))
		return
	}
	selected := petTaskView(sessions).SelectedID
	go func() {
		id, err := pet.EnsureChatSession(ctx, host.Endpoint.Origin, host.Endpoint.Cookie)
		win.Update(func() {
			s.mu.Lock()
			now := s.bootStatus
			current := !s.quitting && s.win == win && s.desktopPet == p && s.sessions == sessions && s.cfgStore == cfg && s.dshMuxReady && now.State == harness.Ready && now.Generation == host.Generation && now.Endpoint.Origin == host.Endpoint.Origin && now.Endpoint.Cookie == host.Endpoint.Cookie
			s.mu.Unlock()
			if !current || !cfg.Get().WhaleAssistantEnabled {
				finish(i18n.T(i18n.KeyCmdConnectionChanged))
				return
			}
			if petTaskView(sessions).SelectedID != selected {
				finish(i18n.T(i18n.KeyCmdConversationChanged))
				return
			}
			if err != nil {
				// Host bodies/errors may contain URLs or private data. Do not publish them
				// to the local renderer or silently substitute the current task session.
				finish(i18n.T(i18n.KeyCmdPetChatUnavailable))
				return
			}
			if !finish(i18n.T(i18n.KeyCmdPetChatOpened)) {
				return
			}
			s.activatePetConversation(sessions, id)
			sessions.RefreshList(context.Background())
		})
	}()
}

// petTaskView reads the pet task strip's selection. It used to call
// Store.Snapshot(), first every frame and then throttled to 500ms; on a long
// session each call cloned the whole transcript (hundreds of MB per second, see
// tmp/perf-20261029). The strip only needs the selection summary.
func petTaskView(store *session.Store) session.SelectionSummary {
	if store == nil {
		return session.SelectionSummary{}
	}
	return store.SelectionSummary()
}
