package main

import (
	"errors"
	"fmt"
	"whaleisle/internal/ui/i18n"

	"github.com/egoist/mygo"
	desktopwebview "whaleisle/internal/desktop/webview"
	browserpreviewui "whaleisle/internal/ui/browserpreview"
	"whaleisle/internal/ui/files"
	"whaleisle/internal/ui/frame"
	termui "whaleisle/internal/ui/terminal"
)

// terminalTargetHandler is created on the UI thread for the currently painted
// native terminal. Its cwd is permanently captured from that instance, never
// substituted with a newly selected session or a shell-reported directory.
func (s *mainState) terminalTargetHandler(win *mygo.Window, m frame.Model, reveal func(string)) func(string) error {
	panel, sessions := m.Terminal, m.Store
	if panel == nil || sessions == nil {
		return nil
	}
	cwd := panel.Workspace()
	before := sessions.Published().Value
	workspace := sessions.WorkspaceCwd()
	s.mu.Lock()
	host := s.bootStatus
	s.mu.Unlock()
	valid := func() bool {
		s.mu.Lock()
		current := !s.quitting && s.win == win && s.sessions == sessions && s.terminalPanel == panel &&
			s.bootStatus.Generation == host.Generation && s.bootStatus.State == host.State &&
			s.bootStatus.Endpoint.Origin == host.Endpoint.Origin && s.bootStatus.Endpoint.Cookie == host.Endpoint.Cookie
		s.mu.Unlock()
		if !current || win == nil || win.IsDestroyed() || panel.Workspace() != cwd || m.WorkspaceRoot != cwd {
			return false
		}
		now := sessions.Published().Value
		if now.SelectedID != before.SelectedID || now.SelectedCwd != before.SelectedCwd || sessions.WorkspaceCwd() != workspace {
			return false
		}
		s.dshMu.Lock()
		client := s.dshClient
		s.dshMu.Unlock()
		return fmt.Sprintf("%p\x00%s", client, now.SelectedID) == m.FileBindingID
	}
	return func(selection string) error {
		return termui.OpenSelectionTarget(selection, cwd, termui.SelectionTargetActions{
			Valid: valid,
			OpenBrowser: func(raw string) error {
				normalized := browserpreviewui.NormalizeURL(raw)
				if normalized == "" {
					return errors.New(i18n.T(i18n.KeyCmdInvalidHTTPURL))
				}
				if m.Sizes != nil && m.Sizes.Workspace != nil && m.NewWorkspaceBrowser != nil {
					if err := m.Sizes.Workspace.QueueTerminalPreview("", normalized, valid, m.NewWorkspaceBrowser); err != nil {
						return err
					}
					if m.RightPaneTab != nil {
						// Keep the initiating resource selected until the queued
						// preview is applied; only reveal the containing dock.
						reveal(*m.RightPaneTab)
					}
				} else {
					// The pure application shell has no conversation dock.
					s.showMainBrowser(normalized)
				}
				return nil
			},
			OpenExternal: func(raw string) error {
				normalized := browserpreviewui.NormalizeURL(raw)
				if normalized == "" {
					return errors.New(i18n.T(i18n.KeyCmdInvalidHTTPURL))
				}
				return desktopwebview.OpenExternal(normalized)
			},
			OpenPath: func(path string, line int) error {
				model := terminalFilesModel(m, cwd, before.SelectedID)
				handled, err := files.OpenPresentedPath(model, path)
				if err != nil {
					return err
				}
				if !handled {
					return errors.New(i18n.T(i18n.KeyCmdTerminalPathUnavailable))
				}
				if line > 0 {
					files.RequestLine(model, line)
				} // Deferred by F05 until the text read completes.
				if m.FileTabs != nil {
					m.FileTabs.Plans.ShowFiles(before.SelectedID)
				}
				reveal("files")
				return nil
			},
		})
	}
}

// terminalFilesModel is the file preview a terminal link opens: it shares the
// pane's tabs and editor state and, unlike the remote navigation model, writes
// into this terminal's local workspace. The save queue still re-reads the file
// and refuses a write when it changed on disk.
func terminalFilesModel(m frame.Model, cwd, sessionID string) files.Model {
	return files.Model{
		BindingID: m.FileBindingID, SessionID: sessionID, WorkspaceRoot: cwd,
		Tabs: m.FileTabs, SelectedFile: m.SelectedFile,
		Preview: m.FilePreview, PreviewErr: m.FilePreviewErr,
		Editing: m.FileEditing, EditDraft: m.FileEditDraft, EditStatus: m.FileEditStatus,
		StatNote: m.FileStatNote, EditViewMode: m.FileEditViewMode, EditSplit: m.FileEditSplit,
		OnSaveEdit: m.FileTabs.LocalTextWriter(m.FileBindingID, cwd),
	}
}
