// Package frame is the M4 main shell: resizable sidebar, chat, optional
// right and bottom regions.
package frame

import (
	"context"
	"fmt"
	"math"
	"strings"
	"sync"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"whaleisle/internal/desktop/media"
	"whaleisle/internal/desktop/voiceinput"
	"whaleisle/internal/desktop/workspacefs"
	"whaleisle/internal/store/cottranslation"
	"whaleisle/internal/store/hostterminal"
	"whaleisle/internal/store/interaction"
	schedstore "whaleisle/internal/store/schedule"
	"whaleisle/internal/store/session"
	"whaleisle/internal/store/settings"
	"whaleisle/internal/ui/browserpreview"
	captainui "whaleisle/internal/ui/captain"
	"whaleisle/internal/ui/chat"
	"whaleisle/internal/ui/composer"
	"whaleisle/internal/ui/diffsurface"
	"whaleisle/internal/ui/files"
	"whaleisle/internal/ui/i18n"
	"whaleisle/internal/ui/planpreview"
	"whaleisle/internal/ui/projects"
	remoteui "whaleisle/internal/ui/remote"
	costui "whaleisle/internal/ui/sessioncost"
	"whaleisle/internal/ui/sidebar"
	termui "whaleisle/internal/ui/terminal"
	"whaleisle/internal/ui/theme"
	"whaleisle/internal/ui/workspacepicker"
)

// LayoutSizes persist split pane dimensions (DIPs) across frames.
type LayoutSizes struct {
	TranscriptWidth      float32 // local message-body preference; independent of pane and composer widths
	transcriptGesture    conversationWidthGesture
	dragging             bool               // transient parent-divider gesture; child tracks must not ease behind it
	Responsive           *SidebarResponsive // transient; never persisted as a width preference
	Workspace            *WorkspacePanes
	Sidebar              float32
	SidebarExpanded      float32 // last expanded preference; Sidebar=0 is the compact rail
	Center               float32 // resolved chat width; not a saved right-pane preference
	viewportW            float32 // viewport the columns were resolved against
	Right                float32 // remembered right width, 0 = first-open viewport default
	Main                 float32 // height of the dialogue column when the terminal is open
	Bottom               float32 // >40 shows the terminal (saved height preference when hidden)
	RightTree            float32 // height of file tree above preview in the right pane
	chatFind             *chat.FindState
	pendingSearchHandoff *pendingChatSearchHandoff
}

// Desktop ui-layout columns.ts contract (anywhere-labs harness-desktop).
const (
	SidebarMin          = float32(264)
	SidebarMax          = float32(420)
	SidebarDefault      = float32(280)
	SidebarCollapsed    = float32(56)
	CenterMin           = float32(400) // protected while details is open
	DetailsMin          = float32(300)
	DetailsDefaultRatio = float32(0.45)
	DetailsMaxRatio     = float32(0.70)
	SplitterWidth       = float32(1) // MyGo Split reserves one DIP per divider
)

// Columns is the resolved three-column geometry for one frame.
type Columns struct {
	Sidebar float32
	Center  float32
	Details float32 // 0 = visually closed (preference may still be open)
}

// ComputeColumns mirrors the current ui-layout columns.ts three-track contract.
// It is pure: concessions never change the saved right-pane preference.
func ComputeColumns(viewport, sidebarPref, detailsPref float32) Columns {
	return computeColumns(viewport, sidebarPref, detailsPref, viewport)
}

func computeColumns(available, sidebarPref, detailsPref, viewport float32) Columns {
	s := clampSidebarWidth(sidebarPref)
	if sidebarPref <= 0 {
		s = SidebarCollapsedWidth()
	}
	if detailsPref <= 0 {
		return Columns{Sidebar: s, Center: maxf(0, available-s)}
	}
	d0 := clampDetailsWidth(detailsPref, viewport)
	if s+d0+CenterMin <= available {
		return Columns{Sidebar: s, Center: available - s - d0, Details: d0}
	}
	d1 := maxf(DetailsMin, available-s-CenterMin)
	if s+d1+CenterMin <= available {
		return Columns{Sidebar: s, Center: CenterMin, Details: d1}
	}
	return Columns{Sidebar: s, Center: maxf(0, available-s)}
}

func clampDetailsWidth(width, viewport float32) float32 {
	return min(maxf(DetailsMin, float32(math.Round(float64(width)))), maxf(DetailsMin, viewport*DetailsMaxRatio))
}

// DefaultDetailsWidth is the first-open preference, independent of concessions.
func DefaultDetailsWidth(viewport float32) float32 {
	return clampDetailsWidth(viewport*DetailsDefaultRatio, viewport)
}

// ResolveColumns includes the real MyGo dividers in the rendered geometry.
// Right is initialized only on first opening and survives shrink and close/open.
func (sizes *LayoutSizes) ResolveColumns(viewport float32, rightOpen bool) Columns {
	return sizes.resolveColumnsWithReserve(viewport, 0, rightOpen)
}

// A docked Pad reserves body space without changing the window's responsive
// breakpoints, the persisted split preferences, or the native caption span.
func (sizes *LayoutSizes) resolveColumnsWithReserve(viewport, reserve float32, rightOpen bool) Columns {
	sizes.observeSidebarViewport(viewport)
	sizes.viewportW = viewport
	if rightOpen && !sizes.Responsive.rightOpen && sizes.Responsive.narrow {
		sizes.Responsive.expanded = false
	}
	sizes.Responsive.rightOpen = rightOpen
	sidebar := sizes.sidebarPreference()
	pref := float32(0)
	if rightOpen {
		if sizes.Right <= 0 {
			sizes.Right = DefaultDetailsWidth(viewport)
		}
		pref = sizes.Right
	}
	sidebarDivider := SplitterWidth
	if sidebar <= 0 && SidebarCollapsedWidth() == 0 {
		sidebarDivider = 0
	}
	available := maxf(0, viewport-maxf(0, reserve))
	cols := computeColumns(maxf(0, available-sidebarDivider-SplitterWidth), sidebar, pref, viewport)
	if cols.Details == 0 {
		// A closed right track has no divider; only the sidebar divider remains.
		cols = computeColumns(maxf(0, available-sidebarDivider), sidebar, 0, viewport)
	}
	sizes.Center = cols.Center
	return cols
}

