package composer

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"whaleisle/internal/store/session"
	"whaleisle/internal/ui/design"
	"whaleisle/internal/ui/i18n"
	"whaleisle/internal/ui/theme"
)

func TestSuggestPopupBelowClampedAndScrollableInShortWindow(t *testing.T) {
	prevLocale := i18n.Locale()
	t.Cleanup(func() { i18n.SetLocale(prevLocale) })
	i18n.SetLocale(i18n.LocaleEN)

	d := NewDraftState("")
	d.Client.input.ReplaceText(nil, "@")
	paths := make([]string, 0, 20)
	for i := range 20 {
		paths = append(paths, "pkg/file-"+string(rune('a'+i))+".go")
	}
	selected := 0
	m := Model{
		State:              d,
		Draft:              &d.Text,
		TextInput:          d.Client,
		UseTextInputClient: true,
		SuggestList:        &ui.ListState{Selected: &selected},
		FilePaths:          paths,
		Snapshot: session.ViewState{
			SelectedID: "s1",
		},
	}

	const rootH = float32(240)
	tt := ui.NewTester(func(c *ui.Context) {
		ui.Column(c).Fill().Padding(design.Sp(2)).Children(func() {
			View(c, m)
		})
	}, 600, int(rootH))
	tt.Frame()
	tt.Frame()

	card, ok := tt.Find("Composer card")
	if !ok {
		t.Fatal("composer card missing")
	}
	if card.Y >= 160 {
		t.Fatalf("expected short-window card near top (Y < 160), got Y=%g", card.Y)
	}
	title, ok := tt.Find(i18n.T(i18n.KeyComposerMentionMenuTitle))
	if !ok {
		t.Fatalf("suggest popup title missing; texts=%q", tt.Texts())
	}
	if title.Y < card.Y+card.H {
		t.Fatalf("expected downward-flipped popup below card bottom %g, got title Y=%g", card.Y+card.H, title.Y)
	}
	footer, ok := tt.Find(i18n.T(i18n.KeyComposerMenuFooter))
	if !ok {
		t.Fatal("suggest popup footer missing")
	}
	if footer.Y+footer.H > rootH+0.5 {
		t.Fatalf("downward-flipped popup footer overflows root viewport: footer bottom=%g > rootH=%g", footer.Y+footer.H, rootH)
	}

	firstBefore, ok := tt.Find("pkg/file-a.go")
	if !ok {
		t.Fatal("first suggest item missing")
	}
	tt.Scroll(firstBefore.X+firstBefore.W/2, firstBefore.Y+firstBefore.H/2, 0, 120)
	tt.Frame()
	firstAfter, ok := tt.Find("pkg/file-a.go")
	if !ok {
		t.Fatal("first suggest item missing after scroll")
	}
	if firstAfter.Y >= firstBefore.Y {
		t.Fatalf("suggest popup scroll area did not scroll: before Y=%g after Y=%g", firstBefore.Y, firstAfter.Y)
	}
}

func TestMentionChipsWrapWithinNarrowCard(t *testing.T) {
	d := NewDraftState("@src/alpha-component.go @src/beta-component.go @src/gamma-component.go @src/delta-component.go")
	m := Model{
		State:              d,
		Draft:              &d.Text,
		UseTextInputClient: false,
	}
	tt := ui.NewTester(func(c *ui.Context) {
		ui.Column(c).Fill().Children(func() {
			View(c, m)
		})
	}, 320, 300)
	tt.Frame()

	card, ok := tt.Find(composerText("输入卡片", "Composer card"))
	if !ok {
		t.Fatal("composer card missing")
	}
	names := []string{
		"@src/alpha-component.go",
		"@src/beta-component.go",
		"@src/gamma-component.go",
		"@src/delta-component.go",
	}
	rows := map[int]bool{}
	for _, name := range names {
		chipRect, ok := tt.Find("file " + name)
		if !ok {
			t.Fatalf("mention chip %q missing; texts=%q", name, tt.Texts())
		}
		if chipRect.X < card.X-0.5 || chipRect.X+chipRect.W > card.X+card.W+0.5 {
			t.Fatalf("mention chip %q (%+v) overflows card (%+v)", name, chipRect, card)
		}
		rows[int(chipRect.Y+0.5)] = true

		rmRect, ok := tt.Find(composerText("移除引用 ", "Remove reference ") + name)
		if !ok {
			t.Fatalf("remove button for %q missing", name)
		}
		if rmRect.X < card.X-0.5 || rmRect.X+rmRect.W > card.X+card.W+0.5 {
			t.Fatalf("remove button for %q (%+v) overflows card (%+v)", name, rmRect, card)
		}
	}
	if len(rows) < 2 {
		t.Fatalf("expected mention chips to wrap onto multiple rows in 320px card, got %d unique Y rows (%v)", len(rows), rows)
	}
}

