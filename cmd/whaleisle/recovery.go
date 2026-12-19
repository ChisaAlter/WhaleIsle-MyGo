package main

import (
	"encoding/json"
	"fmt"
	"log"
	"math"
	"strings"

	"github.com/egoist/mygo"
	launcherctl "whaleisle/internal/app/launcher"
	"whaleisle/internal/errcopy"
	"whaleisle/internal/recovery"
	"whaleisle/internal/store/session"
	"whaleisle/internal/ui/composer"
	"whaleisle/internal/ui/files"
	"whaleisle/internal/ui/frame"
	"whaleisle/internal/ui/i18n"
)

func resumeText(zh, en string) string {
	return i18n.Pick(zh, en)
}

// openResume runs after the ordinary layout defaults, before starting the Host.
// Loading a resume file never writes an editor buffer or executes a command.
func (s *mainState) openResume(dir string) {
	s.openResumeForProfile(launcherctl.ProfileHandle{UserData: dir})
}

func (s *mainState) openResumeForProfile(profile launcherctl.ProfileHandle) {
	store, saved, exists, err := profile.OpenRecoveryStore()
	s.mu.Lock()
	defer s.mu.Unlock()
	if err != nil {
		log.Printf("resume: open %s: %v", profile.UserData, err)
		s.resumeError = errcopy.Sentence(err)
		return
	}
	if !exists {
		s.resumeStore = store
		return
	}
	drafts := make(map[string]*composer.DraftState, len(saved.Drafts))
	for key, raw := range saved.Drafts {
		draft, err := composer.RestoreDraftChecked(raw)
		if err != nil {
			log.Printf("resume: restore draft %q from %s: %v", key, store.Path(), err)
			s.resumeError = errcopy.Sentence(err)
			return
		}
		drafts[key] = draft
	}
	var stagedFiles files.Tabs
	if err := stagedFiles.Restore(saved.Files); err != nil {
		log.Printf("resume: restore files from %s: %v", store.Path(), err)
		s.resumeError = errcopy.Sentence(err)
		return
	}
	l := saved.Layout
	nextLayout := s.layout
	if finiteSize(l.TranscriptWidth, 1, 100000) {
		nextLayout.TranscriptWidth = l.TranscriptWidth
	}
	// Older snapshots have no expanded preference: retain the configured width.
	nextLayout.SidebarExpanded = nextLayout.Sidebar
	if finiteSize(l.SidebarExpanded, 264, 420) {
		nextLayout.SidebarExpanded = l.SidebarExpanded
	}
	if l.Sidebar == 0 {
		nextLayout.Sidebar = 0
	} else if finiteSize(l.Sidebar, 264, 420) {
		nextLayout.Sidebar = l.Sidebar
	}
	if finiteSize(l.Right, 300, 3000) {
		nextLayout.Right = l.Right
	}
	nextTerminalSavedBottom := s.terminalSavedBottom
	if finiteSize(l.Bottom, 80, 1600) {
		nextTerminalSavedBottom = l.Bottom
	}
	nextTerminalVisible := s.terminalVisible
	nextTerminalResumePending := s.terminalResumePending
	if l.TerminalOpen {
		nextTerminalVisible = true
		nextLayout.Bottom = nextTerminalSavedBottom
		nextTerminalResumePending = true
	}
	if finiteSize(l.RightTree, 60, 2000) {
		nextLayout.RightTree = l.RightTree
	}
	nextFilesPaneOpen := l.RightOpen
	nextRightPaneTab := s.rightPaneTab
	if l.RightTab == "files" || l.RightTab == "diff" || l.RightTab == "agents" || l.RightTab == "browser" || l.RightTab == "host-terminal" {
		nextRightPaneTab = l.RightTab
	}
	nextChatPaneTab := s.chatPaneTab
	if l.ChatTab == "chat" || l.ChatTab == "trajectory" {
		nextChatPaneTab = l.ChatTab
	}
	nextPlanBoardOpen := l.PlanOpen
	nextTodoPanelCollapsed := l.TodoCollapsed
	proj := s.workspaceProjectionLocked()
	proj.Sizes = &nextLayout
	proj.RightPaneTab = &nextRightPaneTab
	if len(saved.Files) > 0 {
		proj.FileTabs = &stagedFiles
	}
	layouts, err := parseWorkspaceSessions(saved, nextLayout.Right, nextLayout.RightTree, proj)
	if err != nil {
		stagedFiles.Dispose()
		log.Printf("resume: restore workspace sessions from %s: %v", store.Path(), err)
		s.resumeError = errcopy.Sentence(err)
		return
	}
	// All subfields validated; commit recovery state and bind store atomically.
	s.resumeStore = store
	s.resumePendingSession = saved.SelectedSession
	s.resumeWorkspace = saved.Workspace
	s.composerDrafts = drafts
	if len(saved.Files) > 0 {
		s.fileTabs.Dispose()
		s.fileTabs = stagedFiles
	}
	s.markFileTabsMutatedLocked()
	s.layout = nextLayout
	s.terminalSavedBottom = nextTerminalSavedBottom
	s.terminalVisible = nextTerminalVisible
	s.terminalResumePending = nextTerminalResumePending
	s.filesPaneOpen = nextFilesPaneOpen
	s.rightPaneTab = nextRightPaneTab
	s.chatPaneTab = nextChatPaneTab
	s.planBoardOpen = nextPlanBoardOpen
	s.todoPanelCollapsed = nextTodoPanelCollapsed
	s.workspaceSessions = layouts
	// No layout is active until the actual selected session is known. The
	// recovered session's tree cannot leak into the temporary empty selection.
	s.layout.Workspace = &frame.WorkspacePanes{}
	// Terminal height is remembered, but a previous shell command is never replayed.
}
func finiteSize(v, min, max float32) bool {
	return !math.IsNaN(float64(v)) && !math.IsInf(float64(v), 0) && v >= min && v <= max
}

