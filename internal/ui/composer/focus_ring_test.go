package composer

import (
	"fmt"
	"image"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"whaleisle/internal/store/session"
	"whaleisle/internal/ui/design"
)

func TestComposerCardBorderUnchangedOnFocus(t *testing.T) {
	t.Cleanup(func() { design.SetGlass(false, nil) })
	for _, tc := range []struct {
		name   string
		scheme design.Scheme
		accent ui.Color
	}{
		{"light-deepseek", design.Light, ui.RGB(65, 118, 230)},
		{"dark-deepseek", design.Dark, ui.RGB(122, 170, 255)},
		{"dark-neutral-gray", design.Dark, ui.Hex("#52525b")},
		{"light-neutral-gray", design.Light, ui.Hex("#52525b")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tok := design.Resolve(tc.scheme, tc.accent, ui.Color{})
			if got := composerCardBorder(&tok); got != tok.Input {
				t.Fatalf("composerCardBorder=%v want t.Input=%v", got, tok.Input)
			}
		})
	}

	assertCardEdgePixelsInvariant := func(t *testing.T, label string, render func(*ui.Context)) {
		t.Helper()
		tt := ui.NewTester(render, 560, 420)
		tt.Frame()
		if err := tt.Click("Outside focus target"); err != nil {
			t.Fatalf("focus outside control: %v", err)
		}
		if tt.Focused(composerText("输入草稿", "Composer draft")) {
			t.Fatal("Composer draft unexpectedly focused after clicking outside control")
		}
		card, ok := tt.Find(label)
		if !ok {
			t.Fatalf("card %q not found", label)
		}
		unfocused := copyRGBA(tt.Image())
		if err := tt.Click(composerText("输入草稿", "Composer draft")); err != nil {
			t.Fatalf("focus composer draft: %v", err)
		}
		if !tt.Focused(composerText("输入草稿", "Composer draft")) {
			t.Fatal("Composer draft did not gain focus")
		}
		focused := copyRGBA(tt.Image())

		cx := int(card.X + card.W/2)
		cy := int(card.Y + card.H/2)
		topY := int(card.Y)
		bottomY := int(card.Y+card.H) - 1
		leftX := int(card.X)
		rightX := int(card.X+card.W) - 1

		for dx := -10; dx <= 10; dx++ {
			for _, y := range []int{topY, topY + 1, bottomY - 1, bottomY} {
				if a, b := unfocused.RGBAAt(cx+dx, y), focused.RGBAAt(cx+dx, y); a != b {
					t.Fatalf("%s horizontal border pixel (%d,%d) changed on focus: unfocused=%+v focused=%+v (card=%+v)", label, cx+dx, y, a, b, card)
				}
			}
		}
		for dy := -10; dy <= 10; dy++ {
			for _, x := range []int{leftX, leftX + 1, rightX - 1, rightX} {
				if a, b := unfocused.RGBAAt(x, cy+dy), focused.RGBAAt(x, cy+dy); a != b {
					t.Fatalf("%s vertical border pixel (%d,%d) changed on focus: unfocused=%+v focused=%+v (card=%+v)", label, x, cy+dy, a, b, card)
				}
			}
		}
	}

	paintOutsideTarget := func(c *ui.Context) {
		ui.Box(c).Label("Outside focus target").Size(120, 24).Focusable().FocusRing(false).Cursor(ui.CursorPointer)
	}

	for _, dark := range []bool{false, true} {
		for _, glass := range []bool{false, true} {
			name := fmt.Sprintf("dark=%v/glass=%v", dark, glass)
			t.Run("Composer/"+name, func(t *testing.T) {
				design.SetGlass(glass, func(_ design.Scheme, p *design.Palette) {
					p.Card = p.Card.Alpha(0.80)
					p.Popover = p.Popover.Alpha(0.70)
				})
				d := NewDraftState("")
				assertCardEdgePixelsInvariant(t, composerText("输入卡片", "Composer card"), func(c *ui.Context) {
					if dark {
						c.SetTheme(ui.DarkTheme())
					} else {
						c.SetTheme(ui.LightTheme())
					}
					ui.Column(c).Fill().Background(design.For(c).Background).Padding(24).Gap(84).Children(func() {
						paintOutsideTarget(c)
						View(c, Model{
							State:              d,
							Draft:              &d.Text,
							TextInput:          d.Client,
							UseTextInputClient: true,
							SystemDark:         dark,
							Snapshot:           session.ViewState{SelectedID: "s", ClientReady: true},
						})
					})
				})
			})
			t.Run("ChildEditor/"+name, func(t *testing.T) {
				design.SetGlass(glass, func(_ design.Scheme, p *design.Palette) {
					p.Card = p.Card.Alpha(0.80)
					p.Popover = p.Popover.Alpha(0.70)
				})
				d := NewDraftState("")
				assertCardEdgePixelsInvariant(t, "Child card", func(c *ui.Context) {
					if dark {
						c.SetTheme(ui.DarkTheme())
					} else {
						c.SetTheme(ui.LightTheme())
					}
					ui.Column(c).Fill().Background(design.For(c).Background).Padding(24).Gap(84).Children(func() {
						paintOutsideTarget(c)
						ui.Column(c).Label("Child card").FillWidth().Children(func() {
							ChildEditor(c, ChildEditorModel{
								Draft:      d,
								SystemDark: dark,
								OnSend:     func(string) {},
							})
						})
					})
				})
			})
		}
	}
}

