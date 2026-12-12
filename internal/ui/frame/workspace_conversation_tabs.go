package frame

import (
	"fmt"
	"slices"
	"strings"

	"github.com/egoist/mygo/ui"
	"whaleisle/internal/store/session"
	"whaleisle/internal/ui/coss"
	"whaleisle/internal/ui/design"
	"whaleisle/internal/ui/theme"
)

var conversationTabsHeight = design.Sp(8)

type workspaceConversationTabMemo struct {
	store    *session.Store
	key      session.ProjectionKey
	revision uint64
	view     *session.WorkspaceSessionTabs
}

func workspaceConversationTabsAllowed(m *Model) bool {
	return m.Store != nil && !m.WorkspacePage && m.ActivePanel == "" &&
		(m.Sizes == nil || m.Sizes.Workspace == nil || m.Sizes.Workspace.currentMainChildPtr(m) == nil) &&
		(!m.RightPaneOpen || !workspaceFullscreen(*m))
}

func workspaceConversationTabsPtr(c *ui.Context, m *Model, snap session.ViewState) float32 {
	if !workspaceConversationTabsAllowed(m) || !snap.WorkspaceReady || snap.SelectedID == "" {
		return 0
	}
	seat := ui.Column(c.Key("workspace-conversation-tabs-seat")).FillWidth().MinWidth(0).Shrink(0)
	cache := ui.Local(seat, "tab-projection", func() workspaceConversationTabMemo { return workspaceConversationTabMemo{} })
	key := snap.RosterProjectionKey()
	revision := m.Store.WorkspaceSessionTabsRevision()
	if !key.Valid() || cache.key != key || cache.store != m.Store || cache.revision != revision {
		*cache = workspaceConversationTabMemo{
			store: m.Store, key: key, revision: revision,
			view: m.Store.CaptureWorkspaceSessionTabs(snap.SelectedID, snap.WorkspaceLayout.HostGeneration),
		}
	}
	v := cache.view
	if v == nil || len(v.Items) == 0 && !v.CanReopen() {
		seat.Height(0)
		return 0
	}
	var width float32
	if m.Sizes != nil {
		width = m.Sizes.Center
	}
	if width <= 0 {
		width = 320
	}
	var start func()
	if callback := m.OnCreateWorkspaceTab; callback != nil && !v.Draft {
		start = func() {
			if target, ok := v.CreationTarget(); ok {
				callback(target)
			}
		}
	}
	seat.Height(conversationTabsHeight).Children(func() {
		workspaceConversationTabBar(c.Key(v.ViewKey()), width, workspaceConversationTabBarModel{
			rows: v.Items, selected: v.Selected, closed: v.RecentlyClosed,
			selectTab: v.Select, closeTab: v.Close, keep: v.OpenInTab, reopen: v.Reopen,
			moveTab: v.Reorder, scope: v.ViewKey(), start: start, draft: v.Draft,
			canKeep: v.CanOpenInTab(v.Selected), canReopen: v.CanReopen(),
		})
	})
	return conversationTabsHeight
}

type workspaceConversationTabBarModel struct {
	rows               []session.WorkspaceSessionTab
	selected           string
	closed             session.WorkspaceSessionTab
	selectTab, keep    func(string) bool
	closeTab           func(string) (string, bool)
	reopen             func() bool
	moveTab            func(id, anchor string, after bool) bool
	scope              any
	start              func()
	draft              bool
	canKeep, canReopen bool
}

type workspaceConversationTabFocus struct {
	id     string
	reopen bool
}

// The pointer gesture keeps the original move receipt rather than accepting a
// newly rendered owner at drop time.
type workspaceConversationTabDrag struct {
	scope any
	id    string
	move  func(id, anchor string, after bool) bool
}

func workspaceConversationTabDrop(cell ui.Element, m workspaceConversationTabBarModel, target int, mark ui.Color, focus *workspaceConversationTabFocus) {
	if m.moveTab == nil || len(m.rows) < 2 {
		return
	}
	accept := func(drag workspaceConversationTabDrag, after bool) bool {
		if drag.scope != m.scope || drag.move == nil {
			return false
		}
		from := slices.IndexFunc(m.rows, func(row session.WorkspaceSessionTab) bool { return row.ID == drag.id })
		if from < 0 || from == target {
			return false
		}
		// Don't show an insertion mark for a drop at the original boundary.
		return after && from != target+1 || !after && from != target-1
	}
	if drag, over := ui.DragOver[workspaceConversationTabDrag](cell); over {
		x, _, _ := cell.PointerPosition()
		after := x >= cell.Bounds().W/2
		if accept(drag, after) {
			cell.DrawOver(func(p *ui.Painter, r ui.Rect) {
				x := r.X
				if after {
					x += r.W - 2
				}
				p.Fill(ui.Rect{X: x, Y: r.Y + 3, W: 2, H: r.H - 6}, mark, 1)
			})
		}
	}
	if drag, x, _, dropped := ui.DropAt[workspaceConversationTabDrag](cell); dropped {
		bounds := cell.Bounds()
		after := x >= bounds.X+bounds.W/2
		if accept(drag, after) && drag.move(drag.id, m.rows[target].ID, after) {
			*focus = workspaceConversationTabFocus{id: drag.id}
		}
	}
}

