package composer

import (
	"github.com/egoist/mygo/ui"
	"math"
	"strings"
	"testing"
	"time"
	"whaleisle/internal/dsh"
	"whaleisle/internal/state"
	"whaleisle/internal/store/session"
	"whaleisle/internal/ui/design"
	"whaleisle/internal/ui/i18n"
)

func closeMetric(t *testing.T, got, want float32, name string) {
	t.Helper()
	if math.Abs(float64(got-want)) > .1 {
		t.Errorf("%s=%.2f want %.2f", name, got, want)
	}
}

func TestComposerCurrentCardGeometry(t *testing.T) {
	for _, hero := range []bool{false, true} {
		draft := "hello"
		tt := ui.NewTester(func(c *ui.Context) { View(c, Model{Draft: &draft, Hero: hero}) }, 800, 200)
		card, ok := tt.Find(composerText("输入卡片", "Composer card"))
		if !ok {
			t.Fatal("composer card missing")
		}
		input, ok := tt.Find(composerText("输入草稿", "Composer draft"))
		if !ok {
			t.Fatal("composer input missing")
		}
		// InputBar.card has the same top/side padding in Hero and docked mode;
		// the control row owns its 8-DIP horizontal inset and 6-DIP bottom padding.
		topPad, sideInset, draftShrink, rightInset, bottomInset := float32(8), float32(0), float32(0), float32(8), float32(6)
		if hero {
			bottomInset = 8
		}
		closeMetric(t, input.Y-card.Y, topPad, "card top padding")
		closeMetric(t, input.X-card.X, sideInset, "input owns horizontal inset")
		closeMetric(t, input.W, card.W-draftShrink, "draft scrollport width")
		send, _ := tt.Find(i18n.T(i18n.KeyComposerSend))
		closeMetric(t, send.W, 32, "primary width")
		closeMetric(t, send.H, 32, "primary height")
		closeMetric(t, card.X+card.W-(send.X+send.W), rightInset, "primary right inset")
		closeMetric(t, card.Y+card.H-(send.Y+send.H), bottomInset, "primary bottom inset")
		closeMetric(t, card.X, 16, "shared side clearance")
	}
}

func TestComposerSendAndStopUseInfoFill(t *testing.T) {
	for _, busy := range []bool{false, true} {
		draft := "hello"
		if busy {
			draft = ""
		}
		sent, stopped := "", false
		var wantPrimary ui.Color
		tt := ui.NewTester(func(c *ui.Context) {
			wantPrimary = design.For(c).Primary
			View(c, Model{Draft: &draft, Snapshot: session.ViewState{PromptBusy: busy}, OnSend: func(s string) { sent = s }, OnStop: func() { stopped = true }})
		}, 800, 200)
		label := i18n.T(i18n.KeyComposerSend)
		if busy {
			label = i18n.T(i18n.KeyComposerStop)
		}
		button, ok := tt.Find(label)
		if !ok {
			t.Fatalf("missing %s", label)
		}
		p := tt.Image().RGBAAt(int(button.X+6), int(button.Y+button.H/2))
		if p.R != wantPrimary.R || p.G != wantPrimary.G || p.B != wantPrimary.B {
			t.Errorf("%s fill=%v want primary fill %v", label, p, wantPrimary)
		}
		if err := tt.Click(label); err != nil {
			t.Fatal(err)
		}
		if busy && !stopped {
			t.Fatal("stop callback lost")
		}
		if !busy && sent != "hello" {
			t.Fatalf("send callback=%q", sent)
		}
	}
}

