package coss

import (
	"fmt"
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestCommandPaletteFuzzyMatchingAndRanking(t *testing.T) {
	items := []CommandItem{
		{ID: "session.new", Label: "新建对话", Group: "对话与会话", Keywords: "New conversation chat"},
		{ID: "pane.split", Label: "向右拆分当前面板", Group: "工作区与面板", Keywords: "Split pane right sp"},
		{ID: "settings.mcp", Label: "打开 MCP 设置", Group: "设置与系统", Keywords: "Open MCP settings server"},
		{ID: "settings.skills", Label: "打开技能设置", Group: "设置与系统", Keywords: "Open skills settings"},
		{ID: "window.zoomIn", Label: "放大应用界面", Group: "窗口与视图", Keywords: "Zoom in"},
	}

	// Fuzzy acronym "sp" matches "Split pane right"
	ranked := rankCommandItems(items, "sp")
	if len(ranked) == 0 || items[ranked[0]].ID != "pane.split" {
		t.Fatalf("rankCommandItems(sp) = %v, want pane.split first", ranked)
	}

	// Multi-token bilingual query "设置 mcp" ranks "打开 MCP 设置" first
	ranked = rankCommandItems(items, "设置 mcp")
	if len(ranked) != 1 || items[ranked[0]].ID != "settings.mcp" {
		t.Fatalf("rankCommandItems(设置 mcp) = %v, want only settings.mcp", ranked)
	}

	// Exact/prefix match beats loose subsequence match
	prefixItems := []CommandItem{
		{ID: "loose", Label: "Set active profile"},
		{ID: "prefix", Label: "Settings"},
	}
	ranked = rankCommandItems(prefixItems, "sett")
	if len(ranked) == 0 || prefixItems[ranked[0]].ID != "prefix" {
		t.Fatalf("prefix match did not rank first: %v", ranked)
	}

	// MRU RecentRank breaks ties when match scores are equal
	tieItems := []CommandItem{
		{ID: "alpha", Label: "Alpha Action", RecentRank: 0},
		{ID: "bravo", Label: "Bravo Action", RecentRank: 2},
		{ID: "delta", Label: "Delta Action", RecentRank: 1},
	}
	ranked = rankCommandItems(tieItems, "action")
	if len(ranked) != 3 || tieItems[ranked[0]].ID != "delta" || tieItems[ranked[1]].ID != "bravo" || tieItems[ranked[2]].ID != "alpha" {
		t.Fatalf("MRU tie-breaker order wrong: got [%s, %s, %s]", tieItems[ranked[0]].ID, tieItems[ranked[1]].ID, tieItems[ranked[2]].ID)
	}
}

func TestCommandPaletteEmptyStateAndModalScope(t *testing.T) {
	open := true
	q := "no-such-command-xyz"
	modalName := ""
	tt := ui.NewTester(func(c *ui.Context) {
		ui.Box(c).Fill().Children(func() {
			CommandPalette(c, &open, &q, []CommandItem{
				{ID: "session.new", Label: "新建对话"},
			}, CommandOptions{
				Placeholder: "搜索命令…",
				Empty:       "未找到匹配的命令",
				Footer: func() {
					ui.Text(c, "↑↓ 选择   Enter 执行   Esc 关闭")
				},
			})
		})
		modalName = c.ShortcutModalName()
	}, 900, 600)
	if !tt.HasText("未找到匹配的命令") {
		t.Fatal("expected localized empty state text")
	}
	if !tt.HasText("↑↓ 选择   Enter 执行   Esc 关闭") {
		t.Fatal("expected footer key hints")
	}
	if modalName != "command-palette" {
		t.Fatalf("ShortcutModalName() = %q, want command-palette", modalName)
	}
}

func TestCommandPaletteKeyboardScrollFollowsHighlight(t *testing.T) {
	items := make([]CommandItem, 0, 42)
	groups := []string{"对话与会话", "工作区与面板", "终端与工具", "设置与系统", "窗口与视图"}
	for i := range 42 {
		items = append(items, CommandItem{
			ID:       fmt.Sprintf("cmd.%02d", i),
			Label:    fmt.Sprintf("Command %02d", i),
			Group:    groups[i/9],
			Icon:     IconSearch,
			Shortcut: fmt.Sprintf("Ctrl+%d", i%10),
		})
	}

	open := true
	q := ""
	chosen := ""
	var scrollY float32
	var scrollMaxY float32

	tt := ui.NewTester(func(c *ui.Context) {
		ui.Box(c).Fill().Children(func() {
			p := ui.Column(c)
			id := commandPanel(c, tok(c), p, &q, items, CommandOptions{
				Placeholder: "搜索命令…",
				Empty:       "未找到匹配的命令",
				Footer: func() {
					ui.Text(c, "↑↓ 选择   Enter 执行   Esc 关闭")
				},
			}, true)
			if id != "" {
				chosen = id
				open = false
			}
			st := ui.Local(p, "coss.command", func() commandState { return commandState{} })
			scrollY = st.scroll.Y
			scrollMaxY = st.scroll.MaxY
		})
	}, 900, 600)

	if scrollMaxY <= 0 {
		t.Fatalf("expected scrollable 42-item palette list, got MaxY=%v", scrollMaxY)
	}
	if scrollY != 0 {
		t.Fatalf("initial scroll.Y = %v, want 0", scrollY)
	}

	// ArrowDown 25 times should advance scroll.Y so the highlighted row stays visible.
	for range 25 {
		tt.Key(0, ui.KeyDown)
	}
	if scrollY <= 0 {
		t.Fatalf("expected scroll.Y > 0 after 25 KeyDown presses, got %v", scrollY)
	}
	midY := scrollY

	// Continue to the last item (index 41).
	for range 16 {
		tt.Key(0, ui.KeyDown)
	}
	if scrollY <= midY {
		t.Fatalf("expected scroll.Y to advance further at bottom: midY=%v bottomY=%v", midY, scrollY)
	}

	// One more KeyDown wraps around to index 0 and scrolls back to top.
	tt.Key(0, ui.KeyDown)
	if scrollY != 0 {
		t.Fatalf("expected wrap-around to index 0 to reset scroll.Y to 0, got %v", scrollY)
	}

	// KeyUp from index 0 wraps to last item (index 41) and scrolls down.
	tt.Key(0, ui.KeyUp)
	if scrollY <= 0 {
		t.Fatalf("expected KeyUp wrap-around to bottom to scroll down, got scroll.Y=%v", scrollY)
	}

	// Pressing Enter runs the wrapped last item (cmd.41).
	tt.Key(0, ui.KeyEnter)
	if chosen != "cmd.41" || open {
		t.Fatalf("chosen=%q open=%v, want cmd.41 and open=false", chosen, open)
	}
}
