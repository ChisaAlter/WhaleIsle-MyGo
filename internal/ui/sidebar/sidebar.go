// Package sidebar draws the workspace and session tree: search, create, pin,
// archive, delete and rename over the session store.
package sidebar

import (
	"runtime"
	"strings"

	"github.com/egoist/mygo/ui"

	"whaleisle/internal/product"
	schedstore "whaleisle/internal/store/schedule"
	"whaleisle/internal/store/session"
	"whaleisle/internal/ui/chrome"
	"whaleisle/internal/ui/coss"
	"whaleisle/internal/ui/design"
	"whaleisle/internal/ui/i18n"
	"whaleisle/internal/ui/projects"
	"whaleisle/internal/ui/theme"
	"whaleisle/internal/ui/workspacepicker"
)

// whaleAssistantNavLabel renders only the published snapshot. The name is
// fetched through the Whale settings observation flow (Host plugin RPC); this
// draw path never touches disk.
func whaleAssistantNavLabel(m Model) string {
	fallback := i18n.T(i18n.KeySidebarAssistant)
	if !m.ConnectionReady {
		return fallback
	}
	if name := strings.TrimSpace(m.AssistantName); name != "" {
		return name
	}
	return fallback
}

func sidebarToggleTooltip(m Model, label string) string {
	if shortcut := strings.TrimSpace(m.MenuShortcutLabels["sidebar.toggle"]); shortcut != "" {
		return label + " (" + shortcut + ")"
	}
	return label
}

func sidebarUpdatePhase(m Model) string {
	if m.DesktopUpdateInstalling {
		return "installing"
	}
	switch m.DesktopUpdatePhase {
	case "checking", "available", "incompatible", "downloading", "verifying", "installing", "ready":
		return m.DesktopUpdatePhase
	}
	return ""
}

// viewport is the window's client area in DIPs: the frame's measurement when the
// sidebar is painted inside it, Context.Size otherwise (tests, previews).
func (m Model) viewport(c *ui.Context) (width, height float32) {
	if m.ViewportW > 0 && m.ViewportH > 0 {
		return m.ViewportW, m.ViewportH
	}
	return c.Size()
}

var sidebarVirtualRowHook func(surface string, index int, id string)

func sidebarListMaxHeight(m Model, c *ui.Context, ratio float32) float32 {
	_, winH := m.viewport(c)
	if winH <= 0 {
		winH = 600
	}
	if ratio >= 0.99 {
		return max(120, winH)
	}
	return max(120, winH*ratio)
}

// SearchResultSelection carries the normalized query and snippet from a
// sidebar cross-session search hit so the main conversation can locate it.
type SearchResultSelection struct {
	SessionID string
	Query     string
	Snippet   string
}

// PluginEntry represents one custom installed plugin row in the left sidebar.
type PluginEntry struct {
	ID    string
	Label string
	Order int
}

