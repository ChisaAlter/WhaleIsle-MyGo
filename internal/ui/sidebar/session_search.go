package sidebar

import (
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"
	"whaleisle/internal/store/session"
	"whaleisle/internal/ui/coss"
	"whaleisle/internal/ui/design"
	"whaleisle/internal/ui/i18n"
)

// sessionSearchState belongs to the retained sidebar root, so opening a result
// can collapse the input and reveal the same ordinary row after search unmounts.
// Backspacing the query to empty does not change Expanded.
type sessionSearchState struct {
	Expanded     bool
	Focus        bool
	FocusButton  bool
	ResultQuery  string
	Reveal       string
	RevealSerial uint64
}

// Workspace rendering retains the raised watermark before building this row.
// Consume the one-shot reveal after scrolling, so a later fold can reset it.
func revealSessionSearchRow(row ui.Element, m Model, id string) {
	if m.searchState == nil || m.searchState.Reveal != id {
		return
	}
	shown := ui.Local(row, "search-reveal", func() uint64 { return 0 })
	if *shown != m.searchState.RevealSerial {
		row.ScrollIntoView()
		*shown = m.searchState.RevealSerial
		m.searchState.Reveal = ""
	}
}

// Explicit cancellation returns to the search control. An outside click keeps
// its own destination, and reopening a result still uses the ordinary tree.
func closeSessionSearch(query *string, state *sessionSearchState) {
	*query = ""
	state.Expanded, state.Focus, state.FocusButton = false, false, true
	state.ResultQuery = ""
}

type sessionSearchRow struct {
	Archived           bool
	Item               session.Item
	Workspace, Snippet string
}

// deriveSessionSearchResults is a flat, bounded projection. Ordinary browsing
// order, pin order and parent/child expansion must not reorder content matches.
func deriveSessionSearchResults(snap session.ViewState, query string, filters ...string) ([]sessionSearchRow, bool) {
	query = session.NormalizeSessionSearchQuery(query)
	if query == "" || !snap.WorkspaceReady {
		return nil, false
	}
	filter := "default"
	if len(filters) > 0 {
		filter = filters[0]
	}
	terms := sessionSearchTerms(query)
	workspaces := map[string]string{}
	for _, ws := range snap.Workspaces {
		for _, id := range ws.SessionIDs {
			if _, seen := workspaces[id]; !seen {
				workspaces[id] = ws.Title
			}
		}
	}
	archived := map[string]bool{}
	for _, id := range snap.ArchivedSessionIDs {
		archived[id] = true
	}
	byID := map[string]session.Item{}
	type rankedMatch struct {
		item  session.Item
		score int
	}
	var local []rankedMatch
	for _, it := range snap.Items {
		if it.Presentation != nil && it.Presentation.Owner != "" && it.Presentation.Owner != "whaleisle" {
			continue
		}
		_, member := workspaces[it.SessionID]
		if it.SessionID == "" || it.Blank || it.Origin == "subagent" || (!member && !snap.IsNoDirectory(it)) {
			continue
		}
		if !searchArchiveVisible(archived[it.SessionID], filter) {
			continue
		}
		if _, seen := byID[it.SessionID]; seen {
			continue
		}
		byID[it.SessionID] = it
		if score := localSessionSearchScore(terms, it.SessionID, it.Title, workspaces[it.SessionID]); score > 0 {
			local = append(local, rankedMatch{item: it, score: score})
		}
	}
	sort.SliceStable(local, func(i, j int) bool {
		a, b := local[i], local[j]
		if a.score != b.score {
			return a.score > b.score
		}
		if a.item.UpdatedAt != b.item.UpdatedAt {
			return a.item.UpdatedAt > b.item.UpdatedAt
		}
		return a.item.SessionID < b.item.SessionID
	})
	ready := !snap.SearchLoading && !snap.SearchUseLocal && snap.SearchErr == nil && snap.SearchRPCQuery == query
	snippets := map[string]string{}
	if ready {
		for _, hit := range snap.SearchResults {
			if _, seen := snippets[hit.SessionId]; !seen {
				snippets[hit.SessionId] = hit.Snippet
			}
		}
	}
	seen := map[string]bool{}
	var rows []sessionSearchRow
	include := func(it session.Item) {
		if seen[it.SessionID] {
			return
		}
		seen[it.SessionID] = true
		rows = append(rows, sessionSearchRow{Archived: archived[it.SessionID], Item: it, Workspace: workspaces[it.SessionID], Snippet: snippets[it.SessionID]})
	}
	for _, match := range local {
		include(match.item)
	}
	if ready {
		for _, hit := range snap.SearchResults {
			if it, ok := byID[hit.SessionId]; ok {
				include(it)
			}
		}
	}
	more := ready && snap.SearchHasMore || len(rows) > session.SessionSearchResultLimit
	if len(rows) > session.SessionSearchResultLimit {
		rows = rows[:session.SessionSearchResultLimit]
	}
	return rows, more
}

