package projects

import (
	"slices"
	"testing"

	"github.com/egoist/mygo/ui"
	"whaleisle/internal/projectflow"
	"whaleisle/internal/ui/i18n"
)

func TestObserverFiltersLoadedRequirementsAndPreservesReadingContext(t *testing.T) {
	for _, tc := range []struct {
		locale string
		width  int
		dark   bool
	}{{i18n.LocaleZH, 360, true}, {i18n.LocaleEN, 900, false}} {
		t.Run(tc.locale, func(t *testing.T) {
			previous := i18n.Locale()
			i18n.SetLocale(tc.locale)
			defer i18n.SetLocale(previous)
			m, o := observerTaskFixture(t)
			o.Workbench.Pref = DrawerOpen
			m.SystemDark = tc.dark
			cursor := "next-loaded-fixture"
			m.RequestPage.NextCursor = &cursor
			o.CatalogLoaded = map[string]bool{"current": true, "completed": true, "cancelled": true, "archived": true}
			catalogCalls, details := 0, 0
			var pageKind string
			var pageDelta int
			o.OnLoadCatalog = func(kind string, delta int) {
				catalogCalls++
				pageKind, pageDelta = kind, delta
			}
			m.OnRequestGet = func(id string) {
				details++
				for _, card := range m.RequestPage.Items {
					if card.ID == id {
						copy := card
						m.RequestCard = &copy
						return
					}
				}
			}
			tt := ui.NewTester(func(c *ui.Context) { ObserverView(c, m, o) }, tc.width, 840)
			tt.Frame()
			savedDetails := details
			savedOrder := slices.Clone(o.ReadingOrder)
			label := tr("筛选已加载需求", "Filter loaded requests")
			if err := tt.Click(label); err != nil {
				t.Fatal(err)
			}
			tt.Type("FOLLOW-UP")
			if _, active := tt.Find(tr("任务卡片：", "Task card: ") + "active"); active || !tt.HasText("Prepare the follow-up survey") ||
				!tt.HasText(tr("只在已加载的页面中查找。", "Only loaded pages are searched.")) {
				t.Fatalf("loaded-title filtering failed: %q", tt.Texts())
			}
			if !tt.Focused(label) {
				t.Fatal("filtering moved focus out of the editor")
			}
			tt.Type(" missing")
			if !tt.HasText(tr("已加载的需求中没有匹配项。", "No matching requests on loaded pages.")) {
				t.Fatal("missing query did not show the scoped empty state")
			}
			if _, ok := tt.Find(tr("下一页", "Next")); !ok {
				t.Fatal("a nonmatching loaded page removed pagination")
			}
			if err := tt.Click(tr("清除需求筛选", "Clear request filter")); err != nil {
				t.Fatal(err)
			}
			if _, active := tt.Find(tr("任务卡片：", "Task card: ") + "active"); !active || !tt.Focused(label) || o.RequestQuery != "" {
				t.Fatal("clear did not restore results and input focus")
			}
			tt.Type("retained evidence")
			if _, active := tt.Find(tr("任务卡片：", "Task card: ") + "active"); !active {
				t.Fatal("filter did not match a loaded goal")
			}
			if catalogCalls != 0 || details != savedDetails || !slices.Equal(savedOrder, o.ReadingOrder) {
				t.Fatalf("typing changed the data path or reading order: catalog=%d, details=%d -> %d, order=%v -> %v", catalogCalls, savedDetails, details, savedOrder, o.ReadingOrder)
			}
			if err := tt.Click(tr("下一页", "Next")); err != nil {
				t.Fatal(err)
			}
			if catalogCalls != 1 || pageKind != "current" || pageDelta != 1 || o.RequestQuery != "retained evidence" {
				t.Fatalf("next page changed the filter or bypassed the pager: %d, %q, %d, %q", catalogCalls, pageKind, pageDelta, o.RequestQuery)
			}
			var searched, opened string
			o.OnSearchRequests = func(query string) {
				searched = query
				o.RequestSearch = &ObserverRequestSearch{Query: query, Result: projectflow.RequestSearchResult{
					Hits: []projectflow.RequestSearchHit{{ID: "far", Title: "Retained evidence on a later page", Kind: "archived", Revision: 2}}, Pages: 5,
				}}
			}
			m.OnRequestGet = func(id string) { opened = id }
			tt.Frame()
			if searched != "" {
				t.Fatal("the expanded search ran without explicit click")
			}
			if err := tt.Click(tr("搜索项目需求页", "Search project request pages")); err != nil {
				t.Fatal(err)
			}
			if searched != "retained evidence" || !tt.HasText("Retained evidence on a later page") || o.Pages["current"].NextCursor == nil || *o.Pages["current"].NextCursor != cursor {
				t.Fatalf("expanded result replaced loaded cursor or was not rendered: %q, %q", searched, tt.Texts())
			}
			if err := tt.Click("Retained evidence on a later page"); err != nil || opened != "far" {
				t.Fatalf("search result did not open its exact requirement: %q, %v", opened, err)
			}
			if err := tt.Click(tr("返回已加载页面", "Return to loaded pages")); err != nil || o.RequestSearch != nil || !slices.Equal(savedOrder, o.ReadingOrder) {
				t.Fatalf("leaving expanded search lost loaded reading state: %v", err)
			}
			m.ObserverHost = "replacement-host"
			tt.Frame()
			if _, ok := tt.Find(label); ok || tt.HasText("Review the harbor evidence") {
				t.Fatal("superseded Host could still show the filter or its requests")
			}
		})
	}
}

func TestObserverRequestFilterMatchesLoadedPreviewWithoutHiddenDetails(t *testing.T) {
	card := projectflow.RequestCard{
		Title: "Port Review", GoalPreview: "查验港口计划", Goal: "Check customs windows",
		Constraints: []string{"Only known routes"},
	}
	for _, q := range []string{"review", "港口", "customs"} {
		if !observerRequestMatches(card, q) {
			t.Errorf("lost loaded title or goal match %q", q)
		}
	}
	if observerRequestMatches(card, "known routes") {
		t.Error("search included a detail excluded from loaded result summaries")
	}
	var o ObserverState
	o.Scroll.Y = 95
	var s observerRequestScroll
	s.prepare("", &o.Scroll)
	s.track.Y = 140
	s.prepare("", &o.Scroll)
	s.prepare("review", &o.Scroll)
	if s.track.Y != 0 || o.Scroll.Y != 140 {
		t.Fatalf("filtered reading position overwrote the ordinary position: %v / %v", s.track.Y, o.Scroll.Y)
	}
	s.track.Y = 20
	s.prepare("", &o.Scroll)
	if s.track.Y != 140 || o.Scroll.Y != 140 {
		t.Fatalf("clearing did not restore reading position: %v / %v", s.track.Y, o.Scroll.Y)
	}
}