// Model is sidebar state for one frame.
type Model struct {
	pinnedSection      bool
	scrollbarsVisible  bool
	sidebarBodyFill    bool
	sessionContext     string
	schedulesBySession map[string][]schedstore.Entry
	DirectoryActions   []workspacepicker.DirectoryAction
	// ViewportW/H are the window's client area in DIPs. Context.Size reports
	// device pixels on a scaled display, so the hover cards take their bounds
	// from here and fall back to Context.Size only when the frame did not say.
	ViewportW       float32
	ViewportH       float32
	ConnectionReady bool
	// AssistantName is the published Whale display name snapshot; empty falls
	// back to the localized assistant label. Populated by the Host-side
	// settings observer, never read from disk here.
	AssistantName           string
	ConnectionError         string
	DesktopUpdateInstalling bool
	DesktopUpdatePhase      string
	DesktopUpdateDetail     string
	OnOpenDesktopUpdate     func()
	ConnectionConnecting    bool
	// HostNote is what the empty session list says while the local service is
	// not ready (internal/hoststate). It outranks the workspace copy: with no
	// service there are no sessions to connect to yet.
	HostNote        string
	ConnectionEpoch uint64
	OnReconnect     func()
	PendingStatuses map[string]string
	sessionDrag     *sessionDragContext
	sessionHover    *sessionHoverState
	Batch           session.SessionBatch
	OnBatchEdit     func(string, []session.SessionBatchTarget)
	OnBatchRequest  func(string)
	OnBatchConfirm  func(uint64)
	OnBatchCancel   func(uint64)
	// ArchiveUndo is the store's live undo offer after an archive; the sidebar
	// renders it as a receipt row with a real undo button until it expires.
	ArchiveUndo                 *session.ArchiveUndoNotice
	OnUndoArchive               func(uint64)
	Schedules                   schedstore.ViewState
	OnRetryWorkspacePreferences func()
	OnDropWorkspaceBefore       func(uint64, string, string)
	OnSelectWorkspace           func(string)
	// OnCreateWorkspaceSession opens a session in the addressed Host workspace.
	OnCreateWorkspaceSession     func(uint64, string)
	OnManageWorkspace            func(string)
	OnBeginWorkspaceRename       func(string)
	OnBeginWorkspaceRemoval      func(string)
	OnWorkspaceGrouping          func(string)
	OnWorkspaceOrdering          func(string)
	OnToggleWorkspaceGroup       func(string)
	OnMoveWorkspaceBefore        func(string, string)
	OnMoveWorkspaceSessionBefore func(string, string, string)
	OnMoveLocalSessionBefore     func(uint64, string, string, string)

	Projects projects.Model
	// Legacy is the read-only legacy-project import section; rendered only
	// when the controller reports legacy data.
	Legacy           projects.LegacyModel
	HideArchivedList bool
	// Account is the bottom account seat (avatar, name, menu). The shell fills
	// it from the account details snapshot and the sign-out flow; the zero value
	// still renders the row and routes account settings to OnOpenSettings.
	Account Account
	// OnArchivedFilter writes the shared Host-scoped preference. When present,
	// Snapshot.WorkspaceLayout.ArchivedFilter is the sole live value.
	OnArchivedFilter func(string)
	// BrowseArchivedFilter is a compatibility binding for standalone callers.
	// Browsing and search both read this same choice; product uses the callback.
	BrowseArchivedFilter *string
	archiveExpanded      *bool
	archiveMotion        *workspaceListMotionState
	searchState          *sessionSearchState
	workspaceWatermarks  *workspaceWatermarkState
	sidebarDrag          *sidebarDragState
	Collapsed            bool
	OnToggle             func()
	Snapshot             session.ViewState
	ThemeID              string
	SystemDark           bool
	SearchQuery          *string
	// SearchArchivedFilter is a compatibility alias of BrowseArchivedFilter.
	SearchArchivedFilter *string
	SearchFocus          *bool
	WorkspaceLabel       string
	OnSelect             func(sessionID string)
	OnSelectSearchResult func(SearchResultSelection)
	OnRefresh            func()
	OnCreate             func()
	// ActivePanel is the built-in route or live NativeView handle; empty means conversation.
	ActivePanel        string
	NewSessionShortcut string
	MenuShortcutLabels map[string]string
	OnNoDirectory      func()
	OnOpenMarket       func()
	PluginEntries      []PluginEntry
	// Teammates is the dshbot roster bot section (大肥鱼队友); the shell
	// passes an empty slice when dshbot is disabled or the roster is empty.
	Teammates             []Teammate
	OnOpenTeammate        func(Teammate)
	OnOpenPlugin          func(string)
	OnCreatePlugin        func()
	OnOpenSchedule        func()
	OnOpenAssistant       func()
	OnOpenDesktopSettings func()
	OnContactAccount      func()
	OnOpenSettings        func()
	// OnBrowseWorkspace opens the folder picker (SidebarRoot ☰ / workspace row).
	OnBrowseWorkspace func()
	// OnRevealWorkspace opens the current workspace in the OS file manager.
	OnRevealWorkspace     func()
	OnRevealWorkspacePath func(id, path string)
	ArchiveConfirm        *ArchiveConfirmState
	DeleteConfirm         *DeleteConfirmState
	// OnRenameWorkspace calls workspace/rename when a workspace id is known.
	OnRenameWorkspace func(title string)
	// OnDeleteWorkspace calls workspace/delete when a workspace id is known.
	OnDeleteWorkspace    func()
	WorkspaceRenameDraft *string
	// WorkspaceMenuOpen toggles the ☰ popover; nil uses a package fallback.
	WorkspaceMenuOpen    *bool
	RenameSessionID      string
	RenameDraft          *string
	RenameBusy           bool
	RenameError          string
	OnRenameDraftChanged func(string)
	OnBeginRename        func(sessionID, currentTitle string)
	OnCommitRename       func(sessionID, title string)
	OnCancelRename       func()
	OnArchive            func(sessionID string)
	OnUnarchive          func(sessionID string)
	OnDelete             func(sessionID string)
	OnPin                func(sessionID string)
	OnUnpin              func(sessionID string)
	OnCopySessionID      func(sessionID string)
	OpenInSessionTab     func(sessionID string) func()
	OnFork               func(sessionID string)
	// OnMoveSessionBefore reorders via workspace/insertSessionBefore (beforeSessionID may be empty = top).
	OnMoveSessionBefore func(sessionID, beforeSessionID string)
}

var workspaceMenuFB bool

// sidebarBrand keeps the caption drag surface outside the non-macOS session button.
func sidebarBrand(c *ui.Context, m Model, platform string) {
	sidebarBrandPtr(c, &m, platform)
}

