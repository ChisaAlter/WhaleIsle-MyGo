package composer

import (
	"testing"

	"github.com/egoist/mygo/ui"
	"whaleisle/internal/store/session"
	"whaleisle/internal/ui/design"
)

func TestContextMeterDisclosureAndInvalidation(t *testing.T) {
	snap := session.ViewState{SelectedID: "s", ContextOccupancy: &session.ContextOccupancy{UsedTokens: 250, ContextWindow: 1000, Percent: 25, Breakdown: &session.ContextBreakdown{SystemTokens: 20, ToolsTokens: 30, MessageTokens: 50}}}
	tt := ui.NewTester(func(c *ui.Context) { paintContextMeter(c, &snap, 24) }, 800, 600)
	if _, ok := tt.Find("25%"); !ok {
		t.Fatal("meter does not show its reading")
	}
	if err := tt.Click(composerText("上下文占用", "Context occupancy")); err != nil {
		t.Fatal(err)
	}
	for _, text := range []string{"~250 / 1K", "系统提示词", "工具定义", "对话消息"} {
		if !tt.HasText(text) {
			t.Fatalf("missing %s", text)
		}
	}
	saved := snap.ContextOccupancy
	snap.ContextOccupancy = nil
	tt.Frame()
	if _, ok := tt.Find(composerText("上下文占用", "Context occupancy")); ok {
		t.Fatal("unavailable meter visible")
	}
	if tt.HasText("—%") {
		t.Fatal("unavailable meter painted a placeholder")
	}
	if _, ok := tt.Find("context-meter-placeholder"); ok {
		t.Fatal("unavailable meter kept its seat")
	}
	snap.ContextOccupancy = saved
	tt.Frame()
	if tt.HasText("~250 / 1K") {
		t.Fatal("stale panel reopened")
	}
	tt.Click(composerText("上下文占用", "Context occupancy"))
	snap.SelectedID = "other"
	tt.Frame()
	if tt.HasText("~250 / 1K") {
		t.Fatal("panel crossed session")
	}
}

func TestContextMeterClampsOutOfRangePercentAndNegativeTokens(t *testing.T) {
	tokens := &design.Tokens{}

	t.Run("percent-over-100-without-breakdown", func(t *testing.T) {
		segs := contextSegments(&session.ContextOccupancy{UsedTokens: 1500, ContextWindow: 1000, Percent: 150}, tokens)
		if len(segs) != 1 || segs[0].width != 240 {
			t.Fatalf("expected single segment clamped to 240 DIP, got %+v", segs)
		}
	})

	t.Run("percent-over-100-with-breakdown", func(t *testing.T) {
		segs := contextSegments(&session.ContextOccupancy{
			UsedTokens:    1800,
			ContextWindow: 1000,
			Percent:       180,
			Breakdown:     &session.ContextBreakdown{SystemTokens: 300, ToolsTokens: 600, MessageTokens: 900},
		}, tokens)
		var total float32
		for _, s := range segs {
			if s.width < 0 || s.width > 240 {
				t.Fatalf("segment width out of [0,240]: %+v", s)
			}
			total += s.width
		}
		if total > 240.01 {
			t.Fatalf("segment total width %.2f exceeds 240 DIP", total)
		}
	})

	t.Run("negative-percent-and-negative-tokens", func(t *testing.T) {
		segs := contextSegments(&session.ContextOccupancy{
			UsedTokens:    100,
			ContextWindow: 1000,
			Percent:       -25,
			Breakdown:     &session.ContextBreakdown{SystemTokens: -50, ToolsTokens: 30, MessageTokens: 70},
		}, tokens)
		for _, s := range segs {
			if s.width != 0 {
				t.Fatalf("expected zero width for negative percent, got %+v", s)
			}
		}

		segsMixed := contextSegments(&session.ContextOccupancy{
			UsedTokens:    100,
			ContextWindow: 1000,
			Percent:       50,
			Breakdown:     &session.ContextBreakdown{SystemTokens: -50, ToolsTokens: 30, MessageTokens: 70},
		}, tokens)
		var total float32
		for _, s := range segsMixed {
			if s.width < 0 || s.tokens < 0 {
				t.Fatalf("negative segment produced: %+v", s)
			}
			total += s.width
		}
		if total > 120.01 || total < 119.99 {
			t.Fatalf("expected total width 120 DIP for 50%%, got %.2f (%+v)", total, segsMixed)
		}
	})

	t.Run("popover-renders-with-over-100-percent", func(t *testing.T) {
		snap := session.ViewState{
			SelectedID: "s-over",
			ContextOccupancy: &session.ContextOccupancy{
				UsedTokens:    1500,
				ContextWindow: 1000,
				Percent:       150,
				Breakdown:     &session.ContextBreakdown{SystemTokens: 500, ToolsTokens: 500, MessageTokens: 500},
			},
		}
		tt := ui.NewTester(func(c *ui.Context) { paintContextMeter(c, &snap, 24) }, 400, 300)
		if err := tt.Click(composerText("上下文占用", "Context occupancy")); err != nil {
			t.Fatal(err)
		}
		if !tt.HasText("~1.5K / 1K") {
			t.Fatalf("expected popover usage line, got %v", tt.Texts())
		}
	})
}
