package composer

import (
	"image"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"whaleisle/internal/desktop/wallpapers"
	"whaleisle/internal/dsh"
	"whaleisle/internal/store/session"
	"whaleisle/internal/ui/chrome"
	"whaleisle/internal/ui/design"
	"whaleisle/internal/ui/i18n"
	"whaleisle/internal/ui/theme"
)

func countColorPixels(img *image.RGBA, r ui.Rect, target ui.Color, tol int) int {
	x0 := max(img.Bounds().Min.X, int(r.X))
	y0 := max(img.Bounds().Min.Y, int(r.Y))
	x1 := min(img.Bounds().Max.X, int(r.X+r.W))
	y1 := min(img.Bounds().Max.Y, int(r.Y+r.H))
	count := 0
	for y := y0; y < y1; y++ {
		for x := x0; x < x1; x++ {
			px := img.RGBAAt(x, y)
			if absByte(px.R, target.R) <= tol && absByte(px.G, target.G) <= tol && absByte(px.B, target.B) <= tol {
				count++
			}
		}
	}
	return count
}

func TestPickerRowsAndContextMeterUseAccentForegroundWhenActive(t *testing.T) {
	prevLocale := i18n.Locale()
	t.Cleanup(func() {
		i18n.SetLocale(prevLocale)
		design.SetGlass(false, nil)
	})
	i18n.SetLocale(i18n.LocaleEN)

	accentBG := ui.RGB(20, 40, 180)
	accentFG := ui.RGB(255, 240, 0)
	design.SetGlass(true, func(_ design.Scheme, p *design.Palette) {
		p.Accent = accentBG
		p.AccentForeground = accentFG
		p.Popover = ui.RGB(255, 255, 255)
		p.PopoverForeground = ui.RGB(20, 20, 20)
		p.MutedForeground = ui.RGB(100, 100, 100)
	})

	t.Run("permission_picker_highlighted_row", func(t *testing.T) {
		d := NewDraftState("")
		m := Model{
			State: d,
			Draft: &d.Text,
			PermissionOptions: []session.PermissionOption{
				{Value: "read-only", Label: "Read Only"},
				{Value: "workspace-write", Label: "Workspace Write"},
			},
			OnPermissionChange: func(string) {},
			Snapshot: session.ViewState{
				SelectedID:              "s1",
				SelectedPermission:      "Read Only",
				SelectedPermissionValue: "read-only",
				NativeContributions: dsh.NativeContributions{
					Known:             true,
					PermissionCommand: true,
				},
			},
		}
		tt := ui.NewTester(func(c *ui.Context) {
			ui.Column(c).Fill().Background(ui.RGB(255, 255, 255)).Padding(220, 24, 24, 24).Children(func() {
				paintPermissionPicker(c, m, design.For(c).MutedForeground)
			})
		}, 600, 360)
		now := time.Unix(1000, 0)
		tt.SetTime(now)
		tt.Frame()
		if err := tt.Click("Access mode, current: " + i18n.T(i18n.KeyComposerPermissionReadOnly)); err != nil {
			t.Fatal(err)
		}
		tt.SetTime(now.Add(300 * time.Millisecond))
		tt.Key(0, ui.KeyDown)
		tt.SetTime(now.Add(600 * time.Millisecond))
		tt.Frame()
		rowRect, ok := tt.Find(i18n.T(i18n.KeyComposerPermissionWorkspace))
		if !ok {
			t.Fatal("permission picker row missing")
		}
		if px := countColorPixels(tt.Image(), rowRect, accentFG, 45); px == 0 {
			t.Fatalf("highlighted permission picker row painted 0 pixels near AccentForeground %v in rect %+v", accentFG, rowRect)
		}
	})

	t.Run("preset_picker_highlighted_row", func(t *testing.T) {
		options := []presetChoice{
			{ID: "a", Label: "Alpha", Description: "First option detail"},
			{ID: "b", Label: "Beta", Description: "Second option detail"},
		}
		tt := ui.NewTester(func(c *ui.Context) {
			ui.Column(c).Fill().Background(ui.RGB(255, 255, 255)).Padding(24, 24, 24, 24).Children(func() {
				presetSelect(c, "Alpha", options, func(string) {}, presetOptions{
					Text:     design.For(c).Foreground,
					FontSize: design.TextChip.Size,
				})
			})
		}, 600, 360)
		now := time.Unix(1000, 0)
		tt.SetTime(now)
		tt.Frame()
		if err := tt.Click("Alpha"); err != nil {
			t.Fatal(err)
		}
		tt.SetTime(now.Add(300 * time.Millisecond))
		tt.Key(0, ui.KeyDown)
		tt.SetTime(now.Add(600 * time.Millisecond))
		tt.Frame()
		descRect, ok := tt.Find("Second option detail")
		if !ok {
			t.Fatal("preset picker description missing")
		}
		if px := countColorPixels(tt.Image(), descRect, accentFG, 45); px == 0 {
			t.Fatalf("highlighted preset picker description painted 0 pixels near AccentForeground %v in rect %+v", accentFG, descRect)
		}
	})

	t.Run("context_meter_hovered_trigger", func(t *testing.T) {
		snap := session.ViewState{
			SelectedID:       "s1",
			ContextOccupancy: &session.ContextOccupancy{UsedTokens: 400, ContextWindow: 1000, Percent: 40},
		}
		tt := ui.NewTester(func(c *ui.Context) {
			ui.Column(c).Fill().Background(ui.RGB(255, 255, 255)).Padding(40, 40, 40, 40).Children(func() {
				paintContextMeter(c, snap, 28)
			})
		}, 400, 200)
		tt.Frame()
		triggerRect, ok := tt.Find(composerText("上下文占用", "Context occupancy"))
		if !ok {
			t.Fatal("context meter trigger missing")
		}
		tt.Move(triggerRect.X+triggerRect.W/2, triggerRect.Y+triggerRect.H/2)
		tt.Frame()
		if px := countColorPixels(tt.Image(), triggerRect, accentFG, 45); px == 0 {
			t.Fatalf("hovered context meter painted 0 pixels near AccentForeground %v in rect %+v", accentFG, triggerRect)
		}
	})
}