func workspaceConversationTabMove(m workspaceConversationTabBarModel, at, direction int, focus *workspaceConversationTabFocus) {
	to := at + direction
	if m.moveTab != nil && to >= 0 && to < len(m.rows) && m.moveTab(m.rows[at].ID, m.rows[to].ID, direction > 0) {
		*focus = workspaceConversationTabFocus{id: m.rows[at].ID}
	}
}

func workspaceConversationTabMoveMenu(menu *ui.Menu, m workspaceConversationTabBarModel, at int, focus *workspaceConversationTabFocus) {
	if m.moveTab == nil || len(m.rows) < 2 {
		return
	}
	if menu.Item(paneLabel("前移标签", "Move tab earlier")).Key("move-earlier").Disabled(at == 0).Chosen() {
		workspaceConversationTabMove(m, at, -1, focus)
	}
	if menu.Item(paneLabel("后移标签", "Move tab later")).Key("move-later").Disabled(at+1 == len(m.rows)).Chosen() {
		workspaceConversationTabMove(m, at, 1, focus)
	}
}

func newWorkspaceTabLabel() string {
	return paneLabel("在当前工作区新建会话", "New conversation in this workspace")
}

func workspaceConversationTabTitle(title string) string {
	if title = strings.TrimSpace(title); title != "" {
		return title
	}
	return paneLabel("未命名会话", "Untitled conversation")
}
func workspaceConversationTabLabel(title string) string {
	return paneLabel("会话标签：", "Conversation tab: ") + workspaceConversationTabTitle(title)
}
func workspaceConversationTabCloseLabel(title string) string {
	return paneLabel("关闭会话标签：", "Close conversation tab: ") + workspaceConversationTabTitle(title)
}
func workspaceConversationTabReopenLabel(title string) string {
	return paneLabel("重新打开标签：", "Reopen tab: ") + workspaceConversationTabTitle(title)
}

