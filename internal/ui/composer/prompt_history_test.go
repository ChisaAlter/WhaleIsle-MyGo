package composer

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
	"whaleisle/internal/dsh/api"
	"whaleisle/internal/store/session"
	"whaleisle/internal/ui/i18n"
)

func userTextMsg(body string) session.Message {
	return session.Message{Kind: session.MessageKindText, Role: "user", Body: body}
}

func assistantTextMsg(body string) session.Message {
	return session.Message{Kind: session.MessageKindText, Role: "assistant", Body: body}
}

func TestPromptHistoryHybridMergeDedupAndCapacity(t *testing.T) {
	d := NewDraftState("")
	loaded := []session.Message{
		userTextMsg("first"),
		assistantTextMsg("reply 1"),
		userTextMsg("   \n\t "),
		userTextMsg("second"),
		userTextMsg("second"), // consecutive duplicate in loaded messages
		{Kind: session.MessageKindTool, Role: "user", Body: "ignored tool"},
		userTextMsg("third"),
	}

	// Reopened session with no local sends yet: reverse chronological order.
	got := d.promptHistoryEntries(loaded)
	want := []string{"third", "second", "first"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("loaded-only entries = %v, want %v", got, want)
	}

	// Local send before Host echoes it back into Snapshot.Messages.
	d.RecordPromptHistory("fourth")
	got = d.promptHistoryEntries(loaded)
	want = []string{"fourth", "third", "second", "first"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("pre-echo entries = %v, want %v", got, want)
	}

	// Host echoes "fourth", then user sends "fifth".
	loaded = append(loaded, userTextMsg("fourth"))
	got = d.promptHistoryEntries(loaded)
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("post-echo entries = %v, want %v", got, want)
	}
	d.RecordPromptHistory("fifth")
	loaded = append(loaded, userTextMsg("fifth"))
	got = d.promptHistoryEntries(loaded)
	want = []string{"fifth", "fourth", "third", "second", "first"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("multi-echo overlap entries = %v, want %v", got, want)
	}

	// Whitespace-only and consecutive duplicate sends are ignored.
	d.RecordPromptHistory("   ")
	d.RecordPromptHistory("fifth")
	got = d.promptHistoryEntries(loaded)
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("after blank/dup entries = %v, want %v", got, want)
	}

	// Local ring buffer caps at 50 entries.
	ring := NewDraftState("")
	for i := 1; i <= 60; i++ {
		ring.RecordPromptHistory(fmt.Sprintf("prompt-%02d", i))
	}
	entries := ring.promptHistoryEntries(nil)
	if len(entries) != promptHistoryCapacity {
		t.Fatalf("ring buffer len = %d, want %d", len(entries), promptHistoryCapacity)
	}
	if entries[0] != "prompt-60" || entries[len(entries)-1] != "prompt-11" {
		t.Fatalf("ring buffer bounds = [%q .. %q], want [prompt-60 .. prompt-11]", entries[0], entries[len(entries)-1])
	}
}