func maxf(a, b float32) float32 {
	if a > b {
		return a
	}
	return b
}

// DefaultLayout returns initial split sizes for a 1200脳800 window.
// SplitVertical *size is the FIRST (top) pane height 鈥?that must be Main, not Bottom.
func DefaultLayout() LayoutSizes {
	// ui-layout columns.ts: SIDEBAR_DEFAULT = 280 (min 264, max 420).
	// The drawer opens at the reference's lastDrawerHeight(), lastDrawer ?? 280
	// (ui-layout client.js:720-722), instead of the previous 180 default; 180 is
	// now only its minimum (columns.ts TERMINAL_DRAWER_MIN).
	return LayoutSizes{Sidebar: SidebarDefault, Center: 680, Main: 560, Bottom: TerminalDrawerDefault, RightTree: 280}
}

// TerminalDrawerDefault is the height the terminal drawer opens at before any
// drag: lastDrawer ?? 280 (ui-layout client.js lastDrawerHeight).
const TerminalDrawerDefault = float32(280)

// terminalDrawerMin is the reference's TERMINAL_DRAWER_MIN: a dragged or
// stored drawer never gets shorter than 180 DIP, so the centre column keeps
// 180 DIP for it however tall the window is (columns.ts TERMINAL_DRAWER_MIN).
const terminalDrawerMin = float32(180)

// WorkspaceFilesTarget describes the resolved commandTarget for workspace.files.
type WorkspaceFilesTarget struct {
	PaneID          string
	SessionID       string
	RootSessionID   string
	SubagentAddress session.AgentSessionAddress
	WorkspaceRoot   string
}

