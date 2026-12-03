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
	"whaleisle/internal/store/hostterminal"
	"whaleisle/internal/store/interaction"
	schedstore "whaleisle/internal/store/schedule"
	"whaleisle/internal/store/session"
	"whaleisle/internal/store/settings"
	"whaleisle/internal/ui/agents"
	"whaleisle/internal/ui/browserpreview"
	"whaleisle/internal/ui/chrome"
	"whaleisle/internal/ui/composer"
	"whaleisle/internal/ui/design"
	"whaleisle/internal/ui/diffsurface"
	"whaleisle/internal/ui/filelink"
	"whaleisle/internal/ui/files"
	"whaleisle/internal/ui/i18n"
	interui "whaleisle/internal/ui/interaction"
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
	TranscriptWidth   float32 // local message-body preference; independent of pane and composer widths
	transcriptGesture conversationWidthGesture
	dragging          bool               // transient parent-divider gesture; child tracks must not ease behind it
	Responsive        *SidebarResponsive // transient; never persisted as a width preference
	Workspace         *WorkspacePanes
	Sidebar           float32
	SidebarExpanded   float32 // last expanded preference; Sidebar=0 is the compact rail
	Center            float32 // resolved chat width; not a saved right-pane preference
	viewportW         float32 // viewport the columns were resolved against
	Right             float32 // remembered right width, 0 = first-open viewport default
	Main              float32 // height of the dialogue column when the terminal is open
	Bottom            float32 // >40 shows the terminal (saved height preference when hidden)
	RightTree         float32 // height of file tree above preview in the right pane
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
	OnOpenScheduleTask      func(schedstore.Entry)
	OnOpenScheduleSession   func(schedstore.Entry)
	OnScheduleInvalidate    func()
	// PageShortcutBindings contains committed native overrides; nil uses defaults.
	PageShortcutBindings map[string]string
	SessionSearchFocus   *bool
	OnOpenWorkspaceFiles func()
	BrowserContent       func(*ui.Context)
	RemoteFilesContent   func(*ui.Context, *session.Store, *remoteui.FileWorkspaceState) bool
	NewWorkspaceBrowser  func() *browserpreview.Controller
	OnHideBrowser        func()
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

	RightPaneTab            *string // "files" | "diff" | "agents"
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
	OnStatWorkspaceFile              func(rel string) string
	FileStatNote                     *string
	OnPickHeroWorkspace              func()
	WorkspacePickerAnchor            *ui.Handle
	OnNoDirectory                    func()
	OnCreateWorkspaceSession         func(uint64, string)
	OnSelectWorkspace                func(string)
	OnBrowseWorkspace                func() // SidebarRoot 鈽?/ folder row
	DirectoryActions                 []workspacepicker.DirectoryAction
	OnRevealWorkspace                func()
	OnOpenWorkspaceLocal             func()
	OnRenameWorkspace                func(title string)
	OnDeleteWorkspace                func()
	OnMoveSessionBefore              func(sessionID, beforeSessionID string)
	WorkspaceRenameDraft             *string
	WorkspaceMenuOpen                *bool
	OnOpenFloatingDoc                func(string)
	OnOpenDoc                        func(absPath string, kind workspacefs.DocKind, inWebView bool)
	OnOpenMedia                      func(path string, floating bool)
	OnRevealFile                     func(absPath string)
	OnOpenWithApp                    func(absPath, appID string)
	FileOpenWithApps                 []files.OpenWithApp
	FileOpenWithState                *files.OpenWithState
	OnRefreshFileOpenWith            func()
	OnOpenWithEditor                 func(absPath, editorID string, line int)
	FileEditorApps                   []files.OpenWithApp
	OnRenderOfficePDF                func(rel string)
	OfficePreviewStatus              func(path string) string
	OnOpenBrowserPreview             func()
	OnOpenMarket                     func()
	SidebarPlugins                   []sidebar.PluginEntry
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

	Terminal              *termui.Panel
	HostTerminalStore     *hostterminal.Store
	HostTerminalUI        *termui.HostState
	TerminalShellsNote    string
	OnAddSelectionToChat  func(string) error
	OnOpenTerminalTarget  func(string) error
	CanAddSelectionToChat bool

	ConnectionBanner string
	HostStatus       func(*ui.Context)
	ConnectionReady  bool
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
	OnInlineVisualReply           func(attachmentID string) session.InlineVisualReply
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

	workspacePane     *WorkspacePane
	centerHeight      float32 // resolved height below titlebar for terminal concessions
	captionRightInset float32
	jobsHeaderMounted *bool
}

