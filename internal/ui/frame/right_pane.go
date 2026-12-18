package frame

import (
	"context"
	"fmt"
	"strings"

	"github.com/egoist/mygo/ui"

	"whaleisle/internal/store/session"
	"whaleisle/internal/ui/agents"
	captainui "whaleisle/internal/ui/captain"
	"whaleisle/internal/ui/chrome"
	"whaleisle/internal/ui/design"
	"whaleisle/internal/ui/diffsurface"
	"whaleisle/internal/ui/filelink"
	"whaleisle/internal/ui/files"
	"whaleisle/internal/ui/projects"
	remoteui "whaleisle/internal/ui/remote"
	termui "whaleisle/internal/ui/terminal"
	"whaleisle/internal/ui/theme"
)

func (m Model) gitUnavailable() string {
	if m.GitUnavailable != "" {
		return m.GitUnavailable
	}
	if m.WorkspaceRoot != "" && m.GitScopeCurrent != nil && !m.GitScopeCurrent() {
		return paneLabel("无法确认这个工作区是本机工作区。不会运行本机 Git。", "Git needs a verified local workspace. Local Git was not run.")
	}
	return ""
}

func rightPane(c *ui.Context, m Model) {
	t := tk(c)
	border := t.Border

	tab := "files"
	if m.RightPaneTab != nil {
		switch *m.RightPaneTab {
		case "guide", "project-team", "custom-panels", "session-inspector-log", "changes-review", "subagentchat", "plan", "diff", "agents", "team", "browser", "host-terminal", "schedule-task", "captain":
			tab = *m.RightPaneTab
		}
	}

	artifact := ui.Column(c.Key("frame-right-pane:" + tab)).Label(archiveText("皮肤产物边界", "Skin artifact boundary")).Fill().MinWidth(0)
	prefs := chrome.BackdropPreferences()
	transparentBackdrop := prefs.Transparent && chrome.BackdropHasWallpaper()
	glassRightPane := chrome.BackdropActive() && !transparentBackdrop
	rightGlassHairline := false
	rightHairlineColor := border
	if layout := theme.ResolvedSkinLayout(m.ThemeID, m.SystemDark); layout.Active() {
		if layout.Skin != theme.SkinCodex && chrome.BackdropActive() {
			if glassRightPane {
				chrome.GlassSurface(artifact, t.Sidebar, chrome.MaterialPanel).Radius(0).Padding(0).Clip()
			} else {
				artifact.Background(ui.Transparent).Radius(0).Padding(0).Clip()
			}
			rightGlassHairline = true
			rightHairlineColor = theme.Color(layout.SidebarBorderColor)
		} else {
			artifact.Background(theme.Color(layout.ChatBackground)).Radius(0).Padding(0).Clip()
			artifact.DrawOver(func(p *ui.Painter, r ui.Rect) {
				p.Fill(ui.Rect{X: r.X, Y: r.Y, W: layout.SidebarBorder, H: r.H}, theme.Color(layout.SidebarBorderColor), 0)
			})
		}
	} else if m.workspacePane == nil || m.workspacePane.Kind != "project-observer" {
		// Right pane keeps its translucent panel fill independently of the
		// left rail's HideSidebarMask setting, with zero full-height GPU blur.
		if chrome.BackdropActive() {
			if glassRightPane {
				chrome.GlassSurface(artifact, t.Sidebar, chrome.MaterialPanel)
			} else {
				artifact.Background(ui.Transparent)
			}
			rightGlassHairline = true
		} else {
			artifact.Background(t.Sidebar)
			if t.Glass {
				rightGlassHairline = true
			}
		}
	}
	artifact.Children(func() {
		if rightGlassHairline {
			ui.Box(c.Key("right-pane-glass-hairline")).Absolute().Left(0).Top(0).Bottom(0).Width(1).
				BorderWidth(0, 0, 0, design.BorderWidth*0.5).BorderColor(rightHairlineColor).PassThrough()
		}
		if m.workspacePane != nil && m.workspacePane.Kind == "project-observer" {
			workspaceProjectRequirements(c, m)
			return
		}
		workspacePaneControls(c, m)
		if t.Glass || chrome.BackdropActive() {
			ui.Box(c).FillWidth().Height(1).BorderWidth(0, 0, design.BorderWidth*0.5, 0).BorderColor(border)
		} else {
			ui.Box(c).Fill().Height(1).Draw(func(p *ui.Painter, r ui.Rect) {
				design.DrawHairline(p, r, false, border)
			})
		}
		if tab == "guide" {
			workspaceResourceGuide(c, m)
			return
		}
		if tab == "project-team" {
			workspaceProjectTeam(c, m)
			return
		}
		if tab == "browser" && m.BrowserContent != nil {
			m.BrowserContent(c)
			return
		}
		if m.OnHideBrowser != nil {
			m.OnHideBrowser()
		}
		if tab == "custom-panels" && m.CustomPanelContent != nil {
			m.CustomPanelContent(c)
			return
		}
		if tab == "changes-review" {
			changesReviewPane(c, m)
			return
		}
		if tab == "session-inspector-log" {
			sessionInspectorPane(c, m)
			return
		}
		if tab == "subagentchat" {
			subagentChatPane(c, m)
			return
		}
		if tab == "schedule-task" {
			scheduleTaskPane(c, m)
			return
		}
		if tab == "host-terminal" && m.Store != nil {
			m = hostTerminalPaneModel(m)
			termui.HostView(c, m.HostTerminalUI, m.HostTerminalStore, m.Store.SelectedSessionID(), m.ThemeID, m.SystemDark, hostTerminalActions(m))
			return
		}
		if tab == "captain" && m.Captain != nil {
			captainui.View(c, *m.Captain)
			return
		}
		if tab == "team" {
			workspaceOrdinaryTeam(c, m)
			return
		}
		if tab == "agents" && m.Store != nil {
			store := m.Store
			navigation := store
			if m.AgentNavigationStore != nil {
				navigation = m.AgentNavigationStore
			}
			agents.ViewWithJobs(c, agents.Model{
				ChatPreferences:     m.ChatPreferences,
				CotTranslationStore: m.CotTranslationStore,
				OnOpenChat:          subagentChatOpener(m),
				OnOpenConversation:  subagentConversationOpener(m),
				Interactions:        m.Interactions,
				OnOpenPlanResource:  m.OnOpenPlanResource,
				Store:               navigation,
				Manager:             m.AgentPresetManager,
				PresetManagerOpen:   m.AgentsPresetManagerOpen,
				Snapshot:            renderSnapshot(m),
				ThemeID:             m.ThemeID,
				SystemDark:          m.SystemDark,
				PromptDraft:         m.AgentsPromptDraft,
				ChildDraft:          m.ChildDraft,
				BusyEnter:           m.ChildBusyEnter,
				ComposerOverride: func(c *ui.Context, address session.AgentSessionAddress) bool {
					return projects.ConversationComposer(c, m.Projects, address.ChildSessionID, address.ParentSessionID)
				},
				OnOpenURL: m.OnOpenCitationURL,
				OnInterrupt: func(parentID, childID string) {
					navigation.InterruptChild(context.Background(), parentID, childID, "")
				},
				OnOpenDocument: m.OnOpenAgentDocument,
				OnClose: func() {
					if m.workspacePane != nil {
						workspacePaneClose(m, m.workspacePane)
					} else if m.RightPaneTab != nil {
						*m.RightPaneTab = "files"
					}
				},
			}, func(ctx *ui.Context) { workspaceAgentJobs(ctx, m) })
			return
		}
		if tab == "diff" {
			var referenceToDraft func(string) error
			if m.CanAddSelectionToChat {
				referenceToDraft = m.OnAddSelectionToChat
			}
			openDiffFile := func(address string) error {
				return openWorkspaceFileResource(m, files.Model{
					Tabs:                m.FileTabs,
					BindingID:           m.FileBindingID,
					SessionID:           m.Store.SelectedSessionID(),
					WorkspaceRoot:       m.WorkspaceRoot,
					SelectedFile:        m.SelectedFile,
					Preview:             m.FilePreview,
					PreviewErr:          m.FilePreviewErr,
					Editing:             m.FileEditing,
					EditDraft:           m.FileEditDraft,
					EditStatus:          m.FileEditStatus,
					StatNote:            m.FileStatNote,
					ReadRemote:          m.OnReadWorkspaceFile,
					ReadRemoteContext:   m.OnReadWorkspaceFileContext,
					ReadTextPageContext: m.OnReadWorkspaceTextPageContext,
					OpenDocumentViewer:  m.OnOpenDocumentViewer,
					ReadTableContext:    m.OnReadWorkspaceTableContext,
					ImageGeneration:     m.FileImageGeneration,
					StatRemoteContext:   m.OnStatWorkspaceFileContext,
					StatRemote:          m.OnStatWorkspaceFile,
				}, address)
			}
			diffsurface.View(c, diffsurface.Model{
				DraftReferenceOwner: m.FileBindingID,
				OnReferenceToDraft:  referenceToDraft,
				OnOpenFile:          openDiffFile,
				OnOpenFileAtLine: func(path string, line int) error {
					if line > 0 {
						return openDiffFile(fmt.Sprintf("%s:%d", path, line))
					}
					return openDiffFile(path)
				},
				Workbench:        m.GitWorkbench,
				WorkspaceRoot:    m.WorkspaceRoot,
				Unavailable:      m.gitUnavailable(),
				CaptionAdmission: m.GitScopeCurrent,
				ThemeID:          m.ThemeID,
				SystemDark:       m.SystemDark,
				PathFilter:       m.DiffPath,
				Text:             m.DiffText,
				ErrMsg:           m.DiffErr,
			})
			return
		}
		if m.workspacePane != nil {
			if tab == "files" && m.RemoteFilesContent != nil && (m.workspacePane.Files == nil || m.workspacePane.Files.ResourcePath == "") {
				m.workspacePane.remoteFilesRendered = true
				if m.workspacePane.RemoteFiles == nil {
					m.workspacePane.RemoteFiles = remoteui.NewFileWorkspaceState()
				}
				if m.RemoteFilesContent(c, m.Store, m.workspacePane.RemoteFiles) {
					remote := m.workspacePane.RemoteFiles.Files
					bindWorkspacePageRefresh(m, func() {
						if remote != nil {
							view := remote.Published().Value
							if view.Resolved && !view.Busy && !view.Local && view.RootPath != "" {
								remote.Browse(view.RootPath)
							}
						}
					})
					return
				}
			}
			m.workspacePane.Files.rendered = true
		}
		treeSplit := m.FileTreeSplit
		if treeSplit == nil {
			treeSplit = &m.Sizes.RightTree
		}
		resourceOnly := m.workspacePane != nil && m.workspacePane.Files != nil && m.workspacePane.Files.ResourcePath != ""
		fileModel := rightPaneFileModel(c, m, tab, resourceOnly, treeSplit)
		files.View(c, fileModel)
	})
}