func TestResizeInputHeightPreservedOnFirstFrameWithoutRootBounds(t *testing.T) {
	if got := clampResizeHeight(140, 0); got != 140 {
		t.Fatalf("clampResizeHeight(140, 0) = %g, want 140", got)
	}
	if got := clampResizeHeight(30, 0); got != 52 {
		t.Fatalf("clampResizeHeight(30, 0) = %g, want 52", got)
	}
	if got := clampResizeHeight(140, 100); got != 70 {
		t.Fatalf("clampResizeHeight(140, 100) = %g, want 70", got)
	}

	for _, native := range []bool{true, false} {
		d := NewDraftState("persisted height")
		resize := &ResizeState{Binding: "s1", Height: 120}
		m := Model{
			State:              d,
			Draft:              &d.Text,
			TextInput:          d.Client,
			UseTextInputClient: native,
			ResizeEnabled:      true,
			Resize:             resize,
		}
		var heights []float32
		tt := ui.NewTester(func(c *ui.Context) {
			heights = append(heights, resizeInputHeight(c, m, 36))
			View(c, m)
		}, 600, 400)
		if len(heights) == 0 {
			t.Fatal("expected at least one build pass")
		}
		if heights[0] != 120 {
			t.Fatalf("native=%v first-frame resizeInputHeight = %g, want 120", native, heights[0])
		}
		tt.Frame()
		draftRect, ok := tt.Find(composerText("输入草稿", "Composer draft"))
		if !ok {
			t.Fatal("composer draft missing")
		}
		if draftRect.H != 120 {
			t.Fatalf("native=%v settled composer draft height = %g, want 120", native, draftRect.H)
		}
		if heights[len(heights)-1] != heights[0] {
			t.Fatalf("native=%v height jumped between first frame (%g) and settled frame (%g)", native, heights[0], heights[len(heights)-1])
		}
	}
}