// A nonempty query owns a flat results surface; ordinary tree/archive controls
// resume after clearing or opening a result. Existing selection handles drafts.
func sessionSearchResultsView(c *ui.Context, m Model, fg, muted ui.Color) bool {
	if m.SearchQuery == nil {
		return false
	}
	norm := session.NormalizeSessionSearchQuery(*m.SearchQuery)
	if norm == "" {
		return false
	}
	if m.searchState != nil {
		m.searchState.Reveal = ""
	}
	workspaceRowsStatus(c, m, fg)
	snap := m.Snapshot
	rows, more := deriveSessionSearchResults(snap, norm, searchArchiveFilter(m))
	status := func(text string) {
		ui.Text(c, text).FillWidth().MinWidth(0).FontSize(fs(12)).TextColor(muted).Padding(0, design.Sp(2))
	}
	if len(rows) == 0 && (!snap.WorkspaceReady || snap.ListLoading || snap.ListErr != nil) {
		workspaceListFeedbackWithRows(c, m, true, fg, muted)
	} else {
		switch {
		case snap.SearchLoading || snap.ClientReady && snap.SearchRPCQuery != norm && !snap.SearchUseLocal && snap.SearchErr == nil:
			status(workspaceText("正在搜索会话正文…", "Searching conversation content…"))
		case snap.SearchErr != nil || snap.SearchUseLocal:
			if snap.SearchErr != nil {
				status(workspaceText("暂时无法搜索会话正文。", "Conversation content search is unavailable."))
			}
			if len(rows) == 0 {
				status(workspaceText("没有匹配的标题、工作区或会话 ID。", "No matching titles, workspaces, or session IDs."))
			} else {
				status(workspaceText("仅显示标题、工作区和会话 ID 匹配。", "Showing title, workspace, and session ID matches only."))
			}
		case len(rows) == 0:
			status(i18n.T(i18n.KeyWSSearchNoMatches))
		}
	}
	focusIndex := -1
	if m.searchState != nil && m.searchState.ResultQuery != "" {
		if m.searchState.ResultQuery == norm && !m.Batch.Enabled && m.OnSelect != nil {
			for i, row := range rows {
				if !row.Archived {
					focusIndex = i
					break
				}
			}
		}
		if focusIndex < 0 {
			m.searchState.ResultQuery = ""
		}
	}
	if len(rows) > 0 {
		searchHost := ui.Column(c.Key("sidebar-search-list-host")).FillWidth().MinWidth(0).Gap(design.Sp(0.5))
		if m.sidebarBodyFill {
			searchHost.Grow(1).MinHeight(0)
		} else {
			searchHost.Shrink(0)
		}
		searchHost.Children(func() {
			if m.searchState != nil && searchHost.FocusWithin() && searchHost.Shortcut(0, ui.KeyEscape) {
				closeSessionSearch(m.SearchQuery, m.searchState)
				return
			}
			state := ui.Local(searchHost, "search-list-state", func() struct {
				list  ui.ListState
				query string
			} {
				return struct {
					list  ui.ListState
					query string
				}{}
			})
			if state.query != norm {
				state.query = norm
				state.list.ScrollTo(0, ui.Start)
			}
			if focusIndex >= 0 {
				state.list.ScrollTo(focusIndex, ui.Start)
			}
			capH := sidebarListMaxHeight(m, c, 1.0)
			list := ui.List(c.Key("sidebar-search-results-list"), &state.list, len(rows)).
				ItemKey(func(i int) any {
					return struct {
						Host uint64
						ID   string
					}{m.Snapshot.WorkspaceLayout.HostGeneration, rows[i].Item.SessionID}
				}).
				FillWidth().MinWidth(0).Gap(design.Sp(0.5)).
				MaxHeight(capH).
				ScrollbarsVisible(m.scrollbarsVisible)
			if m.sidebarBodyFill {
				list.Grow(1).MinHeight(0)
			} else {
				intrinsicH := float32(len(rows)*48 + max(0, len(rows)-1)*2)
				list.MinHeight(min(capH, intrinsicH))
			}
			list.Rows(func(lr ui.ListRow) {
				row := rows[lr.Index]
				rc := lr.Context
				if sidebarVirtualRowHook != nil {
					sidebarVirtualRowHook("search", lr.Index, row.Item.SessionID)
				}
				button := renderSearchResultRow(rc, m, row, fg, muted)
				if lr.Index == focusIndex {
					button.Focus()
					m.searchState.ResultQuery = ""
				}
			})
		})
	}
	if more {
		msg := i18n.WSf(i18n.KeyWSSearchHasMore, "n", strconv.Itoa(session.SessionSearchResultLimit))
		if i18n.Locale() == i18n.LocaleEN {
			msg = fmt.Sprintf("Only the first %d results are shown. Narrow your search.", session.SessionSearchResultLimit)
		}
		ui.Box(c).FillWidth().Shrink(0).Label(i18n.WSf(i18n.KeyWSSearchHasMore, "n", strconv.Itoa(session.SessionSearchResultLimit))).Children(func() {
			ui.Text(c, msg).FontSize(fs(12)).TextColor(muted)
		})
	}
	return true
}

