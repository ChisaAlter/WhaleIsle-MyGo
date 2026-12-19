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
				paintPermissionPicker(c, &m, design.For(c).MutedForeground)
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
				paintContextMeter(c, &snap, 28)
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

	t.Run("grouped_model_picker_hovered_trigger_and_highlighted_rows", func(t *testing.T) {
		labels := []string{
			"deepseek-chat",
			"deepseek-reasoner",
			"claude-sonnet",
			"gpt-5",
			"gemini-pro",
		}
		choices := make([]session.ModelCatalogChoice, 0, len(labels))
		for _, lbl := range labels {
			choices = append(choices, session.ModelCatalogChoice{
				Label:        lbl,
				Name:         lbl,
				Provider:     "deepseek-official",
				ProviderName: "DeepSeek",
			})
		}
		d := NewDraftState("")
		m := Model{
			State:         d,
			Draft:         &d.Text,
			OnModelChange: func(string) {},
			Snapshot: session.ViewState{
				SelectedID:          "s1",
				SelectedModel:       "deepseek-chat",
				SelectedModelEffort: "high",
				ModelLabels:         labels,
				ModelCatalogChoices: choices,
				ModelEffortLabels:   []string{"low", "high"},
				NativeContributions: dsh.NativeContributions{
					Known:        true,
					ModelCommand: true,
				},
			},
		}
		tt := ui.NewTester(func(c *ui.Context) {
			ui.Column(c).Fill().Background(ui.RGB(255, 255, 255)).Padding(260, 24, 24, 24).Children(func() {
				paintGroupedModelCatalog(c, &m, 28)
			})
		}, 640, 420)
		now := time.Unix(1000, 0)
		tt.SetTime(now)
		tt.Frame()
		triggerRect, ok := tt.Find("Model catalog")
		if !ok {
			t.Fatal("grouped model catalog trigger missing")
		}
		tt.Move(triggerRect.X+triggerRect.W/2, triggerRect.Y+triggerRect.H/2)
		tt.SetTime(now.Add(300 * time.Millisecond))
		tt.Frame()
		if px := countColorPixels(tt.Image(), triggerRect, accentFG, 45); px == 0 {
			t.Fatalf("hovered grouped model trigger painted 0 pixels near AccentForeground %v in rect %+v", accentFG, triggerRect)
		}

		// Open menu and hover root model row.
		if err := tt.Click("Model catalog"); err != nil {
			t.Fatal(err)
		}
		tt.SetTime(now.Add(600 * time.Millisecond))
		tt.Frame()
		modelRowLabel := i18n.T(i18n.KeyComposerModelMenuModel) + "  " + m.Snapshot.SelectedModel + "  ›"
		rootModelRect, ok := tt.Find(modelRowLabel)
		if !ok {
			t.Fatalf("root model row %q missing", modelRowLabel)
		}
		tt.Move(rootModelRect.X+rootModelRect.W/2, rootModelRect.Y+rootModelRect.H/2)
		tt.SetTime(now.Add(900 * time.Millisecond))
		tt.Frame()
		if px := countColorPixels(tt.Image(), rootModelRect, accentFG, 45); px == 0 {
			t.Fatalf("hovered root model row painted 0 pixels near AccentForeground %v in rect %+v", accentFG, rootModelRect)
		}

		// Navigate into model list (>4 models uses state.Active highlighting).
		tt.Move(0, 0)
		tt.Key(0, ui.KeyRight)
		tt.SetTime(now.Add(1200 * time.Millisecond))
		tt.Frame()
		activeRowRect, ok := tt.Find("Choose model deepseek-chat")
		if !ok {
			t.Fatal("active model option row missing")
		}
		if px := countColorPixels(tt.Image(), activeRowRect, accentFG, 45); px == 0 {
			t.Fatalf("active grouped model option row (>4) painted 0 pixels near AccentForeground %v in rect %+v", accentFG, activeRowRect)
		}

		// Also verify <=4 models branch on hover.
		smallM := m
		smallM.Snapshot.ModelLabels = labels[:2]
		smallM.Snapshot.ModelCatalogChoices = choices[:2]
		smallTT := ui.NewTester(func(c *ui.Context) {
			ui.Column(c).Fill().Background(ui.RGB(255, 255, 255)).Padding(260, 24, 24, 24).Children(func() {
				paintGroupedModelCatalog(c, &smallM, 28)
			})
		}, 640, 420)
		smallTT.SetTime(now)
		smallTT.Frame()
		if err := smallTT.Click("Model catalog"); err != nil {
			t.Fatal(err)
		}
		smallTT.SetTime(now.Add(300 * time.Millisecond))
		if err := smallTT.Click(modelRowLabel); err != nil {
			t.Fatal(err)
		}
		smallTT.SetTime(now.Add(600 * time.Millisecond))
		smallTT.Frame()
		optRect, ok := smallTT.Find("Choose model deepseek-reasoner")
		if !ok {
			t.Fatal("small grouped model option row missing")
		}
		smallTT.Move(optRect.X+optRect.W/2, optRect.Y+optRect.H/2)
		smallTT.SetTime(now.Add(900 * time.Millisecond))
		smallTT.Frame()
		if px := countColorPixels(smallTT.Image(), optRect, accentFG, 45); px == 0 {
			t.Fatalf("hovered grouped model option row (<=4) painted 0 pixels near AccentForeground %v in rect %+v", accentFG, optRect)
		}
	})

	t.Run("flat_model_seat_hovered_trigger", func(t *testing.T) {
		m := Model{
			Snapshot: session.ViewState{
				SelectedID:          "s1",
				SelectedModel:       "deepseek-chat",
				SelectedModelEffort: "high",
				NativeContributions: dsh.NativeContributions{
					Known:        true,
					ModelCommand: true,
				},
			},
		}
		tt := ui.NewTester(func(c *ui.Context) {
			ui.Column(c).Fill().Background(ui.RGB(255, 255, 255)).Padding(40, 40, 40, 40).Children(func() {
				paintModelSeat(c, &m)
			})
		}, 480, 200)
		now := time.Unix(1000, 0)
		tt.SetTime(now)
		tt.Frame()
		triggerRect, ok := tt.Find("deepseek-chat")
		if !ok {
			t.Fatal("flat model seat trigger missing")
		}
		tt.Move(triggerRect.X+triggerRect.W/2, triggerRect.Y+triggerRect.H/2)
		tt.SetTime(now.Add(300 * time.Millisecond))
		tt.Frame()
		if px := countColorPixels(tt.Image(), triggerRect, accentFG, 45); px == 0 {
			t.Fatalf("hovered flat model seat trigger painted 0 pixels near AccentForeground %v in rect %+v", accentFG, triggerRect)
		}
	})

	t.Run("workspace_and_hero_preset_hovered_triggers", func(t *testing.T) {
		d := NewDraftState("")
		pick := "default"
		m := Model{
			Hero:                true,
			State:               d,
			Draft:               &d.Text,
			WorkspaceRoot:       "/tmp/my-project",
			OnPickHeroWorkspace: func() {},
			AgentPresetPick:     &pick,
			AgentPresetSelection: session.AgentPresetSelectionView{
				CanSelect: true,
			},
			AgentPresetOptions: []session.AgentPresetOption{
				{ID: "default", Label: "Default"},
				{ID: "creator", Label: "Creator"},
			},
			OnAgentPresetChange: func(string) {},
			SuggestList:         &ui.ListState{Selected: new(int)},
			Snapshot: session.ViewState{
				SelectedID: "s1",
			},
		}
		tt := ui.NewTester(func(c *ui.Context) {
			ui.Column(c).Fill().Background(ui.RGB(255, 255, 255)).Padding(24, 24, 24, 24).Children(func() {
				View(c, m)
			})
		}, 720, 360)
		now := time.Unix(1000, 0)
		tt.SetTime(now)
		tt.Frame()

		wsRect, ok := tt.Find("Composer workspace")
		if !ok {
			t.Fatal("workspace trigger chip missing")
		}
		tt.Move(wsRect.X+wsRect.W/2, wsRect.Y+wsRect.H/2)
		tt.SetTime(now.Add(300 * time.Millisecond))
		tt.Frame()
		if px := countColorPixels(tt.Image(), wsRect, accentFG, 45); px == 0 {
			t.Fatalf("hovered workspace trigger chip painted 0 pixels near AccentForeground %v in rect %+v", accentFG, wsRect)
		}

		presetRect, ok := tt.Find(presetDisplayName("default"))
		if !ok {
			t.Fatal("hero preset trigger chip missing")
		}
		tt.Move(presetRect.X+presetRect.W/2, presetRect.Y+presetRect.H/2)
		tt.SetTime(now.Add(600 * time.Millisecond))
		tt.Frame()
		if px := countColorPixels(tt.Image(), presetRect, accentFG, 45); px == 0 {
			t.Fatalf("hovered hero preset trigger chip painted 0 pixels near AccentForeground %v in rect %+v", accentFG, presetRect)
		}
	})

	t.Run("skills_popup_highlighted_subtitle", func(t *testing.T) {
		d := NewDraftState("")
		sel := 0
		m := Model{
			State:      d,
			Draft:      &d.Text,
			SkillsList: &ui.ListState{Selected: &sel},
		}
		items := []session.SkillOption{
			{Name: "deploy", Description: "Ship release artifacts", UserOnly: true},
			{Name: "lint", Description: "Run static checks"},
		}
		tt := ui.NewTester(func(c *ui.Context) {
			ui.Column(c).Fill().Background(ui.RGB(255, 255, 255)).Padding(24, 24, 24, 24).Children(func() {
				paintSkillsPopup(c, &m, items, "")
			})
		}, 560, 320)
		now := time.Unix(1000, 0)
		tt.SetTime(now)
		tt.Frame()
		tt.SetTime(now.Add(600 * time.Millisecond))
		tt.Frame()
		wantSub := i18n.T(i18n.KeyComposerSkillUserOnly) + " · Ship release artifacts"
		subRect, ok := tt.Find(wantSub)
		if !ok {
			t.Fatalf("skills popup subtitle %q missing", wantSub)
		}
		if px := countColorPixels(tt.Image(), subRect, accentFG, 45); px == 0 {
			t.Fatalf("highlighted skills popup subtitle painted 0 pixels near AccentForeground %v in rect %+v", accentFG, subRect)
		}
	})

	t.Run("suggest_popup_highlighted_subtitle", func(t *testing.T) {
		d := NewDraftState("/hel")
		sel := 0
		m := Model{
			State:       d,
			Draft:       &d.Text,
			SuggestList: &ui.ListState{Selected: &sel},
		}
		items := []suggestItem{
			{label: "/help", sub: "Show available commands", insert: "/help"},
			{label: "/clear", sub: "Clear history", insert: "/clear"},
		}
		tt := ui.NewTester(func(c *ui.Context) {
			ui.Column(c).Fill().Background(ui.RGB(255, 255, 255)).Padding(200, 24, 24, 24).Children(func() {
				card := ui.Box(c).FillWidth().Height(80)
				card.Children(func() {
					paintSuggestPopup(c, &m, card, items, SuggestSlash, TokenRange{Start: 0, End: 4})
				})
			})
		}, 560, 340)
		now := time.Unix(1000, 0)
		tt.SetTime(now)
		tt.Frame()
		tt.SetTime(now.Add(600 * time.Millisecond))
		tt.Frame()
		subRect, ok := tt.Find("Show available commands")
		if !ok {
			t.Fatal("suggest popup subtitle missing")
		}
		if px := countColorPixels(tt.Image(), subRect, accentFG, 45); px == 0 {
			t.Fatalf("highlighted suggest popup subtitle painted 0 pixels near AccentForeground %v in rect %+v", accentFG, subRect)
		}
	})

	t.Run("native_command_popup_highlighted_detail", func(t *testing.T) {
		d := NewDraftState("")
		snap := session.ViewState{
			SelectedID:         "s1",
			ClientReady:        true,
			SelectedPermission: "Auto review",
			NativeContributions: dsh.NativeContributions{
				Known:             true,
				PermissionCommand: true,
			},
		}
		d.PermissionCommand.Open = true
		d.PermissionCommand.popup = &nativeCommandPopup{
			name:    "permission",
			owner:   nativeCommandOwner(snap, "permission"),
			started: true,
			active:  0,
			rows: []NativeCommandOption{
				{
					ID:     session.PermissionAutoReview,
					Label:  "Auto review",
					Detail: "placeholder detail",
					Active: true,
				},
			},
		}
		m := Model{
			State:    d,
			Draft:    &d.Text,
			Snapshot: snap,
		}
		tt := ui.NewTester(func(c *ui.Context) {
			ui.Column(c).Fill().Background(ui.RGB(255, 255, 255)).Padding(200, 24, 24, 24).Children(func() {
				card := ui.Box(c).FillWidth().Height(80)
				card.Children(func() {
					paintNativeCommandPopup(c, &m, card)
				})
			})
		}, 600, 360)
		now := time.Unix(1000, 0)
		tt.SetTime(now)
		tt.Frame()
		tt.SetTime(now.Add(600 * time.Millisecond))
		tt.Frame()
		wantDetail := "Run without a sandbox after an experimental same-model review of every native tool call and PTC inner call."
		detailRect, ok := tt.Find(wantDetail)
		if !ok {
			t.Fatalf("native command popup detail %q missing", wantDetail)
		}
		if px := countColorPixels(tt.Image(), detailRect, accentFG, 45); px == 0 {
			t.Fatalf("highlighted native command popup detail painted 0 pixels near AccentForeground %v in rect %+v", accentFG, detailRect)
		}
	})

	t.Run("mention_chips_drag_over_and_inline_hover", func(t *testing.T) {
		d := NewDraftState("@alpha.go @beta.go")
		m := Model{
			State: d,
			Draft: &d.Text,
		}
		tt := ui.NewTester(func(c *ui.Context) {
			ui.Column(c).Fill().Background(ui.RGB(255, 255, 255)).Padding(24, 24, 24, 24).Children(func() {
				paintMentionChips(c, &m, ParseDraftMentions(d.Text), design.For(c).MutedForeground, design.For(c).Accent, true, nil, nil)
			})
		}, 500, 160)
		now := time.Unix(1000, 0)
		tt.SetTime(now)
		tt.Frame()
		firstRect, ok := tt.Find("file @alpha.go")
		if !ok {
			t.Fatal("first mention chip missing")
		}
		secondRect, ok := tt.Find("file @beta.go")
		if !ok {
			t.Fatal("second mention chip missing")
		}
		tt.Press(firstRect.X+firstRect.W/2, firstRect.Y+firstRect.H/2)
		tt.Move(secondRect.X+secondRect.W/2, secondRect.Y+secondRect.H/2)
		tt.SetTime(now.Add(300 * time.Millisecond))
		tt.Frame()
		if px := countColorPixels(tt.Image(), secondRect, accentFG, 45); px == 0 {
			t.Fatalf("drag-over mention chip painted 0 pixels near AccentForeground %v in rect %+v", accentFG, secondRect)
		}
		tt.Release(secondRect.X+secondRect.W/2, secondRect.Y+secondRect.H/2)

		// Inline mention chip hover inside Composer.
		inlineDraft := NewDraftState("Check @alpha.go now")
		inlineModel := Model{
			State:              inlineDraft,
			Draft:              &inlineDraft.Text,
			TextInput:          inlineDraft.Client,
			UseTextInputClient: true,
			SuggestList:        &ui.ListState{Selected: new(int)},
			Snapshot: session.ViewState{
				SelectedID: "s1",
			},
		}
		inlineTT := ui.NewTester(func(c *ui.Context) {
			ui.Column(c).Fill().Background(ui.RGB(255, 255, 255)).Padding(24, 24, 24, 24).Children(func() {
				View(c, inlineModel)
			})
		}, 640, 260)
		inlineTT.SetTime(now)
		inlineTT.Frame()
		chipRect, ok := inlineTT.Find("file @alpha.go")
		if !ok {
			t.Fatal("inline mention chip missing")
		}
		inlineTT.Move(chipRect.X+chipRect.W/2, chipRect.Y+chipRect.H/2)
		inlineTT.SetTime(now.Add(300 * time.Millisecond))
		inlineTT.Frame()
		if px := countColorPixels(inlineTT.Image(), chipRect, accentFG, 45); px == 0 {
			t.Fatalf("hovered inline mention chip painted 0 pixels near AccentForeground %v in rect %+v", accentFG, chipRect)
		}
		removeRect, ok := inlineTT.Find("Remove reference @alpha.go")
		if !ok {
			t.Fatal("inline mention chip remove button missing")
		}
		// "×" is a single thin diagonal glyph; under Windows DirectWrite
		// ClearType subpixel filtering and Direct2D gamma correction for
		// high-luminance text, peak per-channel coverage can stay below the
		// ~81% required by tol=45. tol=135 still rejects MutedForeground
		// (100,100,100) blended over Accent (20,40,180), whose R/G channels
		// remain >=140 away from AccentForeground (255,240,0).
		if px := countColorPixels(inlineTT.Image(), removeRect, accentFG, 135); px == 0 {
			t.Fatalf("hovered inline mention chip remove icon painted 0 pixels near AccentForeground %v in rect %+v", accentFG, removeRect)
		}
		inlineTT.Move(removeRect.X+removeRect.W/2, removeRect.Y+removeRect.H/2)
		inlineTT.SetTime(now.Add(600 * time.Millisecond))
		inlineTT.Frame()
		if px := countColorPixels(inlineTT.Image(), removeRect, accentFG, 135); px == 0 {
			t.Fatalf("directly hovered inline mention chip remove icon painted 0 pixels near AccentForeground %v in rect %+v", accentFG, removeRect)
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
