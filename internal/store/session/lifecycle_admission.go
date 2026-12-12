package session

import (
	"context"

	"whaleisle/internal/dsh"
	"whaleisle/internal/dsh/api"
)

func (s *Store) runCreateNoDirectorySession(ctx context.Context, client *dsh.Client, hostGeneration uint64, selectedID string, excludeIDs []string) {
	s.mu.Lock()
	currentHost := s.client == client && s.eventsGeneration == hostGeneration
	s.mu.Unlock()
	if !currentHost {
		return
	}
	id, err := s.CreateNoDirectorySession(ctx, excludeIDs...)
	s.mu.Lock()
	if s.client != client || s.eventsGeneration != hostGeneration {
		s.mu.Unlock()
		return
	}
	if err != nil {
		s.setLastActionFaultLocked("createNoDirSession", "no workspace folder: ", err)
		s.invalidateViewLocked()
		s.mu.Unlock()
		s.fire()
		return
	}
	changed := s.selectedID == selectedID && s.selectedID != id
	if changed {
		s.selectSessionLocked(id)
	}
	s.mu.Unlock()
	if changed {
		s.fire()
		s.refreshSelectedViews()
	}
}

// CreateWorkspaceOrScratchSession is the UI fallback used when a caller does
// not supply a higher-level OnCreateSession hook. It resolves registered Host
// workspace membership first and falls back to scratch only when no registered
// workspace exists on a ready Host.
func (s *Store) CreateWorkspaceOrScratchSession(ctx context.Context, expectedHost uint64) {
	s.mu.Lock()
	client := s.client
	hostGen := s.eventsGeneration
	workspaceReady := s.workspaceReady
	workspaceErr := s.workspaceErr
	workspaceID := s.newSessionWorkspaceIDLocked()
	selectedID := s.selectedID
	var existingIDs []string
	for _, it := range s.items {
		existingIDs = append(existingIDs, it.SessionID)
	}
	s.mu.Unlock()

	if client != nil && expectedHost != 0 && hostGen != expectedHost {
		return
	}
	if client != nil && workspaceID != "" {
		s.CreateSession(ctx)
		return
	}
	if client != nil && workspaceReady && workspaceErr == nil && workspaceID == "" {
		go s.runCreateNoDirectorySession(ctx, client, hostGen, selectedID, existingIDs)
		return
	}
	s.CreateSession(ctx)
}

func (s *Store) workspaceIDForCwdLocked(cwd string) string {
	key := hostPathKey(cwd)
	if key == "" {
		return ""
	}
	if ws, ok := s.workspaceMemberships[s.workspaceID]; ok && ws.WorkspaceID != "" && ws.WorkspaceID != "::scratch" && hostPathKey(ws.Path) == key {
		return ws.WorkspaceID
	}
	for _, ws := range s.workspaceRowsLocked() {
		if ws.WorkspaceID != "" && ws.WorkspaceID != "::scratch" && hostPathKey(ws.Path) == key {
			return ws.WorkspaceID
		}
	}
	return ""
}

func (s *Store) runCreateSession(ctx context.Context, client *dsh.Client, hostGeneration uint64, cwd, stagedPreset string) {
	s.mu.Lock()
	navigation, follow, selected := s.workspaceNavigationToken, s.followGeneration, s.selectedID
	s.mu.Unlock()
	s.runCreateSessionOwned(ctx, client, hostGeneration, cwd, stagedPreset, navigation, follow, selected)
}

func (s *Store) runCreateSessionOwned(ctx context.Context, client *dsh.Client, hostGeneration uint64, cwd, stagedPreset string, navigation, follow uint64, selected string) {
	s.mu.Lock()
	workspaceID := s.workspaceIDForCwdLocked(cwd)
	s.mu.Unlock()
	req := api.SessionCreateRequest{}
	if workspaceID != "" {
		req.WorkspaceId = &workspaceID
	} else if cwd != "" {
		req.Cwd = &cwd
	}
	if stagedPreset != "" {
		req.AgentPreset = &stagedPreset
	}
	var out api.SessionCreateValue
	err := client.Call(ctx, "session/create", map[string]any{"request": req}, &out)
	s.mu.Lock()
	if s.client != client || s.eventsGeneration != hostGeneration || s.workspaceNavigationToken != navigation || s.followGeneration != follow || s.selectedID != selected {
		s.mu.Unlock()
		return
	}
	if err != nil {
		s.setLastActionFaultLocked("createSession", "", err)
		s.invalidateViewLocked()
		s.mu.Unlock()
		s.fire()
		return
	}
	if stagedPreset != "" && s.stagedPresetLocked(cwd) == stagedPreset {
		delete(s.presetDraft.staged, filepathClean(cwd))
	}
	s.selectSessionLocked(out.SessionId)
	s.lastAction = "session created"
	s.mu.Unlock()
	s.fire()
	s.RefreshList(ctx)
	s.FollowSelected(ctx)
	s.InitializeDefaultModel(ctx)
}

func (s *Store) runForkSession(ctx context.Context, client *dsh.Client, hostGeneration uint64, sessionID string) {
	s.mu.Lock()
	navigation, follow, selected := s.workspaceNavigationToken, s.followGeneration, s.selectedID
	s.mu.Unlock()
	s.runForkSessionOwned(ctx, client, hostGeneration, sessionID, navigation, follow, selected)
}

func (s *Store) runForkSessionOwned(ctx context.Context, client *dsh.Client, hostGeneration uint64, sessionID string, navigation, follow uint64, selected string) {
	req := api.SessionForkRequest{SessionId: sessionID}
	var out struct {
		SessionId string `json:"sessionId"`
	}
	err := client.Call(ctx, "session/fork", map[string]any{"request": req}, &out)
	s.mu.Lock()
	if s.client != client || s.eventsGeneration != hostGeneration || s.workspaceNavigationToken != navigation || s.followGeneration != follow || s.selectedID != selected {
		s.mu.Unlock()
		return
	}
	if err != nil {
		s.setLastActionFaultLocked("createSession", "", err)
		s.invalidateViewLocked()
		s.mu.Unlock()
		s.fire()
		return
	}
	if out.SessionId != "" {
		s.selectSessionLocked(out.SessionId)
	}
	if s.lastAction != "session forked" {
		s.invalidateViewLocked()
	}
	s.lastAction = "session forked"
	s.mu.Unlock()
	s.fire()
	s.RefreshList(ctx)
	s.FollowSelected(ctx)
}
