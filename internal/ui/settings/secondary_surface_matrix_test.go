package settings

import (
	"fmt"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"whaleisle/internal/desktop/mcpconfig"
	"whaleisle/internal/desktop/plugininventory"
	"whaleisle/internal/dsh/api"
	"whaleisle/internal/ui/i18n"
)

func secondarySurfaceMatrix(t *testing.T, run func(*testing.T, int, *ui.Theme)) {
	t.Helper()
	for _, locale := range []string{i18n.LocaleZH, i18n.LocaleEN} {
		for _, dark := range []bool{false, true} {
			for _, width := range []int{360, 768} {
				t.Run(fmt.Sprintf("%s/dark=%v/%d", locale, dark, width), func(t *testing.T) {
					i18n.SetLocale(locale)
					defer i18n.SetLocale(i18n.DefaultLocale)
					paint := ui.LightTheme()
					if dark {
						paint = ui.DarkTheme()
					}
					run(t, width, paint)
				})
			}
		}
	}
}

func secondaryCue(t *testing.T, tt *ui.Tester, label string, width int) ui.Rect {
	t.Helper()
	rect, ok := tt.Find(label)
	if !ok || rect.X < 0 || rect.W <= 0 || rect.X+rect.W > float32(width)+1 {
		t.Fatalf("missing or clipped %q (%v): %v", label, rect, tt.Texts())
	}
	return rect
}

func TestSecondaryModelProbeKeepsActionsAndStatusAvailable(t *testing.T) {
	secondarySurfaceMatrix(t, func(t *testing.T, width int, paint *ui.Theme) {
		state := &modelProbeState{query: "claude", candidates: sampleDiscoveryCandidates()}
		for i := range state.candidates {
			state.candidates[i].Picked = false
		}
		saving, writable, calls := false, true, 0
		tt := ui.NewTester(func(c *ui.Context) {
			c.SetTheme(paint)
			ui.Box(c).Fill().Background(tk(c).Background).Children(func() {
				if len(state.candidates) > 0 {
					modelCandidateDialog(c, state, nil, saving, writable, func([]any) { calls++ })
				}
			})
		}, width, 590)
		now := time.Now()
		tt.SetTime(now)
		tt.SetTime(now.Add(time.Second))
		title := providerCopy("选择模型", "Choose models")
		close := providerCopy("关闭", "Close")
		search := providerCopy("搜索候选模型", "Search candidate models")
		update := providerCopy("更新列表", "Update list")
		selectFiltered := providerCopy("全选筛选结果", "Select filtered")
		heading, cross := secondaryCue(t, tt, title, width), secondaryCue(t, tt, close, width)
		if heading.X+heading.W > cross.X+1 || !tt.Focused(search) {
			t.Fatalf("title overlap or missing search autofocus: heading=%v close=%v", heading, cross)
		}
		summary := fmt.Sprintf(providerCopy("匹配 %d / %d 项 · 已选 %d 项", "%d of %d matching · %d selected"), 3, 8, 0)
		stats, toggle := secondaryCue(t, tt, summary, width), secondaryCue(t, tt, selectFiltered, width)
		if stats.X+stats.W > toggle.X+1 {
			t.Fatalf("selection count %v overflows the batch action %v", stats, toggle)
		}
		secondaryCue(t, tt, providerCopy("请至少勾选一个候选模型", "Select at least one candidate model"), width)
		if err := tt.Click(selectFiltered); err != nil {
			t.Fatal(err)
		}
		writable = false
		tt.Frame()
		secondaryCue(t, tt, providerCopy("此模型列表为只读，无法更新。", "This model list is read-only."), width)
		if err := tt.Click(update); err != nil || calls != 0 {
			t.Fatalf("read-only picker dispatched: calls=%d err=%v", calls, err)
		}
		saving = true
		tt.Frame()
		secondaryCue(t, tt, providerCopy("正在保存模型列表…", "Saving the model list…"), width)
		_ = tt.Click(close)
		tt.Key(0, ui.KeyEscape)
		tt.ClickAt(3, 3)
		if len(state.candidates) == 0 || calls != 0 {
			t.Fatal("saving picker escaped or dispatched a second update")
		}
		saving, writable = false, true
		tt.Frame()
		if err := tt.Click(update); err != nil || calls != 1 {
			t.Fatalf("selected models did not dispatch once: calls=%d err=%v", calls, err)
		}
	})
}

func TestSecondaryInventoryDistinguishesLoadingAndFilterEmpty(t *testing.T) {
	secondarySurfaceMatrix(t, func(t *testing.T, width int, paint *ui.Theme) {
		plugins := &PluginInventoryAccess{}
		plugins.OnQuery = func(query string) { plugins.Snapshot.Query = query }
		catalog := &MCPCatalogAccess{Snapshot: mcpconfig.Snapshot{
			Query: "missing", EnabledFilter: "enabled", Rows: []api.McpServerSnapshotServersItem{{Id: "fixture-mcp-entry"}},
		}}
		mcp := &MCPAccess{HasListRPC: true, Catalog: catalog}
		catalog.OnQuery = func(query string) { catalog.Snapshot.Query = query }
		catalog.OnFilter = func(filter string) {
			catalog.Snapshot.EnabledFilter = filter
			if catalog.Snapshot.Query == "" && filter == "all" {
				mcp.Servers = []MCPServerRow{{ID: "fixture-mcp-entry", Origin: "managed"}}
			}
		}
		showMCP := false
		tt := ui.NewTester(func(c *ui.Context) {
			c.SetTheme(paint)
			ui.Column(c).Fill().Background(tk(c).Background).Padding(12).Gap(4).Children(func() {
				if showMCP {
					mcpPane(c, Model{MCP: mcp}, tk(c).Foreground, tk(c).MutedForeground)
				} else {
					pluginInventoryPane(c, plugins, tk(c).Foreground, tk(c).MutedForeground)
				}
			})
		}, width, 650)
		secondaryCue(t, tt, pluginsText("运行时未连接。", "Runtime disconnected."), width)
		plugins.Snapshot = plugininventory.Snapshot{Connected: true, Busy: true}
		tt.Frame()
		secondaryCue(t, tt, pluginsText("正在读取插件库存…", "Loading plugin inventory…"), width)
		searchPlugins := pluginsText("搜索插件", "Search plugins")
		if _, ok := tt.Find(searchPlugins); ok {
			t.Fatal("initial loading showed an inoperable search")
		}
		plugins.Snapshot = plugininventory.Snapshot{Connected: true, Ready: true}
		tt.Frame()
		secondaryCue(t, tt, pluginsText("此视图没有插件实例。", "No plugin entries in this view."), width)
		plugins.Snapshot.Query = "missing"
		tt.Frame()
		secondaryCue(t, tt, pluginsText("没有匹配的插件实例。", "No matching plugin entries."), width)
		clear := pluginsText("清除搜索", "Clear search")
		secondaryCue(t, tt, clear, width)
		if err := tt.Click(clear); err != nil || plugins.Snapshot.Query != "" {
			t.Fatalf("plugin search did not clear: %v", err)
		}

		showMCP = true
		tt.Frame()
		secondaryCue(t, tt, mcpCatalogText("没有匹配的服务器", "No matching servers"), width)
		reset := mcpCatalogText("清除筛选", "Clear filters")
		secondaryCue(t, tt, reset, width)
		if err := tt.Click(reset); err != nil || len(mcp.Servers) != 1 {
			t.Fatalf("MCP search and status filters did not reset: %v", err)
		}
		secondaryCue(t, tt, "fixture-mcp-entry", width)
	})
}