func sidebarBrandPtr(c *ui.Context, m *Model, platform string) {
	t := tok(c)
	fg, muted := t.Foreground, t.MutedForeground
	skinLayout := theme.ResolvedSkinLayout(m.ThemeID, m.SystemDark)
	identity := func() {
		if skinLayout.Skin == theme.SkinCodex {
			ui.Text(c, product.Name).Font(theme.RenderPreferences().Interface.Family).FontSize(15).FontWeight(design.WeightSemibold).LetterSpacing(-.15).Grow(1).MinWidth(0).SingleLine().TextColor(fg)
			return
		}
		if bmp := chrome.BrandAvatar(); bmp != nil {
			ui.Image(c, bmp).Size(38, 38).Fit(ui.Contain)
		} else {
			ui.Box(c).Size(38, 38).Radius(design.RadiusFull).Background(t.Primary.Alpha(0.25))
		}
		// Claude's brand scope uses the user's sans stack rather than Inter.
		ui.Column(c).Gap(design.Sp(0.25)).Grow(1).MinWidth(0).Font(theme.RenderPreferences().Interface.Family).Children(func() {
			ui.Row(c).Gap(design.Sp(1)).AlignItems(ui.Center).MinWidth(0).Children(func() {
				ui.Row(c).Label(product.Name).Gap(0).Shrink(0).AlignItems(ui.Center).Children(func() {
					ui.Text(c, "鲸").FontSize(fs(14)).FixedLineHeight(fs(20)).
						FontWeight(design.WeightBold).TextColor(fg).SingleLine()
					ui.Text(c, "屿 MyGo").FontSize(fs(14)).FixedLineHeight(fs(20)).
						FontWeight(design.WeightBold).TextColor(t.Primary).SingleLine()
				})
				ui.Text(c, "WHALE ISLE MYGO").Shrink(0).FontSize(fs(8.5)).FixedLineHeight(fs(14)).
					FontWeight(design.WeightBold).LetterSpacing(0.1).TextColor(fg.Alpha(0.88)).SingleLine()
			})
			ui.Text(c, "BASED ON DEEPSEEK HARNESS").FontSize(fs(8.5)).
				FixedLineHeight(fs(11)).FontWeight(design.WeightMedium).LetterSpacing(0.28).TextColor(muted)
		})
	}
	if platform == "darwin" || m.OnCreate == nil {
		ui.Row(c.Key("sidebar-brand-identity")).Label(product.Name).Grow(1).MinWidth(0).Gap(design.Sp(1.75)).AlignItems(ui.Center).DragWindow().Children(identity)
		return
	}
	brand := coss.Button(c, "", coss.ButtonOptions{
		Variant: coss.ButtonGhost,
		Size:    coss.ButtonMD,
		Label:   product.Name,
		Key:     "sidebar-brand-new",
		Content: func() {},
	}).Description(i18n.T(i18n.KeySidebarNewSessionFallback)).
		Grow(1).Shrink(1).MinWidth(0).Height(38).Gap(design.Sp(1.75)).Padding(0).BorderWidth(0).
		AlignItems(ui.Center).Justify(ui.Start).Radius(design.RadiusMD)
	brand.Children(identity)
	if brand.Clicked() {
		m.OnCreate()
	}
}

var newSessionIcon = ui.MustParseSVG([]byte(`<svg viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1"><path d="M2.37091 11.2501C1.58745 9.89288 1.32067 8.29835 1.61969 6.76006C1.91872 5.22177 2.76342 3.8433 3.99826 2.87846C5.2331 1.91362 6.77494 1.42737 8.33988 1.50925C9.90482 1.59113 11.3875 2.23562 12.5149 3.32406C13.6425 4.41269 14.3387 5.87206 14.4754 7.4334C14.612 8.99474 14.18 10.5529 13.2587 11.8209C12.3375 13.0888 10.9891 13.9813 9.46194 14.3337C8.18691 14.628 6.85895 14.5294 5.64989 14.0605C5.1712 13.8748 4.76962 13.4932 4.26534 13.3967C3.67413 13.2835 2.95257 13.5598 2.03794 14.3337"/><path d="M8 5V11M5 8H11"/></svg>`))

func newSessionButton(c *ui.Context, m Model) {
	newSessionButtonPtr(c, &m)
}