func TestPromptHistoryStashAndRestoreReferences(t *testing.T) {
	liveText := "review @internal/ui/composer/draft_navigation.go please"
	d := NewDraftState(liveText)
	d.Client.Sync()
	if len(d.Client.references) != 1 {
		t.Fatalf("expected 1 inline reference in live draft, got %+v", d.Client.references)
	}
	wantRefs := append([]draftReference(nil), d.Client.references...)

	m := Model{
		Draft:     &d.Text,
		State:     d,
		TextInput: d.Client,
		Snapshot:  session.ViewState{SelectedID: "s1", Messages: []session.Message{userTextMsg("older one"), userTextMsg("recent @main.go")}},
	}
	key := func(k ui.Key) bool {
		return draftInputEvent(d.Client, m, ui.InputEvent{Kind: ui.InputKeyDown, Key: k})
	}

	if !key(ui.KeyUp) {
		t.Fatal("first Up did not recall history")
	}
	if d.Text != "recent @main.go" {
		t.Fatalf("first Up text = %q, want %q", d.Text, "recent @main.go")
	}
	if cur, total, active := d.PromptHistoryPosition(m.Snapshot.Messages); !active || cur != 1 || total != 2 {
		t.Fatalf("position = (%d,%d,%v), want (1,2,true)", cur, total, active)
	}
	if len(d.Client.references) != 1 {
		t.Fatalf("recalled prompt did not parse inline reference: %+v", d.Client.references)
	}

	if !key(ui.KeyUp) {
		t.Fatal("second Up did not step to older entry")
	}
	if d.Text != "older one" {
		t.Fatalf("second Up text = %q, want %q", d.Text, "older one")
	}
	if cur, total, active := d.PromptHistoryPosition(m.Snapshot.Messages); !active || cur != 2 || total != 2 {
		t.Fatalf("position = (%d,%d,%v), want (2,2,true)", cur, total, active)
	}

	// Stepping past oldest stays at oldest without wrapping.
	if !key(ui.KeyUp) || d.Text != "older one" {
		t.Fatalf("Up at oldest = %q", d.Text)
	}

	// Step forward to newest history item.
	if !key(ui.KeyDown) || d.Text != "recent @main.go" {
		t.Fatalf("Down to newest = %q", d.Text)
	}

	// Step forward past newest restores stashed draft and exact @ references.
	if !key(ui.KeyDown) {
		t.Fatal("Down past newest did not restore stashed draft")
	}
	if d.Text != liveText {
		t.Fatalf("restored text = %q, want %q", d.Text, liveText)
	}
	if d.promptHistoryBrowsing() {
		t.Fatal("history browsing should be inactive after restoring draft")
	}
	if len(d.Client.references) != len(wantRefs) || d.Client.references[0] != wantRefs[0] {
		t.Fatalf("restored references = %+v, want %+v", d.Client.references, wantRefs)
	}
}

func TestPromptHistoryExitsOnEditPasteAndUndo(t *testing.T) {
	msgs := []session.Message{userTextMsg("old prompt")}

	t.Run("character-edit", func(t *testing.T) {
		d := NewDraftState("draft")
		m := Model{Draft: &d.Text, State: d, TextInput: d.Client, Snapshot: session.ViewState{Messages: msgs}}
		draftInputEvent(d.Client, m, ui.InputEvent{Kind: ui.InputKeyDown, Key: ui.KeyUp})
		if !d.promptHistoryBrowsing() {
			t.Fatal("expected history browsing active")
		}
		d.Client.ReplaceText(nil, "!")
		d.syncPromptHistory(msgs)
		if d.promptHistoryBrowsing() {
			t.Fatal("expected edit to exit history browsing")
		}
		if d.Text != "old prompt!" {
			t.Fatalf("edited text = %q, want %q", d.Text, "old prompt!")
		}
	})

	t.Run("paste-and-delete-edit", func(t *testing.T) {
		d := NewDraftState("draft")
		m := Model{Draft: &d.Text, State: d, TextInput: d.Client, Snapshot: session.ViewState{Messages: msgs}}
		draftInputEvent(d.Client, m, ui.InputEvent{Kind: ui.InputKeyDown, Key: ui.KeyUp})
		r := d.Client.target(nil)
		d.Client.ReplaceText(&r, " pasted")
		d.syncPromptHistory(msgs)
		if d.promptHistoryBrowsing() {
			t.Fatal("expected paste to exit history browsing")
		}
		if d.Text != "old prompt pasted" {
			t.Fatalf("pasted text = %q, want %q", d.Text, "old prompt pasted")
		}

		// Backspace also exits history browsing and preserves edited content.
		draftInputEvent(d.Client, m, ui.InputEvent{Kind: ui.InputKeyDown, Key: ui.KeyUp})
		if !d.promptHistoryBrowsing() {
			t.Fatal("expected history browsing before backspace")
		}
		draftInputEvent(d.Client, m, ui.InputEvent{Kind: ui.InputKeyDown, Key: ui.KeyBackspace})
		d.syncPromptHistory(msgs)
		if d.promptHistoryBrowsing() {
			t.Fatal("expected backspace to exit history browsing")
		}
		if d.Text != "old promp" {
			t.Fatalf("after backspace text = %q, want %q", d.Text, "old promp")
		}
	})

	t.Run("undo-command", func(t *testing.T) {
		d := NewDraftState("")
		d.Client.ReplaceText(nil, "typed")
		m := Model{Draft: &d.Text, State: d, TextInput: d.Client, Snapshot: session.ViewState{Messages: msgs}}
		draftInputEvent(d.Client, m, ui.InputEvent{Kind: ui.InputKeyDown, Key: ui.KeyUp})
		if !d.promptHistoryBrowsing() || d.Text != "old prompt" {
			t.Fatalf("before undo: active=%v text=%q", d.promptHistoryBrowsing(), d.Text)
		}
		if !draftInputEvent(d.Client, m, ui.InputEvent{Kind: ui.InputKeyDown, Key: ui.KeyZ, Mods: ui.Cmd}) {
			t.Fatal("expected Cmd+Z undo to succeed")
		}
		if d.promptHistoryBrowsing() {
			t.Fatal("expected undo to exit history browsing")
		}
	})
}