// Model wires the frame to session state and layout handles.
type Model struct {
	OnCloseWindow          func()
	OnCloseForegroundModal func() bool
	ChildBusyEnter         string
	RightOverlayReserve    float32
	Media                  *media.Owner
	OpenUIParent           uintptr
	OpenUIWindow           *mygo.Window
	CustomPanelContent     func(*ui.Context)
	OnOpenDocumentViewer   func(string) (files.DocumentSurface, error)
	GroupRoom              bool
	GroupMembers           []session.GroupMember
	OnReplyGroupThread     func(string)
	DisableDeveloperTools  bool
	DeveloperToolsPending  bool
	TitlebarPreferences    settings.TitlebarPreferences
	WorkspaceTrailing      func(*ui.Context, string, bool)
	WorkspacePage          bool
	// ActivePanel is the visible global route, or empty for a conversation.
	ActivePanel             string
	WorkspaceOpenInApp      *WorkspaceOpenInAppState
	HideArchivedList        bool
	ChatPreferences         settings.ChatPreferences
	ConversationPreferences settings.ConversationPreferences
	ComposerResize          *composer.ResizeState
	OnComposerResizeEnd     func(axis string, value float32)
	ScheduleStore           *schedstore.Store
	CotTranslationStore     *cottranslation.Store
	OnOpenScheduleTask      func(schedstore.Entry)
	OnOpenScheduleSession   func(schedstore.Entry)
	OnScheduleInvalidate    func()
	// PageShortcutBindings contains committed native overrides; nil uses defaults.
	PageShortcutBindings map[string]string
	// ShortcutInputCaptured suppresses page commands while the shortcut recorder
	// or reset confirmation owns keyboard input.
	ShortcutInputCaptured bool
	SessionSearchFocus    *bool
	OnOpenWorkspaceFiles  func(WorkspaceFilesTarget)
	BrowserContent        func(*ui.Context)
	RemoteFilesContent    func(*ui.Context, *session.Store, *remoteui.FileWorkspaceState) bool
	NewWorkspaceBrowser   func() *browserpreview.Controller
	OnHideBrowser         func()
	// ExternalNavigation reuses NavigationShell instead of mounting a second rail.
	ExternalNavigation bool
	// ViewportW/H are the window's client area in DIPs (viewportDIP). Children
	// that clamp tooltips or popovers to the screen read them instead of
	// Context.Size, which reports device pixels on a scaled display.
	ViewportW       float32
	ViewportH       float32
	OnSelectSession func(string)
	OnCreateSession func()

	Projects projects.Model
	// ProjectsLegacy feeds the read-only legacy-project import section.
	ProjectsLegacy projects.LegacyModel
	// Account is the sidebar's bottom account seat (avatar, name, menu).
	Account sidebar.Account
	Store   *session.Store
	// FrameView is a read-only handle for synchronous view construction. The view
	// it returns is shared with the store and valid for the current pass only.
	// Event callbacks and asynchronous work must use Store.Snapshot instead.
	FrameView               *session.FrameSnapshot
	AgentPresetManager      *session.AgentPresetManager
	AgentsPresetManagerOpen *bool
	Interactions            *interaction.Store
	OnAutoAllowChanged      func(on bool)
	Sizes                   *LayoutSizes
	ChatList                *ui.ListState
	ThemeID                 string
	SystemDark              bool
	Draft                   *string
	ComposerState           *composer.DraftState
	OnSubmitComposer        func()
	OnSubmitComposerGesture func(accelerated bool)
	OnNativeCommandAction   func(composer.NativeCommandOwner, string) bool
	OnNativeCommandChanged  func()
	OnAttachComposerFiles   func([]string)
	OnRetryComposerFile     func(int)
	OnPasteComposerImage    func(bool)
	ModelPick               *string
	PermissionPick          *string
	AgentPresetPick         *string
	ThinkingExpanded        *map[string]bool
	RenameSessionID         *string
	RenameDraft             *string
	SessionSearch           *string

	WorkspaceRoot   string
	FileBindingID   string
	invalidate      func()
	FileTabs        *files.Tabs
	GitWorkbench    *diffsurface.Workbench
	GitUnavailable  string
	GitScopeCurrent func() bool
	FileExpanded    *map[string]bool
	SelectedFile    *string
	FileFilter      *string
	FilePreview     *string
	FilePreviewErr  *string
	FilePreviewList *ui.ListState
	FileTreeSplit   *float32
	FileShortcuts   func() bool
	// OnOpenFilePicker backs the file strip's trailing control. Nil hides it.
	OnOpenFilePicker func()
	FileEditing      *bool
	FileEditDraft    *string
	FileEditStatus   *string
	FileEditViewMode *files.EditViewMode
	FileEditSplit    *float32
	FilePaneWidth    *float32 // resolved width for responsive file-preview layout
	RightPaneOpen    bool     // explicit visibility; Sizes.Right remains remembered when closed

	RightPaneTab *string // "files" | "diff" | "agents"
	// Captain is the Captain work-items pane model for this frame, nil when
	// the feature or its service is unavailable.
	Captain                 *captainui.Model
	OnOpenAgents            func()
	OnOpenTeam              func()
	OrdinaryTeam            func() projects.OrdinaryTeamModel
	AgentsPromptDraft       *string
	OnOpenAgentDocument     func(uint64, session.AgentSessionAddress, string)
	OnOpenAgentPaneDocument func(string, *session.Store, uint64, session.AgentSessionAddress, string)
	AgentNavigationStore    *session.Store
	DiffPath                *string
	DiffText                *string
	DiffErr                 *string

	ComposerSuggest         *ui.ListState
	ComposerSlash           []composer.SlashCommand
	ComposerPaths           []string
	ComposerSkillsOpen      bool
	ComposerSkillsList      *ui.ListState
	ComposerSkillsFilter    *string
	ComposerChipEdit        *composer.ChipEdit
	ComposerTextInput       *composer.DraftClient
	UseComposerTextInput    bool
	OnIndexWorkspace        func(root string) []string
	OnSearchFileRefs        func(query string) []string
	OnSearchReferences      func(query string, quoted bool) []session.ReferenceCandidate
	OnQueryReferences       func(context.Context, string, bool) ([]session.ReferenceCandidate, error)
	ChildDraft              func(string, session.AgentSessionAddress) *composer.DraftState
	OnToggleComposerSkills  func(open bool)
	OnSearchSkillHub        func(query string)
	OnInstallSkillHub       func(hit session.SkillHubHit)
	OnDeleteSkill           func(name string)
	SkillCreateName         *string
	OnCreateSkill           func(name string)
	OnToggleSkillModel      func(name string, modelInvocable bool)
	OnPickComposerDirectory func()
	OnPickComposerImage     func()
	OnPickComposerSpeech    func()
	OnCycleComposerSpeech   func()

	ComposerVoice         voiceinput.Status
	OnStartComposerVoice  func()
	OnStopComposerVoice   func()
	OnCancelComposerVoice func()
	OnInsertComposerVoice func()

	// OnListWorkspaceFiles is optional workspaceFiles/list fallback for the files pane.
	OnListWorkspaceFiles             func(rel string) ([]workspacefs.Entry, error)
	OnListWorkspaceFilesContext      workspacefs.RemoteDirectoryLister
	OnWatchWorkspaceDirectoryContext workspacefs.RemoteDirectoryWatcher
	// OnReadWorkspaceFile is optional workspaceFiles/read fallback for preview.
	OnReadWorkspaceFile            func(rel string) (string, error)
	OnReadWorkspaceTextPageContext func(context.Context, string, int64) (workspacefs.TextPage, error)
	OnReadWorkspaceFileContext     func(context.Context, string) (string, error)
	OnReadWorkspaceImageContext    func(context.Context, string, int64) ([]byte, error)
	OnReadWorkspaceTableContext    func(context.Context, string, workspacefs.XLSXPageRequest) (*workspacefs.XLSXPage, error)
	FileImageGeneration            uint64
	OnStatWorkspaceFileContext     func(context.Context, string) string
	// OnStatWorkspaceFile returns a short workspaceFiles/stat summary.
	OnStatWorkspaceFile      func(rel string) string
	FileStatNote             *string
	OnPickHeroWorkspace      func()
	WorkspacePickerAnchor    *ui.Handle
	OnNoDirectory            func()
	OnCreateWorkspaceSession func(uint64, string)
	OnCreateWorkspaceTab     func(session.WorkspaceTabCreation)
	OnSelectWorkspace        func(string)
	OnBrowseWorkspace        func() // SidebarRoot 鈽?/ folder row
	DirectoryActions         []workspacepicker.DirectoryAction
	OnRevealWorkspace        func()
	OnOpenWorkspaceLocal     func()
	OnRenameWorkspace        func(title string)
	OnDeleteWorkspace        func()
	OnMoveSessionBefore      func(sessionID, beforeSessionID string)
	WorkspaceRenameDraft     *string
	WorkspaceMenuOpen        *bool
	OnOpenFloatingDoc        func(string)
	OnOpenDoc                func(absPath string, kind workspacefs.DocKind, inWebView bool)
	OnOpenMedia              func(path string, floating bool)
	OnRevealFile             func(absPath string)
	OnOpenWithApp            func(absPath, appID string)
	FileOpenWithApps         []files.OpenWithApp
	FileOpenWithState        *files.OpenWithState
	OnRefreshFileOpenWith    func()
	OnOpenWithEditor         func(absPath, editorID string, line int)
	FileEditorApps           []files.OpenWithApp
	OnRenderOfficePDF        func(rel string)
	OfficePreviewStatus      func(path string) string
	OnOpenBrowserPreview     func()
	OnOpenMarket             func()
	SidebarPlugins           []sidebar.PluginEntry
	// SidebarTeammates is the dshbot roster bot section fed by the captain
	// glue; OnOpenTeammate opens the bot conversation and focuses the pane.
	SidebarTeammates                 []sidebar.Teammate
	OnOpenTeammate                   func(sidebar.Teammate)
	OnOpenSidebarPlugin              func(string)
	OnCreatePluginDraft              func(region string)
	OnOpenSchedule                   func()
	OnOpenAssistant                  func()
	OnOpenWhaleSettings              func()
	OnNewHostTerminal                func()
	OnPreviewDeliverablePresentation func(string, string) error
	OnOpenDesktopSettings            func()
	OnContactAccount                 func()
	OnOpenSettings                   func()
	OnOpenModelSettings              func()
	OnVoiceSettings                  func()
	// ModalOverlayActive reports that a foreground modal covers the main shell,
	// letting underlying glass surfaces (such as the composer) pause live blur.
	ModalOverlayActive bool
	OnToggleTools      func()
	OnToggleTerminal   func()
	OnOpenHostTerminal func()
	OnRestartTerminal  func()
	OnCloseTerminal    func()

	Terminal                  *termui.Panel
	HostTerminalStore         *hostterminal.Store
	HostTerminalUI            *termui.HostState
	TerminalShellsNote        string
	TerminalShells            []termui.ShellOption
	TerminalRemoteShell       *termui.RemoteShellTarget
	TerminalDefaultShell      string
	OnSelectTerminalShell     func(string) error
	OnAddSelectionToChat      func(string) error
	OnOpenTerminalTarget      func(string) error
	OnOpenTerminalExternalURL func(string) error
	CanAddSelectionToChat     bool

	ConnectionBanner  string
	CheckpointBanner  string
	OnRetryCheckpoint func()
	HostStatus        func(*ui.Context)
	ConnectionReady   bool
	// HostNote and HostPlaceholder are the sidebar's empty-session line and the
	// composer's placeholder while the local service is not ready
	// (internal/hoststate). Empty keeps each surface's own default.
	HostNote        string
	HostPlaceholder string
	// AssistantName is the published Whale display name snapshot for the
	// sidebar panel row; empty falls back to the localized assistant label.
	AssistantName                           string
	ConnectionConnecting                    bool
	ConnectionError                         string
	ConnectionEpoch                         uint64
	DesktopUpdateInstalling                 bool
	DesktopUpdatePhase, DesktopUpdateDetail string
	OnOpenDesktopUpdate                     func()
	OnReconnect                             func()
	UsageJobsToday                          *int
	UsageBalance                            string
	SessionCost                             costui.Model
	OnOpenUsage                             func()
	EditMessageSeq                          *float64
	FeedbackCommentMsgID                    *string
	FeedbackCommentDraft                    *string
	PlanBoardOpen                           *bool
	GoalDraft                               *string
	// TodoPanelCollapsed mirrors Electron TodoPanel header chevron (composer dock).
	TodoPanelCollapsed            *bool
	ImageLightboxPath             *string
	OnOpenImageLightbox           func(displayPath string)
	OnCloseImageLightbox          func()
	OnOpenCitationURL             func(url string)
	OnOpenPlanResource            func(planpreview.Document)
	OnOpenDeliverable             func(path string)
	OnPreviewDeliverable          func(path string) error
	OnOpenHistoryReference        func(path string, complete func(error))
	ConversationContributions     func(*ui.Context, session.ViewState, string)
	ConversationTurnContributions func(*ui.Context, session.ViewState, session.Message)
	OnDownloadSessionLog          func(string)
	SessionLogDownloading         func(string) bool
	OnOpenSessionFeedback         func(string)
	VisualReply                   session.VisualReplyState
	VisualReplyBitmap             *ui.Bitmap
	OnPreviewVisualReply          func(attachmentID string)
	OnInteractVisualReply         func(attachmentID string)
	OnStopInteractiveVisualReply  func()
	OnReadVisualReply             func(attachmentID string)
	OnSaveVisualReply             func(attachmentID string)
	OnCloseVisualReply            func()
	// ChatPaneTab is ConversationRoot in-column tab: "chat" (default) or "trajectory".
	ChatPaneTab *string
	// HideChatViewTabs mirrors Electron submissionPolicy.viewTabs=false.
	HideChatViewTabs bool
	// Trajectory UI state (owned by main; package fallbacks if nil).
	TrajSearch         *string
	TrajSelectedID     *string
	TrajActualDuration *bool
	TrajTurnsCollapsed *bool
	TrajCallsCollapsed *bool
	TrajDetailTab      *string
	TrajectoryLineWrap *chat.TrajectoryLineWrap

	workspacePane     *WorkspacePane
	centerHeight      float32 // resolved height below titlebar for terminal concessions
	captionRightInset float32
	jobsHeaderMounted *bool
}

