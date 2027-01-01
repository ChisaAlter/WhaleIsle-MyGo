package sidebar

import (
	"testing"

	"github.com/egoist/mygo/ui"
	"whaleisle/internal/product"
	"whaleisle/internal/store/session"
	"whaleisle/internal/ui/i18n"
	"whaleisle/internal/ui/theme"
)

func TestSkinSidebarConditionalAssistantAndEmptyArchive(t *testing.T) {
	i18n.SetLocale("en")
	t.Cleanup(func() { i18n.SetLocale(i18n.DefaultLocale) })
	for _, collapsed := range []bool{false, true} {
		for _, enabled := range []bool{false, true} {
			m := Model{Collapsed: collapsed, OnCreate: func() {}, OnToggle: func() {}, Snapshot: session.ViewState{WorkspaceReady: true}}
			if enabled {
				m.OnOpenAssistant = func() {}
			}
			tt := ui.NewTester(func(c *ui.Context) { ui.Column(c).Fill().Children(func() { View(c, m) }) }, 280, 700)
			_, present := tt.Find(i18n.T(i18n.KeySidebarAssistant))
			if present != enabled {
				t.Fatalf("collapsed%v enabled%v row%v", collapsed, enabled, present)
			}
			if !collapsed {
				name := i18n.T(i18n.KeySidebarArchivedSection)
				if _, ok := tt.Find(name); !ok {
					t.Fatalf("empty default archive disclosure missing texts%q", tt.Texts())
				}
				if err := tt.Click(name); err != nil {
					t.Fatal(err)
				}
				if !tt.HasText("No archived sessions") {
					t.Fatal("empty archive expansion has no explanation")
				}
			}
		}
	}
}

func TestSkinSidebarMetricsKeepDefaultPreferenceScale(t *testing.T) {
	old := theme.CurrentPreferences()
	t.Cleanup(func() { theme.SetPreferences(old) })
	p := theme.Defaults()
	p.Interface.Size = 20
	theme.SetPreferences(p)
	if l := theme.ResolvedSkinLayout(theme.IDSystem, false); l.SidebarFont != 17.5 || l.NewHeight != 47.5 || l.BrandHeight != 75 || l.NavHeight != 45 {
		t.Fatalf("default skin sidebar user scale lost: %+v", l)
	}
	p.Light = "codex"
	theme.SetPreferences(p)
	if l := theme.ResolvedSkinLayout(theme.IDSystem, false); l.SidebarFont != 16.25 || l.NewHeight != 40 || l.BrandHeight != 55 || l.NavHeight != 40 {
		t.Fatalf("codex skin sidebar user scale lost: %+v", l)
	}
	p.Light = "claude"
	theme.SetPreferences(p)
	if l := theme.ResolvedSkinLayout(theme.IDSystem, false); l.SidebarFont != 16.25 || l.NewHeight != 47.5 || l.BrandHeight != 75 || l.NavHeight != 45 {
		t.Fatalf("claude skin sidebar user scale lost: %+v", l)
	}
}