func TestPromptHistorySendPathsRecordAndResetCursor(t *testing.T) {
	t.Run("detached-send", func(t *testing.T) {
		d := NewDraftState("detached prompt")
		if _, ok := d.BeginDetachedSend(); !ok {
			t.Fatal("BeginDetachedSend failed")
		}
		m := Model{Draft: &d.Text, State: d, TextInput: d.Client}
		draftInputEvent(d.Client, m, ui.InputEvent{Kind: ui.InputKeyDown, Key: ui.KeyUp})
		if d.Text != "detached prompt" {
			t.Fatalf("recalled detached prompt = %q", d.Text)
		}
	})

	t.Run("exclusive-complete-send", func(t *testing.T) {
		d := NewDraftState("/compact now")
		id := d.BeginExclusiveSubmission("req-1", "s1", d.Text, nil, 0)
		d.CompleteDetachedSend(id, nil, nil)
		if d.Text != "" {
			t.Fatalf("expected cleared draft, got %q", d.Text)
		}
		m := Model{Draft: &d.Text, State: d, TextInput: d.Client}
		draftInputEvent(d.Client, m, ui.InputEvent{Kind: ui.InputKeyDown, Key: ui.KeyUp})
		if d.Text != "/compact now" {
			t.Fatalf("recalled exclusive prompt = %q", d.Text)
		}
	})

	t.Run("direct-enter-onsend-and-slash", func(t *testing.T) {
		d := NewDraftState("direct send")
		var sent, slashed string
		m := Model{
			Draft:     &d.Text,
			State:     d,
			TextInput: d.Client,
			OnSend:    func(s string) { sent = s },
			OnExecuteSlash: func(_ context.Context, line string) {
				slashed = line
			},
		}
		draftInputEvent(d.Client, m, ui.InputEvent{Kind: ui.InputKeyDown, Key: ui.KeyEnter})
		if sent != "direct send" || d.Text != "" {
			t.Fatalf("direct send: sent=%q draft=%q", sent, d.Text)
		}
		d.Text = "/help"
		d.Client.Sync()
		draftInputEvent(d.Client, m, ui.InputEvent{Kind: ui.InputKeyDown, Key: ui.KeyEnter})
		if slashed != "/help" || d.Text != "" {
			t.Fatalf("slash send: slashed=%q draft=%q", slashed, d.Text)
		}
		draftInputEvent(d.Client, m, ui.InputEvent{Kind: ui.InputKeyDown, Key: ui.KeyUp})
		if d.Text != "/help" {
			t.Fatalf("first Up = %q, want /help", d.Text)
		}
		draftInputEvent(d.Client, m, ui.InputEvent{Kind: ui.InputKeyDown, Key: ui.KeyUp})
		if d.Text != "direct send" {
			t.Fatalf("second Up = %q, want direct send", d.Text)
		}
	})
}