func renderSearchResultRow(c *ui.Context, m Model, row sessionSearchRow, fg, muted ui.Color) ui.Element {
	t := tok(c)
	batch := m.Batch.Enabled
	locked := batch && (m.Batch.Busy || m.Batch.Confirming || m.OnBatchEdit == nil)
	checkboxChanged := false
	selected := row.Item.SessionID == displayedSessionID(m)
	if batch {
		_, selected = m.Batch.Selected[row.Item.SessionID]
	}
	button := coss.Button(c, "", coss.ButtonOptions{
		Variant:  coss.ButtonGhost,
		Size:     coss.ButtonMD,
		Disabled: batch && (locked || row.Item.Blank),
		Pressed:  selected,
		Label:    workspaceText("打开搜索结果 ", "Open search result ") + row.Item.SessionID,
		Key: struct {
			Host uint64
			ID   string
		}{m.Snapshot.WorkspaceLayout.HostGeneration, row.Item.SessionID},
		Content: func() {},
	}).FillWidth().MinHeight(48).BorderWidth(0).Radius(design.RadiusXL).Padding(design.Sp(1), design.Sp(2))
	if batch {
		button.Label(workspaceText("选择会话 ", "Select session ") + row.Item.SessionID)
	}
	menuOpen := button.MenuOpen()
	hovered := button.Hovered() || button.FocusWithin() || menuOpen
	if selected {
		button.Background(sbSelectedBg(t))
	} else if hovered {
		button.Background(sbHoverBg(t))
	} else {
		button.Background(ui.Transparent)
	}
	if !batch && !menuOpen {
		button.Tooltip(statusLabel(sessionStatus(m, row.Item)))
	}
	menu := func(menu *ui.Menu) {
		menu.CloseOnPointerLeave(true)
		if m.OnUnarchive != nil && menu.Item(i18n.T(i18n.KeySidebarUnarchive)).Icon(menuUnarchiveArtwork).Chosen() {
			m.OnUnarchive(row.Item.SessionID)
		}
		// The existing callback opens the confirmation, never the delete RPC.
		if m.OnDelete != nil && menu.Item(i18n.T(i18n.KeySidebarDelete)).Icon(menuTrashArtwork).Danger(true).Chosen() {
			m.OnDelete(row.Item.SessionID)
		}
	}
	if row.Archived && !batch {
		button.ContextMenu(menu)
	}
	button.Children(func() {
		ui.Column(c).FillWidth().MinWidth(0).Gap(0).Children(func() {
			ui.Row(c).FillWidth().MinWidth(0).Height(20).AlignItems(ui.Center).Children(func() {
				status := sessionStatus(m, row.Item)
				if row.Archived {
					status = ""
				}
				if batch {
					checkboxChanged = batchCheckboxSlot(c, &selected, locked || row.Item.Blank, "Select search checkbox "+row.Item.SessionID, "batch-search-checkbox-"+row.Item.SessionID)
				} else {
					sessionStatusSlot(c, status, muted)
				}
				title := strings.TrimSpace(row.Item.Title)
				if title == "" {
					title = workspaceText("未命名会话", "Untitled session")
				}
				ink := sbRowInk(t, selected, fg)
				if row.Archived && !selected {
					ink = muted
				}
				titleText := ui.Text(c, title).FontSize(fs(14)).FixedLineHeight(fs(20)).TextColor(ink).MinWidth(0).Grow(1).Margin(0, 0, 0, design.Sp(1)).SingleLine()
				if row.Archived && !batch {
					more := coss.Button(c, "", coss.ButtonOptions{
						Variant: coss.ButtonGhost,
						Size:    coss.ButtonIconXS,
						Label:   sessionActionsLabel(row.Item.SessionID, row.Item.Title),
						Key:     "search-result-menu-" + row.Item.SessionID,
						Content: func() {},
					}).Absolute().Right(0).Size(design.IconSM, design.IconSM).Padding(0).BorderWidth(0).TextColor(muted).Center().Menu(menu)
					if !menuOpen {
						more.Tooltip(workspaceText("会话操作", "Session actions"))
					}
					more.Children(func() { ui.Icon(c, menuEllipsisArtwork).Size(design.IconSM, design.IconSM).TextColor(muted) })
					showActions := button.Hovered() || button.FocusWithin() || button.MenuOpen()
					if !showActions && !more.Focused() {
						more.Opacity(0)
					} else {
						applySidebarTitleFadeOverflow(titleText, design.IconSM+4, sidebarTitleFadeWidth)
					}
				}
			})
			// The 20px status inset belongs outside the flex context: percentage
			// limits must resolve against the remaining metadata width.
			ui.Box(c).FillWidth().MinWidth(0).Height(17).Padding(0, 0, 0, design.Sp(5)).Children(func() {
				ui.Row(c).Label(workspaceText("搜索结果上下文 ", "Search result context ") + row.Item.SessionID).FillWidth().MinWidth(0).Height(17).Gap(design.Sp(1.5)).AlignItems(ui.Center).Children(func() {
					label := row.Workspace
					if label == "" {
						label = workspaceText("无目录会话", "No workspace folder")
					}
					workspace := ui.Text(c, label).FontSize(fs(12)).FixedLineHeight(fs(17)).TextColor(muted).SingleLine().MinWidth(0).MaxWidthPercent(100)
					if row.Snippet != "" {
						workspace.MaxWidthPercent(40)
						ui.Text(c, row.Snippet).FontSize(fs(12)).FixedLineHeight(fs(17)).TextColor(muted).SingleLine().Grow(1).MinWidth(0)
					}
				})
			})
		})
	})
	clicked := button.Clicked()
	if batch {
		if !locked && !row.Item.Blank && (checkboxChanged || clicked) {
			m.OnBatchEdit("select", []session.SessionBatchTarget{{ID: row.Item.SessionID, Title: row.Item.Title}})
		}
	} else if clicked && !row.Archived && (m.OnSelectSearchResult != nil || m.OnSelect != nil) {
		rawQuery := ""
		if m.SearchQuery != nil {
			rawQuery = *m.SearchQuery
		}
		if m.searchState != nil && strings.TrimSpace(m.searchState.ResultQuery) != "" {
			rawQuery = m.searchState.ResultQuery
		}
		normalizedQuery := session.NormalizeSessionSearchQuery(rawQuery)
		snippet := strings.TrimSpace(row.Snippet)
		revealSessionSearchResult(m, row.Item.SessionID)
		if m.SearchQuery != nil {
			*m.SearchQuery = ""
		}
		if m.searchState != nil {
			m.searchState.Expanded, m.searchState.Focus = false, false
			m.searchState.Reveal = row.Item.SessionID
			m.searchState.RevealSerial++
		}
		if m.SearchFocus != nil {
			*m.SearchFocus = false
		}
		if m.OnSelectSearchResult != nil {
			m.OnSelectSearchResult(SearchResultSelection{
				SessionID: row.Item.SessionID,
				Query:     normalizedQuery,
				Snippet:   snippet,
			})
		} else {
			m.OnSelect(row.Item.SessionID)
		}
	}
	return button
}