func TestComposerControlsExpandWithScaledTypographyAndBorderWidth(t *testing.T) {
	oldPrefs := theme.CurrentPreferences()
	oldXS, oldSM, oldChip := design.TextXS, design.TextSM, design.TextChip
	t.Cleanup(func() {
		theme.SetPreferences(oldPrefs)
		design.TextXS, design.TextSM, design.TextChip = oldXS, oldSM, oldChip
	})

	measureControls := func(scale float32) (planH, chipH, meterH, heroPresetH, effortH, statusH float32) {
		p := theme.Defaults()
		p.Interface.Size = 16 * scale
		theme.SetPreferences(p)
		design.TextXS = design.TextStyle{Size: oldXS.Size * scale, LineHeight: oldXS.LineHeight * scale}
		design.TextSM = design.TextStyle{Size: oldSM.Size * scale, LineHeight: oldSM.LineHeight * scale}
		design.TextChip = design.TextStyle{Size: oldChip.Size * scale, LineHeight: oldChip.LineHeight * scale}

		d := NewDraftState("/")
		effort := "high"
		snap := session.ViewState{
			SelectedID:           "s1",
			SlashCommandsLoading: true,
			PlanModeControl: session.PlanModeControl{
				Present:   true,
				Effective: true,
			},
			ContextOccupancy: &session.ContextOccupancy{
				UsedTokens:    400,
				ContextWindow: 1000,
				Percent:       40,
			},
			ModelChoices: map[string]session.ModelSelection{
				"ModelA": {ReasoningEffort: &effort},
			},
			ModelEffortChoices: map[string]session.ModelSelection{
				"high": {ReasoningEffort: &effort},
			},
		}
		m := Model{
			State:              d,
			Draft:              &d.Text,
			TextInput:          d.Client,
			UseTextInputClient: true,
			Hero:               true,
			Snapshot:           snap,
			OnExitPlanMode:     func() {},
		}
		tt := ui.NewTester(func(c *ui.Context) {
			tok := design.For(c)
			ui.Column(c).Fill().Gap(design.Sp(2)).Padding(design.Sp(2)).Children(func() {
				View(c, m)
				paintPlanModeControl(c, m, tok.Foreground, chipHeight)
				chip(c, false, tok.Foreground).Label("scaled-chip").Children(func() {
					ui.Text(c, "Chip").FontSize(design.TextChip.Size).FixedLineHeight(design.TextChip.LineHeight).TextColor(tok.Foreground).SingleLine()
				})
				paintContextMeter(c, snap, chipHeight)
				paintInlineModelEffortChip(c, tok, snap, "ModelA", "high", false, func(string, string) {})
			})
		}, 800, 600)
		tt.SetPreferences(ui.Preferences{ReduceMotion: true, TextScale: scale})
		tt.Frame()

		planRect, ok := tt.Find(composerText("计划模式已开启，按下关闭", "Plan mode on, press to turn off"))
		if !ok {
			t.Fatalf("scale=%g: plan mode control missing", scale)
		}
		chipRect, ok := tt.Find("scaled-chip")
		if !ok {
			t.Fatalf("scale=%g: scaled-chip missing", scale)
		}
		meterRect, ok := tt.Find(composerText("上下文占用", "Context occupancy"))
		if !ok {
			t.Fatalf("scale=%g: context meter missing", scale)
		}
		heroPresetRect, ok := tt.Find(composerText("输入框欢迎预设", "Composer hero preset"))
		if !ok {
			t.Fatalf("scale=%g: hero preset fallback missing", scale)
		}
		effortRect, ok := tt.Find(composerText("选择推理强度 ", "Choose effort ") + "high" + composerText("，用于 ", " for ") + "ModelA")
		if !ok {
			t.Fatalf("scale=%g: effort chip missing", scale)
		}
		loadingRect, ok := tt.Find(i18n.T(i18n.KeyCommandCatalogLoading))
		if !ok {
			t.Fatalf("scale=%g: slash loading status text missing", scale)
		}
		return planRect.H, chipRect.H, meterRect.H, heroPresetRect.H, effortRect.H, loadingRect.H
	}

	plan1, chip1, meter1, hero1, effort1, status1 := measureControls(1)
	plan2, chip2, meter2, hero2, effort2, status2 := measureControls(2)

	if plan2 <= plan1 {
		t.Fatalf("plan mode control did not expand at 2x font scale: 1x=%g 2x=%g", plan1, plan2)
	}
	if chip2 <= chip1 {
		t.Fatalf("chip did not expand at 2x font scale: 1x=%g 2x=%g", chip1, chip2)
	}
	if meter2 <= meter1 {
		t.Fatalf("context meter did not expand at 2x font scale: 1x=%g 2x=%g", meter1, meter2)
	}
	if hero2 <= hero1 {
		t.Fatalf("hero preset fallback did not expand at 2x font scale: 1x=%g 2x=%g", hero1, hero2)
	}
	if effort2 <= effort1 {
		t.Fatalf("effort chip did not expand at 2x font scale: 1x=%g 2x=%g", effort1, effort2)
	}
	if status2 <= status1 {
		t.Fatalf("slash status row text did not expand at 2x font scale: 1x=%g 2x=%g", status1, status2)
	}

	raw, err := os.ReadFile("attachment_display.go")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "design.BorderWidth*0.5") {
		t.Fatal("attachment_display.go still contains design.BorderWidth*0.5")
	}
}