// View paints the main dialogue shell below the title bar.
func View(c *ui.Context, m Model) {
	ViewPtr(c, &m)
}

// ViewPtr paints the main dialogue shell below the title bar using a caller-owned
// Model pointer without mutating caller callback fields across reused frames.
func ViewPtr(c *ui.Context, m *Model) {
	if m == nil {
		return
	}
	origWorkspaceTrailing := m.WorkspaceTrailing
	origPreviewDeliverable := m.OnPreviewDeliverable
	origPreviewPresentation := m.OnPreviewDeliverablePresentation
	defer func() {
		m.WorkspaceTrailing = origWorkspaceTrailing
		m.OnPreviewDeliverable = origPreviewDeliverable
		m.OnPreviewDeliverablePresentation = origPreviewPresentation
	}()

	jobsMounted := false
	m.jobsHeaderMounted = &jobsMounted
	if m.Interactions != nil {
		m.Interactions.BeginQuestionFocusFrame()
		defer m.Interactions.EndQuestionFocusFrame()
	}
	if m.Sizes == nil {
		fallback := DefaultLayout()
		m.Sizes = &fallback
	}
	if m.ComposerResize != nil {
		m.ComposerResize.Adopt(m.FileBindingID, m.ConversationPreferences.ComposerResizeHeight, m.ConversationPreferences.ComposerResizeWidth)
	}
	if c != nil {
		m.invalidate = c.Services().Invalidate
	}
	prepareWorkspace(*m)
	m.Sizes.Workspace.beginFileProjectionPtr(m)
	defer m.Sizes.Workspace.finishFileProjectionPtr(m)
	if !workspaceVisible(*m, "browser") && m.OnHideBrowser != nil {
		m.OnHideBrowser()
	}

	if m.FileTabs != nil && !workspaceVisible(*m, "files") {
		m.FileTabs.CancelPlanRead()
		m.FileTabs.Pause()
	}
	if m.Store == nil {
		return
	}
	syncExternalAccount(c, *m)
	if !workspaceVisible(*m, "agents") {
		m.Store.CloseAgentNavigation()
	}
	viewport, viewportHeight := viewportDIP(c)
	m.ViewportW, m.ViewportH = viewport, viewportHeight
	m.Sizes.observeSidebarGeometry(c, viewport, viewportHeight)
	m.Sizes.ObserveSidebarSessionSelection(m.Store.Published().Value)
	mp := m
	registerPageCommandsPtr(c, mp)
	th := theme.Resolve(m.ThemeID)
	colors := th.ActiveFor(c, m.SystemDark)
	t := tk(c)
	border := t.Border
	muted := t.MutedForeground
	if m.DisableDeveloperTools && !m.DeveloperToolsPending && m.ChatPaneTab != nil && *m.ChatPaneTab == "trajectory" {
		selectConversationView(*m, "chat")
	}
	m.Store.LoadStopSequenceConfig()
	scratch := frameScratch(c)
	scratch.snap = renderSnapshotPtr(m)
	snap := &scratch.snap
	snap.AgentPresetLabels = m.Store.AgentPresetLabelsForDeveloperTools(!m.DisableDeveloperTools)
	if m.HostTerminalUI != nil {
		observeHostTerminalPanes(*m)
	}
	if m.FileTabs != nil {
		m.FileTabs.SyncPlanSession(snap.SelectedID)
	}
	if m.Interactions != nil {
		SyncSessionInteractions(m.Store, m.Interactions, *snap)
	}
	if m.Sizes == nil {
		fallback := DefaultLayout()
		m.Sizes = &fallback
	}
	cols := m.Sizes.resolveColumnsWithReserve(viewport, m.RightOverlayReserve, m.RightPaneOpen)
	// Below 768 the right dock derives fullscreen from the live frame width.
	// At larger widths an explicit delivery still needs a visible fallback if
	// the normal details track cannot fit. Failed previews never change mode.
	if preview := m.OnPreviewDeliverable; preview != nil {
		sizes := m.Sizes
		reserve := m.RightOverlayReserve
		m.OnPreviewDeliverable = func(path string) error {
			if err := preview(path); err != nil {
				return err
			}
			// Compute against a copy: opening the drawer updates responsive state,
			// but this check must not mutate the live frame's layout preferences.
			proposed := *sizes
			if sizes.Responsive != nil {
				responsive := *sizes.Responsive
				proposed.Responsive = &responsive
			}
			if viewport >= workspaceAutoFullscreenWidth && proposed.resolveColumnsWithReserve(viewport, reserve, true).Details == 0 {
				w := sizes.Workspace
				if w != nil && w.Fullscreen == "" && w.Root != nil && w.Root.find(w.Active) != nil {
					w.Fullscreen = w.Active
				}
			}
			return nil
		}
	}
	if m.FilePaneWidth == nil {
		m.FilePaneWidth = &cols.Details
	} else {
		*m.FilePaneWidth = cols.Details
	}

	// Grow below titlebar without percent-height double counting. Theme BG is
	// the center's surface; the sidebar and right track own their own surfaces.
	shell := ui.Column(c).Grow(1).MinHeight(0)
	// ExternalNavigation's outer NavigationShell already owns the common canvas
	// when flat; under a live backdrop each column owns its own single layer.
	if !m.ExternalNavigation && !frameSplitBackdropColumns(*m) {
		shell.Background(frameCanvasFill(t))
	}
	workspaceFloatDropSurfacePtr(c, mp, shell)
	_, height := viewportDIP(c)
	// The titlebar is above this shell. Its previous-frame origin remains
	// stable during a window resize; preserve a visible terminal below it.
	m.centerHeight = maxf(0, height-shell.Bounds().Y)
	shell.Children(func() {
		mainRowPtr(c, mp, snap, colors, border, muted)
	})
	if !jobsMounted && m.Store != nil {
		m.Store.UnmountNativeJobs()
	}
	workflowMemberDialog(c, mp)
}