func TestPromptHistoryKeyboardPriorityAndGuards(t *testing.T) {
	msgs := []session.Message{userTextMsg("history entry")}

	t.Run("multiline-internal-navigation-wins", func(t *testing.T) {
		d := NewDraftState("line1\nline2\nline3")
		d.Client.SetSelectionUTF16(8, 8) // middle line ("line2")
		m := Model{Draft: &d.Text, State: d, TextInput: d.Client, Snapshot: session.ViewState{Messages: msgs}}

		// Middle line Up moves to line1, does NOT recall history.
		draftInputEvent(d.Client, m, ui.InputEvent{Kind: ui.InputKeyDown, Key: ui.KeyUp})
		if d.promptHistoryBrowsing() || d.Text != "line1\nline2\nline3" {
			t.Fatalf("middle-line Up triggered history: active=%v text=%q", d.promptHistoryBrowsing(), d.Text)
		}
		// Now on line1: Up recalls history.
		draftInputEvent(d.Client, m, ui.InputEvent{Kind: ui.InputKeyDown, Key: ui.KeyUp})
		if !d.promptHistoryBrowsing() || d.Text != "history entry" {
			t.Fatalf("first-line Up failed to recall history: active=%v text=%q", d.promptHistoryBrowsing(), d.Text)
		}
	})

	t.Run("ime-composing-blocks-history", func(t *testing.T) {
		d := NewDraftState("")
		d.Client.SetMarkedText(nil, "ni", ui.TextInputRange{Start: 2, End: 2})
		m := Model{Draft: &d.Text, State: d, TextInput: d.Client, Snapshot: session.ViewState{Messages: msgs}}
		if draftInputEvent(d.Client, m, ui.InputEvent{Kind: ui.InputKeyDown, Key: ui.KeyUp}) {
			t.Fatal("IME composing should not be consumed by history")
		}
		if d.promptHistoryBrowsing() {
			t.Fatal("IME composing triggered history")
		}
	})

	t.Run("suggest-popup-wins-over-history", func(t *testing.T) {
		for _, trigger := range []string{"/", "@r"} {
			d, m, _ := suggestionFixture(trigger)
			m.Snapshot.SlashCommands = []api.ListResultItem2{
				{Name: "goal", Input: &api.ListResultItem2Input{Hint: "Goal"}},
				{Name: "compact", Input: &api.ListResultItem2Input{Hint: "Compact"}},
			}
			m.Snapshot.Messages = msgs
			if !draftInputEvent(d.Client, m, ui.InputEvent{Kind: ui.InputKeyDown, Key: ui.KeyDown}) {
				t.Fatalf("suggest %q Down not handled", trigger)
			}
			if *m.SuggestList.Selected != 1 || d.promptHistoryBrowsing() {
				t.Fatalf("suggest %q Down: sel=%d browsing=%v", trigger, *m.SuggestList.Selected, d.promptHistoryBrowsing())
			}
			if !draftInputEvent(d.Client, m, ui.InputEvent{Kind: ui.InputKeyDown, Key: ui.KeyUp}) {
				t.Fatalf("suggest %q Up not handled", trigger)
			}
			if *m.SuggestList.Selected != 0 || d.promptHistoryBrowsing() || d.Text != trigger {
				t.Fatalf("suggest %q Up stole event into history: sel=%d browsing=%v text=%q", trigger, *m.SuggestList.Selected, d.promptHistoryBrowsing(), d.Text)
			}
		}
	})

	t.Run("model-and-permission-command-block-history", func(t *testing.T) {
		d := NewDraftState("")
		d.ModelCommand = ModelCommandState{Open: true, SessionID: "s1"}
		m := Model{Draft: &d.Text, State: d, TextInput: d.Client, Snapshot: session.ViewState{SelectedID: "s1", Messages: msgs}}
		draftInputEvent(d.Client, m, ui.InputEvent{Kind: ui.InputKeyDown, Key: ui.KeyUp})
		if d.promptHistoryBrowsing() {
			t.Fatal("ModelCommand open should block history")
		}
		d.ModelCommand.Open = false
		d.PermissionCommand = ModelCommandState{Open: true, SessionID: "s1"}
		draftInputEvent(d.Client, m, ui.InputEvent{Kind: ui.InputKeyDown, Key: ui.KeyUp})
		if d.promptHistoryBrowsing() {
			t.Fatal("PermissionCommand open should block history")
		}
	})

	t.Run("edit-seq-protects-message-reedit-and-stashed-text", func(t *testing.T) {
		d := NewDraftState("original live draft")
		if !d.BeginEdit("s1", 42, "editing old message") {
			t.Fatal("BeginEdit failed")
		}
		m := Model{Draft: &d.Text, State: d, TextInput: d.Client, Editing: true, Snapshot: session.ViewState{SelectedID: "s1", Messages: msgs}}
		draftInputEvent(d.Client, m, ui.InputEvent{Kind: ui.InputKeyDown, Key: ui.KeyUp})
		if d.promptHistoryBrowsing() {
			t.Fatal("EditSeq > 0 must disable prompt history")
		}
		if d.Text != "editing old message" || d.stashedText != "original live draft" {
			t.Fatalf("EditSeq corrupted draft/stash: text=%q stash=%q", d.Text, d.stashedText)
		}
	})

	t.Run("esc-esc-stop-sequence-unaffected-while-browsing", func(t *testing.T) {
		d := NewDraftState("")
		stops := 0
		m := Model{
			Draft:     &d.Text,
			State:     d,
			TextInput: d.Client,
			OnStop:    func() { stops++ },
			Snapshot: session.ViewState{
				SelectedID:     "s1",
				ClientReady:    true,
				PromptBusy:     true,
				StopSequenceMS: 600,
				StopTurnSeq:    1,
				Items:          []session.Item{{SessionID: "s1", Running: true}},
				Messages:       msgs,
			},
		}
		draftInputEvent(d.Client, m, ui.InputEvent{Kind: ui.InputKeyDown, Key: ui.KeyUp})
		if !d.promptHistoryBrowsing() {
			t.Fatal("expected history browsing")
		}
		draftInputEvent(d.Client, m, ui.InputEvent{Kind: ui.InputKeyDown, Key: ui.KeyEscape})
		draftInputEvent(d.Client, m, ui.InputEvent{Kind: ui.InputKeyUp, Key: ui.KeyEscape})
		draftInputEvent(d.Client, m, ui.InputEvent{Kind: ui.InputKeyDown, Key: ui.KeyEscape})
		if stops != 1 {
			t.Fatalf("Esc Esc stops = %d, want 1", stops)
		}
	})

	t.Run("save-draft-excludes-prompt-history", func(t *testing.T) {
		d := NewDraftState("unsent")
		d.RecordPromptHistory("secret local history")
		raw := d.SaveDraft()
		if strings.Contains(string(raw), "secret local history") {
			t.Fatalf("SaveDraft leaked prompt history into JSON: %s", raw)
		}
		var obj map[string]json.RawMessage
		if err := json.Unmarshal(raw, &obj); err != nil {
			t.Fatal(err)
		}
		restored, err := RestoreDraftChecked(raw)
		if err != nil || restored.Text != "unsent" {
			t.Fatalf("RestoreDraftChecked = (%+v, %v)", restored, err)
		}
	})
}

