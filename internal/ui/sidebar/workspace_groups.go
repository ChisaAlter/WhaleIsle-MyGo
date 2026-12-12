package sidebar

import (
	"maps"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"
	"whaleisle/internal/store/session"
	"whaleisle/internal/ui/coss"
	"whaleisle/internal/ui/design"
	"whaleisle/internal/ui/i18n"
)

const flatSessionPageBase = 50

func sidebarPaginationToggle(c *ui.Context, key, label, accessible string, muted ui.Color) bool {
	return coss.Button(c, label, coss.ButtonOptions{
		Variant: coss.ButtonGhost,
		Size:    coss.ButtonSM,
		Key:     key,
	}).Label(accessible).FillWidth().Height(28).FontSize(fs(12)).TextColor(muted).BorderWidth(0).Clicked()
}

func workspaceText(zh, en string) string {
	return i18n.Pick(zh, en)
}

func visibleWorkspaceGroups(m Model, items []session.Item) []session.WorkspaceGroup {
	filter := browseArchiveFilter(m)
	var out []session.WorkspaceGroup
	groups := session.BuildSidebarWorkspaceGroups(m.Snapshot, items)
	if filter != "only" {
		if len(items) > 0 || (len(m.Snapshot.Workspaces) > 0 && m.Snapshot.WorkspaceLayout.GroupBy != "flat") {
			out = groups
		}
	} else {
		visible := make(map[string]bool, len(groups))
		parents := make(map[string]string, len(groups))
		for _, group := range groups {
			visible[group.Key] = len(group.Items) > 0
			parents[group.Key] = group.ParentID
		}
		for _, group := range groups {
			if !visible[group.Key] {
				continue
			}
			group.ParentID = ""
			group.Depth = 0
			for parent := parents[group.Key]; parent != ""; parent = parents[parent] {
				if visible[parent] {
					if group.ParentID == "" {
						group.ParentID = parent
					}
					group.Depth++
				}
			}
			out = append(out, group)
		}
	}
	return out
}

type groupedVirtualKind uint8

const (
	vrowGroupHeader groupedVirtualKind = iota
	vrowSession
	vrowGroupOverflow
)

type groupedVirtualRow struct {
	kind         groupedVirtualKind
	spanIndex    int
	group        session.WorkspaceGroup
	collapsed    bool
	topGap       bool
	row          session.WorkspaceSessionRow
	groupRows    []session.WorkspaceSessionRow
	hidden       int
	watermark    int
	baseline     int
	itemKey      any
	slotKey      any
	rowKey       any
	title        string
	toggleLabel  string
	chevronLabel string
	folderLabel  string
	chevronKey   string
	folderKey    string
	overflowKey  string
	overflowText string
	overflowAcc  string
}

type workspaceGroupsViewKey struct {
	rosterKey       session.ProjectionKey
	projKey         session.ProjectionKey
	selectedID      string
	itemsLen        int
	workspacesLen   int
	hostGeneration  uint64
	locale          string
	archiveFilter   string
	searchQuery     string
	activePanel     string
	collapsed       bool
	batchEnabled    bool
	revealID        string
	moveBefore      bool
	pendingStatuses map[string]string
	subagent        map[string]session.SidebarSubagentActivity
	watermarkGen    uint64
	watermarkVer    uint64
	watermarkLen    int
}

type workspaceGroupsViewModel struct {
	valid           bool
	key             workspaceGroupsViewKey
	groups          []session.WorkspaceGroup
	highlights      map[string]bool
	owners          map[string]string
	workspaceTitles map[string]string
	prevByWorkspace map[string]map[string]string
	flatVisible     workspaceWatermarkRows
	spanGroups      []session.WorkspaceGroup
	spansScratch    []workspaceGroupSpan
	vrows           []groupedVirtualRow
	revealIdx       int
	motionSig       string
}

func trimmedSearchQuery(q *string) string {
	if q == nil {
		return ""
	}
	return strings.TrimSpace(*q)
}