func clampSidebarWidth(w float32) float32 {
	// ui-layout columns.ts: SIDEBAR_MIN = 264, SIDEBAR_MAX = 420.
	if w < SidebarMin {
		return SidebarMin
	}
	if w > SidebarMax {
		return SidebarMax
	}
	return w
}

// externalAccounts remembers the account a session store showed last. The shell
// owns the store's lifetime and calls ForgetExternalAccount where it installs a
// replacement, so this memory cannot hold a store the window no longer uses.
var externalAccounts sync.Map

// RememberExternalAccount records the account a store's shell showed.
func RememberExternalAccount(store *session.Store, account sidebar.Account) {
	if store == nil {
		return
	}
	externalAccounts.Store(store, account)
}

// RememberedExternalAccount returns the account recorded for a store.
func RememberedExternalAccount(store *session.Store) (sidebar.Account, bool) {
	if store == nil {
		return sidebar.Account{}, false
	}
	value, ok := externalAccounts.Load(store)
	if !ok {
		return sidebar.Account{}, false
	}
	account, ok := value.(sidebar.Account)
	return account, ok
}

// ForgetExternalAccount drops the memory a retired store owned.
func ForgetExternalAccount(store *session.Store) {
	if store == nil {
		return
	}
	externalAccounts.Delete(store)
}

