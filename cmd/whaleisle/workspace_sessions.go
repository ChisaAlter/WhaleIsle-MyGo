package main

import (
	"encoding/json"
	"fmt"

	"whaleisle/internal/recovery"
	"whaleisle/internal/store/session"
	"whaleisle/internal/ui/frame"
)

// The configured workspace scopes session IDs across different Host projects.
// Unlike the binding token, this key is stable across reconnects and restarts.
func workspaceSessionKey(scope, workspace, session string) string {
	raw, _ := json.Marshal([3]string{scope, workspace, session})
	return string(raw)
}

type workspaceSessionLayout struct {
	restoreReadScope string
	restoreReadRoot  string
	Panes            *frame.WorkspacePanes `json:"-"`
	Saved            json.RawMessage       `json:"panes"`
	Open             bool                  `json:"open"`
	Tab              string                `json:"tab"`
	Right            float32               `json:"right"`
	Tree             float32               `json:"tree"`
}

type workspaceSessionLayouts struct {
	Version   int                                `json:"version"`
	BySession map[string]*workspaceSessionLayout `json:"bySession"`
	active    string
}

func (s *mainState) workspaceProjectionLocked() frame.Model {
	return frame.Model{Sizes: &s.layout, FileTabs: &s.fileTabs,
		FileExpanded: &s.fileExpanded, SelectedFile: &s.selectedFile,
		FileFilter: &s.fileFilter, FilePreview: &s.filePreview,
		FilePreviewErr: &s.filePreviewErr, FileEditDraft: &s.fileEditDraft,
		FileEditStatus: &s.fileEditStatus, FileStatNote: &s.fileStatNote,
		FileEditing: &s.fileEditing, FileEditViewMode: &s.fileEditViewMode,
		FileEditSplit: &s.fileEditSplit, FilePreviewList: &s.filePreviewList,
		RightPaneTab: &s.rightPaneTab, DiffPath: &s.diffPath,
		DiffText: &s.diffText, DiffErr: &s.diffErr, GitWorkbench: &s.gitWorkbench, WorkspaceRoot: s.gitWorkbench.Root}
}

func (s *mainState) captureWorkspaceSessionLocked() {
	if s.workspaceSessions.BySession == nil || s.workspaceSessions.active == "" {
		return
	}
	entry := s.workspaceSessions.BySession[s.workspaceSessions.active]
	if entry == nil {
		return
	}
	entry.Panes = s.layout.Workspace
	entry.Panes.CaptureSessionProjection(s.workspaceProjectionLocked())
	entry.Open, entry.Tab = s.filesPaneOpen, s.rightPaneTab
	entry.Right, entry.Tree = s.layout.Right, s.layout.RightTree
}

// Called under state.mu before frame-local adapters are copied or rebound.
// Returns an optional cleanup callback to run immediately after releasing s.mu.
func (s *mainState) selectWorkspaceSessionLocked() func() {
	scope, workspace, session := "", "", ""
	if s.cfgStore != nil {
		workspace = s.cfgStore.Get().Workspace
	}
	if s.sessions != nil {
		session = s.sessions.SelectedSessionID()
		scope = s.sessions.WorkspaceLayoutScope()
	}
	s.restoreSavedAgentReadersLocked(scope, workspace)
	return s.switchWorkspaceSessionLocked(scope, workspace, session)
}

func (s *mainState) switchWorkspaceSessionLocked(scope, workspace, session string) func() {
	if s.layout.Workspace == nil {
		s.layout.Workspace = &frame.WorkspacePanes{}
	}
	key := workspaceSessionKey(scope, workspace, session)
	layouts := &s.workspaceSessions
	if layouts.BySession == nil {
		layouts.Version = 1
		layouts.BySession = map[string]*workspaceSessionLayout{key: {Panes: s.layout.Workspace}}
		layouts.active = key
		s.captureWorkspaceSessionLocked()
		return nil
	}
	if layouts.active == key {
		return nil
	}
	s.captureWorkspaceSessionLocked()
	s.layout.Workspace.SuspendSession()
	s.hostTerminalUI.Observe(&s.hostTerminals, "", false)
	reclaim := s.detachTransientWebSurfacesLocked()
	entry := layouts.BySession[key]
	if entry == nil && scope != "" {
		legacyKey := workspaceSessionKey("legacy", workspace, session)
		if legacy := layouts.BySession[legacyKey]; legacy != nil {
			entry = legacy
			layouts.BySession[key] = entry
			delete(layouts.BySession, legacyKey)
		}
	}
	if entry == nil {
		entry = &workspaceSessionLayout{Panes: &frame.WorkspacePanes{}, Tab: "guide", Right: s.layout.Right, Tree: s.layout.RightTree}
		layouts.BySession[key] = entry
	}
	layouts.active = key
	s.layout.Workspace = entry.Panes
	s.filesPaneOpen, s.rightPaneTab = entry.Open, entry.Tab
	s.layout.Right, s.layout.RightTree = entry.Right, entry.Tree
	s.layout.Workspace.PublishSessionProjection(s.workspaceProjectionLocked())
	s.markWorkspaceProjectionMutatedLocked()
	s.fileOpenWithFor, s.fileOpenWithApps = "", nil
	return reclaim
}