func workspaceConversationTabBar(c *ui.Context, width float32, m workspaceConversationTabBarModel) {
	const wideMinPerTab = 134
	bar := ui.Row(c.Key("conversation-tab-strip")).Width(width).Height(conversationTabsHeight).
		MinWidth(0).Shrink(0).AlignItems(ui.Center).Gap(design.Sp(2)).Padding(0, design.Sp(3))
	focus := ui.Local(bar, "conversation-tab-focus", func() workspaceConversationTabFocus { return workspaceConversationTabFocus{} })
	t := tk(c)
	bar.Children(func() {
		toolsWidth := float32(48)
		if m.canKeep {
			toolsWidth += 132
		}
		if m.canReopen {
			toolsWidth += 126
		}
		if m.start != nil {
			toolsWidth += 30
		}
		if m.draft {
			toolsWidth += 76
		}
		if width < toolsWidth+wideMinPerTab*float32(len(m.rows)) {
			name := paneLabel("会话标签", "Conversation tabs")
			caption := fmt.Sprintf("%s (%d)", name, len(m.rows))
			if m.draft {
				caption = fmt.Sprintf(paneLabel("新草稿 · %d 个会话标签", "New draft · %d conversation tabs"), len(m.rows))
			}
			menuButton := coss.Button(c, caption, coss.ButtonOptions{
				Key: "conversation-tabs-switcher", Variant: coss.ButtonGhost, Size: coss.ButtonSM, Label: name,
			}).MinWidth(0).Label(name).Menu(func(menu *ui.Menu) {
				for _, row := range m.rows {
					title := workspaceConversationTabTitle(row.Title)
					if row.ID == m.selected {
						title += paneLabel("（当前）", " (current)")
					}
					if menu.Item(title).Key("select:" + row.ID).Chosen() {
						m.selectTab(row.ID)
					}
				}
				for index, row := range m.rows {
					if row.ID != m.selected {
						continue
					}
					if menu.Item(workspaceConversationTabCloseLabel(row.Title)).Key("close-current").Chosen() {
						m.closeTab(row.ID)
					}
					workspaceConversationTabMoveMenu(menu, m, index, focus)
					break
				}
				if m.start != nil && menu.Item(newWorkspaceTabLabel()).Key("new").Icon(coss.IconPlus.SVG()).Chosen() {
					m.start()
				}
				if m.canKeep && menu.Item(paneLabel("把当前会话留在标签栏", "Keep current conversation in tabs")).Key("keep").Chosen() {
					m.keep(m.selected)
				}
				if m.canReopen && menu.Item(workspaceConversationTabReopenLabel(m.closed.Title)).Key("reopen").Chosen() {
					m.reopen()
				}
			})
			if focus.id != "" || focus.reopen {
				menuButton.Focus()
				*focus = workspaceConversationTabFocus{}
			}
			return
		}
		ui.Row(c.Key("conversation-tab-items")).MinWidth(0).Grow(1).AlignItems(ui.Center).
			Gap(design.Sp(1)).Role(ui.RoleTabList).FocusGroup(ui.Horizontal).Label(paneLabel("会话标签", "Conversation tabs")).Children(func() {
			for index, row := range m.rows {
				rc := c.Key(row.ID)
				active := row.ID == m.selected
				cell := ui.Row(rc).Grow(1).MinWidth(0).MaxWidth(192).Height(design.Sp(6)).AlignItems(ui.Center).
					Radius(design.RadiusMD).Gap(design.Sp(0.5))
				if active {
					cell.Background(frameInsetBg(t))
				}
				workspaceConversationTabDrop(cell, m, index, t.Foreground, focus)
				cell.Children(func() {
					title := workspaceConversationTabTitle(row.Title)
					tab := coss.Button(rc, "", coss.ButtonOptions{
						Key: "select-tab", Label: workspaceConversationTabLabel(title), Variant: coss.ButtonGhost, Size: coss.ButtonSM, Pressed: active,
						Content: func() {
							ui.Text(rc, title).MinWidth(0).Grow(1).FontSize(theme.InterfaceSize(12)).SingleLine().Ellipsis("…")
						},
					}).Role(ui.RoleTab).Selected(active).Grow(1).MinWidth(0).Height(design.Sp(6)).Tooltip(title)
					if m.moveTab != nil && len(m.rows) > 1 {
						tab.Drag(workspaceConversationTabDrag{scope: m.scope, id: row.ID, move: m.moveTab}).
							ContextMenu(func(menu *ui.Menu) { workspaceConversationTabMoveMenu(menu, m, index, focus) })
						if tab.Shortcut(ui.Cmd|ui.Shift, ui.KeyPageUp) {
							workspaceConversationTabMove(m, index, -1, focus)
						} else if tab.Shortcut(ui.Cmd|ui.Shift, ui.KeyPageDown) {
							workspaceConversationTabMove(m, index, 1, focus)
						}
					}
					if focus.id == row.ID {
						tab.Focus()
						*focus = workspaceConversationTabFocus{}
					}
					if tab.Clicked() {
						m.selectTab(row.ID)
					}
					label := workspaceConversationTabCloseLabel(row.Title)
					close := coss.Button(rc, "", coss.ButtonOptions{
						Key: "close-tab", Label: label, Variant: coss.ButtonGhost, Size: coss.ButtonIconXS,
						Content: func() { ui.Icon(rc, workspacePaneCloseIcon).Size(10, 10).TextColor(t.MutedForeground).PassThrough() },
					}).Size(design.Sp(5), design.Sp(5)).Shrink(0).Padding(0).Tooltip(label)
					if close.Clicked() {
						if next, ok := m.closeTab(row.ID); ok {
							*focus = workspaceConversationTabFocus{id: next, reopen: next == ""}
						}
					}
				})
			}
		})
		if m.draft {
			ui.Text(c, paneLabel("新草稿", "New draft")).MaxWidth(76).SingleLine().Ellipsis("…").
				FontSize(theme.InterfaceSize(12)).TextColor(t.Foreground).Background(frameInsetBg(t)).
				Padding(design.Sp(1), design.Sp(2)).Radius(design.RadiusMD)
		}
		if m.start != nil {
			label := newWorkspaceTabLabel()
			if coss.Button(c, "", coss.ButtonOptions{Key: "conversation-tab-new", Label: label,
				Variant: coss.ButtonGhost, Size: coss.ButtonIconSM,
				Content: func() {
					ui.Icon(c, coss.IconPlus.SVG()).Size(design.IconSM, design.IconSM).TextColor(t.Foreground).PassThrough()
				},
			}).Shrink(0).Tooltip(label).Clicked() {
				m.start()
			}
		}
		if m.canKeep {
			label := paneLabel("保留当前会话", "Keep current chat")
			if coss.Button(c, label, coss.ButtonOptions{Key: "keep-current", Variant: coss.ButtonGhost, Size: coss.ButtonSM}).Shrink(0).Clicked() && m.keep(m.selected) {
				focus.id = m.selected
			}
		}
		if m.canReopen {
			label := workspaceConversationTabReopenLabel(m.closed.Title)
			button := coss.Button(c, paneLabel("重开标签", "Reopen tab"), coss.ButtonOptions{Key: "reopen", Label: label, Variant: coss.ButtonGhost, Size: coss.ButtonSM}).Label(label).Shrink(0).Tooltip(label)
			if focus.reopen {
				button.Focus()
				*focus = workspaceConversationTabFocus{}
			}
			if button.Clicked() && m.reopen() {
				*focus = workspaceConversationTabFocus{id: m.closed.ID}
			}
		}
	})
}