func rightPaneFileModel(c *ui.Context, m Model, tab string, resourceOnly bool, treeSplit *float32) files.Model {
	hostOnly := m.gitUnavailable() != ""
	var invalidate func()
	if c != nil {
		invalidate = c.Services().Invalidate
	}
	var sessionID string
	var readSubagentPlan func(context.Context, string, session.PlanResourceTarget, func()) *session.PlanResourceRead
	if m.Store != nil {
		sessionID = m.Store.SelectedSessionID()
		readSubagentPlan = m.Store.ReadSubagentPlan
	}
	fileModel := files.Model{
		TreeOnly:            tab == "files" && !resourceOnly,
		ResourceOnly:        resourceOnly,
		HostOnly:            hostOnly,
		Media:               m.Media,
		PlanOnly:            tab == "plan",
		AllowPageShortcuts:  m.FileShortcuts,
		OnNewTab:            m.OnOpenFilePicker,
		PlanSnapshot:        renderSnapshot(m),
		OnLoadPlanHistory:   func() { m.Store.LoadEarlierHistory(context.Background()) },
		ReadSubagentPlan:    readSubagentPlan,
		Tabs:                m.FileTabs,
		BindingID:           m.FileBindingID,
		SessionID:           sessionID,
		OnReferenceFile:     func(ref filelink.Reference) error { return insertWorkspaceReference(m, ref) },
		WorkspaceRoot:       m.WorkspaceRoot,
		ThemeID:             m.ThemeID,
		SystemDark:          m.SystemDark,
		Expanded:            m.FileExpanded,
		SelectedFile:        m.SelectedFile,
		Filter:              m.FileFilter,
		Preview:             m.FilePreview,
		PreviewErr:          m.FilePreviewErr,
		PreviewList:         m.FilePreviewList,
		PreviewSplit:        treeSplit,
		Editing:             m.FileEditing,
		EditDraft:           m.FileEditDraft,
		EditStatus:          m.FileEditStatus,
		EditViewMode:        m.FileEditViewMode,
		EditSplit:           m.FileEditSplit,
		PaneWidth:           m.FilePaneWidth,
		ListRemote:          m.OnListWorkspaceFiles,
		ListRemoteContext:   m.OnListWorkspaceFilesContext,
		WatchRemoteContext:  m.OnWatchWorkspaceDirectoryContext,
		ReadRemote:          m.OnReadWorkspaceFile,
		ReadRemoteContext:   m.OnReadWorkspaceFileContext,
		ReadTextPageContext: m.OnReadWorkspaceTextPageContext,
		OpenDocumentViewer:  m.OnOpenDocumentViewer,
		ReadTableContext:    m.OnReadWorkspaceTableContext,
		ImageGeneration:     m.FileImageGeneration,
		StatRemoteContext:   m.OnStatWorkspaceFileContext,
		StatRemote:          m.OnStatWorkspaceFile,
		StatNote:            m.FileStatNote,
		OnShowDiff: func(rel string) {
			if m.RightPaneTab != nil {
				*m.RightPaneTab = "diff"
			}
			if m.DiffPath != nil {
				*m.DiffPath = rel
			}
			if m.gitUnavailable() == "" {
				diffsurface.StartDiffAsync(m.GitWorkbench, m.WorkspaceRoot, rel, m.DiffText, m.DiffErr, invalidate)
			}
		},
		OnSaveEdit:          m.FileTabs.LocalTextWriter(m.FileBindingID, m.WorkspaceRoot),
		OnOpenFloatingDoc:   m.OnOpenFloatingDoc,
		OnOpenDoc:           m.OnOpenDoc,
		OnOpenMedia:         m.OnOpenMedia,
		OnReveal:            m.OnRevealFile,
		OnOpenWith:          m.OnOpenWithApp,
		OpenWithApps:        m.FileOpenWithApps,
		OpenWithState:       m.FileOpenWithState,
		OnRefreshOpenWith:   m.OnRefreshFileOpenWith,
		ReadImageContext:    m.OnReadWorkspaceImageContext,
		OnOpenWithEditor:    m.OnOpenWithEditor,
		EditorApps:          m.FileEditorApps,
		OnRenderPDF:         m.OnRenderOfficePDF,
		OfficePreviewStatus: m.OfficePreviewStatus,
		OnAddToChat:         m.OnAddSelectionToChat,
		CanAddToChat:        m.CanAddSelectionToChat,
		OnOpenLink:          m.OnOpenCitationURL,
	}
	if !fileModel.HostOnly && !fileModel.PlanOnly && !fileModel.ResourceOnly && m.FileTabs != nil && strings.TrimSpace(m.WorkspaceRoot) != "" {
		fileModel.WorkspaceFS = m.FileTabs.LocalWorkspaceFS(m.FileBindingID, m.WorkspaceRoot)
	}
	if !fileModel.HostOnly {
		fileModel.GitStatus = m.FileGitStatus
		fileModel.OnGitStatusMutated = m.OnRefreshGitStatus
	}
	if fileModel.TreeOnly && m.Store != nil {
		snap := renderSnapshot(m)
		if source := m.Store.CaptureWorkspaceFileSearch(snap.SelectedID, m.WorkspaceRoot, snap.WorkspaceLayout.HostGeneration); source != nil {
			options := files.WorkspaceSearchOptions{Generation: source.Generation(), Find: source.Search, Read: source.Preferences}
			if source.CanSavePreferences() {
				options.Save = source.SavePreferences
			}
			fileModel.SearchOptions = &options
		}
	}
	fileModel.OnOpenResource = func(path string) error { return openWorkspaceFileResource(m, fileModel, path) }
	if m.Sizes != nil && m.Sizes.Workspace != nil {
		binding, root := m.FileBindingID, m.WorkspaceRoot
		ws := m.Sizes.Workspace
		fileModel.OnPathRenamed = func(oldRel, newRel string) {
			ws.MigrateRenamedFilePath(binding, root, oldRel, newRel)
		}
		fileModel.OnPathDeleted = func(rel string) {
			ws.HandleDeletedFilePath(binding, root, rel)
		}
		fileModel.HasUnsavedForPath = func(rel string) bool {
			return ws.HasUnsavedFilePath(binding, root, rel)
		}
	}
	if resourceOnly {
		fileModel.OnNewTab = nil
	}
	if tab == "files" {
		bindWorkspacePageRefresh(m, func() {
			if fileModel.TreeOnly {
				files.RefreshExplorer(fileModel)
			} else {
				files.ReloadSelectedFile(fileModel)
			}
		})
	}
	return fileModel
}