func syncExternalAccount(c *ui.Context, m Model) {
	if !m.ExternalNavigation || m.Store == nil {
		return
	}
	prev, known := RememberedExternalAccount(m.Store)
	RememberExternalAccount(m.Store, m.Account)
	if !known {
		if m.Account.Name != "" || m.Account.SignedIn {
			c.Invalidate()
		}
		return
	}
	if prev.Name != m.Account.Name || prev.Detail != m.Account.Detail || prev.SignedIn != m.Account.SignedIn || prev.Busy != m.Account.Busy {
		c.Invalidate()
	}
}

func resolveNavigationAccount(m Model) sidebar.Account {
	account := m.Account
	if account.Name == "" && !account.SignedIn && m.Store != nil {
		if ext, ok := RememberedExternalAccount(m.Store); ok {
			onOpen := account.OnOpen
			account = ext
			if account.OnOpen == nil {
				account.OnOpen = onOpen
			}
		}
	}
	return account
}

// navigationView is shared by chat and the global main panels. Its owning
// shell stays mounted while only the center content changes.
func navigationView(c *ui.Context, m Model, snap session.ViewState) {
	navigationViewPtr(c, &m, &snap)
}

type navigationAdapter struct {
	store *session.Store
	sizes *LayoutSizes

	projects            projects.Model
	selectedID          string
	hostGen             uint64
	onSelectSession     func(string)
	onToggleTools       func()
	rightPaneOpen       bool
	rightPaneTab        *string
	onCreatePluginDraft func(string)
	renameDraft         string

	defaultCreateSession func()
	onObserver           func(string)
	onCreatePlugin       func()
	openInSessionTab     func(string) func()

	batchScopeSet     bool
	batchScopeHostGen uint64
	batchScopeCwd     string
	batchScope        session.SessionBatchScope

	sidebar sidebar.Model
}

func (a *navigationAdapter) bind(store *session.Store, sizes *LayoutSizes) {
	a.store = store
	a.sizes = sizes
	a.batchScopeSet = false
	a.batchScopeHostGen = 0
	a.batchScopeCwd = ""
	a.batchScope = session.SessionBatchScope{}
	a.sidebar = sidebar.Model{}
	if sizes != nil {
		a.sidebar.OnToggle = sizes.ToggleSidebar
	}
	if store == nil {
		a.defaultCreateSession = nil
		a.onObserver = nil
		a.onCreatePlugin = nil
		a.openInSessionTab = nil
		return
	}
	a.defaultCreateSession = func() { store.CreateWorkspaceOrScratchSession(context.Background(), a.hostGen) }
	a.onObserver = func(id string) {
		openProjectObserver(Model{
			Store:         store,
			Sizes:         sizes,
			Projects:      a.projects,
			RightPaneOpen: a.rightPaneOpen,
			RightPaneTab:  a.rightPaneTab,
			OnToggleTools: a.onToggleTools,
		}, id)
	}
	a.onCreatePlugin = func() {
		if a.onCreatePluginDraft != nil {
			a.onCreatePluginDraft("leftbar")
		}
	}
	a.openInSessionTab = func(id string) func() {
		tabs := store.CaptureWorkspaceSessionTabs(a.selectedID, a.hostGen)
		if !tabs.CanOpenInTab(id) {
			return nil
		}
		return func() { tabs.OpenInTab(id) }
	}
	a.sidebar.OnBatchEdit = store.EditSessionBatch
	a.sidebar.OnBatchRequest = store.RequestSessionBatch
	a.sidebar.OnBatchConfirm = func(token uint64) { store.ConfirmSessionBatch(context.Background(), token) }
	a.sidebar.OnBatchCancel = store.CancelSessionBatch
	a.sidebar.OnUndoArchive = store.UndoArchive
	a.sidebar.OnRenameDraftChanged = store.EditSessionRename
	a.sidebar.OnSelect = func(id string) {
		if sizes != nil {
			sizes.clearChatSearchHandoffIfOtherSession(id)
		}
		for _, item := range store.Published().Value.Items {
			if item.SessionID == id && routeRegisteredSessionOpenPtr(&Model{Store: store, Projects: a.projects}, item) {
				return
			}
		}
		if sizes != nil && sizes.Workspace != nil {
			sizes.Workspace.closeMainChild()
		}
		store.MarkMainConversationViewed(id)
		if a.onSelectSession != nil {
			a.onSelectSession(id)
		} else {
			store.Select(id)
		}
	}
	a.sidebar.OnSelectSearchResult = func(sel sidebar.SearchResultSelection) {
		if sizes != nil {
			sizes.queueChatSearchHandoff(a.hostGen, sel)
		}
		a.sidebar.OnSelect(sel.SessionID)
	}
	a.sidebar.OnRefresh = func() {
		store.RefreshList(context.Background())
	}
	a.sidebar.OnRetryWorkspacePreferences = store.RetryWorkspacePreferences
	a.sidebar.OnDropWorkspaceBefore = func(generation uint64, id, before string) {
		store.InsertWorkspaceBeforeForHost(context.Background(), generation, id, before)
	}
	a.sidebar.OnManageWorkspace = store.BeginWorkspaceManagement
	a.sidebar.OnBeginWorkspaceRename = store.BeginWorkspaceRename
	a.sidebar.OnBeginWorkspaceRemoval = store.BeginWorkspaceRemoval
	a.sidebar.OnWorkspaceGrouping = store.SetWorkspaceGrouping
	a.sidebar.OnWorkspaceOrdering = store.SetWorkspaceOrdering
	a.sidebar.OnArchivedFilter = store.SetWorkspaceArchivedFilter
	a.sidebar.OnToggleWorkspaceGroup = store.ToggleWorkspaceGroup
	a.sidebar.OnMoveWorkspaceBefore = func(id, before string) {
		store.InsertWorkspaceBefore(context.Background(), id, before)
	}
	a.sidebar.OnMoveLocalSessionBefore = store.InsertLocalSessionBefore
	a.sidebar.OnMoveWorkspaceSessionBefore = func(workspaceID, id, before string) {
		store.InsertSessionBeforeForHost(a.hostGen, workspaceID, id, before)
	}
	a.sidebar.OnBeginRename = func(id, title string) {
		beginConversationRenamePtr(&Model{Store: store, Projects: a.projects}, id, title)
	}
	a.sidebar.OnCommitRename = store.SubmitSessionRename
	a.sidebar.OnCancelRename = store.CancelSessionRename
	a.sidebar.OnArchive = func(sessionID string) {
		archiveConversationPtr(&Model{Store: store, Projects: a.projects}, sessionID, false)
	}
	a.sidebar.OnUnarchive = func(sessionID string) {
		archiveConversationPtr(&Model{Store: store, Projects: a.projects}, sessionID, true)
	}
	a.sidebar.OnDelete = func(sessionID string) {
		// Electron session delete: confirm before session/delete.
		title := sessionID
		for _, item := range store.Published().Value.Items {
			if item.SessionID == sessionID && item.Title != "" {
				title = item.Title
				break
			}
		}
		choice, err := mygo.Dialog.Message(mygo.MessageOptions{
			Type:          mygo.MessageWarning,
			Title:         i18n.T(i18n.KeySidebarDelete),
			Message:       fmt.Sprintf(i18n.T(i18n.KeySidebarDeleteConfirm), title),
			Buttons:       []string{i18n.T(i18n.KeySidebarDelete), i18n.T(i18n.KeySidebarRenameCancel)},
			DefaultButton: 1,
			CancelButton:  1,
		})
		if err != nil || choice.Button != 0 {
			return
		}
		store.DeleteSession(context.Background(), sessionID)
	}
	a.sidebar.OnPin = func(sessionID string) {
		store.PinSession(context.Background(), sessionID)
	}
	a.sidebar.OnUnpin = func(sessionID string) {
		store.UnpinSession(context.Background(), sessionID)
	}
	a.sidebar.OnCopySessionID = func(sessionID string) {
		if strings.TrimSpace(sessionID) != "" {
			mygo.Clipboard.WriteText(sessionID)
			store.SetLastAction(i18n.T(i18n.KeySidebarCopyID) + ": " + sessionID)
		}
	}
	a.sidebar.OnFork = func(sessionID string) {
		if item, ok := conversationActionItemPtr(&Model{Store: store}, sessionID); ok && !routeProjectConversationActionPtr(&Model{Store: store, Projects: a.projects}, item, "fork") {
			store.ForkSession(context.Background(), sessionID)
		}
	}
}