func (k *workspaceGroupsViewKey) matches(m *Model, items []session.Item) bool {
	rosterKey := m.Snapshot.RosterProjectionKey()
	searchQuery := trimmedSearchQuery(m.SearchQuery)
	if !rosterKey.Valid() || k.rosterKey != rosterKey {
		return false
	}
	if searchQuery != "" {
		projKey := m.Snapshot.ProjectionKey()
		if !projKey.Valid() || k.projKey != projKey {
			return false
		}
	}
	if k.selectedID != m.Snapshot.SelectedID ||
		k.itemsLen != len(items) ||
		k.workspacesLen != len(m.Snapshot.Workspaces) ||
		k.hostGeneration != m.Snapshot.WorkspaceLayout.HostGeneration ||
		k.locale != string(i18n.Locale()) ||
		k.archiveFilter != browseArchiveFilter(*m) ||
		k.searchQuery != searchQuery ||
		k.activePanel != m.ActivePanel ||
		k.collapsed != m.Collapsed ||
		k.batchEnabled != m.Batch.Enabled ||
		k.revealID != workspaceReveal(*m) ||
		k.moveBefore != (m.OnMoveWorkspaceSessionBefore != nil) {
		return false
	}
	var wmGen, wmVer uint64
	var wmLen int
	if m.workspaceWatermarks != nil {
		wmGen = m.workspaceWatermarks.HostGeneration
		wmVer = m.workspaceWatermarks.Version
		wmLen = len(m.workspaceWatermarks.Marks)
	}
	if k.watermarkGen != wmGen || k.watermarkVer != wmVer || k.watermarkLen != wmLen {
		return false
	}
	if !maps.Equal(k.pendingStatuses, m.PendingStatuses) {
		return false
	}
	return maps.Equal(k.subagent, m.Snapshot.SidebarSubagentActivity)
}

func workspaceRowsView(c *ui.Context, m Model, items []session.Item, fg, muted, border ui.Color) {
	workspaceRowsViewPtr(c, &m, items, fg, muted, border)
}

func workspaceRowsViewPtr(c *ui.Context, m *Model, items []session.Item, fg, muted, border ui.Color) {
	workspaceRowsViewHasGroups(c, m, items, fg, muted, border)
}

