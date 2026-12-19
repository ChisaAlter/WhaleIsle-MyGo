package frame

import (
	"github.com/egoist/mygo/ui"
	"whaleisle/internal/store/session"
)

type workspacePageRefresh struct {
	owner                            *session.Store
	binding, fileBinding, root, kind string
}

// Focus, not the last selected dock tab, determines a page command target.
// Committed bindings also resolve descendants without construction-order races.
func focusedWorkspacePage(c *ui.Context, m Model) *WorkspacePane {
	if m.WorkspacePage || m.Sizes == nil || m.Sizes.Workspace == nil {
		return nil
	}
	w := m.Sizes.Workspace
	n := w.Root.find(ui.FocusedValue(c, &w.focusedResource))
	if n == nil || n.First != nil {
		return nil
	}
	if n.Float != nil {
		if n.Float.Minimized {
			return nil
		}
		return n
	}
	if !m.RightPaneOpen {
		return nil
	}
	group := w.Root.dockGroup(n.ID)
	if group == nil || group.dockedLeaf() != n {
		return nil
	}
	return n
}

func splitFocusedWorkspacePage(c *ui.Context, m Model) {
	if n := focusedWorkspacePage(c, m); n != nil && n.Float == nil {
		w := m.Sizes.Workspace
		w.activateDockTab(n.ID)
		if m.RightPaneTab != nil {
			*m.RightPaneTab = n.Kind
		}
		splitWorkspaceDock(m, false)
	}
}

func maximizeFocusedWorkspacePage(c *ui.Context, m Model) {
	if n := focusedWorkspacePage(c, m); n != nil {
		workspacePaneMaximize(m, n)
	}
}

func closeFocusedWorkspacePage(c *ui.Context, m Model) {
	if m.OnCloseForegroundModal != nil && m.OnCloseForegroundModal() {
		return
	}
	// Unknown dialogs/menus retain ownership rather than closing a background
	// resource or the window. The top modal's own owner handles its close.
	if !c.MenuOverlayClear() {
		return
	}
	if n := focusedWorkspacePage(c, m); n != nil && m.Sizes.Workspace.canCloseResource(n) {
		workspacePaneClose(m, n)
		return
	}
	if m.OnCloseWindow != nil {
		m.OnCloseWindow()
	}
}

func refreshFocusedWorkspacePage(c *ui.Context, m Model) {
	if !c.MenuOverlayClear() {
		return
	}
	if n := focusedWorkspacePage(c, m); n != nil && n.refreshResource != nil {
		n.refreshResource()
	}
}

func workspaceFilesTargetForPane(m *Model, pane *WorkspacePane) WorkspaceFilesTarget {
	target := WorkspaceFilesTarget{
		WorkspaceRoot: m.WorkspaceRoot,
	}
	if m.Store != nil {
		selected := m.Store.SelectedSessionID()
		target.SessionID = selected
		target.RootSessionID = selected
	}
	if pane == nil {
		return target
	}
	target.PaneID = pane.ID
	if pane.SubagentChat != nil {
		target.RootSessionID = pane.SubagentChat.Root
		target.SubagentAddress = pane.SubagentChat.Address
		if pane.SubagentChat.Address.ChildSessionID != "" {
			target.SessionID = pane.SubagentChat.Address.ChildSessionID
		} else if pane.SubagentChat.Root != "" {
			target.SessionID = pane.SubagentChat.Root
		}
		return target
	}
	if pane.Files != nil && pane.Files.ProjectTarget != nil {
		target.SessionID = pane.Files.ProjectTarget.CoordinatorSessionID
		target.RootSessionID = pane.Files.ProjectTarget.CoordinatorSessionID
		target.WorkspaceRoot = pane.Files.ProjectTarget.Root
	}
	return target
}

func openFocusedQuickOpen(c *ui.Context, m *Model) {
	if m == nil || m.OnOpenQuickOpen == nil {
		return
	}
	var target WorkspaceFilesTarget
	if n := focusedWorkspacePage(c, *m); n != nil {
		target = workspaceFilesTargetForPane(m, n)
	} else if m.Sizes != nil && m.Sizes.Workspace != nil {
		if child := m.Sizes.Workspace.currentMainChildPtr(m); child != nil {
			target = workspaceFilesTargetForPane(m, child)
		} else {
			target = workspaceFilesTargetForPane(m, nil)
		}
	} else {
		target = workspaceFilesTargetForPane(m, nil)
	}
	m.OnOpenQuickOpen(target)
}

func openFocusedWorkspaceFiles(c *ui.Context, m *Model) {
	if m == nil || m.OnOpenWorkspaceFiles == nil {
		return
	}
	var target WorkspaceFilesTarget
	if n := focusedWorkspacePage(c, *m); n != nil {
		target = workspaceFilesTargetForPane(m, n)
		w := m.Sizes.Workspace
		if n.Float != nil {
			if n.Kind == "files" {
				w.activateDockTab(n.ID)
				w.focusPending = n.ID
			}
		} else if opened := w.selectKind(n, "files"); opened != nil {
			w.focusPending = opened.ID
			target.PaneID = opened.ID
		}
	} else if m.Sizes != nil && m.Sizes.Workspace != nil {
		if child := m.Sizes.Workspace.currentMainChildPtr(m); child != nil {
			target = workspaceFilesTargetForPane(m, child)
		} else {
			target = workspaceFilesTargetForPane(m, nil)
		}
	} else {
		target = workspaceFilesTargetForPane(m, nil)
	}
	m.OnOpenWorkspaceFiles(target)
}

// A page command can arrive in NavigationShell before frame.View projects the
// current adapter. Record its owner now and execute when this occurrence binds
// its current model below that projection. Running a previous-frame reader
// immediately would let the adapter overwrite its newly created read state.
func bindWorkspacePageRefresh(m Model, refresh func()) {
	n := m.workspacePane
	if n == nil || m.Store == nil || m.Sizes == nil || m.Sizes.Workspace == nil {
		return
	}
	w, owner := m.Sizes.Workspace, m.Store
	binding := owner.PlanHistoryBinding()
	request := workspacePageRefresh{owner: owner, binding: binding, fileBinding: m.FileBindingID, root: m.WorkspaceRoot, kind: n.Kind}
	n.refreshResource = func() {
		if w.Root.find(n.ID) != n || owner.PlanHistoryBinding() != binding {
			return
		}
		n.refreshPending = &request
	}
	pending := n.refreshPending
	n.refreshPending = nil
	if pending != nil && *pending == request {
		refresh()
	}
}