func navigationViewPtr(c *ui.Context, m *Model, snap *session.ViewState) {
	store := m.Store
	sizes := m.Sizes
	a := ui.Local(c.Root(), "frame-navigation-adapter", func() navigationAdapter { return navigationAdapter{} })
	if a.store != store || a.sizes != sizes {
		a.bind(store, sizes)
	}

	a.projects = m.Projects
	a.selectedID = snap.SelectedID
	a.hostGen = snap.WorkspaceLayout.HostGeneration
	a.onSelectSession = m.OnSelectSession
	a.onToggleTools = m.OnToggleTools
	a.rightPaneOpen = m.RightPaneOpen
	a.rightPaneTab = m.RightPaneTab
	a.onCreatePluginDraft = m.OnCreatePluginDraft

	rename := store.SessionRename()
	a.renameDraft = rename.Draft

	projectModel := m.Projects
	projectModel.SearchQuery = derefString(m.SessionSearch)
	projectModel.OnResolvedFile = m.OnOpenDeliverable
	if sizes != nil || m.OnToggleTools != nil {
		projectModel.OnObserver = a.onObserver
	}

	schedules := schedstore.ViewState{}
	if m.ScheduleStore != nil {
		m.ScheduleStore.EnsureContext(context.Background(), snap.SelectedID, nil)
		schedules = m.ScheduleStore.Published().Value
	}
	menuShortcutLabels := resolvedMenuShortcutLabels(m.PageShortcutBindings)
	newSessionShortcut := menuShortcutLabels["session.new"]
	batchScope := sidebar.BatchSelectionScope(sidebar.Model{Snapshot: *snap, Collapsed: sizes.sidebarCollapsed(), SearchQuery: m.SessionSearch})
	if !a.batchScopeSet || a.batchScopeHostGen != a.hostGen || a.batchScopeCwd != snap.WorkspaceCwd || a.batchScope != batchScope {
		store.SetSessionBatchScope(batchScope)
		a.batchScopeSet = true
		a.batchScopeHostGen = a.hostGen
		a.batchScopeCwd = snap.WorkspaceCwd
		a.batchScope = batchScope
	}
	activePanel := m.ActivePanel
	if activePanel == "" && isWhaleAssistantSession(*snap) {
		activePanel = "assistant"
	}

	sb := &a.sidebar
	sb.ActivePanel = activePanel
	sb.NewSessionShortcut = newSessionShortcut
	sb.MenuShortcutLabels = menuShortcutLabels
	sb.PendingStatuses = sidebarPendingStatuses(*m)
	sb.Batch = store.SessionBatch()
	sb.ArchiveUndo = store.ArchiveUndoNotice()
	sb.HideArchivedList = m.HideArchivedList
	sb.Account = resolveNavigationAccount(*m)
	sb.Schedules = schedules
	sb.Projects = projectModel
	sb.Legacy = m.ProjectsLegacy
	sb.Collapsed = sizes.sidebarCollapsed()
	sb.ViewportW = m.ViewportW
	sb.ViewportH = m.ViewportH
	sb.Snapshot = *snap
	sb.ThemeID = m.ThemeID
	sb.SystemDark = m.SystemDark
	sb.SearchQuery = m.SessionSearch
	sb.SearchFocus = m.SessionSearchFocus
	sb.WorkspaceLabel = snap.WorkspaceCwd
	sb.RenameSessionID = rename.SessionID
	sb.RenameDraft = &a.renameDraft
	sb.RenameBusy = rename.Busy
	sb.RenameError = rename.Error
	if m.OnCreateSession != nil {
		sb.OnCreate = m.OnCreateSession
	} else {
		sb.OnCreate = a.defaultCreateSession
	}
	sb.OnOpenMarket = m.OnOpenMarket
	sb.PluginEntries = m.SidebarPlugins
	sb.Teammates = m.SidebarTeammates
	sb.OnOpenTeammate = m.OnOpenTeammate
	sb.OnOpenPlugin = m.OnOpenSidebarPlugin
	if m.OnCreatePluginDraft != nil {
		sb.OnCreatePlugin = a.onCreatePlugin
	} else {
		sb.OnCreatePlugin = nil
	}
	if workspaceConversationTabsAllowed(m) && snap.WorkspaceReady && snap.SelectedID != "" {
		sb.OpenInSessionTab = a.openInSessionTab
	} else {
		sb.OpenInSessionTab = nil
	}
	sb.OnOpenSchedule = m.OnOpenSchedule
	sb.OnOpenAssistant = m.OnOpenAssistant
	sb.OnOpenDesktopSettings = m.OnOpenDesktopSettings
	sb.OnOpenSettings = m.OnOpenSettings
	sb.ConnectionReady = m.ConnectionReady
	sb.ConnectionConnecting = m.ConnectionConnecting
	sb.ConnectionEpoch = m.ConnectionEpoch
	sb.HostNote = m.HostNote
	sb.AssistantName = m.AssistantName
	sb.ConnectionError = m.ConnectionError
	sb.OnReconnect = m.OnReconnect
	sb.DesktopUpdateInstalling = m.DesktopUpdateInstalling
	sb.DesktopUpdatePhase = m.DesktopUpdatePhase
	sb.DesktopUpdateDetail = m.DesktopUpdateDetail
	sb.OnOpenDesktopUpdate = m.OnOpenDesktopUpdate
	sb.OnContactAccount = m.OnContactAccount
	sb.OnSelectWorkspace = m.OnSelectWorkspace
	sb.OnCreateWorkspaceSession = m.OnCreateWorkspaceSession
	sb.OnBrowseWorkspace = m.OnBrowseWorkspace
	sb.DirectoryActions = m.DirectoryActions
	sb.OnNoDirectory = m.OnNoDirectory
	sb.OnRevealWorkspace = m.OnRevealWorkspace
	sb.OnRenameWorkspace = m.OnRenameWorkspace
	sb.OnDeleteWorkspace = m.OnDeleteWorkspace
	sb.OnMoveSessionBefore = m.OnMoveSessionBefore
	sb.WorkspaceRenameDraft = m.WorkspaceRenameDraft
	sb.WorkspaceMenuOpen = m.WorkspaceMenuOpen

	sidebar.ViewPtr(c, sb)
	archiveConfirmation(c, m)
	sessionFeedbackDialog(c, m)
	permissionRiskConfirmation(c, m)
}