func TestComposerResolvedAndCustomPalette(t *testing.T) {
	for _, dark := range []bool{false, true} {
		for _, busy := range []bool{false, true} {
			draft := "hello"
			if busy {
				draft = ""
			}
			var tok *design.Tokens
			tt := ui.NewTester(func(c *ui.Context) {
				if dark {
					c.SetTheme(ui.DarkTheme())
				}
				tok = design.For(c)
				ui.Box(c).Fill().Background(tok.Background).Children(func() {
					View(c, Model{Draft: &draft, WorkspaceRoot: "fixture", SystemDark: dark, Snapshot: session.ViewState{PromptBusy: busy}, OnStop: func() {}})
				})
			}, 800, 200)
			label := i18n.T(i18n.KeyComposerSend)
			if busy {
				label = i18n.T(i18n.KeyComposerStop)
			}
			r, ok := tt.Find(label)
			if !ok {
				t.Fatalf("missing primary %s", label)
			}
			want := tok.Primary
			got := tt.Image().RGBAAt(int(r.X+6), int(r.Y+r.H/2))
			if absByte(got.R, want.R) > 1 || absByte(got.G, want.G) > 1 || absByte(got.B, want.B) > 1 {
				t.Errorf("dark=%v primary ignores design.Primary %v: %v", dark, want, got)
			}
			ink := tok.PrimaryForeground
			if !busy {
				// coss Button draws standard icons at design.OpacityIcon over button fill.
				op := float64(design.OpacityIcon)
				a := int(op*255 + 0.5)
				ink = ui.RGBA(
					uint8((int(ink.R)*a+int(want.R)*(255-a)+127)/255),
					uint8((int(ink.G)*a+int(want.G)*(255-a)+127)/255),
					uint8((int(ink.B)*a+int(want.B)*(255-a)+127)/255),
					255,
				)
			}
			inkPixels := 0
			rendered := tt.Image()
			for y := int(r.Y + 6); y < int(r.Y+r.H-6); y++ {
				for x := int(r.X + 9); x < int(r.X+r.W-9); x++ {
					p := rendered.RGBAAt(x, y)
					if absByte(p.R, ink.R) < 20 && absByte(p.G, ink.G) < 20 && absByte(p.B, ink.B) < 20 {
						inkPixels++
					}
				}
			}
			if inkPixels < 1 {
				t.Errorf("dark=%v primary glyph did not use PrimaryForeground %v (%d pixels)", dark, ink, inkPixels)
			}
			card, _ := tt.Find(composerText("输入卡片", "Composer card"))
			fill := composerCardFill(tok)
			bg := tok.Background
			// Sample below the rim highlight band.
			p := tt.Image().RGBAAt(int(card.X+40), int(card.Y+16))
			for i, pair := range [][3]uint8{{p.R, fill.R, bg.R}, {p.G, fill.G, bg.G}, {p.B, fill.B, bg.B}} {
				expected := uint8((int(pair[1])*int(fill.A) + int(pair[2])*(255-int(fill.A)) + 127) / 255)
				if absByte(pair[0], expected) > 2 {
					t.Errorf("dark=%v card channel %d=%d want %d", dark, i, pair[0], expected)
				}
			}
		}
	}
}
func absByte(a, b uint8) int { return int(math.Abs(float64(a) - float64(b))) }