func newSessionButtonPtr(c *ui.Context, m *Model) {
	t := tok(c)
	fg := t.Foreground
	label := i18n.T(i18n.KeySidebarNewSessionFallback)
	tip := label
	if sc := strings.TrimSpace(m.NewSessionShortcut); sc != "" {
		tip = label + " (" + sc + ")"
	}
	if theme.ResolvedSkin(m.ThemeID, m.SystemDark) == theme.SkinCodex {
		btn := coss.Button(c, "", coss.ButtonOptions{
			Variant: coss.ButtonGhost,
			Size:    coss.ButtonMD,
			Label:   label,
			Key:     "sidebar-new-session",
			Content: func() {},
		}).FillWidth().Height(32).Radius(design.RadiusMD).Margin(design.Sp(0.5), 0, design.Sp(1.5), 0).
			Padding(0, design.Sp(2)).BorderWidth(0).Justify(ui.Start).Gap(design.Sp(2)).TextColor(fg).Tooltip(tip)
		btn.Children(func() {
			ui.Icon(c, newSessionIcon).Key("sidebar-new-icon").Size(design.IconSM, design.IconSM).Shrink(0).TextColor(fg)
			ui.Text(c, label).Key("sidebar-new-label").FontSize(13).FontWeight(design.WeightMedium).SingleLine().TextColor(fg)
		})
		if btn.Clicked() {
			m.OnCreate()
		}
		return
	}
	glassMode := t.Glass || chrome.BackdropActive()
	variant := coss.ButtonOutline
	if glassMode {
		variant = coss.ButtonGhost
	}
	btn := coss.Button(c, "", coss.ButtonOptions{
		Variant: variant,
		Size:    coss.ButtonLG,
		Label:   label,
		Key:     "sidebar-new-session",
		Content: func() {},
	}).FillWidth().Height(38).Radius(design.RadiusXL).
		Margin(design.Sp(1), design.Sp(0.5), 0, design.Sp(0.5)).MaxWidth(252).
		TextColor(fg).FontSize(fs(14)).FontWeight(design.WeightMedium).
		Padding(design.Sp(2), design.Sp(3), design.Sp(2), design.Sp(3)).
		Justify(ui.Center).AlignItems(ui.Center).Gap(design.Sp(1.5)).Tooltip(tip)
	if glassMode {
		if t.IsDark() {
			fill := design.SidebarNewSessionDarkGlassFill
			if btn.Hovered() || btn.Pressed() {
				fill = design.SidebarNewSessionDarkGlassHover
			}
			btn.Background(fill).Border(design.BorderWidth, design.DarkGlassSurfaceRim)
		} else {
			fill := design.SidebarNewSessionLightGlassFill
			if btn.Hovered() || btn.Pressed() {
				fill = design.SidebarNewSessionLightGlassHover
			}
			btn.Background(fill)
		}
	}
	btn.Children(func() {
		ui.Icon(c, newSessionIcon).Key("sidebar-new-icon").Size(14, 14).Shrink(0).TextColor(fg)
		ui.Text(c, label).Key("sidebar-new-label").Role(ui.RoleNone).FontSize(fs(14)).FontWeight(design.WeightMedium).
			FixedLineHeight(22).SingleLine().TextColor(fg).PassThrough()
	})
	if btn.Clicked() {
		m.OnCreate()
	}
}

type treeNode struct {
	item     session.Item
	children []treeNode
}

// View paints the left session tree.
func View(c *ui.Context, m Model) {
	ViewPtr(c, &m)
}