func TestSkinSidebarLargeFontNoOverlapOrClipping(t *testing.T) {
	oldPrefs := theme.CurrentPreferences()
	oldLocale := i18n.Locale()
	t.Cleanup(func() {
		theme.SetPreferences(oldPrefs)
		i18n.SetLocale(oldLocale)
	})
	i18n.SetLocale("en")

	families := []string{"deepseek", "codex", "claude"}
	sizes := []float32{16, 20, 24, 32, 48}

	for _, family := range families {
		for _, ifaceSize := range sizes {
			p := theme.Defaults()
			p.Light = family
			p.Dark = family
			p.Interface.Size = ifaceSize
			theme.SetPreferences(p)

			skinLayout := theme.ResolvedSkinLayout(theme.IDSystem, false)
			navLineHeight := fs(22)
			navPadV := float32(14)
			if skinLayout.Active() {
				navLineHeight = fs(20)
			}
			if skinLayout.Skin == theme.SkinCodex {
				navPadV = 12
			}
			if navLineHeight < skinLayout.SidebarFont {
				t.Fatalf("family=%s size=%g: nav lineHeight=%g < SidebarFont=%g", family, ifaceSize, navLineHeight, skinLayout.SidebarFont)
			}

			query := ""
			m := Model{
				OnCreate:        func() {},
				OnToggle:        func() {},
				OnOpenMarket:    func() {},
				OnOpenSchedule:  func() {},
				OnOpenAssistant: func() {},
				SearchQuery:     &query,
				Snapshot:        session.ViewState{WorkspaceReady: true},
			}
			tt := ui.NewTester(func(c *ui.Context) {
				ui.Column(c).Fill().Children(func() { View(c, m) })
			}, 280, 1200)

			brandRect, ok := tt.Find(product.Name)
			if !ok || brandRect.H <= 0 {
				t.Fatalf("family=%s size=%g: brand missing or collapsed: %+v", family, ifaceSize, brandRect)
			}

			newLabel := i18n.T(i18n.KeySidebarNewSessionFallback)
			newRects := tt.FindAll(newLabel)
			if len(newRects) < 2 {
				t.Fatalf("family=%s size=%g: expected new-session button and label rects, got %d (%+v)", family, ifaceSize, len(newRects), newRects)
			}
			newBtnRect, newTextRect := newRects[0], newRects[1]
			if newBtnRect.H < skinLayout.NewHeight-0.5 {
				t.Fatalf("family=%s size=%g: new-session button height=%g < NewHeight=%g", family, ifaceSize, newBtnRect.H, skinLayout.NewHeight)
			}
			if newTextRect.Y < newBtnRect.Y-0.5 || newTextRect.Y+newTextRect.H > newBtnRect.Y+newBtnRect.H+0.5 {
				t.Fatalf("family=%s size=%g: new-session label %+v overflows button %+v", family, ifaceSize, newTextRect, newBtnRect)
			}
			if brandRect.Y+brandRect.H > newBtnRect.Y+0.5 {
				t.Fatalf("family=%s size=%g: brand %+v overlaps new-session button %+v", family, ifaceSize, brandRect, newBtnRect)
			}

			panelRows := sidebarPanelRows(m)
			if len(panelRows) < 2 {
				t.Fatalf("family=%s size=%g: expected at least 2 nav rows, got %d", family, ifaceSize, len(panelRows))
			}
			var prevNavRect ui.Rect
			for i, pr := range panelRows {
				r, ok := tt.Find(pr.label)
				if !ok || r.H <= 0 || r.W <= 0 {
					t.Fatalf("family=%s size=%g: nav %q missing or zero rect: %+v", family, ifaceSize, pr.label, r)
				}
				if r.H > navLineHeight+1.0 {
					t.Fatalf("family=%s size=%g: nav %q wrapped or exceeded single line height: got H=%g want <= %g", family, ifaceSize, pr.label, r.H, navLineHeight+1.0)
				}
				if r.H > skinLayout.NavHeight-navPadV+0.5 {
					t.Fatalf("family=%s size=%g: nav %q H=%g overflows inner nav height %g", family, ifaceSize, pr.label, r.H, skinLayout.NavHeight-navPadV)
				}
				if i == 0 {
					if newBtnRect.Y+newBtnRect.H > r.Y+0.5 {
						t.Fatalf("family=%s size=%g: new-session button %+v overlaps first nav %q %+v", family, ifaceSize, newBtnRect, pr.label, r)
					}
				} else {
					if prevNavRect.Y+prevNavRect.H > r.Y+0.5 {
						t.Fatalf("family=%s size=%g: nav %q %+v overlaps previous nav %+v", family, ifaceSize, pr.label, r, prevNavRect)
					}
					if r.Y-prevNavRect.Y < skinLayout.NavHeight-0.5 {
						t.Fatalf("family=%s size=%g: nav %q step=%g < NavHeight=%g", family, ifaceSize, pr.label, r.Y-prevNavRect.Y, skinLayout.NavHeight)
					}
				}
				prevNavRect = r
			}

			wsLabel := i18n.T(i18n.KeySidebarWorkspaceSection)
			wsRect, ok := tt.Find(wsLabel)
			if !ok || wsRect.H <= 0 {
				t.Fatalf("family=%s size=%g: workspace heading %q missing: %+v", family, ifaceSize, wsLabel, wsRect)
			}
			if prevNavRect.Y+prevNavRect.H > wsRect.Y+0.5 {
				t.Fatalf("family=%s size=%g: last nav %+v overlaps workspace heading %+v", family, ifaceSize, prevNavRect, wsRect)
			}
			wantWSHeight := max(float32(36), fs(36))
			if wsRect.H > wantWSHeight+0.5 {
				t.Fatalf("family=%s size=%g: workspace heading text H=%g exceeds container height %g", family, ifaceSize, wsRect.H, wantWSHeight)
			}
		}
	}
}
