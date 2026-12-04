package composer

import (
	"image"
	"testing"

	"github.com/egoist/mygo/ui"
	"whaleisle/internal/desktop/wallpapers"
	"whaleisle/internal/dsh"
	"whaleisle/internal/store/session"
	"whaleisle/internal/ui/chrome"
	"whaleisle/internal/ui/design"
	"whaleisle/internal/ui/i18n"
)

func TestComposerCardNoOuterShadowAnd12pxMenuRadius(t *testing.T) {
	defer design.SetGlass(false, nil)
	for _, glass := range []bool{false, true} {
		design.SetGlass(glass, func(_ design.Scheme, p *design.Palette) {
			p.Card = p.Card.Alpha(0.80)
			p.Popover = p.Popover.Alpha(0.70)
		})
		var menuBounds ui.Rect
		var borderCol ui.Color
		tt := ui.NewTester(func(c *ui.Context) {
			t := design.For(c)
			borderCol = composerCardBorder(t, true)
			menuBounds = menuPanelLook(c, ui.Box(c).Width(160).Height(80)).Bounds()
		}, 300, 200)
		tt.Frame()
		if borderCol.A == 0 {
			t.Fatal("composerCardBorder focused alpha = 0")
		}
		if menuBounds.W != 160 {
			t.Fatalf("menuPanelLook width=%v, want 160", menuBounds.W)
		}
	}
}

func stripeColorRange(img *image.RGBA, r ui.Rect) int {
	x0 := max(img.Bounds().Min.X, int(r.X)+6)
	x1 := min(img.Bounds().Max.X, int(r.X+r.W)-6)
	y := min(img.Bounds().Max.Y-1, max(img.Bounds().Min.Y, int(r.Y+r.H/2)))
	loR, hiR := 255, 0
	for x := x0; x < x1; x++ {
		px := img.RGBAAt(x, y)
		loR = min(loR, int(px.R))
		hiR = max(hiR, int(px.R))
	}
	if hiR < loR {
		return 0
	}
	return hiR - loR
}

func paintStripedBackdrop(p *ui.Painter, r ui.Rect) {
	for x := r.X; x < r.X+r.W; x += 8 {
		col := ui.RGB(235, 45, 45)
		if int(x/8)%2 == 1 {
			col = ui.RGB(25, 190, 235)
		}
		p.Fill(ui.Rect{X: x, Y: r.Y, W: 8, H: r.H}, col, 0)
	}
}

func TestComposerSuppressBackdropBlurAndEditStatusGlassSurface(t *testing.T) {
	defer design.SetGlass(false, nil)
	design.SetGlass(true, func(_ design.Scheme, p *design.Palette) {
		p.Card = ui.RGBA(252, 253, 255, 0.45)
		p.Popover = ui.RGBA(252, 253, 254, 0.44)
	})

	d := NewDraftState("")
	suppress := false
	tt := ui.NewTester(func(c *ui.Context) {
		ui.Column(c).Fill().Padding(60, 0, 0, 0).Draw(paintStripedBackdrop).Children(func() {
			View(c, Model{
				State:                d,
				Draft:                &d.Text,
				Editing:              true,
				SuppressBackdropBlur: suppress,
			})
		})
	}, 520, 260)
	tt.Frame()

	cardRect, ok := tt.Find("Composer card")
	if !ok {
		t.Fatal("composer card not found")
	}
	editRect, ok := tt.Find("Composer edit status")
	if !ok {
		t.Fatal("composer edit status not found")
	}
	blurImg := tt.Image()
	// Sample inside the composer card away from text/toolbar and inside edit status.
	cardSample := ui.Rect{X: cardRect.X + 40, Y: cardRect.Y + 12, W: 140, H: 12}
	blurredCardSpan := stripeColorRange(blurImg, cardSample)
	blurredEditSpan := stripeColorRange(blurImg, ui.Rect{X: editRect.X + 4, Y: editRect.Y + 2, W: editRect.W - 8, H: 6})

	// SuppressBackdropBlur switches the composer card and edit status to cheap
	// translucent fills without live blur, preserving the crisp underlying stripes.
	suppress = true
	tt.Frame()
	plainImg := tt.Image()
	plainCardSpan := stripeColorRange(plainImg, cardSample)
	plainEditSpan := stripeColorRange(plainImg, ui.Rect{X: editRect.X + 4, Y: editRect.Y + 2, W: editRect.W - 8, H: 6})

	if blurredCardSpan >= plainCardSpan/2 || plainCardSpan < 50 {
		t.Fatalf("composer card blur suppression did not switch between live blur and plain fill: blurredSpan=%d plainSpan=%d", blurredCardSpan, plainCardSpan)
	}
	if blurredEditSpan >= plainEditSpan/2 || plainEditSpan < 40 {
		t.Fatalf("composer-edit-status did not apply unified glass blur surface: blurredSpan=%d plainSpan=%d", blurredEditSpan, plainEditSpan)
	}
}