// restoreResumeSelection waits for a successful list on the saved workspace.
// It does not send a prompt or create a missing session.
func (s *mainState) restoreResumeSelection() {
	s.mu.Lock()
	id, workspace, sessions := s.resumePendingSession, s.resumeWorkspace, s.sessions
	current := ""
	if s.cfgStore != nil {
		current = s.cfgStore.Get().Workspace
	}
	s.mu.Unlock()
	if id == "" || sessions == nil {
		return
	}
	snap := sessions.SelectionSummary()
	if !snap.ClientReady || snap.ListLoading || snap.ListErr != nil {
		return
	}
	// The initial empty snapshot arrives before RefreshList is scheduled.
	if !sessions.HasListedItems() {
		return
	}
	s.mu.Lock()
	s.resumePendingSession = ""
	s.mu.Unlock()
	if snap.SelectedID != "" && snap.SelectedID != id && !sessions.SelectedIsAutoDefault() {
		return
	}
	if workspace != current {
		sessions.SetLastAction(i18n.T(i18n.KeyCmdRecoveredDraftsWereKeptTheWorkspaceCha))
		return
	}
	if snap.SelectedID == id {
		return
	}
	if sessions.HasListedSession(id) {
		sessions.Select(id)
		return
	}
	sessions.SetLastAction(i18n.T(i18n.KeyCmdThePreviousSessionIsNotInTheCurrentL))
}

func (s *mainState) saveResume() error {
	s.mu.Lock()
	resumeErr := s.resumeError
	interactions := s.interactions
	checkpoint := s.resumeCheckpoint
	win := s.win
	s.mu.Unlock()
	if resumeErr != "" {
		return fmt.Errorf("%s", resumeErr)
	}
	if checkpoint != nil {
		checkpoint.pause()
		defer checkpoint.resume()
	}
	// Flush outside mainState.mu: the draft writer owns a separate serial lock
	// and its resume callback must finish before the final combined snapshot.
	if interactions != nil {
		if err := interactions.FlushQuestionDraftPersistence(); err != nil {
			return err
		}
	}
	var next recovery.State
	var store *recovery.Store
	var err error
	capture := func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		store = s.resumeStore
		next, err = s.captureResumeOwnedLocked()
	}
	// Protected quit can originate on a worker. Mutable native editor/pane
	// state is always captured on its UI owner, never by that worker.
	if win != nil {
		mygo.RunOnMain(capture)
	} else {
		capture() // Non-UI callers own their isolated state directly.
	}
	if err != nil {
		return err
	}
	err = store.Update(func(v *recovery.State) { applyResumeOwned(v, next) })
	if err == nil && checkpoint != nil {
		checkpoint.acceptFinal(next)
	}
	return err
}