func copyRGBA(src *image.RGBA) *image.RGBA {
	dst := image.NewRGBA(src.Bounds())
	copy(dst.Pix, src.Pix)
	return dst
}

func TestComposerFocusZeroShift(t *testing.T) {
	for _, dark := range []bool{false, true} {
		d := NewDraftState("")
		tt := ui.NewTester(func(c *ui.Context) {
			if dark {
				c.SetTheme(ui.DarkTheme())
			} else {
				c.SetTheme(ui.LightTheme())
			}
			ui.Column(c).Fill().Background(design.For(c).Background).Padding(24).Children(func() {
				View(c, Model{
					State:      d,
					Draft:      &d.Text,
					SystemDark: dark,
				})
			})
		}, 520, 220)
		if dark {
			tt.SetDark(true)
		}
		tt.Frame()
		tt.Frame()
		ui.AssertHoverFocusZeroShift(t, tt)
	}
}

func TestComposerSharedChipAndMenuRowKeyboardFocusRing(t *testing.T) {
	t.Run("chip outer focus ring", func(t *testing.T) {
		tt := ui.NewTester(func(c *ui.Context) {
			c.SetTheme(ui.LightTheme())
			ui.Box(c).Fill().Background(design.For(c).Background).Padding(20).AlignItems(ui.Start).Children(func() {
				tr := chip(c, false, design.For(c).MutedForeground).Label("Model picker")
				tr.Children(func() {
					ui.Text(c, "DeepSeek").FontSize(design.TextXS.Size).TextColor(design.For(c).Foreground)
				})
			})
		}, 240, 80)
		tt.Frame()
		bounds, ok := tt.Find("Model picker")
		if !ok {
			t.Fatal("Model picker chip not found")
		}
		before := copyRGBA(tt.Image())
		tt.Key(0, ui.KeyTab)
		tt.SetTime(time.Now().Add(time.Second))
		tt.Frame()
		sampleX := int(bounds.X) - 1
		sampleY := int(bounds.Y + bounds.H/2)
		if before.RGBAAt(sampleX, sampleY) == tt.Image().RGBAAt(sampleX, sampleY) {
			t.Fatalf("Tab focus drew no outer ring on chip at (%d,%d)", sampleX, sampleY)
		}
	})

	t.Run("menuRow inset focus ring unclipped", func(t *testing.T) {
		tt := ui.NewTester(func(c *ui.Context) {
			c.SetTheme(ui.LightTheme())
			ui.Box(c).Fill().Background(design.For(c).Background).Children(func() {
				ui.Column(c).FillWidth().Clip().Children(func() {
					row := menuRow(c).Label("Option one")
					row.Children(func() {
						ui.Text(c, "Option one").FontSize(design.TextChip.Size).TextColor(design.For(c).PopoverForeground)
					})
				})
			})
		}, 240, 80)
		tt.Frame()
		bounds, ok := tt.Find("Option one")
		if !ok {
			t.Fatal("Option one menuRow not found")
		}
		before := copyRGBA(tt.Image())
		tt.Key(0, ui.KeyTab)
		tt.SetTime(time.Now().Add(time.Second))
		tt.Frame()
		sampleX := int(bounds.X) + 1
		sampleY := int(bounds.Y + bounds.H/2)
		if before.RGBAAt(sampleX, sampleY) == tt.Image().RGBAAt(sampleX, sampleY) {
			t.Fatalf("Tab focus drew no inset ring on menuRow at (%d,%d)", sampleX, sampleY)
		}
	})
}