// ViewPtr paints the left session tree using a caller-owned Model pointer.
func ViewPtr(c *ui.Context, m *Model) {
	if m == nil {
		return
	}
	defer withSidebarTheme(c, *m)()
	t := tok(c)
	fg := t.Foreground
	muted := t.MutedForeground
	border := t.SidebarBorder
	// SidebarRoot.root: flex column height 100%, pad 6 / inline 12.
	// Children (flex:none): logoRow (60), newSession, panelList;
	// regionArea flex:1 min-height:0; footArea flex:none (pinned bottom).
	skinLayout := theme.ResolvedSkinLayout(m.ThemeID, m.SystemDark)
	root := ui.Column(c.Key("sidebar-root")).Fill().MinWidth(0).Padding(design.Sp(1.5), skinLayout.SidebarInline, design.Sp(1.5), skinLayout.SidebarInline)
	beginSessionHoverPtr(root, m)
	m.schedulesBySession = buildActiveScheduleMap(m.Schedules)
	if skinLayout.Active() {
		root.FontSize(skinLayout.SidebarFont)
	}
	if m.Collapsed {
		root.Padding(design.Sp(4.5), design.Sp(2.5), design.Sp(1.5), design.Sp(2.5))
	}
	if m.SearchFocus == nil {
		m.SearchFocus = ui.Local(root, "search-focus-request", func() bool { return false })
	}
	// The archive filter belongs to the Host-scoped store, not this retained UI.
	// Only the independent management section's expansion is session-local.
	m.archiveExpanded = ui.Local(root, "archive-expanded", func() bool { return false })
	m.archiveMotion = ui.Local(root, "workspace-archive-motion", func() workspaceListMotionState { return workspaceListMotionState{} })
	m.searchState = ui.Local(root, "session-search", func() sessionSearchState {
		return sessionSearchState{Expanded: m.SearchQuery != nil && strings.TrimSpace(*m.SearchQuery) != ""}
	})
	m.workspaceWatermarks = ui.Local(root, "workspace-watermarks", func() workspaceWatermarkState { return workspaceWatermarkState{} })
	m.sidebarDrag = ui.Local(root, "sidebar-drag-state", func() sidebarDragState { return sidebarDragState{} })
	fill := t.Sidebar
	sidebarBackdropFill := func() {
		mat := chrome.MaterialSidebar
		base := fill
		if chrome.BackdropPreferences().HideSidebarMask {
			mat = chrome.MaterialCanvas
			base = t.Background
		}
		chrome.GlassSurface(root, base, mat).Radius(0)
	}
	if skinLayout.Active() {
		if m.Collapsed && skinLayout.Skin == theme.SkinCodex {
			fill = t.Background
		}
		if skinLayout.Skin != theme.SkinCodex && chrome.BackdropActive() {
			sidebarBackdropFill()
		} else {
			root.Background(fill).Radius(0)
			root.DrawOver(func(p *ui.Painter, r ui.Rect) {
				p.Fill(ui.Rect{X: r.X + r.W - skinLayout.SidebarBorder, Y: r.Y, W: skinLayout.SidebarBorder, H: r.H}, t.SidebarBorder, 0)
			})
		}
	} else if chrome.BackdropActive() {
		sidebarBackdropFill()
	} else {
		root.Background(fill).Radius(0)
	}
	root.Children(func() {
		if m.Collapsed {
			rail := ui.Column(c.Key("sidebar-rail-content")).FillWidth().Grow(1).MinHeight(0)
			if !c.Preferences().ReduceMotion {
				rail.Transition(ui.ElementTransition{
					Duration: design.DurationDefault,
					Ease:     design.EaseInOut,
					Position: true,
					Enter:    &ui.Motion{X: 49, Opacity: 0},
				})
			}
			rail.Children(func() { collapsedRail(c, *m, fg) })
		} else {
			wide := ui.Column(c.Key("sidebar-wide-content")).FillWidth().Grow(1).MinHeight(0)
			if !c.Preferences().ReduceMotion {
				wide.Transition(ui.ElementTransition{
					Duration: design.MotionDefault,
					Ease:     design.EaseInOut,
					Enter:    &ui.Motion{Opacity: 0},
				})
			}
			wide.Children(func() {
				ui.Column(c.Key("sidebar-brand-memo")).FillWidth().Shrink(0).Memo(sidebarBrandMemoVersion(m)).Children(func() {
					ui.Row(c).Key("sidebar-brand-row").FillWidth().Height(skinLayout.BrandHeight).Margin(0, 0, skinLayout.BrandBottom, 0).Gap(design.Sp(1.5)).AlignItems(ui.Center).
						DragWindow().Children(func() {
						sidebarBrandPtr(c, m, runtime.GOOS)
						if m.OnToggle != nil {
							collapse := coss.Button(c, "", coss.ButtonOptions{
								Variant: coss.ButtonGhost,
								Size:    coss.ButtonIconSM,
								Label:   i18n.T(i18n.KeySidebarCollapse),
								Key:     "sidebar-collapse",
								Content: func() {},
							}).Label(i18n.T(i18n.KeySidebarCollapse)).Tooltip(sidebarToggleTooltip(*m, i18n.T(i18n.KeySidebarCollapse))).
								Size(28, 28).Shrink(0).Padding(0).Radius(design.RadiusMD).BorderWidth(0).Center()
							collapseInk := t.MutedForeground
							if collapse.Hovered() {
								collapseInk = fg
							}
							collapse.Children(func() {
								ui.Icon(c, sidebarRailIcons["panel"]).Size(design.IconSM, design.IconSM).TextColor(collapseInk)
							})
							if collapse.Clicked() {
								m.OnToggle()
							}
						}
					})
					if m.OnCreate != nil {
						newSessionButtonPtr(c, m)
						if skinLayout.Skin != theme.SkinCodex {
							ui.Box(c).Height(12)
						}
					}
				})
				ui.Column(c.Key("sidebar-panels-memo")).Label(sidebarLocaleText("panels.label")).FillWidth().Padding(0, design.Sp(0.5), design.Sp(2), design.Sp(0.5)).Gap(design.Sp(0.5)).Memo(sidebarPanelsMemoVersion(m)).Children(func() {
					nav := func(id, key string, drawIcon func(ui.Color), label string, fn func(), contextMenu func(*ui.Menu)) {
						row := coss.Button(c, "", coss.ButtonOptions{
							Variant: coss.ButtonGhost,
							Size:    coss.ButtonMD,
							Pressed: m.ActivePanel == id,
							Key:     "sidebar-panel-" + key,
							Content: func() {},
						}).FillWidth().Height(skinLayout.NavHeight).Radius(design.RadiusXL).
							TextColor(fg).BorderWidth(0).
							Padding(design.Sp(1.75), design.Sp(2), design.Sp(1.75), design.Sp(2)).AlignItems(ui.Center)
						active := m.ActivePanel == id
						if active {
							row.Background(sbSelectedBg(t))
						} else if row.Hovered() || row.FocusVisible() {
							row.Background(sbHoverBg(t))
						} else {
							row.Background(ui.Transparent)
						}
						if skinLayout.Skin == theme.SkinCodex {
							row.Padding(design.Sp(1.5), design.Sp(2)).MinHeight(32)
						}
						ink := sbRowInk(t, active, fg)
						row.Children(func() {
							ui.Row(c).FillWidth().Gap(design.Sp(2)).AlignItems(ui.Center).Children(func() {
								if drawIcon != nil {
									drawIcon(ink)
								}
								lineHeight := fs(22)
								if skinLayout.Active() {
									lineHeight = 20
								}
								ui.Text(c, label).FontSize(skinLayout.SidebarFont).FontWeight(design.WeightMedium).
									FixedLineHeight(lineHeight).TextColor(ink).Grow(1)
							})
						})
						if contextMenu != nil {
							row.ContextMenu(contextMenu)
						}
						if fn != nil && row.Clicked() {
							fn()
						}
					}
					for _, panel := range sidebarPanelRows(*m) {
						panel := panel
						var menu func(*ui.Menu)
						if panel.id == "plugins" && m.OnCreatePlugin != nil {
							onOpenMarket := m.OnOpenMarket
							onCreatePlugin := m.OnCreatePlugin
							menu = func(ctxMenu *ui.Menu) {
								ctxMenu.CloseOnPointerLeave(true)
								if onOpenMarket != nil && ctxMenu.Item(sidebarLocaleText("panels.browse")).Chosen() {
									onOpenMarket()
								}
								if ctxMenu.Item(sidebarLocaleText("panels.create")).Chosen() {
									onCreatePlugin()
								}
							}
						}
						nav(panel.active, "builtin:"+panel.id, func(ink ui.Color) { sidebarPanelIcon(c, panel.id, ink) }, panel.label, panel.run, menu)
					}
				})
				if len(m.Teammates) > 0 {
					ui.Column(c.Key("sidebar-teammates-memo")).FillWidth().Shrink(0).Padding(0, design.Sp(0.5), design.Sp(1), design.Sp(0.5)).Gap(design.Sp(0.25)).Memo(sidebarTeammatesMemoVersion(m)).Children(func() {
						teammatesSectionPtr(c, m, fg, muted)
					})
				}
				menuOpen := &workspaceMenuFB
				if m.WorkspaceMenuOpen != nil {
					menuOpen = m.WorkspaceMenuOpen
				}
				ui.Column(c).FillWidth().Grow(1).MinHeight(0).Gap(design.Sp(1)).Padding(design.Sp(0.6675), 0, 0, 0).Children(func() {
					sectionInk := t.SidebarForeground
					workspaceHeadingPtr(c, m, menuOpen, fg, sectionInk)
					batchToolbar(c, *m, fg)
					m.scrollbarsVisible = sidebarScrollbarLinger(c, root)
					searchActive := m.SearchQuery != nil && session.NormalizeSessionSearchQuery(*m.SearchQuery) != ""
					if searchActive {
						m.sidebarBodyFill = true
						ui.Column(c.Key("sidebar-search-body")).FillWidth().Grow(1).MinHeight(0).Gap(design.Sp(0.5)).Children(func() {
							sessionSearchResultsView(c, *m, fg, muted)
							// Project 功能已改版，侧栏区块暂时下线；恢复时取消注释。
							// projects.View(c, m.Projects)
							legacySearch := m.Legacy
							if m.SearchQuery != nil {
								legacySearch.SearchQuery = *m.SearchQuery
							}
							projects.LegacyView(c, legacySearch)
						})
					} else {
						filter := browseArchiveFilter(*m)
						items := sidebarItemsForArchiveFilter(m.Snapshot, m.SearchQuery, filter)
						archivedItems := archivedSectionItems(*m)
						showArchived := (filter == "default" && !m.HideArchivedList) || len(archivedItems) > 0
						m.sidebarBodyFill = true
						treeBody := ui.Column(c.Key("sidebar-tree-body")).FillWidth().Grow(1).MinHeight(0).Gap(design.Sp(0.5))
						treeMemoState := ui.Local(treeBody, "sidebar-tree-body-memo", func() sidebarTreeBodyMemoState {
							return sidebarTreeBodyMemoState{}
						})
						if sidebarTreeBodyCanMemo(c, m, searchActive) {
							treeBody.Memo(sidebarTreeBodyMemoVersion(c, m, treeMemoState, filter, len(items), len(archivedItems), showArchived))
						}
						treeBody.Children(func() {
							hasGroups := workspaceRowsViewHasGroups(c, m, items, fg, muted, border)
							workspaceListFeedbackWithRows(c, *m, hasGroups || len(archivedItems) > 0, fg, muted)
							// Project 功能已改版，侧栏区块暂时下线；恢复时取消注释。
							// projects.View(c, m.Projects)
							projects.LegacyView(c, m.Legacy)
							if showArchived {
								archivedSectionPtr(c, m, archivedItems, sectionInk, muted)
							}
						})
					}
				})
			})
		}
		batchResultReceipt(c, *m)
		archiveUndoRow(c, *m)
		ui.Column(c.Key("sidebar-footer")).FillWidth().Padding(design.Sp(2), 0, design.Sp(2), 0).Gap(design.Sp(0.5)).Shrink(0).Memo(sidebarFooterMemoVersion(c, m)).Children(func() {
			// The footer's top edge drags the window, like the logo row does.
			ui.Box(c).Key("sidebar-footer-drag").FillWidth().Height(6).DragWindow()
			updatePhase := sidebarUpdatePhase(*m)
			footerRow := ui.Row(c.Key("sidebar-footer-row")).FillWidth().AlignItems(ui.Center)
			if !m.Collapsed && updatePhase != "" {
				footerRow.Gap(design.Sp(0.5))
			}
			footerRow.Children(func() {
				ui.Column(c.Key("sidebar-footer-account-slot")).Grow(1).MinWidth(0).Children(func() {
					accountRow(c, *m, m.Collapsed)
				})
				if !m.Collapsed && updatePhase != "" {
					ui.Box(c).Key("sidebar-footer-update-seat").Size(36, 36).Shrink(0).Margin(0, design.Sp(0.5), 0, 0).Children(func() {
						desktopUpdateSeat(c, *m, updatePhase)
					})
				}
			})
		})
	})
	renderSessionHover(c, *m, root, m.sessionHover.dragging)
	sessionRenameDialogPtr(c, m)
	sessionArchiveConfirmDialog(c, *m)
	sessionDeleteConfirmDialog(c, *m)
	batchDialogPtr(c, m)
}