// View paints the main dialogue shell below the title bar.
func View(c *ui.Context, m Model) {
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
	prepareWorkspace(m)
	m.Sizes.Workspace.beginFileProjectionPtr(&m)
	defer m.Sizes.Workspace.finishFileProjection(m)
	if !workspaceVisible(m, "browser") && m.OnHideBrowser != nil {
		m.OnHideBrowser()
	}

	if m.FileTabs != nil && !workspaceVisible(m, "files") {
		m.FileTabs.CancelPlanRead()
		m.FileTabs.Pause()
	}
	if m.Store == nil {
		return
	}
	syncExternalAccount(c, m)
	if !workspaceVisible(m, "agents") {
		m.Store.CloseAgentNavigation()
	}
	viewport, viewportHeight := viewportDIP(c)
	m.ViewportW, m.ViewportH = viewport, viewportHeight
	m.Sizes.observeSidebarGeometry(c, viewport, viewportHeight)
	m.Sizes.ObserveSidebarSessionSelection(m.Store.Published().Value)
	b := frameBridgeFor(c)
	b.m = m
	mp := &b.m
	registerPageCommandsPtr(c, mp)
	th := theme.Resolve(mp.ThemeID)
	colors := th.Active(mp.SystemDark)
	t := tk(c)
	border := t.Border
	muted := t.MutedForeground
	if mp.DisableDeveloperTools && !mp.DeveloperToolsPending && mp.ChatPaneTab != nil && *mp.ChatPaneTab == "trajectory" {
		selectConversationView(*mp, "chat")
	}
	mp.Store.LoadStopSequenceConfig()
	b.snap = renderSnapshot(*mp)
	b.snap.AgentPresetLabels = mp.Store.AgentPresetLabelsForDeveloperTools(!mp.DisableDeveloperTools)
	if mp.HostTerminalUI != nil {
		observeHostTerminalPanes(*mp)
	}
	if mp.FileTabs != nil {
		mp.FileTabs.SyncPlanSession(b.snap.SelectedID)
	}
	if mp.Interactions != nil {
		SyncSessionInteractions(mp.Store, mp.Interactions, b.snap)
	}
	if mp.Sizes == nil {
		fallback := DefaultLayout()
		mp.Sizes = &fallback
	}
	cols := mp.Sizes.resolveColumnsWithReserve(viewport, mp.RightOverlayReserve, mp.RightPaneOpen)
	// Below 768 the right dock derives fullscreen from the live frame width.
	// At larger widths an explicit delivery still needs a visible fallback if
	// the normal details track cannot fit. Failed previews never change mode.
	if preview := mp.OnPreviewDeliverable; preview != nil {
		b.previewFn = preview
		b.previewSizes = mp.Sizes
		b.previewViewport = viewport
		b.previewReserve = mp.RightOverlayReserve
		mp.OnPreviewDeliverable = b.previewDeliverable
	}
	if mp.FilePaneWidth == nil {
		mp.FilePaneWidth = &cols.Details
	} else {
		*mp.FilePaneWidth = cols.Details
	}

	// Grow below titlebar without percent-height double counting. Theme BG is
	// the center's surface; the sidebar and right track own their own surfaces.
	shell := ui.Column(c).Grow(1).MinHeight(0)
	// ExternalNavigation's outer NavigationShell already owns the common canvas
	// when flat; under a live backdrop each column owns its own single layer.
	if !mp.ExternalNavigation && !frameSplitBackdropColumns(*mp) {
		shell.Background(frameCanvasFill(t))
	}
	workspaceFloatDropSurfacePtr(c, mp, shell)
	_, height := viewportDIP(c)
	// The titlebar is above this shell. Its previous-frame origin remains
	// stable during a window resize; preserve a visible terminal below it.
	mp.centerHeight = maxf(0, height-shell.Bounds().Y)
	b.colors = colors
	b.border = border
	b.muted = muted
	shell.Children(b.shellChildren)
	if !jobsMounted && mp.Store != nil {
		mp.Store.UnmountNativeJobs()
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
	navigationViewPtr(c, &m, snap)
}

func navigationViewPtr(c *ui.Context, m *Model, snap session.ViewState) {
	b := frameBridgeFor(c)
	store := m.Store
	sizes := m.Sizes
	projectsCopy := m.Projects
	selectRoot := m.OnSelectSession
	if selectRoot == nil {
		selectRoot = store.Select
	}
	b.navStore = store
	b.navSizes = sizes
	b.navProjects = projectsCopy
	b.navHostGen = snap.WorkspaceLayout.HostGeneration
	b.navSelectRoot = selectRoot
	b.navCreateFn = m.OnCreateSession
	b.navCreatePluginFn = m.OnCreatePluginDraft
	b.navToggleTools = m.OnToggleTools
	b.navRightPaneOpen = m.RightPaneOpen
	b.navRightPaneTab = m.RightPaneTab

	rename := store.SessionRename()
	projectModel := projectsCopy
	projectModel.SearchQuery = derefString(m.SessionSearch)
	projectModel.OnResolvedFile = m.OnOpenDeliverable
	if sizes != nil || m.OnToggleTools != nil {
		projectModel.OnObserver = b.navObserver
	}
	schedules := schedstore.ViewState{}
	if m.ScheduleStore != nil {
		m.ScheduleStore.EnsureContext(context.Background(), snap.SelectedID, nil)
		schedules = m.ScheduleStore.Published().Value
	}
	menuShortcutLabels := resolvedMenuShortcutLabels(m.PageShortcutBindings)
	newSessionShortcut := menuShortcutLabels["session.new"]
	store.SetSessionBatchScope(sidebar.BatchSelectionScope(sidebar.Model{Snapshot: snap, Collapsed: sizes.sidebarCollapsed(), SearchQuery: m.SessionSearch}))
	activePanel := m.ActivePanel
	if activePanel == "" && isWhaleAssistantSession(snap) {
		activePanel = "assistant"
	}
	var onCreatePlugin func()
	if m.OnCreatePluginDraft != nil {
		onCreatePlugin = b.navCreatePlugin
	}
	sidebar.View(c, sidebar.Model{
		ActivePanel:           activePanel,
		NewSessionShortcut:    newSessionShortcut,
		MenuShortcutLabels:    menuShortcutLabels,
		PendingStatuses:       sidebarPendingStatuses(*m),
		Batch:                 store.SessionBatch(),
		OnBatchEdit:           store.EditSessionBatch,
		OnBatchRequest:        store.RequestSessionBatch,
		OnBatchConfirm:        b.navBatchConfirm,
		OnBatchCancel:         store.CancelSessionBatch,
		ArchiveUndo:           store.ArchiveUndoNotice(),
		OnUndoArchive:         store.UndoArchive,
		HideArchivedList:      m.HideArchivedList,
		Account:               resolveNavigationAccount(*m),
		Schedules:             schedules,
		Projects:              projectModel,
		Collapsed:             sizes.sidebarCollapsed(),
		ViewportW:             m.ViewportW,
		ViewportH:             m.ViewportH,
		OnToggle:              sizes.ToggleSidebar,
		Snapshot:              snap,
		ThemeID:               m.ThemeID,
		SystemDark:            m.SystemDark,
		SearchQuery:           m.SessionSearch,
		SearchFocus:           m.SessionSearchFocus,
		WorkspaceLabel:        store.WorkspaceCwd(),
		RenameSessionID:       rename.SessionID,
		RenameDraft:           &rename.Draft,
		RenameBusy:            rename.Busy,
		RenameError:           rename.Error,
		OnRenameDraftChanged:  store.EditSessionRename,
		OnSelect:              b.navSelectSession,
		OnRefresh:             b.navRefresh,
		OnCreate:              b.navCreateSession,
		OnOpenMarket:          m.OnOpenMarket,
		PluginEntries:         m.SidebarPlugins,
		OnOpenPlugin:          m.OnOpenSidebarPlugin,
		OnCreatePlugin:        onCreatePlugin,
		OnOpenSchedule:        m.OnOpenSchedule,
		OnOpenAssistant:       m.OnOpenAssistant,
		OnOpenDesktopSettings: m.OnOpenDesktopSettings,
		OnOpenSettings:        m.OnOpenSettings,
		ConnectionReady:       m.ConnectionReady, ConnectionConnecting: m.ConnectionConnecting, ConnectionEpoch: m.ConnectionEpoch,
		HostNote:                m.HostNote,
		AssistantName:           m.AssistantName,
		ConnectionError:         m.ConnectionError,
		OnReconnect:             m.OnReconnect,
		DesktopUpdateInstalling: m.DesktopUpdateInstalling,
		DesktopUpdatePhase:      m.DesktopUpdatePhase, DesktopUpdateDetail: m.DesktopUpdateDetail, OnOpenDesktopUpdate: m.OnOpenDesktopUpdate,
		OnContactAccount:             m.OnContactAccount,
		OnRetryWorkspacePreferences:  store.RetryWorkspacePreferences,
		OnDropWorkspaceBefore:        b.navDropWorkspaceBefore,
		OnSelectWorkspace:            m.OnSelectWorkspace,
		OnCreateWorkspaceSession:     m.OnCreateWorkspaceSession,
		OnManageWorkspace:            store.BeginWorkspaceManagement,
		OnBeginWorkspaceRename:       store.BeginWorkspaceRename,
		OnBeginWorkspaceRemoval:      store.BeginWorkspaceRemoval,
		OnWorkspaceGrouping:          store.SetWorkspaceGrouping,
		OnWorkspaceOrdering:          store.SetWorkspaceOrdering,
		OnArchivedFilter:             store.SetWorkspaceArchivedFilter,
		OnToggleWorkspaceGroup:       store.ToggleWorkspaceGroup,
		OnMoveWorkspaceBefore:        b.navMoveWorkspaceBefore,
		OnMoveLocalSessionBefore:     store.InsertLocalSessionBefore,
		OnMoveWorkspaceSessionBefore: b.navMoveWorkspaceSessionBefore,
		OnBrowseWorkspace:            m.OnBrowseWorkspace,
		DirectoryActions:             m.DirectoryActions,
		OnNoDirectory:                m.OnNoDirectory,
		OnRevealWorkspace:            m.OnRevealWorkspace,
		OnRenameWorkspace:            m.OnRenameWorkspace,
		OnDeleteWorkspace:            m.OnDeleteWorkspace,
		OnMoveSessionBefore:          m.OnMoveSessionBefore,
		WorkspaceRenameDraft:         m.WorkspaceRenameDraft,
		WorkspaceMenuOpen:            m.WorkspaceMenuOpen,
		OnBeginRename:                b.navBeginRename,
		OnCommitRename:               store.SubmitSessionRename,
		OnCancelRename:               store.CancelSessionRename,
		OnArchive:                    b.navArchive,
		OnUnarchive:                  b.navUnarchive,
		OnDelete:                     b.navDelete,
		OnPin:                        b.navPin,
		OnUnpin:                      b.navUnpin,
		OnCopySessionID:              b.navCopySessionID,
		OnFork:                       b.navFork,
	})
	archiveConfirmation(c, m)
	sessionFeedbackDialog(c, m)
	permissionRiskConfirmation(c, m)
}

func mainRow(c *ui.Context, m Model, snap session.ViewState, colors theme.Colors, border, muted ui.Color) {
	mainRowPtr(c, &m, snap, colors, border, muted)
}

func mainRowPtr(c *ui.Context, m *Model, snap session.ViewState, colors theme.Colors, border, muted ui.Color) {
	b := frameBridgeFor(c)
	if m != &b.m {
		b.m = *m
		m = &b.m
	}
	b.snap = snap
	b.colors = colors
	b.border = border
	b.muted = muted
	b.inspectToolCall = toolCallNavigationFrame(c, m, snap)
	if m.ExternalNavigation || workspaceAutoFullscreen(*m) {
		mainRowBodyBridge(b)
		return
	}
	sidebarColumns(c, m.Sizes, b.navSidebarWrap, b.mainWithNavBody)
}

// The visible takeover follows the pending-interaction registry, before the
// selected pending value is passed to composer slots. Larger precedence wins:
// plan review 2, question 1, approval 0; newest publication wins within a rank.
// Continued late-answer cards are history and do not hide the draft.
func composerInteraction(snap interaction.ViewState) (interaction.ViewState, bool) {
	return interui.SelectComposerInteraction(snap)
}

func derefString(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

// conversationContentWidth is the shared raw width axis from ConversationRoot:
// clamp(680, 64% column, 920). Each seat clamps its own rendered envelope, so
// transcript W and input-card W+32 remain aligned even on a narrow column.
func conversationContentWidth(colW float32) float32 {
	return min(float32(920), maxf(680, colW*0.64))
}

func rightPane(c *ui.Context, m Model) {
	t := tk(c)
	border := t.Border

	tab := "files"
	if m.RightPaneTab != nil {
		switch *m.RightPaneTab {
		case "guide", "project-team", "custom-panels", "session-inspector-log", "changes-review", "subagentchat", "plan", "diff", "agents", "team", "browser", "host-terminal", "schedule-task":
			tab = *m.RightPaneTab
		}
	}

	artifact := ui.Column(c.Key("frame-right-pane:" + tab)).Label("Skin artifact boundary").Fill().MinWidth(0)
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
	} else {
		if m.workspacePane == nil || m.workspacePane.Kind != "project-observer" {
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
				ChatPreferences:    m.ChatPreferences,
				OnOpenChat:         subagentChatOpener(m),
				OnOpenConversation: subagentConversationOpener(m),
				Interactions:       m.Interactions,
				OnOpenPlanResource: m.OnOpenPlanResource,
				Store:              navigation,
				Manager:            m.AgentPresetManager,
				PresetManagerOpen:  m.AgentsPresetManagerOpen,
				Snapshot:           renderSnapshot(m),
				ThemeID:            m.ThemeID,
				SystemDark:         m.SystemDark,
				PromptDraft:        m.AgentsPromptDraft,
				ChildDraft:         m.ChildDraft,
				BusyEnter:          m.ChildBusyEnter,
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
			diffsurface.View(c, diffsurface.Model{
				OnOpenFile: func(path string) error {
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
					}, path)
				},
				Workbench:     m.GitWorkbench,
				WorkspaceRoot: m.WorkspaceRoot,
				ThemeID:       m.ThemeID,
				SystemDark:    m.SystemDark,
				PathFilter:    m.DiffPath,
				Text:          m.DiffText,
				ErrMsg:        m.DiffErr,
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
		fileModel := files.Model{
			TreeOnly:            tab == "files" && !resourceOnly,
			ResourceOnly:        resourceOnly,
			Media:               m.Media,
			PlanOnly:            tab == "plan",
			AllowPageShortcuts:  m.FileShortcuts,
			OnNewTab:            m.OnOpenFilePicker,
			PlanSnapshot:        renderSnapshot(m),
			OnLoadPlanHistory:   func() { m.Store.LoadEarlierHistory(context.Background()) },
			ReadSubagentPlan:    m.Store.ReadSubagentPlan,
			Tabs:                m.FileTabs,
			BindingID:           m.FileBindingID,
			SessionID:           m.Store.SelectedSessionID(),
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
				diffsurface.StartDiffAsync(m.GitWorkbench, m.WorkspaceRoot, rel, m.DiffText, m.DiffErr, c.Services().Invalidate)
			},
			OnSaveEdit: func(rel, text string) error {
				full, err := workspacefs.JoinRoot(m.WorkspaceRoot, rel)
				if err != nil {
					return err
				}
				return workspacefs.WriteFileText(full, text)
			},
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
		fileModel.OnOpenResource = func(path string) error { return openWorkspaceFileResource(m, fileModel, path) }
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
		files.View(c, fileModel)
	})
}

var (
	telemetrySpeedSVG = ui.MustParseSVG([]byte(`<svg width="16" height="16" viewBox="0 0 16 16" fill="none" xmlns="http://www.w3.org/2000/svg" stroke-width="1"><path d="M3.4041 13.096C2.49514 12.187 1.87614 11.0288 1.62537 9.76798C1.37459 8.50716 1.50331 7.20028 1.99525 6.01261C2.48719 4.82494 3.32025 3.80981 4.3891 3.09557C5.45795 2.38134 6.71458 2.00008 8.0001 2C9.28563 2.00008 10.5423 2.38134 11.6111 3.09557C12.68 3.80981 13.513 4.82494 14.005 6.01261C14.4969 7.20028 14.6256 8.50716 14.3748 9.76798C14.1241 11.0288 13.5051 12.187 12.5961 13.096" stroke="currentColor"/><path d="M8 8.49994L11.6114 4.88855" stroke="currentColor"/><path d="M8 9.75C8.69036 9.75 9.25 9.19036 9.25 8.5C9.25 7.80964 8.69036 7.25 8 7.25C7.30964 7.25 6.75 7.80964 6.75 8.5C6.75 9.19036 7.30964 9.75 8 9.75Z" fill="currentColor"/></svg>`))
	telemetryCacheSVG = ui.MustParseSVG([]byte(`<svg width="16" height="16" viewBox="0 0 16 16" fill="none" xmlns="http://www.w3.org/2000/svg" stroke-width="1"><path d="M13.1967 5.1869C13.7232 4.77378 14.0003 4.30517 14.0001 3.82819C14.0003 3.3512 13.7232 2.88259 13.1967 2.46947C12.6702 2.05635 11.9128 1.71328 11.0006 1.47475C10.0885 1.23621 9.05371 1.11062 8.00039 1.1106C6.94707 1.11057 5.9123 1.23612 5.00009 1.47461C4.08742 1.71301 3.32948 2.05604 2.80249 2.46919C2.2755 2.88235 1.99805 3.35106 1.99805 3.82819C1.99805 4.30531 2.2755 4.77402 2.80249 5.18718C3.32948 5.60033 4.08742 5.94336 5.00009 6.18176C5.9123 6.42025 6.94707 6.5458 8.00039 6.54578C9.05371 6.54575 10.0885 6.42016 11.0006 6.18163C11.9128 5.94309 12.6702 5.60002 13.1967 5.1869Z" stroke="currentColor"/><path d="M2 3.80371V11.7848" stroke="currentColor"/><path d="M14 3.80371V11.7848" stroke="currentColor"/><path d="M2 7.81396C2 8.60524 2.63214 9.36411 3.75736 9.92363C4.88258 10.4832 6.4087 10.7975 8 10.7975C9.5913 10.7975 11.1174 10.4832 12.2426 9.92363C13.3679 9.36411 14 8.60524 14 7.81396" stroke="currentColor"/><path d="M2 11.7847C2 12.6081 2.63214 13.3977 3.75736 13.98C4.88258 14.5622 6.4087 14.8893 8 14.8893C9.5913 14.8893 11.1174 14.5622 12.2426 13.98C13.3679 13.3977 14 12.6081 14 11.7847" stroke="currentColor"/></svg>`))
)

func composerTelemetryDock(c *ui.Context, snap session.ViewState, m costui.Model, muted ui.Color) bool {
	if snap.SelectedID == "" || m.State == nil {
		return false
	}
	for _, ns := range m.Preferences.Namespaces {
		if ns.NS == "ui-conversation" {
			raw := strings.ReplaceAll(string(ns.Value), " ", "")
			if strings.Contains(raw, `"sessionCost":true`) || strings.Contains(raw, `"statsLine":false`) {
				return false
			}
			break
		}
	}
	memo := ui.Local(c.Root(), "dock-performance-history-derived", func() session.HistoryDerivedMemo { return session.HistoryDerivedMemo{} })
	perfTokens, perfMS, _ := memo.RecordedPerformance(snap)
	var prompt, hit float64
	for _, source := range snap.CostSources {
		if source.ID != snap.SelectedID || source.Usage == nil {
			continue
		}
		for _, route := range source.Usage.Models {
			if route.Peak != nil {
				prompt += route.Peak.Miss + route.Peak.Hit
				hit += route.Peak.Hit
			}
			if route.OffPeak != nil {
				prompt += route.OffPeak.Miss + route.OffPeak.Hit
				hit += route.OffPeak.Hit
			}
		}
	}
	if prompt <= 0 {
		for _, source := range snap.CostSources {
			if source.Usage == nil {
				continue
			}
			for _, route := range source.Usage.Models {
				if route.Peak != nil {
					prompt += route.Peak.Miss + route.Peak.Hit
					hit += route.Peak.Hit
				}
				if route.OffPeak != nil {
					prompt += route.OffPeak.Miss + route.OffPeak.Hit
					hit += route.OffPeak.Hit
				}
			}
		}
	}
	hasSpeed := perfMS > 0 && perfTokens > 0
	hasCache := prompt > 0
	if !hasSpeed && !hasCache {
		return false
	}
	// InputBar .dock keeps its 24px stat row 4px under the card and 4px above
	// the window edge; the region's own 4 DIP bottom pad ends the strip.
	ui.Column(c).Key("composer-dock").Label("Composer dock").FillWidth().MinHeight(28).Padding(design.Sp(1), design.Sp(2), 0, design.Sp(2)).Gap(design.Sp(1)).AlignItems(ui.Center).Children(func() {
		ui.Row(c).Key("composer-dock-stats").FillWidth().Justify(ui.Center).AlignItems(ui.Center).Gap(design.Sp(3)).Children(func() {
			if hasSpeed {
				ui.Row(c).AlignItems(ui.Center).Gap(design.Sp(1.5)).Padding(design.BorderWidth, design.Sp(2)).Children(func() {
					ui.Icon(c, telemetrySpeedSVG).Size(14, 14).TextColor(muted)
					ui.Text(c, fmt.Sprintf("%.0f %s", perfTokens*1000/perfMS, i18n.T(i18n.KeyComposerDockSpeedUnit))).FontSize(design.TextXS.Size).FixedLineHeight(design.TextXS.LineHeight).TextColor(muted)
				})
			}
			if hasCache {
				pct := 100 * hit / prompt
				pctText := fmt.Sprintf("%.0f%%", math.Round(pct))
				if pct < 100 && math.Round(pct) >= 100 {
					pctText = fmt.Sprintf("%.1f%%", pct)
				}
				ui.Row(c).AlignItems(ui.Center).Gap(design.Sp(1.5)).Padding(design.BorderWidth, design.Sp(2)).Children(func() {
					ui.Icon(c, telemetryCacheSVG).Size(14, 14).TextColor(muted)
					ui.Text(c, fmt.Sprintf(i18n.T(i18n.KeyComposerDockCacheHit), pctText)).FontSize(design.TextXS.Size).FixedLineHeight(design.TextXS.LineHeight).TextColor(muted)
				})
			}
		})
	})
	return true
}

func selectedConversationParent(snap session.ViewState) string {
	for _, item := range snap.Items {
		if item.SessionID == snap.SelectedID {
			return item.ParentID
		}
	}
	return ""
}