func TestComposerNarrowToolbarKeepsPrimaryAndActionsVisible(t *testing.T) {
	for _, width := range []int{320, 400, 598} {
		d := NewDraftState("hello")
		selected := 0
		picked, speech, cycled, skills, modes := 0, 0, 0, 0, 0
		model := Model{State: d, Draft: &d.Text, TextInput: d.Client, UseTextInputClient: true, SuggestList: &ui.ListState{Selected: &selected}, WorkspaceRoot: "fixture", OnPickImage: func() { picked++ }, OnPickDirectory: func() {}, OnPickSpeech: func() { speech++ }, OnCycleSpeech: func() { cycled++ }, OnPromptModeChange: func(session.PromptMode) { modes++ }, OnToggleSkills: func(bool) { skills++ }}
		tt := ui.NewTester(func(c *ui.Context) { View(c, model) }, width, 700)
		card, _ := tt.Find(composerText("输入卡片", "Composer card"))
		send, ok := tt.Find(i18n.T(i18n.KeyComposerSend))
		if !ok {
			t.Fatalf("width %d lost primary", width)
		}
		closeMetric(t, send.W, 32, "narrow primary width")
		closeMetric(t, send.H, 32, "narrow primary height")
		closeMetric(t, card.X+card.W-(send.X+send.W), 8, "narrow primary right inset")
		if card.H > 120 {
			t.Fatalf("idle tools expanded card at width %d: %v", width, card)
		}
		for _, label := range []string{composerText("添加文件", "Add files"), composerText("转写语音文件", "Transcribe audio file"), composerText("切换语音服务", "Change speech provider"), composerText("忙碌时排队", "Queue while busy"), composerText("技能", "Skills")} {
			if tt.HasText(label) {
				t.Fatalf("idle tool %q is permanently visible", label)
			}
			if err := tt.Click(i18n.T(i18n.KeyComposerCommands)); err != nil {
				t.Fatal(err)
			}
			if !tt.HasText(label) {
				t.Fatalf("width %d tool %q missing from +", width, label)
			}
			// Select through the same list and Enter path as the native keyboard.
			items := buildSuggestItems(&model, SuggestSlash, "")
			for i, item := range items {
				if item.label == label {
					selected = i
					break
				}
			}
			tt.Key(0, ui.KeyEnter)
			if d.Text != "hello" {
				t.Fatalf("tool %q replaced draft: %q", label, d.Text)
			}
		}
		if picked != 1 || speech != 1 || cycled != 1 || skills != 1 || modes != 1 {
			t.Fatalf("width %d callbacks pick=%d speech=%d cycle=%d skills=%d modes=%d", width, picked, speech, cycled, skills, modes)
		}
	}
}
func TestComposerLongModelLabelsKeepPrimaryVisible(t *testing.T) {
	for _, width := range []int{320, 400, 598, 800, 1200} {
		for _, busy := range []bool{false, true} {
			draft := "hello"
			if busy {
				draft = ""
			}
			model := strings.Repeat("DeepSeek-Reasoner-Extended-", 3)
			permission := strings.Repeat("Workspace write ", 3)
			preset := strings.Repeat("Coding Agent ", 3)
			tt := ui.NewTester(func(c *ui.Context) {
				View(c, Model{Draft: &draft, WorkspaceRoot: "fixture", ModelPick: &model, PermissionPick: &permission, AgentPresetPick: &preset, Snapshot: session.ViewState{NativeContributions: dsh.NativeContributions{Known: true, ModelCommand: true, PermissionCommand: true}, ModelLabels: []string{model, "small"}, PermissionLabels: []string{permission, "read"}, AgentPresetLabels: []string{preset, "default"}, PromptBusy: busy}, OnStop: func() {}, OnPickImage: func() {}, OnPickDirectory: func() {}, OnPickSpeech: func() {}, OnCycleSpeech: func() {}, OnPromptModeChange: func(session.PromptMode) {}, OnToggleSkills: func(bool) {}})
			}, width, 1000)
			label := i18n.T(i18n.KeyComposerSend)
			if busy {
				label = i18n.T(i18n.KeyComposerStop)
			}
			card, _ := tt.Find(composerText("输入卡片", "Composer card"))
			r, ok := tt.Find(label)
			t.Logf("width=%d busy=%v card=%v primary=%v", width, busy, card, r)
			if !ok || r.W < 31.9 || r.H < 31.9 || r.X < card.X || r.X+r.W > card.X+card.W+.1 {
				t.Errorf("width=%d busy=%v clipped primary: %v card=%v", width, busy, r, card)
			}
			tt.SetSize(320, 1000)
			r, _ = tt.Find(label)
			card, _ = tt.Find(composerText("输入卡片", "Composer card"))
			if r.W < 31.9 || r.X < card.X || r.X+r.W > card.X+card.W+.1 {
				t.Errorf("shrink clipped primary: %v card=%v", r, card)
			}
			tt.SetSize(1200, 1000)
			r, _ = tt.Find(label)
			card, _ = tt.Find(composerText("输入卡片", "Composer card"))
			if r.W < 31.9 || r.X < card.X || r.X+r.W > card.X+card.W+.1 {
				t.Errorf("expand clipped primary: %v card=%v", r, card)
			}
		}
	}
}