// sessionRowActionsWidth returns the exact width of the trailing action cluster
// in a session row: 1 button = 24, 2 buttons = 50, 3 buttons = 76 (24px buttons
// with 2px gap). Blank draft rows render no actions (0).
func sessionRowActionsWidth(m Model, it session.Item) float32 {
	return sessionRowActionsWidthPtr(&m, it)
}

func sessionRowActionsWidthPtr(m *Model, it session.Item) float32 {
	if it.Blank {
		return 0
	}
	count := 1 // more menu button is always present for non-blank sessions
	if m.OnArchive != nil {
		count++
	}
	if pinActionPtr(m, it) != nil {
		count++
	}
	return float32(count)*design.Sp(6) + float32(count-1)*design.Sp(0.5)
}

func rowSession(c *ui.Context, it session.Item, depth int, m Model, fg, muted, border ui.Color) {
	rowSessionPtr(c, it, depth, &m, fg, muted, border)
}

func rowSessionPtr(c *ui.Context, it session.Item, depth int, m *Model, fg, muted, border ui.Color) {
	label := it.Title
	if it.Blank {
		label = i18n.T(i18n.KeySidebarNewSessionFallback)
	}
	if strings.TrimSpace(label) == "" {
		label = workspaceText("未命名会话", "Untitled session")
	}
	label = sessionRowLabel(label)
	if batchSessionRow(c, *m, it, depth, label, fg, muted) {
		return
	}
	t := tok(c)
	selected := it.SessionID == displayedSessionID(*m)
	renaming := m.RenameSessionID == it.SessionID && m.RenameDraft != nil
	status := sessionStatus(*m, it)
	hint := label
	if it.Cwd != "" {
		hint += "\n" + it.Cwd
	}
	if text := statusLabel(status); text != "" {
		hint += "\n" + text
	}
	tasks := activeSchedulesForSession(*m, it.SessionID)
	row := coss.Button(c, "", coss.ButtonOptions{
		Variant: coss.ButtonGhost,
		Size:    coss.ButtonSM,
		Pressed: selected,
		Label:   label,
		Content: func() {},
	}).Description(hint).FillWidth().Height(32).Radius(design.RadiusMD).
		BorderWidth(0).Padding(0, design.Sp(2), 0, design.Sp(2)+float32(depth)*design.Sp(3)).Clip().AlignItems(ui.Center)
	revealSessionSearchRow(row, *m, it.SessionID)
	showActions := row.Hovered() || row.FocusWithin() || row.MenuOpen()
	if selected {
		row.Background(sbSelectedBg(t))
	} else if showActions {
		row.Background(sbHoverBg(t))
	} else {
		row.Background(ui.Transparent)
	}
	menu := sessionRowMenuPtr(m, it)
	if !it.Blank && !renaming {
		row.ContextMenu(menu)
	}
	hoverPressed := row.Pressed()
	titleInk := sbRowInk(t, selected, fg)
	trailingW := ui.Local(row, "trailing-width", func() float32 { return 0 })
	if it.Blank {
		*trailingW = 0
	}
	reserveRight := float32(0)
	if showActions && !it.Blank {
		reserveRight = max(float32(0), sessionRowActionsWidthPtr(m, it)+4-*trailingW)
	}
	row.Children(func() {
		ui.Row(c).FillWidth().MinWidth(0).Height(32).AlignItems(ui.Center).Gap(0).Children(func() {
			if status == "" && !it.Blank {
				if len(tasks) > 0 {
					sessionScheduleMark(c, len(tasks), muted)
				} else {
					sessionStatusSlot(c, status, muted)
				}
			} else {
				sessionStatusSlot(c, status, muted)
			}
			title := sessionTitleCell(c, row, it.SessionID, label, titleInk, reserveRight)
			if m.sessionHover != nil {
				m.sessionHover.dragging = m.sessionHover.dragging || title.Dragging()
			}
			if !it.Blank && !renaming && m.OnBeginRename != nil {
				// Pressed makes its receiver a click owner. Only query the title
				// when its rename/select handlers actually own title input.
				hoverPressed = hoverPressed || title.Pressed()
				sessionDragSource(title, *m, it)
				if title.DoubleClicked() {
					m.OnBeginRename(it.SessionID, it.Title)
				} else if title.Clicked() && m.OnSelect != nil {
					m.OnSelect(it.SessionID)
				}
			}
			if !it.Blank {
				trailing := ui.Row(c).Shrink(0).AlignItems(ui.Center).Gap(0)
				trailing.ObserveLayout(func(r ui.Rect) { *trailingW = r.W })
				if showActions {
					trailing.Invisible()
				}
				trailing.Children(func() {
					if m.pinnedSection {
						ui.Text(c, m.sessionContext).Label("Workspace " + it.SessionID).MaxWidth(64).MinWidth(0).
							FontSize(fs(10)).FixedLineHeight(16).TextColor(muted).SingleLine().Tooltip(m.sessionContext)
					} else {
						ui.Text(c, sessionTrailingLabel(status, it.UpdatedAt)).Label(workspaceText("会话时间 ", "Session time ") + it.SessionID).
							FontSize(fs(10)).FixedLineHeight(16).TextColor(muted).SingleLine()
						if it.Pinned {
							sessionPinIndicator(c, it.SessionID, muted)
						}
					}
				})
				actions := ui.Row(c).Key("session-actions-" + it.SessionID).Absolute().Right(0).Top(0).Bottom(0).Shrink(0).AlignItems(ui.Center).Gap(design.Sp(0.5))
				if !showActions {
					actions.Opacity(0)
				}
				actions.Children(func() {
					more := coss.Button(c, "", coss.ButtonOptions{
						Variant: coss.ButtonGhost,
						Size:    coss.ButtonIconXS,
						Label:   sessionActionsLabel(it.SessionID, label),
						Key:     "session-menu-" + it.SessionID,
						Content: func() {},
					}).Tooltip(workspaceText("会话操作", "Session actions")).Size(design.Sp(6), design.Sp(6)).Padding(0).
						BorderWidth(0).TextColor(muted).Center().Menu(menu)
					more.Children(func() { ui.Icon(c, menuEllipsisArtwork).Size(design.Sp(3.5), design.Sp(3.5)).TextColor(muted) })
					sessionRowAction(c, "archive-"+it.SessionID, menuArchiveArtwork, i18n.T(i18n.KeySidebarArchive),
						i18n.T(i18n.KeySidebarArchive), muted, !showActions, archiveActionPtr(m, it))
					pinArt := menuPinArtwork
					if it.Pinned {
						pinArt = sessionPinArtwork
					}
					sessionRowAction(c, "pin-"+it.SessionID, pinArt, sessionPinLabel(it.Pinned),
						sessionPinTip(it.Pinned), muted, !showActions, pinActionPtr(m, it))
				})
			}
		})
	})
	if m.sessionHover != nil {
		m.sessionHover.dragging = m.sessionHover.dragging || row.Dragging()
	}
	sessionHoverCard(c, *m, row, it, label, status, hoverPressed)
	if !renaming {
		sessionDragSource(row, *m, it)
		sessionRowDropTarget(row, *m, it, fg)
		if row.Clicked() && m.OnSelect != nil {
			m.OnSelect(it.SessionID)
		}
	}
	_ = border
}

func buildTree(items []session.Item, pinnedOrder []string) []treeNode {
	byID := map[string]session.Item{}
	children := map[string][]session.Item{}
	var roots []session.Item
	for _, it := range items {
		byID[it.SessionID] = it
	}
	for _, it := range items {
		if _, parentPresent := byID[it.ParentID]; it.ParentID == "" || !parentPresent {
			roots = append(roots, it)
		} else {
			children[it.ParentID] = append(children[it.ParentID], it)
		}
	}
	session.SortItemsSidebar(roots, pinnedOrder)
	var build func(it session.Item) treeNode
	build = func(it session.Item) treeNode {
		kids := children[it.SessionID]
		session.SortItemsSidebar(kids, pinnedOrder)
		n := treeNode{item: it}
		for _, k := range kids {
			n.children = append(n.children, build(k))
		}
		return n
	}
	out := make([]treeNode, 0, len(roots))
	for _, r := range roots {
		out = append(out, build(r))
	}
	return out
}