func TestChildEditorMentionDismissAndGestureSend(t *testing.T) {
	prevLocale := i18n.Locale()
	t.Cleanup(func() { i18n.SetLocale(prevLocale) })
	i18n.SetLocale(i18n.LocaleEN)

	t.Run("outside_click_dismisses_and_cancels_query", func(t *testing.T) {
		d := NewDraftState("")
		d.Client.input.ReplaceText(nil, "@app")
		started := make(chan struct{}, 1)
		canceled := make(chan struct{}, 1)
		tt := ui.NewTester(func(c *ui.Context) {
			ui.Column(c).Fill().Gap(design.Sp(4)).Padding(design.Sp(2)).Children(func() {
				ui.ButtonBase(c).Label("Outside target").Height(28).Children(func() {
					ui.Text(c, "Outside")
				})
				ChildEditor(c, ChildEditorModel{
					Draft: d,
					OnQueryReferences: func(ctx context.Context, _ string, _ bool) ([]session.ReferenceCandidate, error) {
						select {
						case started <- struct{}{}:
						default:
						}
						<-ctx.Done()
						select {
						case canceled <- struct{}{}:
						default:
						}
						return nil, ctx.Err()
					},
				})
			})
		}, 600, 360)
		tt.Frame()
		select {
		case <-started:
		case <-time.After(time.Second):
			t.Fatal("reference query did not start")
		}
		if _, open := tt.Find(i18n.T(i18n.KeyComposerMentionMenuTitle)); !open {
			t.Fatalf("expected child mention popup open; texts=%q", tt.Texts())
		}
		if err := tt.Click("Outside target"); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
		if _, open := tt.Find(i18n.T(i18n.KeyComposerMentionMenuTitle)); open {
			t.Fatal("child mention popup remained open after outside click")
		}
		select {
		case <-canceled:
		case <-time.After(time.Second):
			t.Fatal("active reference query was not canceled on outside click")
		}
	})

	t.Run("escape_dismisses_when_focus_outside_draft_input", func(t *testing.T) {
		d := NewDraftState("")
		d.Client.input.ReplaceText(nil, "@")
		tt := ui.NewTester(func(c *ui.Context) {
			ui.Column(c).Fill().Padding(design.Sp(2)).Children(func() {
				ChildEditor(c, ChildEditorModel{
					Draft: d,
					OnQueryReferences: func(context.Context, string, bool) ([]session.ReferenceCandidate, error) {
						return []session.ReferenceCandidate{{Kind: "file", Label: "main.go", Path: "main.go"}}, nil
					},
					OnPickImages: func() {},
				})
			})
		}, 600, 360)
		tt.Frame()
		if _, open := tt.Find(i18n.T(i18n.KeyComposerMentionMenuTitle)); !open {
			t.Fatal("expected mention popup open")
		}
		// Click Tools twice to toggle its menu closed while keeping focus on the Tools button
		// (inside ChildEditor root, outside Composer draft).
		if err := tt.Click(composerText("工具", "Tools")); err != nil {
			t.Fatal(err)
		}
		if err := tt.Click(composerText("工具", "Tools")); err != nil {
			t.Fatal(err)
		}
		if tt.Focused("Composer draft") {
			t.Fatal("expected focus to be on Tools button, not Composer draft")
		}
		tt.Key(0, ui.KeyEscape)
		tt.Frame()
		if _, open := tt.Find(i18n.T(i18n.KeyComposerMentionMenuTitle)); open {
			t.Fatal("Escape did not dismiss child mention popup when focus was outside draft input")
		}
	})

	t.Run("no_empty_shell_without_reference_query", func(t *testing.T) {
		d := NewDraftState("")
		d.Client.input.ReplaceText(nil, "@zzznomatch")
		tt := ui.NewTester(func(c *ui.Context) {
			ui.Column(c).Fill().Padding(design.Sp(2)).Children(func() {
				ChildEditor(c, ChildEditorModel{
					Draft: d,
				})
			})
		}, 600, 360)
		tt.Frame()
		if _, open := tt.Find(i18n.T(i18n.KeyComposerMentionMenuTitle)); open {
			t.Fatal("child mention popup should not render an empty shell without OnQueryReferences or matching candidates")
		}
	})

	t.Run("escape_dismisses_with_empty_reference_query", func(t *testing.T) {
		d := NewDraftState("")
		d.Client.input.ReplaceText(nil, "@zzznomatch")
		done := make(chan struct{}, 1)
		tt := ui.NewTester(func(c *ui.Context) {
			ui.Column(c).Fill().Padding(design.Sp(2)).Children(func() {
				ChildEditor(c, ChildEditorModel{
					Draft: d,
					OnQueryReferences: func(context.Context, string, bool) ([]session.ReferenceCandidate, error) {
						select {
						case done <- struct{}{}:
						default:
						}
						return nil, nil
					},
				})
			})
		}, 600, 360)
		tt.Frame()
		select {
		case <-done:
		case <-time.After(time.Second):
			t.Fatal("empty reference query did not complete")
		}
		tt.Frame()
		if _, open := tt.Find(i18n.T(i18n.KeyComposerMentionMenuTitle)); !open {
			t.Fatal("expected mention popup open for active empty reference query")
		}
		if _, ok := tt.Find("没有匹配的引用"); !ok {
			t.Fatalf("expected empty-state copy in mention popup; texts=%q", tt.Texts())
		}
		if err := tt.Click("Composer draft"); err != nil {
			t.Fatal(err)
		}
		tt.Key(0, ui.KeyEscape)
		tt.Frame()
		if _, open := tt.Find(i18n.T(i18n.KeyComposerMentionMenuTitle)); open {
			t.Fatal("Escape did not dismiss child mention popup with empty reference query")
		}
	})

	t.Run("ime_composition_escape_preserved", func(t *testing.T) {
		d := NewDraftState("")
		d.Client.input.ReplaceText(nil, "@")
		tt := ui.NewTester(func(c *ui.Context) {
			ChildEditor(c, ChildEditorModel{Draft: d})
		}, 600, 300)
		tt.Frame()
		d.Client.SetMarkedText(nil, "ni", ui.TextInputRange{Start: 2, End: 2})
		tt.Frame()
		if _, open := tt.Find(i18n.T(i18n.KeyComposerMentionMenuTitle)); open {
			t.Fatal("mention popup should not stay open while IME is composing")
		}
		if !d.Client.composing() {
			t.Fatal("expected IME composition active before Escape")
		}
		tt.Key(0, ui.KeyEscape)
		tt.Frame()
		if d.Suggestions.dismissed != nil {
			t.Fatalf("IME Escape unexpectedly dismissed suggestion state: %+v", d.Suggestions.dismissed)
		}
		if _, marked := d.Client.MarkedRange(); !marked {
			t.Fatal("IME marked range was unexpectedly cleared by root Escape shortcut")
		}
	})

	t.Run("gesture_only_send_button_enabled_and_fires", func(t *testing.T) {
		d := NewDraftState("gesture send")
		var gotText string
		var gotAccel bool
		calls := 0
		tt := ui.NewTester(func(c *ui.Context) {
			ChildEditor(c, ChildEditorModel{
				Draft: d,
				OnSendGesture: func(text string, accel bool) {
					calls++
					gotText = text
					gotAccel = accel
				},
			})
		}, 600, 300)
		tt.Frame()
		if err := tt.Click(i18n.T(i18n.KeyComposerSend)); err != nil {
			t.Fatal(err)
		}
		if calls != 1 || gotText != "gesture send" || gotAccel {
			t.Fatalf("gesture-only send click got calls=%d text=%q accel=%v, want 1 %q false", calls, gotText, gotAccel, "gesture send")
		}
	})
}

