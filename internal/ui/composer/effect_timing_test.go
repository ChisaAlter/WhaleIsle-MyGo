package composer

import (
	"encoding/json"
	"math"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

func effectNear(t *testing.T, got, want float64) {
	t.Helper()
	if math.Abs(got-want) > 1e-6 {
		t.Fatalf("got %.9f, want %.9f", got, want)
	}
}

func TestEffectTimingCSSBezier(t *testing.T) {
	// Exact coordinates at bezier parameter .25 or .5, independent of
	// the inversion implementation. All three source curves are distinct.
	for _, tc := range []struct {
		easing string
		x, y   float64
	}{
		{"linear", .25, .25}, {"ease", .3125, .5375},
		{"ease-in-out", .274375, .15625}, {"cubic-bezier", .2125, .15625},
	} {
		effectNear(t, beamEase(tc.x, tc.easing), tc.y)
		effectNear(t, beamEase(0, tc.easing), 0)
		effectNear(t, beamEase(1, tc.easing), 1)
	}
	effectNear(t, typingEase(.35), .5)
}

func TestEffectTimingTypingKeyframes(t *testing.T) {
	for _, tc := range []struct {
		effect                  string
		p, alpha, offset, scale float64
	}{
		{"drop", 0, 0, -.55, 1.18}, {"drop", .55, -1, 0, 1}, {"drop", 1, 0, 0, 1},
		{"drop", .35, 1, 1, -1}, {"drop", .1225, .5, 1, -1},
		{"drop", .1925, -1, -.275, 1.09},
		{"rise", 0, .9, 0, 1}, {"rise", .35, .45, -.35, 1}, {"rise", 1, 0, -.7, 1},
		{"flash", 0, 0, 0, 1.35}, {"flash", .2, 1, 0, -1},
		{"flash", .07, .5, 0, -1}, {"flash", .35, -1, 0, 1.175}, {"flash", 1, 0, 0, 1},
	} {
		t.Run(tc.effect+"/"+time.Duration(tc.p*1000).String(), func(t *testing.T) {
			a, y, s := typingKeyframe(tc.effect, tc.p)
			if tc.alpha >= 0 {
				effectNear(t, float64(a), tc.alpha)
			}
			if tc.offset <= 0 {
				effectNear(t, float64(y), tc.offset)
			}
			if tc.scale >= 0 {
				effectNear(t, float64(s), tc.scale)
			}
		})
	}
	if typingDuration(100) != 400*time.Millisecond || typingDuration(200) != 200*time.Millisecond {
		t.Fatal("typing duration no longer derives from 400ms source token")
	}
}

func TestEffectTimingCaretScheduling(t *testing.T) {
	for _, tc := range []struct {
		ms      int
		visible bool
		next    int
	}{
		{0, true, 500}, {450, true, 50}, {499, true, 1}, {500, false, 500},
		{950, false, 50}, {999, false, 1}, {1000, true, 500}, {1370, true, 130},
	} {
		visible, next := typingCaretBlink(time.Duration(tc.ms) * time.Millisecond)
		if visible != tc.visible || next != time.Duration(tc.next)*time.Millisecond {
			t.Fatalf("at %dms got visible=%v next=%v", tc.ms, visible, next)
		}
	}
	// A late repaint still schedules the next phase boundary, without drift.
	visible, next := typingCaretBlink(1703 * time.Millisecond)
	if visible || next != 297*time.Millisecond {
		t.Fatal(visible, next)
	}
}

func TestEffectTimingBeamActivationAndReducedMotion(t *testing.T) {
	origin := time.Date(2026, 10, 19, 12, 34, 56, 370_000_000, time.UTC)
	var timeline beamTimeline
	style := readBeamStyle(nil)
	frame := timeline.frame(origin, style, false, false)
	if frame.opacity != (beamOpacities{}) || frame.seconds != 0 || frame.animate {
		t.Fatal(frame)
	}
	frame = timeline.frame(origin, style, true, false)
	if frame.opacity != (beamOpacities{}) || frame.seconds != 0 || !frame.animate {
		t.Fatal(frame)
	}
	frame = timeline.frame(origin.Add(210*time.Millisecond), style, true, false)
	effectOpacityNear(t, frame.opacity, beamOpacities{.6 * .802403387584857, .42 * .802403387584857, .36 * .802403387584857})
	effectNear(t, frame.seconds, .21)
	frame = timeline.frame(origin.Add(420*time.Millisecond), style, true, false)
	effectOpacityNear(t, frame.opacity, beamOpacities{.6, .42, .36})
	frame = timeline.frame(origin.Add(time.Second), style, false, false)
	if frame.seconds != 0 || !frame.animate {
		t.Fatal(frame)
	}
	effectOpacityNear(t, frame.opacity, beamOpacities{.6, .42, .36})
	frame = timeline.frame(origin.Add(1420*time.Millisecond), style, false, false)
	if frame.opacity != (beamOpacities{}) || frame.animate {
		t.Fatal(frame)
	}
	frame = timeline.frame(origin.Add(2*time.Second), style, true, false)
	if frame.seconds != 0 {
		t.Fatal("reactivation retained old animation phase")
	}
	frame = timeline.frame(origin.Add(2100*time.Millisecond), style, true, true)
	if frame.opacity != (beamOpacities{}) || frame.seconds != 0 || frame.animate || timeline.active {
		t.Fatal("reduced motion retained beam")
	}
	frame = timeline.frame(origin.Add(3*time.Second), style, true, false)
	if frame.seconds != 0 {
		t.Fatal("reduced-motion release retained old animation phase")
	}
}

func TestEffectTimingBeamTransitionReversal(t *testing.T) {
	origin := time.Unix(100, 0)
	var timeline beamTimeline
	style := readBeamStyle(nil)
	timeline.frame(origin, style, true, false)
	before := beamOpacities{timeline.stroke.value(origin.Add(210 * time.Millisecond)), timeline.inner.value(origin.Add(210 * time.Millisecond)), timeline.bloom.value(origin.Add(210 * time.Millisecond))}
	frame := timeline.frame(origin.Add(210*time.Millisecond), style, false, false)
	effectOpacityNear(t, frame.opacity, before)
	for _, layer := range []beamOpacityTransition{timeline.stroke, timeline.inner, timeline.bloom} {
		if layer.duration >= beamOpacityDuration || layer.duration <= 0 {
			t.Fatal("CSS reverse did not shorten transition", layer.duration)
		}
	}
	frame = timeline.frame(origin.Add(210*time.Millisecond+timeline.stroke.duration), style, false, false)
	if frame.opacity != (beamOpacities{}) || frame.animate {
		t.Fatal("fade did not retire", frame)
	}
	if !timeline.idle() {
		t.Fatalf("expected timeline.idle() after reversal fade-out completed: stroke=%+v inner=%+v bloom=%+v", timeline.stroke, timeline.inner, timeline.bloom)
	}
}

func TestEffectTimingBeamIdleResetsAfterFadeOut(t *testing.T) {
	origin := time.Unix(200, 0)
	var timeline beamTimeline
	style := readBeamStyle(nil)

	if !timeline.idle() {
		t.Fatal("fresh beamTimeline must be idle")
	}
	// Activate beam -> not idle.
	frame := timeline.frame(origin, style, true, false)
	if !frame.animate || timeline.idle() {
		t.Fatalf("active beam must not be idle: frame=%+v", frame)
	}
	// Advance past fade-in -> still active, not idle.
	frame = timeline.frame(origin.Add(beamOpacityDuration), style, true, false)
	if !frame.animate || timeline.idle() {
		t.Fatalf("fully visible active beam must not be idle: frame=%+v", frame)
	}
	// Deactivate -> fading out, still animating and not idle.
	frame = timeline.frame(origin.Add(time.Second), style, false, false)
	if !frame.animate || timeline.idle() {
		t.Fatalf("fading-out beam must not be idle yet: frame=%+v", frame)
	}
	// Complete fade-out -> duration must reset to 0 so idle() returns true again.
	frame = timeline.frame(origin.Add(time.Second+beamOpacityDuration), style, false, false)
	if frame.animate || frame.opacity != (beamOpacities{}) {
		t.Fatalf("beam did not finish fade-out: frame=%+v", frame)
	}
	if !timeline.idle() {
		t.Fatalf("expected timeline.idle() == true after fade-out completed: stroke=%+v inner=%+v bloom=%+v", timeline.stroke, timeline.inner, timeline.bloom)
	}
	if timeline.stroke.duration != 0 || timeline.inner.duration != 0 || timeline.bloom.duration != 0 {
		t.Fatalf("fade-out left non-zero transition duration: stroke=%v inner=%v bloom=%v", timeline.stroke.duration, timeline.inner.duration, timeline.bloom.duration)
	}
}

func TestEffectTimingBeamChildActivation(t *testing.T) {
	origin := time.Unix(100, 0)
	var timeline beamTimeline
	style := readBeamStyle(nil)
	style.HueCycle.Enabled = false
	timeline.frame(origin, style, true, false)
	timeline.effectTimes(origin, style)
	style.HueCycle.Enabled = true
	b, h := timeline.effectTimes(origin.Add(2*time.Second), style)
	if b != 0 || h != 0 {
		t.Fatal("new child inherited parent phase", b, h)
	}
	style.Breathing.Enabled = true
	b, h = timeline.effectTimes(origin.Add(3*time.Second), style)
	if b != 0 || h != 1 {
		t.Fatal("enabling breathing restarted existing hue", b, h)
	}
	style.HueCycle.Enabled = false
	timeline.effectTimes(origin.Add(4*time.Second), style)
	style.HueCycle.Enabled = true
	b, h = timeline.effectTimes(origin.Add(5*time.Second), style)
	if b != 2 || h != 0 {
		t.Fatal("hue reactivation retained phase or restarted breathing", b, h)
	}
	timeline.frame(origin.Add(6*time.Second), style, false, false)
	b, h = timeline.effectTimes(origin.Add(6*time.Second), style)
	if b != 0 || h != 0 || !timeline.hueStarted.IsZero() || !timeline.breatheStarted.IsZero() {
		t.Fatal("inactive class retained child animations")
	}
}

func TestEffectTimingBeamTrajectories(t *testing.T) {
	style := readBeamStyle(nil)
	style.Period, style.Easing = 2, "ease"
	style.Direction = "clockwise"
	effectNear(t, beamPhase(.625, style), .5375)
	style.Direction = "counterclockwise"
	effectNear(t, beamPhase(1.375, style), .5375)
	style.Direction = "pingPong"
	effectNear(t, beamPhase(3.375, style), .5375)
	style.Breathing.Enabled, style.Breathing.Period, style.Breathing.Amplitude = true, 6, .3
	for _, tc := range []struct{ seconds, want float64 }{{0, 1}, {3, 1.3}, {6, 1}, {9, 1.3}, {12, 1}} {
		effectNear(t, beamBreathing(tc.seconds, style), tc.want)
	}
	style.Hue, style.HueCycle.Range, style.HueCycle.Period = 10, 30, 8
	effectNear(t, beamHue(0, style), -20)
	effectNear(t, beamHue(4, style), 40)
	effectNear(t, beamHue(8, style), -20)
	style.Breathing.Enabled = false
	effectNear(t, beamHue(6, style), 40) // source standalone hue duration is 12s
	style.HueCycle.Enabled = false
	effectNear(t, beamHue(6, style), 0)
}

func TestEffectTimingTypingLifecycle(t *testing.T) {
	draft := ""
	client := NewDraftClient(&draft)
	m := Model{TypingFx: true, TypingFxStyle: json.RawMessage(`{"effect":"drop","cursor":"block"}`)}
	client.configureTyping(&m, false)
	born := time.Unix(100, 123)
	client.typing.caretBorn = born
	client.captureTyping("", "a")
	client.configureTyping(&m, false)
	if len(client.typing.echoes) != 1 || client.typing.caretBorn != born {
		t.Fatal("ordinary frame restarted typing effects")
	}
	m.TypingFxStyle = json.RawMessage(`{"effect":"rise","cursor":"block"}`)
	client.configureTyping(&m, false)
	if len(client.typing.echoes) != 0 {
		t.Fatal("effect switch retained canceled echoes")
	}
	client.captureTyping("", "a")
	client.configureTyping(&m, true)
	if len(client.typing.echoes) != 0 || !client.typing.caretBorn.IsZero() {
		t.Fatal("reduced motion retained typing animation")
	}
}

func TestTypingEffectsIMECommitPasteUndoDeleteAndBatch(t *testing.T) {
	draft := ""
	client := NewDraftClient(&draft)
	m := Model{TypingFx: true, TypingFxStyle: json.RawMessage(`{"effect":"drop","cursor":"block"}`)}
	client.configureTyping(&m, false)

	ti := typingInputClient{DraftClient: client}

	// 1. IME composition: SetMarkedText emits 0 echoes; direct commit emits 1 echo for final text.
	ti.SetMarkedText(nil, "zh", ui.TextInputRange{Start: 2, End: 2})
	if len(client.typing.echoes) != 0 {
		t.Fatalf("SetMarkedText emitted echoes during composition: %d", len(client.typing.echoes))
	}
	ti.SetMarkedText(nil, "zhong", ui.TextInputRange{Start: 5, End: 5})
	if len(client.typing.echoes) != 0 {
		t.Fatalf("SetMarkedText update emitted echoes: %d", len(client.typing.echoes))
	}
	ti.ReplaceText(nil, "中")
	if len(client.typing.echoes) != 1 || client.typing.echoes[0].text != "中" {
		t.Fatalf("direct IME commit echoes = %+v, want single echo \"中\"", client.typing.echoes)
	}

	// 2. OS IME pattern: UnmarkText followed by ReplaceText(&marked, committed)
	// must emit only 1 echo for the final committed text (never intermediate preedit).
	client.typing.echoes = nil
	marked := ui.TextInputRange{Start: ui.UTF16Len(draft), End: ui.UTF16Len(draft) + 3}
	ti.SetMarkedText(nil, "wen", ui.TextInputRange{Start: 3, End: 3})
	ti.UnmarkText()
	ti.ReplaceText(&marked, "文")
	if len(client.typing.echoes) != 1 || client.typing.echoes[0].text != "文" {
		t.Fatalf("unmark+replace IME commit echoes = %+v, want single echo \"文\"", client.typing.echoes)
	}

	// 3. Standalone UnmarkText (accept preedit as-is) emits 1 echo.
	client.typing.echoes = nil
	ti.SetMarkedText(nil, "字", ui.TextInputRange{Start: 1, End: 1})
	ti.UnmarkText()
	if len(client.typing.echoes) != 1 || client.typing.echoes[0].text != "字" {
		t.Fatalf("standalone UnmarkText echoes = %+v, want single echo \"字\"", client.typing.echoes)
	}

	// 4. Direct client.ReplaceText (paste / delete / cut), Undo, Redo, whitespace and >16 UTF-16 batch emit 0 echoes.
	client.typing.echoes = nil
	end := ui.UTF16Len(draft)
	client.ReplaceText(&ui.TextInputRange{Start: end, End: end}, "pasted") // paste bypasses typingInputClient
	client.ReplaceText(&ui.TextInputRange{Start: end, End: end + 6}, "")   // delete
	ti.ReplaceText(nil, " ")                                               // whitespace-only keystroke
	ti.ReplaceText(nil, "abcdefghijklmnopq")                               // 17 UTF-16 code units (>16 batch)
	client.Undo()
	client.Redo()
	if len(client.typing.echoes) != 0 {
		t.Fatalf("paste/delete/whitespace/batch/undo/redo emitted unexpected echoes: %+v", client.typing.echoes)
	}
}

func BenchmarkEffectTimingKeyframes(b *testing.B) {
	style := readBeamStyle(nil)
	style.Easing = "cubic-bezier"
	style.Breathing.Enabled = true
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		p := float64(i%1000) / 1000
		typingKeyframe("drop", p)
		beamPhase(p, style)
		beamBreathing(p, style)
		beamHue(p, style)
	}
}