// Opening a hit returns to the normal tree. Reveal only its existing group
// chain, otherwise a collapsed workspace would immediately hide the result.
func revealSessionSearchResult(m Model, id string) {
	if m.OnToggleWorkspaceGroup == nil || m.Snapshot.WorkspaceLayout.GroupBy == "flat" {
		return
	}
	key := "::scratch"
	for _, group := range session.BuildSidebarWorkspaceGroups(m.Snapshot, m.Snapshot.Items) {
		if group.Kind != "pinned" {
			continue
		}
		for _, item := range group.Items {
			if item.SessionID == id {
				if session.WorkspaceGroupCollapsed(m.Snapshot, group.Key) {
					m.OnToggleWorkspaceGroup(group.Key)
				}
				return
			}
		}
	}
	for _, ws := range m.Snapshot.Workspaces {
		for _, member := range ws.SessionIDs {
			if member == id {
				key = ws.WorkspaceID
				break
			}
		}
		if key != "::scratch" {
			break
		}
	}
	parents := map[string]string{}
	for _, group := range session.BuildWorkspaceGroups(m.Snapshot, m.Snapshot.Items) {
		parents[group.Key] = group.ParentID
	}
	var chain []string
	seen := map[string]bool{}
	for key != "" && !seen[key] {
		seen[key] = true
		chain = append(chain, key)
		key = parents[key]
	}
	for i := len(chain) - 1; i >= 0; i-- {
		if session.WorkspaceGroupCollapsed(m.Snapshot, chain[i]) {
			m.OnToggleWorkspaceGroup(chain[i])
		}
	}
}

func searchArchiveFilter(m Model) string {
	return sharedArchiveFilter(m)
}
func searchArchiveVisible(archived bool, filter string) bool {
	switch filter {
	case "show":
		return true
	case "only":
		return archived
	default:
		return !archived
	}
}