type frameRenderScratch struct {
	snap           session.ViewState
	rawInteraction interaction.ViewState
}

func frameScratch(c *ui.Context) *frameRenderScratch {
	return ui.Local(c.Root(), "frame-render-scratch", func() frameRenderScratch { return frameRenderScratch{} })
}

func mainRow(c *ui.Context, m Model, snap session.ViewState, colors theme.Colors, border, muted ui.Color) {
	mainRowPtr(c, &m, &snap, colors, border, muted)
}

func mainRowPtr(c *ui.Context, m *Model, snap *session.ViewState, colors theme.Colors, border, muted ui.Color) {
	inspectToolCall := toolCallNavigationFrame(c, m, *snap)
	withNavigation := func(body func()) {
		if m.ExternalNavigation || workspaceAutoFullscreen(*m) {
			body()
			return
		}
		sidebarColumns(c, m.Sizes, func() {
			ui.Column(c.Key("frame-sidebar-pane")).Fill().MinWidth(0).MinHeight(0).Children(func() {
				navigationViewPtr(c, m, snap)
			})
		}, body)
	}
	withNavigation(func() {
		scratch := frameScratch(c)
		if m.Interactions != nil {
			scratch.rawInteraction = m.Interactions.SnapshotForAgent(snap.SelectedID)
		} else {
			scratch.rawInteraction = interaction.ViewState{}
		}
		rawInteraction := &scratch.rawInteraction
		hero := conversationPhase(*snap, viewHasSessionInteractions(*rawInteraction)) == conversationHero
		paintHeader := func() {
			headerHeight := workspaceSharedCaptionPtr(c, m, snap, colors, hero, rawInteraction)
			headerHeight += workspaceConversationTabsPtr(c, m, *snap)
			m.centerHeight = max(float32(0), m.centerHeight-headerHeight)
		}
		// Electron desktop defaults to 2-column (rail | chat). Files/diff mounts
		// only when FilePaneWidth > 0 (tools toggle); otherwise chat fills.
		paintChat := func() {
			paintConversationAreaPtr(c, m, snap, rawInteraction, colors, muted, inspectToolCall)
		}
		paintCenter := func() {
			centerTerminalColumnPtr(c, m, paintChat, func() {
				termui.View(c, termui.Model{
					Panel: m.Terminal, ThemeID: m.ThemeID, SystemDark: m.SystemDark,
					ShellsNote: m.TerminalShellsNote, Shells: m.TerminalShells, RemoteShell: m.TerminalRemoteShell,
					DefaultShell: m.TerminalDefaultShell, OnSelectDefaultShell: m.OnSelectTerminalShell,
					OnRestart: m.OnRestartTerminal, OnClose: m.OnCloseTerminal,
					OnAddToChat: m.OnAddSelectionToChat, CanAddToChat: m.CanAddSelectionToChat,
					TargetBinding: m.FileBindingID, OnOpenTarget: m.OnOpenTerminalTarget, OnOpenShortcuts: m.OnOpenSettings,
				})
			})
		}
		workspaceColumnsPtr(c, m, paintCenter, paintHeader)
	})
}
