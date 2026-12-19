package composer

import (
	"github.com/egoist/mygo/ui"
	"testing"
	"whaleisle/internal/store/session"
	"whaleisle/internal/ui/i18n"
)

func TestBusyEnterNativeGestureIMEAndFocus(t *testing.T) {
	d := NewDraftState("draft 😀")
	var gestures []bool
	legacy := 0
	m := Model{Draft: &d.Text, State: d, TextInput: d.Client, UseTextInputClient: true, Snapshot: session.ViewState{SelectedID: "A"}, OnSubmitGesture: func(acc bool) { gestures = append(gestures, acc) }, OnSubmit: func() { legacy++ }}
	key := func(mods ui.Modifiers, repeat bool) bool {
		return draftInputEvent(d.Client, &m, ui.InputEvent{Kind: ui.InputKeyDown, Key: ui.KeyEnter, Mods: mods, Repeat: repeat})
	}
	otherMod := ui.Super
	if ui.Cmd == ui.Super {
		otherMod = ui.Ctrl
	}
	for _, mods := range []ui.Modifiers{0, ui.Cmd} {
		if !key(mods, false) {
			t.Fatal("gesture not handled")
		}
	}
	if key(otherMod, false) {
		t.Fatal("opposite OS modifier should not trigger complementary submit")
	}
	if len(gestures) != 2 || gestures[0] || !gestures[1] || legacy != 0 {
		t.Fatalf("gesture forwarding: %v legacy=%d", gestures, legacy)
	}
	before := d.Text
	key(ui.Alt, false)
	key(ui.Ctrl|ui.Super, false)
	key(ui.Ctrl|ui.Shift, false)
	key(0, true)
	if len(gestures) != 2 || d.Text != before {
		t.Fatal("alternate/repeated chord submitted or edited")
	}
	key(ui.Shift, false)
	if d.Text != before+"\n" || len(gestures) != 2 {
		t.Fatal("Shift newline changed")
	}
	d.Client.SetMarkedText(nil, "候选", ui.TextInputRange{Start: 2, End: 2})
	before = d.Text
	if key(0, false) || len(gestures) != 2 || d.Text != before {
		t.Fatal("IME Enter was claimed")
	}
	d.Client.UnmarkText()
	// Busy/focus assertions own independent user gestures after the closing key
	// releases, rather than passing because the IME guard masks them.
	d.Client.noteIMEKeyUp(ui.KeyEnter, "Enter")
	d.Preparing = 1
	key(0, false)
	d.Preparing = 0
	d.Sending = true
	key(0, false)
	d.Sending = false
	if len(gestures) != 2 {
		t.Fatal("busy editor submitted")
	}
	other := "other"
	tt := ui.NewTester(func(c *ui.Context) {
		ui.Column(c).FillWidth().Children(func() {
			ui.TextInput(c, &other).Label("Other input")
			View(c, m)
		})
	}, 900, 600)
	if err := tt.Click("Other input"); err != nil {
		t.Fatal(err)
	}
	tt.Key(0, ui.KeyEnter)
	if len(gestures) != 2 || !tt.Focused("Other input") {
		t.Fatal("composer stole foreign Enter/focus")
	}
	if err := tt.Click(composerText("输入草稿", "Composer draft")); err != nil {
		t.Fatal(err)
	}
	tt.Key(otherMod, ui.KeyEnter)
	if len(gestures) != 2 {
		t.Fatalf("opposite OS modifier submitted via tester: %v", gestures)
	}
	tt.Key(ui.Cmd, ui.KeyEnter)
	if len(gestures) != 3 || !gestures[2] {
		t.Fatalf("shipped native Mod+Enter: %v", gestures)
	}
	if err := tt.Click(i18n.T(i18n.KeyComposerSend)); err != nil {
		t.Fatal(err)
	}
	if len(gestures) != 4 || gestures[3] {
		t.Fatalf("primary button differs from plain Enter: %v", gestures)
	}
}