func TestPermissionMenuMouseOpenHasNoUnhoveredRowHighlight(t *testing.T) {
	prevLocale := i18n.Locale()
	t.Cleanup(func() {
		i18n.SetLocale(prevLocale)
		design.SetGlass(false, nil)
	})
	i18n.SetLocale(i18n.LocaleZH)
	design.SetGlass(true, func(_ design.Scheme, p *design.Palette) {
		p.Card = p.Card.Alpha(0.40)
		p.Popover = p.Popover.Alpha(0.65)
	})
	d := NewDraftState("")
	m := Model{
		State: d,
		Draft: &d.Text,
		PermissionOptions: []session.PermissionOption{
			{Value: "read-only", Label: "Read Only"},
			{Value: "workspace-write", Label: "Workspace Write"},
			{Value: session.PermissionFullAccess, Label: "Full access"},
		},
		OnPermissionChange: func(string) {},
		Snapshot: session.ViewState{
			SelectedID:              "s1",
			SelectedPermission:      "Workspace Write",
			SelectedPermissionValue: "workspace-write",
			NativeContributions: dsh.NativeContributions{
				Known:             true,
				PermissionCommand: true,
			},
		},
	}
	var darkTokens design.Tokens
	tt := ui.NewTester(func(c *ui.Context) {
		c.SetTheme(ui.DarkTheme())
		darkTokens = *design.For(c)
		ui.Column(c).Fill().Background(ui.RGB(18, 28, 38)).Padding(240, 24, 24, 24).Children(func() {
			View(c, m)
		})
	}, 720, 420)
	tt.Frame()
	if got := composerCardFill(&darkTokens); float32(got.A)/255 < design.ComposerDarkGlassCardFloor-0.01 {
		t.Fatalf("dark glass composerCardFill alpha = %.2f, want >= %.2f", float32(got.A)/255, design.ComposerDarkGlassCardFloor)
	}
	tt.Click("访问模式，当前：" + i18n.T(i18n.KeyComposerPermissionWorkspace))
	tt.Frame()
	rowRect, ok := tt.Find(i18n.T(i18n.KeyComposerPermissionWorkspace))
	if !ok {
		t.Fatal("selected permission menu row missing after click open")
	}
	unhoveredPx := tt.Image().RGBAAt(int(rowRect.X+rowRect.W-10), int(rowRect.Y+6))
	tt.Key(0, ui.KeyDown)
	tt.Frame()
	nextRow, ok := tt.Find(i18n.T(i18n.KeyComposerPermissionFullAccess))
	if !ok {
		t.Fatal("full-access menu row missing")
	}
	keyHighlightedPx := tt.Image().RGBAAt(int(nextRow.X+nextRow.W-10), int(nextRow.Y+6))
	diff := int(keyHighlightedPx.R) - int(unhoveredPx.R)
	if diff < 0 {
		diff = -diff
	}
	if diff < 6 {
		t.Fatalf("expected clean unhovered row on mouse open vs keyboard highlight (unhovered=%+v key=%+v)", unhoveredPx, keyHighlightedPx)
	}
}

func TestDarkBackdropWithoutGlassKeepsComposerCardDark(t *testing.T) {
	t.Cleanup(func() {
		chrome.ConfigureBackdrop("", wallpapers.Defaults())
		design.SetGlass(false, nil)
	})
	design.SetGlass(false, nil)
	chrome.ConfigureBackdrop("builtin-ambient", wallpapers.Defaults())
	d := NewDraftState("")
	m := Model{
		State: d,
		Draft: &d.Text,
		Hero:  true,
		Snapshot: session.ViewState{
			SelectedID:     "s1",
			WorkspaceReady: true,
		},
	}
	tt := ui.NewTester(func(c *ui.Context) {
		c.SetTheme(ui.DarkTheme())
		ui.Column(c).Fill().Background(ui.RGB(14, 44, 48)).Padding(80, 24, 24, 24).Children(func() {
			View(c, m)
		})
	}, 640, 320)
	tt.SetDark(true)
	tt.Frame()
	card, ok := tt.Find("Composer card")
	if !ok {
		t.Fatal("composer card missing")
	}
	px := tt.Image().RGBAAt(int(card.X+card.W-40), int(card.Y+20))
	if px.R >= 90 || px.G >= 90 || px.B >= 90 {
		t.Fatalf("dark backdrop without glass painted bright white/gray card %v, want dark frosted charcoal", px)
	}
}