func TestChildEditorInheritsThemeCodexRadiusAndGlassSurface(t *testing.T) {
	old := theme.CurrentPreferences()
	t.Cleanup(func() {
		theme.SetPreferences(old)
		chrome.ConfigureBackdrop("", wallpapers.Defaults())
		design.SetGlass(false, nil)
	})

	p := theme.Defaults()
	p.Light = "codex"
	p.Dark = "codex"
	theme.SetPreferences(p)

	var gotRadius float32
	tt := ui.NewTester(func(c *ui.Context) {
		gotRadius = composerCardRadius(c, theme.IDSystem, false)
	}, 400, 200)
	tt.Frame()
	wantCodex := theme.LayoutForSkin(theme.SkinCodex).ComposerRadius
	if gotRadius != wantCodex {
		t.Fatalf("Codex composerCardRadius = %v, want %v", gotRadius, wantCodex)
	}

	// Verify ChildEditor renders with glass/backdrop surface when enabled.
	d := NewDraftState("child prompt")
	chrome.ConfigureBackdrop("builtin-ambient", wallpapers.Defaults())
	design.SetGlass(true, func(_ design.Scheme, p *design.Palette) {
		p.Card = ui.RGBA(252, 253, 255, 0.45)
	})
	glassTT := ui.NewTester(func(c *ui.Context) {
		ui.Column(c).Fill().Padding(40, 20, 20, 20).Background(ui.RGB(220, 40, 40)).Children(func() {
			ChildEditor(c, ChildEditorModel{
				ThemeID:    theme.IDSystem,
				SystemDark: false,
				Draft:      d,
			})
		})
	}, 520, 240)
	glassTT.Frame()
	glassPx := glassTT.Image().RGBAAt(120, 54)

	chrome.ConfigureBackdrop("", wallpapers.Defaults())
	design.SetGlass(false, nil)
	solidTT := ui.NewTester(func(c *ui.Context) {
		ui.Column(c).Fill().Padding(40, 20, 20, 20).Background(ui.RGB(220, 40, 40)).Children(func() {
			ChildEditor(c, ChildEditorModel{
				ThemeID:    theme.IDSystem,
				SystemDark: false,
				Draft:      d,
			})
		})
	}, 520, 240)
	solidTT.Frame()
	solidPx := solidTT.Image().RGBAAt(120, 54)

	if glassPx == solidPx {
		t.Fatalf("ChildEditor did not change surface fill under glass/backdrop mode: glass=%+v solid=%+v", glassPx, solidPx)
	}
}