func TestChildEditorSuggestPopupShortWindowAnchorAndScroll(t *testing.T) {
	prevLocale := i18n.Locale()
	t.Cleanup(func() { i18n.SetLocale(prevLocale) })
	i18n.SetLocale(i18n.LocaleEN)

	makeCandidates := func(n int) []session.ReferenceCandidate {
		out := make([]session.ReferenceCandidate, 0, n)
		for i := range n {
			p := "pkg/file-" + string(rune('a'+i)) + ".go"
			out = append(out, session.ReferenceCandidate{Kind: "file", Label: p, Path: p})
		}
		return out
	}

	t.Run("downward_flip_with_attachments_toolbar_and_error_clamps_and_scrolls", func(t *testing.T) {
		d := NewDraftState("")
		d.Client.input.ReplaceText(nil, "@")
		d.Error = "Send failed: temporary error"
		candidates := makeCandidates(20)
		done := make(chan struct{}, 1)

		const rootH = float32(340)
		tt := ui.NewTester(func(c *ui.Context) {
			ui.Column(c).Fill().Padding(design.Sp(2)).Children(func() {
				ChildEditor(c, ChildEditorModel{
					Draft:        d,
					Images:       []string{"/tmp/example-shot.png"},
					OnPickImages: func() {},
					OnSend:       func(string) {},
					OnQueryReferences: func(context.Context, string, bool) ([]session.ReferenceCandidate, error) {
						select {
						case done <- struct{}{}:
						default:
						}
						return candidates, nil
					},
				})
			})
		}, 600, int(rootH))
		tt.SetPreferences(ui.Preferences{ReduceMotion: true, TextScale: 1})
		tt.Frame()
		select {
		case <-done:
		case <-time.After(time.Second):
			t.Fatal("reference query did not complete")
		}
		tt.Frame()
		tt.Frame()

		errRect, ok := tt.Find(FormatComposerError(d.Error))
		if !ok {
			t.Fatalf("child editor error text missing; texts=%q", tt.Texts())
		}
		title, ok := tt.Find(i18n.T(i18n.KeyComposerMentionMenuTitle))
		if !ok {
			t.Fatalf("child editor suggest popup title missing; texts=%q", tt.Texts())
		}
		if title.Y < errRect.Y+errRect.H {
			t.Fatalf("expected downward-flipped popup below error text (%g), got title Y=%g", errRect.Y+errRect.H, title.Y)
		}
		footer, ok := tt.Find(i18n.T(i18n.KeyComposerMenuFooter))
		if !ok {
			t.Fatal("child editor suggest popup footer missing")
		}
		if footer.Y+footer.H > rootH+0.5 {
			t.Fatalf("child editor popup footer overflows root viewport: footer bottom=%g > rootH=%g", footer.Y+footer.H, rootH)
		}

		firstBefore, ok := tt.Find("pkg/file-a.go")
		if !ok {
			t.Fatal("first suggest item missing")
		}
		tt.Scroll(firstBefore.X+firstBefore.W/2, firstBefore.Y+firstBefore.H/2, 0, 120)
		tt.Frame()
		firstAfter, ok := tt.Find("pkg/file-a.go")
		if !ok {
			t.Fatal("first suggest item missing after scroll")
		}
		if firstAfter.Y >= firstBefore.Y {
			t.Fatalf("child editor suggest popup did not scroll: before Y=%g after Y=%g", firstBefore.Y, firstAfter.Y)
		}
	})

	t.Run("threshold_with_attachment_rail_flips_below_instead_of_clipping_above", func(t *testing.T) {
		d := NewDraftState("")
		d.Client.input.ReplaceText(nil, "@")
		candidates := makeCandidates(12)
		done := make(chan struct{}, 1)

		// Top spacer 120 puts root.Y == 120 (< 160), while the 66px attachment rail
		// pushes the text input area.Y past 180 (>= 160). Anchoring to root must
		// flip downward instead of expanding upward and clipping.
		const rootH = float32(420)
		tt := ui.NewTester(func(c *ui.Context) {
			ui.Column(c).Fill().Children(func() {
				ui.Box(c).Height(120)
				ChildEditor(c, ChildEditorModel{
					Draft:        d,
					Images:       []string{"/tmp/example-shot.png"},
					OnPickImages: func() {},
					OnSend:       func(string) {},
					OnQueryReferences: func(context.Context, string, bool) ([]session.ReferenceCandidate, error) {
						select {
						case done <- struct{}{}:
						default:
						}
						return candidates, nil
					},
				})
			})
		}, 600, int(rootH))
		tt.SetPreferences(ui.Preferences{ReduceMotion: true, TextScale: 1})
		tt.Frame()
		select {
		case <-done:
		case <-time.After(time.Second):
			t.Fatal("reference query did not complete")
		}
		tt.Frame()
		tt.Frame()

		sendBtn, ok := tt.Find(i18n.T(i18n.KeyComposerSend))
		if !ok {
			t.Fatal("child editor send button missing")
		}
		title, ok := tt.Find(i18n.T(i18n.KeyComposerMentionMenuTitle))
		if !ok {
			t.Fatalf("child editor suggest popup title missing; texts=%q", tt.Texts())
		}
		if title.Y < sendBtn.Y+sendBtn.H {
			t.Fatalf("expected popup to flip below root when root.Y < 160 with attachment rail: send bottom=%g title Y=%g", sendBtn.Y+sendBtn.H, title.Y)
		}
		footer, ok := tt.Find(i18n.T(i18n.KeyComposerMenuFooter))
		if !ok {
			t.Fatal("child editor suggest popup footer missing")
		}
		if footer.Y+footer.H > rootH+0.5 {
			t.Fatalf("threshold downward-flipped popup overflows viewport: footer bottom=%g > rootH=%g", footer.Y+footer.H, rootH)
		}
	})

	t.Run("scaled_typography_clamps_within_short_viewport", func(t *testing.T) {
		oldPrefs := theme.CurrentPreferences()
		oldXS, oldSM, oldChip := design.TextXS, design.TextSM, design.TextChip
		t.Cleanup(func() {
			theme.SetPreferences(oldPrefs)
			design.TextXS, design.TextSM, design.TextChip = oldXS, oldSM, oldChip
		})
		const scale = float32(1.5)
		p := theme.Defaults()
		p.Interface.Size = 16 * scale
		theme.SetPreferences(p)
		design.TextXS = design.TextStyle{Size: oldXS.Size * scale, LineHeight: oldXS.LineHeight * scale}
		design.TextSM = design.TextStyle{Size: oldSM.Size * scale, LineHeight: oldSM.LineHeight * scale}
		design.TextChip = design.TextStyle{Size: oldChip.Size * scale, LineHeight: oldChip.LineHeight * scale}

		d := NewDraftState("")
		d.Client.input.ReplaceText(nil, "@")
		d.Error = "Scaled error banner"
		candidates := makeCandidates(12)
		done := make(chan struct{}, 1)

		const rootH = float32(380)
		tt := ui.NewTester(func(c *ui.Context) {
			ui.Column(c).Fill().Padding(design.Sp(2)).Children(func() {
				ChildEditor(c, ChildEditorModel{
					Draft:        d,
					Images:       []string{"/tmp/example-shot.png"},
					OnPickImages: func() {},
					OnSend:       func(string) {},
					OnQueryReferences: func(context.Context, string, bool) ([]session.ReferenceCandidate, error) {
						select {
						case done <- struct{}{}:
						default:
						}
						return candidates, nil
					},
				})
			})
		}, 600, int(rootH))
		tt.SetPreferences(ui.Preferences{ReduceMotion: true, TextScale: scale})
		tt.Frame()
		select {
		case <-done:
		case <-time.After(time.Second):
			t.Fatal("reference query did not complete")
		}
		tt.Frame()
		tt.Frame()

		footer, ok := tt.Find(i18n.T(i18n.KeyComposerMenuFooter))
		if !ok {
			t.Fatal("scaled child editor suggest popup footer missing")
		}
		if footer.Y+footer.H > rootH+0.5 {
			t.Fatalf("scaled child editor popup footer overflows viewport: footer bottom=%g > rootH=%g", footer.Y+footer.H, rootH)
		}
	})
}