// Called only on the native UI thread (or an isolated non-UI owner), with mu
// held. Each serialized payload is detached before a disk worker receives it.
func (s *mainState) captureResumeOwnedLocked() (recovery.State, error) {
	if s.resumeError != "" {
		return recovery.State{}, fmt.Errorf("%s", s.resumeError)
	}
	if s.resumeStore == nil {
		return recovery.State{}, fmt.Errorf("%s", i18n.T(i18n.KeyCmdResumeStorageUnavailable))
	}
	next := recovery.State{Version: 1}
	if s.cfgStore != nil {
		next.Workspace = s.cfgStore.Get().Workspace
	}
	if s.sessions != nil {
		next.SelectedSession = s.sessions.SelectedSessionID()
	}
	if s.resumePendingSession != "" {
		next.SelectedSession = s.resumePendingSession
	}
	bottom := s.terminalSavedBottom
	if s.terminalVisible && s.layout.Bottom > 80 {
		bottom = s.layout.Bottom
	}
	next.Layout = recovery.Layout{TranscriptWidth: s.layout.TranscriptWidth, Sidebar: s.layout.Sidebar, SidebarExpanded: s.layout.SidebarExpanded, Right: s.layout.Right, Bottom: bottom, TerminalOpen: s.terminalVisible, RightTree: s.layout.RightTree, RightOpen: s.filesPaneOpen, RightTab: s.rightPaneTab, ChatTab: s.chatPaneTab, PlanOpen: s.planBoardOpen, TodoCollapsed: s.todoPanelCollapsed}
	next.Layout.WorkspacePanes = s.exportWorkspaceSessionsLocked()
	next.Drafts = make(map[string]json.RawMessage, len(s.composerDrafts))
	for key, draft := range s.composerDrafts {
		if draft != nil {
			next.Drafts[key] = draft.SaveDraft()
		}
	}
	files, err := s.fileTabs.Export()
	if err != nil {
		return recovery.State{}, err
	}
	next.Files = files
	return next, nil
}

// Question drafts have their own serialized writer. A combined UI checkpoint
// may never overwrite a newer question write with an earlier captured field.
func applyResumeOwned(v *recovery.State, next recovery.State) {
	previousDrafts := v.Drafts
	v.Workspace, v.SelectedSession, v.Layout, v.Files = next.Workspace, next.SelectedSession, next.Layout, next.Files
	v.Drafts = make(map[string]json.RawMessage, len(next.Drafts))
	for key, raw := range next.Drafts {
		v.Drafts[key] = raw
	}
	// Keep terminal request identities until the same committed UI checkpoint
	// no longer contains their detached snapshot. This makes retirement atomic
	// with UI recovery and keeps the journal bounded by unresolved operations.
	var pending session.SubmissionRecovery
	if len(v.Submissions) == 0 || json.Unmarshal(v.Submissions, &pending) != nil {
		return
	}
	active := make(map[string]bool)
	sequences := make(map[string]uint64)
	for key, raw := range next.Drafts {
		var draft struct {
			Sends        []struct{ RequestID string }
			SendSequence uint64
		}
		if json.Unmarshal(raw, &draft) == nil {
			sequences[key] = draft.SendSequence
			for _, send := range draft.Sends {
				active[send.RequestID] = true
			}
		}
	}
	for id, record := range pending.Records {
		sequence := sequences[record.DraftKey]
		if record.DraftKey == "" && record.SessionID != "" {
			// A confirmed first send moves the scratch composer to its newly
			// created session, retaining the same submission sequence even if
			// a fresh scratch composer reoccupies the empty draft key.
			sequence = max(sequence, sequences[record.SessionID])
		}
		if record.DraftSequence > 0 && sequence < record.DraftSequence {
			// A deferred pre-send checkpoint must not overwrite the atomic
			// request/draft record or retire its newer terminal tombstone.
			if prior, ok := previousDrafts[record.DraftKey]; ok {
				v.Drafts[record.DraftKey] = prior
			}
			continue
		}
		if !active[id] && (record.Phase == "confirmed" || record.Phase == "failed") {
			delete(pending.Records, id)
		}
	}
	if raw, err := json.Marshal(pending); err == nil {
		v.Submissions = raw
	}
}

// A normal quit must not silently discard an unsaved editor/composer. Default
// action is to keep the window open so the user can resolve the disk problem.
func (s *mainState) saveResumeBeforeClose(win *mygo.Window) bool {
	s.mu.Lock()
	hasFontEditor := s.appearanceEditor != nil
	s.mu.Unlock()
	if hasFontEditor {
		mygo.RunOnMain(func() { s.flushInactiveGeneralFontEdits(true) })
	}
	confirmUnsaved := func(title string, err error) bool {
		return s.askConfirmBlocking(confirmAskRequest{Owner: win,
			Title:       title,
			Body:        strings.Join([]string{errcopy.Sentence(err), i18n.T(i18n.KeyCmdTheOriginalFileWasNotOverwrittenKeepT)}, "\n\n"),
			CancelLabel: i18n.T(i18n.KeyCmdKeepWindowOpen), ConfirmLabel: i18n.T(i18n.KeyCmdQuitWithoutSaving), Danger: true})
	}
	if err := s.saveResume(); err != nil && !confirmUnsaved(i18n.T(i18n.KeyCmdCouldNotSaveResumeState), err) {
		return false
	}
	if err := s.flushPendingConfigWrites(); err != nil {
		return confirmUnsaved(i18n.T(i18n.KeySurfacesSettingsSaveFailed), err)
	}
	return true
}