func (s *mainState) restoreWorkspaceSessions(saved recovery.State) error {
	layouts, err := parseWorkspaceSessions(saved, s.layout.Right, s.layout.RightTree, s.workspaceProjectionLocked())
	if err != nil {
		return err
	}
	s.workspaceSessions = layouts
	// No layout is active until the actual selected session is known. The
	// recovered session's tree cannot leak into the temporary empty selection.
	s.layout.Workspace = &frame.WorkspacePanes{}
	return nil
}

func parseWorkspaceSessions(saved recovery.State, defaultRight, defaultTree float32, legacyProjection frame.Model) (workspaceSessionLayouts, error) {
	raw := saved.Layout.WorkspacePanes
	var envelope struct {
		BySession json.RawMessage `json:"bySession"`
	}
	if len(raw) != 0 {
		if err := json.Unmarshal(raw, &envelope); err != nil {
			return workspaceSessionLayouts{}, err
		}
	}
	layouts := workspaceSessionLayouts{Version: 1, BySession: map[string]*workspaceSessionLayout{}}
	if len(envelope.BySession) != 0 {
		if err := json.Unmarshal(raw, &layouts); err != nil {
			return workspaceSessionLayouts{}, err
		}
		if layouts.BySession == nil {
			return workspaceSessionLayouts{}, fmt.Errorf("missing session layouts")
		}
		if layouts.Version != 1 {
			return workspaceSessionLayouts{}, fmt.Errorf("unsupported session layout version %d", layouts.Version)
		}
		for key, entry := range layouts.BySession {
			if entry == nil {
				return workspaceSessionLayouts{}, fmt.Errorf("invalid session layout %q", key)
			}
			panes, err := frame.RestoreWorkspacePanes(entry.Saved)
			if err != nil {
				return workspaceSessionLayouts{}, fmt.Errorf("session layout %q: %w", key, err)
			}
			if panes == nil {
				panes = &frame.WorkspacePanes{}
			}
			entry.Panes = panes
			var route [3]string
			if json.Unmarshal([]byte(key), &route) == nil && route[0] != "" && route[0] != "legacy" {
				entry.restoreReadScope, entry.restoreReadRoot = route[0], route[2]
			}
			if !finiteSize(entry.Right, 300, 3000) {
				entry.Right = defaultRight
			}
			if !finiteSize(entry.Tree, 60, 2000) {
				entry.Tree = defaultTree
			}
		}
	} else {
		panes, err := frame.RestoreWorkspacePanes(raw)
		if err != nil {
			return workspaceSessionLayouts{}, err
		}
		if panes == nil || panes.Root == nil {
			panes = &frame.WorkspacePanes{}
			// Pre-pane snapshots stored editor drafts only in State.Files.
			panes.CaptureSessionProjection(legacyProjection)
		}
		l := saved.Layout
		layouts.BySession[workspaceSessionKey("legacy", saved.Workspace, saved.SelectedSession)] = &workspaceSessionLayout{Panes: panes, Open: l.RightOpen, Tab: l.RightTab, Right: defaultRight, Tree: defaultTree}
	}
	return layouts, nil
}

func (s *mainState) exportWorkspaceSessionsLocked() json.RawMessage {
	if s.workspaceSessions.BySession == nil {
		return s.layout.Workspace.Export()
	}
	s.captureWorkspaceSessionLocked()
	for _, entry := range s.workspaceSessions.BySession {
		entry.Saved = entry.Panes.Export()
	}
	raw, _ := json.Marshal(s.workspaceSessions)
	return raw
}

func (s *mainState) disposeWorkspaceSessions() {
	if s.workspaceSessions.BySession == nil {
		s.layout.Workspace.DisposeContent()
		return
	}
	activeDisposed := false
	for _, entry := range s.workspaceSessions.BySession {
		if entry == nil || entry.Panes == nil {
			continue
		}
		if entry.Panes == s.layout.Workspace {
			activeDisposed = true
		}
		entry.Panes.DisposeContent()
	}
	if !activeDisposed && s.layout.Workspace != nil {
		s.layout.Workspace.DisposeContent()
	}
}

// newSessionStoreLocked creates a session store with trajectory projection
// disabled unless the Trajectory tab is already active, so normal chat
// streaming avoids eager trajectory cloning.
func (s *mainState) newSessionStoreLocked() *session.Store {
	store := session.New()
	store.SetTrajectoryEnabled(s.chatPaneTab == "trajectory")
	store.SetStreamingSplitEnabled(true)
	return store
}

// replaceSessionsLocked installs next as the session store and releases the
// frame memory the previous store owned. Every store installation goes through
// here, so a replaced store cannot stay reachable through that bookkeeping.
func (s *mainState) replaceSessionsLocked(next *session.Store) {
	if previous := s.sessions; previous != nil && previous != next {
		frame.ForgetExternalAccount(previous)
	}
	s.sessions = next
}

// Only records that arrived with a durable Host scope are eligible. Legacy
// layout migration cannot retroactively prove the saved child belonged here.
func (s *mainState) restoreSavedAgentReadersLocked(scope, workspace string) {
	if s.sessions == nil || scope == "" {
		return
	}
	for key, entry := range s.workspaceSessions.BySession {
		if entry == nil || entry.restoreReadScope != scope || entry.restoreReadRoot == "" {
			continue
		}
		var route [3]string
		if json.Unmarshal([]byte(key), &route) != nil || route[0] != scope || route[1] != workspace || route[2] != entry.restoreReadRoot {
			continue
		}
		entry.Panes.RestoreRetainedAgentReaders(s.sessions, scope, entry.restoreReadRoot)
	}
}