func workspaceRowsViewHasGroups(c *ui.Context, m *Model, items []session.Item, fg, muted, border ui.Color) bool {
	if m.schedulesBySession == nil && len(m.Schedules.Rows) > 0 {
		m.schedulesBySession = buildActiveScheduleMap(m.Schedules)
	}
	layout := m.Snapshot.WorkspaceLayout
	workspaceRowsStatus(c, *m, fg)
	list := ui.Column(c.Key("workspace-drop-list")).FillWidth().Gap(design.Sp(0.5))
	if m.sidebarBodyFill {
		list.Grow(1).MinHeight(0)
	} else {
		list.Shrink(0)
	}
	*m = workspaceDragModel(list, *m)
	vm := ui.Local(list, "workspace-groups-view-model", func() workspaceGroupsViewModel {
		return workspaceGroupsViewModel{}
	})
	onMoveWorkspaceSessionBefore := m.OnMoveWorkspaceSessionBefore
	searchQuery := trimmedSearchQuery(m.SearchQuery)
	canCache := m.Snapshot.RosterProjectionKey().Valid() && (searchQuery == "" || m.Snapshot.ProjectionKey().Valid())
	if !canCache || !vm.valid || !vm.key.matches(m, items) {
		groups := visibleWorkspaceGroups(*m, items)
		highlights := workspaceGroupHighlights(*m, groups)
		owners := session.WorkspaceSessionOwnersForView(m.Snapshot, items)
		workspaceTitles := make(map[string]string, len(m.Snapshot.Workspaces))
		for _, workspace := range m.Snapshot.Workspaces {
			workspaceTitles[workspace.WorkspaceID] = session.WorkspaceDisplayTitle(workspace.Title, workspace.Path)
		}
		var prevByWorkspace map[string]map[string]string
		if onMoveWorkspaceSessionBefore != nil {
			prevByWorkspace = make(map[string]map[string]string, len(m.Snapshot.Workspaces))
			for _, ws := range m.Snapshot.Workspaces {
				if len(ws.SessionIDs) <= 1 {
					continue
				}
				mPrev := make(map[string]string, len(ws.SessionIDs)-1)
				for i := 1; i < len(ws.SessionIDs); i++ {
					mPrev[ws.SessionIDs[i]] = ws.SessionIDs[i-1]
				}
				prevByWorkspace[ws.WorkspaceID] = mPrev
			}
		}

		vm.groups = groups
		vm.highlights = highlights
		vm.owners = owners
		vm.workspaceTitles = workspaceTitles
		vm.prevByWorkspace = prevByWorkspace
		vm.motionSig = ""

		flatHost := len(groups) == 1 && groups[0].Kind == "flat"
		if flatHost {
			vm.flatVisible = visibleWorkspaceSessionRowsWithAttention(*m, groups[0], nil)
			vm.spanGroups = nil
			vm.vrows = nil
			vm.revealIdx = -1
		} else {
			vm.flatVisible = workspaceWatermarkRows{}
			hiddenParents := make(map[string]bool, len(groups))
			spanGroups := make([]session.WorkspaceGroup, 0, len(groups))
			vrows := make([]groupedVirtualRow, 0, len(groups)*4)
			revealIdx := -1
			revealID := workspaceReveal(*m)
			searchActive := trimmedSearchQuery(m.SearchQuery) != ""
			var sharedAttention map[string]bool
			for _, group := range groups {
				g := group
				if hiddenParents[g.ParentID] {
					hiddenParents[g.Key] = true
					continue
				}
				collapsed := !searchActive && session.WorkspaceGroupCollapsed(m.Snapshot, g.Key)
				spanIdx := len(spanGroups)
				spanGroups = append(spanGroups, g)
				topGap := spanIdx > 0
				title := session.WorkspaceDisplayTitle(g.Workspace.Title, i18n.T(i18n.KeyWSDefaultWorkspaceTitle))
				if title == "" {
					title = g.Workspace.Path
				}
				if g.Kind == "scratch" {
					title = workspaceText("无工作目录", "No working directory")
				}
				if g.Kind == "pinned" {
					title = workspaceText("已置顶", "Pinned")
				}
				if g.Kind == "other" {
					title = workspaceText("其他会话", "Other sessions")
				}
				vrows = append(vrows, groupedVirtualRow{
					kind:         vrowGroupHeader,
					spanIndex:    spanIdx,
					group:        g,
					collapsed:    collapsed,
					topGap:       topGap,
					itemKey:      workspaceRowKey{HostGeneration: layout.HostGeneration, ID: g.Key},
					title:        title,
					toggleLabel:  workspaceText("折叠工作区 ", "Toggle workspace ") + g.Key,
					chevronLabel: workspaceText("展开箭头 ", "Workspace chevron ") + g.Key,
					folderLabel:  workspaceText("工作区文件夹 ", "Workspace folder ") + g.Key,
					chevronKey:   "ws-chevron-slot:" + g.Key,
					folderKey:    "ws-folder-slot:" + g.Key,
				})
				if collapsed {
					resetWorkspaceWatermark(*m, g.Key, groups)
					hiddenParents[g.Key] = true
					continue
				}
				if sharedAttention == nil {
					sharedAttention = workspaceWatermarkAttention(*m)
				}
				visible := visibleWorkspaceSessionRowsWithAttention(*m, g, sharedAttention)
				retainWorkspaceWatermark(*m, g.Key, visible.Watermark)
				for _, r := range visible.Rows {
					if revealID != "" && revealIdx < 0 && r.Item.SessionID == revealID {
						revealIdx = len(vrows)
					}
					vrows = append(vrows, groupedVirtualRow{
						kind:      vrowSession,
						spanIndex: spanIdx,
						group:     g,
						row:       r,
						groupRows: visible.Rows,
						itemKey:   sessionRowKey{layout.HostGeneration, g.Key, r.Item.SessionID},
						slotKey:   sessionRowKey{layout.HostGeneration, g.Key, "slot/" + r.Item.SessionID},
						rowKey:    sessionRowKey{layout.HostGeneration, g.Key, r.Item.SessionID},
					})
				}
				if visible.Hidden > 0 || visible.Watermark > visible.Baseline {
					label := i18n.WSf(i18n.KeyWSSessionsExpand, "n", strconv.Itoa(visible.Hidden))
					accessible := workspaceText("显示更多", "Show more") + " " + g.Key
					if visible.Hidden == 0 {
						label, accessible = i18n.T(i18n.KeyWSSessionsCollapse), workspaceText("收起会话", "Show less")+" "+g.Key
					}
					vrows = append(vrows, groupedVirtualRow{
						kind:         vrowGroupOverflow,
						spanIndex:    spanIdx,
						group:        g,
						hidden:       visible.Hidden,
						watermark:    visible.Watermark,
						baseline:     visible.Baseline,
						itemKey:      workspaceRowKey{HostGeneration: layout.HostGeneration, ID: "overflow/" + g.Key},
						overflowKey:  "workspace-overflow/" + g.Key,
						overflowText: label,
						overflowAcc:  accessible,
					})
				}
			}
			vm.spanGroups = spanGroups
			vm.vrows = vrows
			vm.revealIdx = revealIdx
		}

		if canCache {
			var wmGen, wmVer uint64
			var wmLen int
			if m.workspaceWatermarks != nil {
				wmGen = m.workspaceWatermarks.HostGeneration
				wmVer = m.workspaceWatermarks.Version
				wmLen = len(m.workspaceWatermarks.Marks)
			}
			var projKey session.ProjectionKey
			if searchQuery != "" {
				projKey = m.Snapshot.ProjectionKey()
			}
			vm.key = workspaceGroupsViewKey{
				rosterKey:       m.Snapshot.RosterProjectionKey(),
				projKey:         projKey,
				selectedID:      m.Snapshot.SelectedID,
				itemsLen:        len(items),
				workspacesLen:   len(m.Snapshot.Workspaces),
				hostGeneration:  m.Snapshot.WorkspaceLayout.HostGeneration,
				locale:          string(i18n.Locale()),
				archiveFilter:   browseArchiveFilter(*m),
				searchQuery:     searchQuery,
				activePanel:     m.ActivePanel,
				collapsed:       m.Collapsed,
				batchEnabled:    m.Batch.Enabled,
				revealID:        workspaceReveal(*m),
				moveBefore:      onMoveWorkspaceSessionBefore != nil,
				pendingStatuses: maps.Clone(m.PendingStatuses),
				subagent:        maps.Clone(m.Snapshot.SidebarSubagentActivity),
				watermarkGen:    wmGen,
				watermarkVer:    wmVer,
				watermarkLen:    wmLen,
			}
			vm.valid = true
		} else {
			vm.key = workspaceGroupsViewKey{}
			vm.valid = false
		}
	}

	groups := vm.groups
	highlights := vm.highlights
	owners := vm.owners
	workspaceTitles := vm.workspaceTitles
	prevByWorkspace := vm.prevByWorkspace
	flatHost := len(groups) == 1 && groups[0].Kind == "flat"
	hoverState := workspaceHoverGroup(c, list, *m)
	hoverAnchors := make([]workspaceHoverAnchor, 0, min(len(groups), 16))

	renderSessionRow := func(rc *ui.Context, g session.WorkspaceGroup, rows []session.WorkspaceSessionRow, r session.WorkspaceSessionRow, slotKey, rowKey any) ui.Element {
		local := g.Kind == "flat" || g.Kind == "scratch" || g.Kind == "other"
		origMove := m.OnMoveSessionBefore
		origDrag := m.sessionDrag
		origPinned := m.pinnedSection
		origContext := m.sessionContext
		defer func() {
			m.OnMoveSessionBefore = origMove
			m.sessionDrag = origDrag
			m.pinnedSection = origPinned
			m.sessionContext = origContext
		}()
		m.OnMoveSessionBefore = nil
		m.sessionDrag = nil
		m.pinnedSection = g.Kind == "pinned"
		m.sessionContext = ""
		if m.pinnedSection {
			m.sessionContext = workspaceTitles[owners[r.Item.SessionID]]
			if m.sessionContext == "" {
				m.sessionContext = workspaceText("无工作目录", "No working directory")
			}
		}
		if g.Kind == "workspace" && !m.Batch.Enabled && onMoveWorkspaceSessionBefore != nil {
			m.sessionDrag = &sessionDragContext{Workspace: g.Key, Order: g.Workspace.SessionIDs, Rows: rows}
		}
		if local && !m.Batch.Enabled && m.OnMoveLocalSessionBefore != nil {
			m.sessionDrag = &sessionDragContext{Local: true, Workspace: g.Key, Order: g.Workspace.SessionIDs, Rows: rows}
		}
		// A selected session in another workspace must reorder that workspace,
		// never whichever cwd happens to be selected for the next new conversation.
		owner := owners[r.Item.SessionID]
		if !local && g.Kind != "pinned" && owner != "" && prevByWorkspace != nil {
			if previous, ok := prevByWorkspace[owner][r.Item.SessionID]; ok && previous != "" {
				m.OnMoveSessionBefore = func(id, _ string) { onMoveWorkspaceSessionBefore(owner, id, previous) }
			}
		}
		depth := r.Depth
		if g.Kind != "flat" {
			depth += g.Depth
		}
		if slotKey == nil {
			slotKey = sessionRowKey{layout.HostGeneration, g.Key, "slot/" + r.Item.SessionID}
		}
		if rowKey == nil {
			rowKey = sessionRowKey{layout.HostGeneration, g.Key, r.Item.SessionID}
		}
		rowSlot := ui.Column(rc.Key(slotKey)).FillWidth().Shrink(0)
		rowSlot.Children(func() {
			if isArchived(m.Snapshot, r.Item.SessionID) {
				title := r.Item.Title
				if strings.TrimSpace(title) == "" {
					title = i18n.T(i18n.KeySidebarNewSessionFallback)
				}
				rowArchivedSession(rc.Key(rowKey), r.Item.SessionID, title, depth, *m, muted)
			} else {
				rowSessionPtr(rc.Key(rowKey), r.Item, depth, m, fg, muted, border)
			}
		})
		return rowSlot
	}

	if flatHost {
		g := groups[0]
		visible := vm.flatVisible
		list.Children(func() {
			block := ui.Column(c.Key(workspaceRowKey{HostGeneration: layout.HostGeneration, ID: "group/" + g.Key})).FillWidth().Gap(design.Sp(0.5))
			if m.sidebarBodyFill {
				block.Grow(1).MinHeight(0)
			} else {
				block.Shrink(0)
			}
			block.Children(func() {
				rows := visible.Rows
				flatLimit := ui.Local(block, workspaceRowKey{HostGeneration: layout.HostGeneration, ID: "flat-limit"}, func() int { return flatSessionPageBase })
				if *flatLimit < flatSessionPageBase {
					*flatLimit = flatSessionPageBase
				}
				revealIdx := -1
				if m.searchState != nil && m.searchState.Reveal != "" {
					for idx, candidate := range rows {
						if candidate.Item.SessionID == m.searchState.Reveal {
							revealIdx = idx
							if idx >= *flatLimit {
								*flatLimit = ((idx / flatSessionPageBase) + 1) * flatSessionPageBase
							}
							break
						}
					}
				}
				flatHidden := 0
				if len(rows) > *flatLimit {
					flatHidden = len(rows) - *flatLimit
					rows = rows[:*flatLimit]
				}
				if len(rows) > 0 {
					flatState := ui.Local(block, workspaceRowKey{HostGeneration: layout.HostGeneration, ID: "flat-list-state"}, func() struct {
						list         ui.ListState
						revealSerial uint64
					} {
						return struct {
							list         ui.ListState
							revealSerial uint64
						}{}
					})
					if revealIdx >= 0 && revealIdx < len(rows) && m.searchState != nil && flatState.revealSerial != m.searchState.RevealSerial {
						flatState.list.ScrollTo(revealIdx, ui.Center)
						flatState.revealSerial = m.searchState.RevealSerial
					}
					capRatio := float32(1.0)
					if m.archiveExpanded != nil && *m.archiveExpanded {
						capRatio = 0.52
					}
					capH := sidebarListMaxHeight(*m, c, capRatio)
					flatList := ui.List(c.Key(workspaceRowKey{HostGeneration: layout.HostGeneration, ID: "flat-list"}), &flatState.list, len(rows)).
						ItemKey(func(i int) any { return sessionRowKey{layout.HostGeneration, g.Key, rows[i].Item.SessionID} }).
						FillWidth().MinWidth(0).Gap(design.Sp(0.5)).
						MaxHeight(capH).
						ScrollbarsVisible(m.scrollbarsVisible)
					if m.sidebarBodyFill {
						flatList.Grow(1).MinHeight(0)
					} else {
						intrinsicH := float32(len(rows)*32 + max(0, len(rows)-1)*2)
						flatList.MinHeight(min(capH, intrinsicH))
					}
					flatList.Rows(func(lr ui.ListRow) {
						r := rows[lr.Index]
						if sidebarVirtualRowHook != nil {
							sidebarVirtualRowHook("flat", lr.Index, r.Item.SessionID)
						}
						renderSessionRow(lr.Context, g, rows, r, nil, nil)
					})
				}
				if flatHidden > 0 || (len(visible.Rows) > flatSessionPageBase && *flatLimit > flatSessionPageBase) {
					label := i18n.WSf(i18n.KeyWSSessionsExpand, "n", strconv.Itoa(flatHidden))
					accessible := workspaceText("显示更多", "Show more") + " " + g.Key
					if flatHidden == 0 {
						label, accessible = i18n.T(i18n.KeyWSSessionsCollapse), workspaceText("收起会话", "Show less")+" "+g.Key
					}
					ui.Box(c).FillWidth().Shrink(0).Children(func() {
						if sidebarPaginationToggle(c, "flat-overflow/"+g.Key, label, accessible, muted) {
							if flatHidden == 0 {
								*flatLimit = flatSessionPageBase
							} else {
								*flatLimit += flatSessionPageBase
							}
						}
					})
				}
			})
		})
		registerWorkspaceHover(c, *m, list, hoverState, hoverAnchors)
		return len(groups) > 0
	}

	// Flatten visible workspace groups, session rows, and per-group pagination
	// toggles into a single virtualized ui.List so large workspaces only build
	// the rows currently inside the viewport.
	vrows := vm.vrows
	revealIdx := vm.revealIdx
	trackSpans := !layout.Reordering && m.OnDropWorkspaceBefore != nil && len(vm.spanGroups) > 0
	var spans []workspaceGroupSpan
	if trackSpans {
		if cap(vm.spansScratch) < len(vm.spanGroups) {
			vm.spansScratch = make([]workspaceGroupSpan, len(vm.spanGroups))
		} else {
			vm.spansScratch = vm.spansScratch[:len(vm.spanGroups)]
		}
		spans = vm.spansScratch
		for i, sg := range vm.spanGroups {
			spans[i] = workspaceGroupSpan{group: sg}
		}
	}

	list.Children(func() {
		if len(vrows) == 0 {
			return
		}
		var rowTransition ui.ElementTransition
		if !m.sidebarBodyFill {
			if vm.motionSig == "" {
				vm.motionSig = workspaceGroupMotionSignature(groups)
			}
			rowTransition = workspaceGroupListMotionWithSig(c, list, layout.HostGeneration, vm.motionSig)
		}
		renderVirtualRow := func(rc *ui.Context, index int) {
			vr := vrows[index]
			g := vr.group
			switch vr.kind {
			case vrowGroupHeader:
				if sidebarVirtualRowHook != nil {
					sidebarVirtualRowHook("workspace", index, "group:"+g.Key)
				}
				t := tok(rc)
				title := vr.title
				// The 34-DIP header carries the group's accessible name and
				// treeitem role; non-first headers add 2 DIP top margin so
				// collapsed group pitch matches the reference 38 DIP (34+2+2).
				header := ui.Row(rc.Key(vr.itemKey)).
					Role(ui.RoleTreeItem).Label(title).FillWidth().Height(34).Gap(0).AlignItems(ui.Center).
					Padding(0, design.Sp(2), 0, design.Sp(2)+float32(g.Depth)*design.Sp(3)).Radius(design.RadiusMD)
				if vr.topGap {
					header.Margin(design.Sp(0.5), 0, 0, 0)
				}
				if !m.sidebarBodyFill {
					header.Transition(rowTransition)
				}
				if header.Hovered() || header.FocusWithin() || header.MenuOpen() {
					header.Background(sbHoverBg(t))
				}
				holdsSelection := highlights[g.Key]
				anchor := workspaceHoverAnchor{row: header, workspace: g.Workspace, label: title, pressed: header.Pressed()}
				collapsed := vr.collapsed
				header.Children(func() {
					hovered := header.Hovered() || header.FocusWithin()
					lead := coss.Button(rc, "", coss.ButtonOptions{
						Variant: coss.ButtonGhost,
						Size:    coss.ButtonIconXS,
						Label:   vr.toggleLabel,
						Content: func() {},
					}).Size(16, 20).Shrink(0).Padding(0).BorderWidth(0).Background(ui.Transparent).Center()
					lead.Children(func() {
						if g.Kind == "scratch" || g.Kind == "pinned" {
							size, ink := design.IconXS, t.MutedForeground
							if holdsSelection {
								ink = t.Primary
							}
							groupChevronIcon(rc, lead, collapsed, size, ink, vr.chevronLabel)
							return
						}
						chevronSlot := ui.Box(rc.Key(vr.chevronKey)).Absolute().Fill().Center()
						if !hovered {
							chevronSlot.Invisible()
						}
						chevronSlot.Children(func() {
							groupChevronIcon(rc, lead, collapsed, 12, muted, vr.chevronLabel)
						})
						ink := muted
						if holdsSelection {
							ink = t.Primary
						}
						folder := workspaceFolderClosedArtwork
						if !collapsed {
							folder = workspaceFolderOpenArtwork
						}
						folderSlot := ui.Box(rc.Key(vr.folderKey)).Absolute().Fill().Center()
						if hovered {
							folderSlot.Invisible()
						}
						folderSlot.Children(func() {
							ui.Icon(rc, folder).Size(design.IconSM, design.IconSM).TextColor(ink).
								Label(vr.folderLabel)
						})
					})
					if lead.Clicked() && m.OnToggleWorkspaceGroup != nil {
						resetWorkspaceWatermark(*m, g.Key, groups)
						m.OnToggleWorkspaceGroup(g.Key)
					}
					titleButton := coss.Button(rc, "", coss.ButtonOptions{
						Variant: coss.ButtonGhost,
						Size:    coss.ButtonSM,
						Label:   title,
						Content: func() {},
					}).Grow(1).MinWidth(0).Height(32).Padding(0, design.Sp(1.5), 0, design.Sp(1.5)).BorderWidth(0).Background(ui.Transparent).TextColor(fg)
					headerShown := header.Hovered() || header.FocusWithin() || header.MenuOpen()
					actionsW := workspaceRowActionsWidth(*m, g)
					titleButton.Children(func() {
						text := ui.Text(rc, title).FontSize(fs(14)).TextColor(fg).MinWidth(0).Grow(1).SingleLine()
						if g.Kind == "scratch" || g.Kind == "pinned" {
							text.FontSize(fs(12)).FontWeight(design.WeightMedium).TextColor(t.MutedForeground).FixedLineHeight(fs(18))
						}
						if headerShown && actionsW > 0 {
							applySidebarTitleFadeOverflow(text, max(float32(0), actionsW-2), sidebarTitleFadeWidth)
						}
					})
					if g.Kind == "workspace" && !layout.Reordering {
						workspaceDragSource(titleButton, *m, g.Key)
					}
					if titleButton.Clicked() && m.OnToggleWorkspaceGroup != nil {
						resetWorkspaceWatermark(*m, g.Key, groups)
						m.OnToggleWorkspaceGroup(g.Key)
					}
					anchor.pressed = anchor.pressed || lead.Pressed() || titleButton.Pressed()
					if g.Kind != "pinned" {
						workspaceRowActions(rc, *m, header, g, muted)
					}
				})
				if g.Kind == "workspace" && g.Workspace.CreatedAt != "" {
					hoverAnchors = append(hoverAnchors, anchor)
				}
				if header.Clicked() && m.OnToggleWorkspaceGroup != nil {
					resetWorkspaceWatermark(*m, g.Key, groups)
					m.OnToggleWorkspaceGroup(g.Key)
				}
				if trackSpans {
					spans[vr.spanIndex].include(header)
				}

			case vrowSession:
				if sidebarVirtualRowHook != nil {
					sidebarVirtualRowHook("workspace", index, vr.row.Item.SessionID)
				}
				el := renderSessionRow(rc, g, vr.groupRows, vr.row, vr.slotKey, vr.rowKey)
				if trackSpans {
					spans[vr.spanIndex].include(el)
				}

			case vrowGroupOverflow:
				if sidebarVirtualRowHook != nil {
					sidebarVirtualRowHook("workspace", index, "overflow:"+g.Key)
				}
				slot := ui.Box(rc).FillWidth().Shrink(0)
				slot.Children(func() {
					if sidebarPaginationToggle(rc, vr.overflowKey, vr.overflowText, vr.overflowAcc, muted) {
						if vr.hidden == 0 {
							resetWorkspaceWatermark(*m, g.Key, nil)
						} else {
							retainWorkspaceWatermark(*m, g.Key, vr.watermark+workspaceWatermarkBase)
						}
					}
				})
				if trackSpans {
					spans[vr.spanIndex].include(slot)
				}
			}
		}

		if m.sidebarBodyFill {
			vstate := ui.Local(list, workspaceRowKey{HostGeneration: layout.HostGeneration, ID: "workspace-vlist-state"}, func() struct {
				list         ui.ListState
				revealSerial uint64
			} {
				return struct {
					list         ui.ListState
					revealSerial uint64
				}{}
			})
			if revealIdx >= 0 && revealIdx < len(vrows) && m.searchState != nil && vstate.revealSerial != m.searchState.RevealSerial {
				vstate.list.ScrollTo(revealIdx, ui.Center)
				vstate.revealSerial = m.searchState.RevealSerial
			}
			capRatio := float32(1.0)
			if m.archiveExpanded != nil && *m.archiveExpanded {
				capRatio = 0.52
			}
			capH := sidebarListMaxHeight(*m, c, capRatio)
			vlist := ui.List(c.Key(workspaceRowKey{HostGeneration: layout.HostGeneration, ID: "workspace-vlist"}), &vstate.list, len(vrows)).
				ItemKey(func(i int) any { return vrows[i].itemKey }).
				FillWidth().MinWidth(0).Grow(1).MinHeight(0).Gap(design.Sp(0.5)).
				MaxHeight(capH).
				ScrollbarsVisible(m.scrollbarsVisible)
			vlist.Rows(func(lr ui.ListRow) {
				renderVirtualRow(lr.Context, lr.Index)
			})
		} else {
			for i := range vrows {
				renderVirtualRow(c, i)
			}
		}
		workspaceDropVirtualGroupsTarget(list, *m, spans, fg)
	})
	registerWorkspaceHover(c, *m, list, hoverState, hoverAnchors)
	return len(groups) > 0
}