func TestReviewOrdinaryModelStatusKeepsPrimary(t *testing.T) {
	for _, label := range []string{"deepseek-reasoner (thinking)", "DeepSeek-V3.2-Exp (reasoning enabled)", "connection reset by peer while fetching models"} {
		for _, errorMode := range []bool{false, true} {
			draft := "x"
			model := label
			ss := session.ViewState{NativeContributions: dsh.NativeContributions{Known: true, ModelCommand: true, PermissionCommand: true}, ModelLabels: []string{label}}
			if errorMode {
				ss.ModelLabels = nil
				ss.ModelsErr = state.FaultText(label)
			}
			tt := ui.NewTester(func(c *ui.Context) {
				View(c, Model{Draft: &draft, WorkspaceRoot: "fixture", ModelPick: &model, Snapshot: ss})
			}, 320, 500)
			r, _ := tt.Find(i18n.T(i18n.KeyComposerSend))
			t.Logf("label=%q error=%v primary=%v", label, errorMode, r)
			if r.W < 31.9 || r.X+r.W > 304.1 {
				t.Errorf("primary collapsed or offcard for %q error=%v: %v", label, errorMode, r)
			}
		}
	}
}

func TestComposerTruncatedModelKeepsRealValueAndSelection(t *testing.T) {
	draft := "hello"
	original := "DeepSeek-V3.2-Exp (reasoning enabled)"
	model := original
	changed := ""
	changes := 0
	snap := session.ViewState{NativeContributions: dsh.NativeContributions{Known: true, ModelCommand: true}, SelectedID: "s", SelectedModel: original, ModelLabels: []string{original, "small"}}
	tt := ui.NewTester(func(c *ui.Context) {
		View(c, Model{Draft: &draft, WorkspaceRoot: "fixture", ModelPick: &model, Snapshot: snap, OnModelChange: func(s string) { changed = s; changes++ }})
	}, 320, 500)
	now := time.Now()
	tt.SetPreferences(ui.Preferences{ReduceMotion: true, TextScale: 1})
	tt.SetTime(now)
	trigger, ok := tt.Find(original)
	if !ok {
		t.Fatal("complete model value not available through trigger label")
	}
	if trigger.W > 220.1 {
		t.Errorf("model trigger exceeds source cap: %v", trigger)
	}
	if model != original || changes != 0 {
		t.Fatal("rendering changed real model selection")
	}
	if err := tt.Click(original); err != nil {
		t.Fatal(err)
	}
	tt.SetTime(now.Add(time.Second))
	if err := tt.Click(composerText("模型", "Model") + "  " + original + "  ›"); err != nil {
		t.Fatal(err)
	}
	tt.SetTime(now.Add(2 * time.Second))
	if _, ok := tt.Find(composerText("选择模型 ", "Choose model ") + original); !ok {
		t.Fatal("full model choice missing from popup")
	}
	if err := tt.Click(composerText("选择模型 ", "Choose model ") + "small"); err != nil {
		t.Fatal(err)
	}
	if model != "small" || changed != "small" || changes != 1 {
		t.Fatalf("selection/callback: model=%q changed=%q count=%d", model, changed, changes)
	}
	if snap.SelectedModel != original {
		t.Fatal("gesture invented a Host acknowledgement")
	}
	// The Host's acknowledgement relabels the trigger independently of the
	// optimistic local pick pointer used by this isolated composer fixture.
	snap.SelectedModel = "small"
	tt.Frame()
	if err := tt.Click(composerText("模型目录", "Model catalog")); err != nil {
		t.Fatal(err)
	}
	tt.Key(0, ui.KeyEscape)
	if model != "small" || changes != 1 {
		t.Fatal("dismissal changed selection or repeated callback")
	}
}
