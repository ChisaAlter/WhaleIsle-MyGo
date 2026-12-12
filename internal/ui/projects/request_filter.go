package projects

import (
	"fmt"

	"github.com/egoist/mygo/ui"
	"whaleisle/internal/projectflow"
	"whaleisle/internal/ui/coss"
	"whaleisle/internal/ui/design"
	"whaleisle/internal/ui/theme"
)

type ObserverRequestSearch struct {
	Query        string
	Busy, Failed bool
	Result       projectflow.RequestSearchResult
	Cancel       func()
}

func (o *ObserverState) leaveRequestSearch() {
	if prior := o.RequestSearch; prior != nil && prior.Cancel != nil {
		prior.Cancel()
	}
	o.RequestSearch = nil
}

func observerRequestFilter(c *ui.Context, o *ObserverState, muted ui.Color, busy bool) string {
	// A new Host or Project may have a request with the same display title.
	// It must not inherit the preceding native input's key or focus.
	c = c.Key(struct{ Host, Project, Lead string }{o.Host, o.ProjectID, o.CoordinatorSessionID})
	ui.Column(c).FillWidth().MinWidth(0).Shrink(0).Gap(design.Sp(1)).Padding(0, design.Sp(3), design.Sp(2), design.Sp(3)).Children(func() {
		ui.Row(c).FillWidth().MinWidth(0).Gap(design.Sp(1)).AlignItems(ui.Center).Children(func() {
			input := pRowInput(c, &o.requestQuery, coss.InputOptions{
				Key:         "loaded-project-requests",
				Label:       tr("筛选已加载需求", "Filter loaded requests"),
				Placeholder: tr("标题或目标", "Title or goal"),
				Size:        coss.InputSM,
			})
			if o.requestQuery != "" && projectIconButton(c, "clear-request-filter", tr("清除需求筛选", "Clear request filter"), "close", muted).Clicked() {
				o.requestQuery = ""
				input.Focus()
			}
		})
		query := projectflow.RequestSearchText(o.requestQuery)
		if o.RequestSearch != nil && o.RequestSearch.Query != query {
			o.leaveRequestSearch()
		}
		if query == "" {
			return
		}
		if o.RequestSearch == nil {
			ui.Text(c, tr("只在已加载的页面中查找。", "Only loaded pages are searched.")).FillWidth().MinWidth(0).FontSize(theme.InterfaceSize(12)).TextColor(muted)
		}
		if o.OnSearchRequests != nil {
			ui.Row(c).FillWidth().MinWidth(0).Wrap().Gap(design.Sp(1)).Children(func() {
				if pButton(c, tr("搜索项目需求页", "Search project request pages"), busy || !projectflow.ValidRequestSearch(query)).Clicked() {
					o.OnSearchRequests(query)
				}
				if o.RequestSearch != nil && pGhost(c, tr("返回已加载页面", "Return to loaded pages"), false).Clicked() {
					o.leaveRequestSearch()
				}
			})
		}
	})
	return projectflow.RequestSearchText(o.requestQuery)
}

func observerRequestMatches(card projectflow.RequestCard, query string) bool {
	return projectflow.RequestMatchesText(card, query)
}

func observerSearchResults(c *ui.Context, m Model, outcome *ObserverRequestSearch) {
	var status string
	switch {
	case outcome.Busy:
		status = tr("正在读取此项目的需求页…", "Reading this Project’s request pages…")
	case outcome.Failed:
		status = tr("未能读取此项目的需求页，可重新搜索。", "Could not read this Project’s request pages. Search again to retry.")
	case outcome.Result.Partial:
		status = fmt.Sprintf(tr("仅显示部分结果 · 已读取 %d 页。", "Partial results · %d pages read."), outcome.Result.Pages)
	case len(outcome.Result.Hits) == 0:
		status = tr("此项目的需求页中没有匹配项。", "No matching requests in this Project’s pages.")
	default:
		status = fmt.Sprintf(tr("匹配 %d 项 · 已读取 %d 页", "%d matches · %d pages read"), len(outcome.Result.Hits), outcome.Result.Pages)
	}
	ui.Text(c, status).Role(ui.RoleStatus).FillWidth().MinWidth(0).Wrap()
	for _, hit := range outcome.Result.Hits {
		id := hit.ID
		title := hit.Title
		if title == "" {
			title = tr("未命名需求", "Untitled request")
		}
		row := c.Key(id)
		if pListButton(row, title, m.Busy || m.OnRequestGet == nil).Clicked() && m.OnRequestGet != nil {
			m.OnRequestGet(id)
		}
		kind := tr("当前", "Current")
		switch hit.Kind {
		case "completed":
			kind = tr("已交付", "Delivered")
		case "cancelled":
			kind = tr("已取消", "Cancelled")
		case "archived":
			kind = tr("已归档", "Archived")
		}
		ui.Text(row, fmt.Sprintf(tr("%s · 第 %d 版", "%s · Revision %d"), kind, hit.Revision)).
			FillWidth().MinWidth(0).FontSize(theme.InterfaceSize(12))
	}
}

// A filtered viewport can have a different length; do not clamp or replace
// the unfiltered reading position with that smaller list's scroll offset.
type observerRequestScroll struct {
	teamSurfaceScroll
	query string
}

func (s *observerRequestScroll) prepare(query string, position *ui.ScrollState) {
	if query == "" {
		if s.query == query && s.track.Y != s.applied {
			position.Y = s.track.Y
		}
		s.track.Y = position.Y
	} else if s.query != query {
		s.track.Y = 0
	}
	s.query, s.applied = query, s.track.Y
}