func TestPromptHistoryToolbarIndicatorAndChildEditorIsolation(t *testing.T) {
	prev := i18n.Locale()
	t.Cleanup(func() { i18n.SetLocale(prev) })

	for _, tc := range []struct {
		locale      string
		wantCounter string
		wantRestore string
	}{
		{i18n.LocaleZH, "历史 1/2", "恢复草稿"},
		{i18n.LocaleEN, "History 1/2", "Restore draft"},
	} {
		t.Run("main-composer-"+tc.locale, func(t *testing.T) {
			i18n.SetLocale(tc.locale)
			d := NewDraftState("my live draft")
			m := permissionModelFixture()
			m.Draft = &d.Text
			m.State = d
			m.TextInput = d.Client
			m.UseTextInputClient = true
			m.Snapshot.Messages = []session.Message{
				userTextMsg("first prompt"),
				userTextMsg("second prompt"),
			}

			tt := ui.NewTester(func(c *ui.Context) { View(c, m) }, 640, 260)
			if _, ok := tt.Find(tc.wantCounter); ok {
				t.Fatalf("history indicator should be hidden before Up")
			}

			if !draftInputEvent(d.Client, m, ui.InputEvent{Kind: ui.InputKeyDown, Key: ui.KeyUp}) {
				t.Fatal("Up did not recall history")
			}
			tt.Frame()

			counterRect, okCounter := tt.Find(tc.wantCounter)
			restoreRect, okRestore := tt.Find(tc.wantRestore)
			sendRect, okSend := tt.Find(i18n.T(i18n.KeyComposerSend))
			if !okCounter || !okRestore || !okSend {
				t.Fatalf("missing indicator seats: counter=%v restore=%v send=%v texts=%v", okCounter, okRestore, okSend, tt.Texts())
			}
			mid := func(r ui.Rect) float32 { return r.Y + r.H/2 }
			if diff := mid(counterRect) - mid(sendRect); diff > 4 || diff < -4 {
				t.Fatalf("counter not on toolbar row: counter=%+v send=%+v", counterRect, sendRect)
			}
			if diff := mid(restoreRect) - mid(sendRect); diff > 4 || diff < -4 {
				t.Fatalf("restore button not on toolbar row: restore=%+v send=%+v", restoreRect, sendRect)
			}
			if restoreRect.X+restoreRect.W > sendRect.X {
				t.Fatalf("restore button overlaps send button: restore=%+v send=%+v", restoreRect, sendRect)
			}

			if err := tt.Click(tc.wantRestore); err != nil {
				t.Fatalf("click restore button: %v", err)
			}
			tt.Frame()
			if d.Text != "my live draft" || d.promptHistoryBrowsing() {
				t.Fatalf("restore click failed: text=%q browsing=%v", d.Text, d.promptHistoryBrowsing())
			}
			if _, ok := tt.Find(tc.wantCounter); ok {
				t.Fatalf("history indicator should hide after restore")
			}
		})
	}

	t.Run("child-editor-isolated-history-and-toolbar", func(t *testing.T) {
		i18n.SetLocale(i18n.LocaleZH)
		childDraft := NewDraftState("child live")
		mainDraft := NewDraftState("")
		mainDraft.RecordPromptHistory("main only prompt")

		childSnap := session.ViewState{
			SelectedID: "child-1",
			Messages:   []session.Message{userTextMsg("child loaded prompt")},
		}
		v := ChildEditorModel{
			Snapshot: childSnap,
			Draft:    childDraft,
			OnSend:   func(string) {},
		}
		tt := ui.NewTester(func(c *ui.Context) { ChildEditor(c, v) }, 480, 220)

		// ChildEditor sets Editing=true with Child=true, EditSeq=0: history must still work!
		childModel := Model{Draft: &childDraft.Text, State: childDraft, TextInput: childDraft.Client, Editing: true, Child: true, Snapshot: childSnap}
		if !draftInputEvent(childDraft.Client, childModel, ui.InputEvent{Kind: ui.InputKeyDown, Key: ui.KeyUp}) {
			t.Fatal("ChildEditor Up did not recall child history")
		}
		if childDraft.Text != "child loaded prompt" {
			t.Fatalf("ChildEditor recalled %q, want %q (must not see main history)", childDraft.Text, "child loaded prompt")
		}
		tt.Frame()
		if _, ok := tt.Find("历史 1/1"); !ok {
			t.Fatalf("ChildEditor toolbar missing history counter in %v", tt.Texts())
		}
		if err := tt.Click("恢复草稿"); err != nil {
			t.Fatalf("ChildEditor restore click failed: %v", err)
		}
		tt.Frame()
		if childDraft.Text != "child live" || childDraft.promptHistoryBrowsing() {
			t.Fatalf("ChildEditor restore failed: text=%q browsing=%v", childDraft.Text, childDraft.promptHistoryBrowsing())
		}
	})
}
