package settings

import (
	"errors"
	"strings"
	"testing"

	"whaleisle/internal/shortcuts"

	"github.com/egoist/mygo/ui"
)

func TestShortcutRecorderKeyOwnership(t *testing.T) {
	raw, ok := recordedShortcutChord(ui.InputEvent{Kind: ui.InputKeyDown, Key: ui.KeyF5, Mods: ui.Cmd | ui.Shift})
	if !ok || raw != "Mod+Shift+F5" {
		t.Fatal(raw, ok)
	}
	for _, ev := range []ui.InputEvent{{Kind: ui.InputText, Text: "F5"}, {Kind: ui.InputCompose, Text: "拼音"}, {Kind: ui.InputKeyDown, Key: ui.KeyF5}, {Kind: ui.InputKeyDown, Key: ui.KeyF5, Mods: ui.Cmd, Repeat: true}, {Kind: ui.InputKeyDown, Key: ui.KeyEscape, Mods: ui.Cmd}} {
		if _, ok := recordedShortcutChord(ev); ok {
			t.Fatalf("captured %+v", ev)
		}
	}
}

func countTextOccurrences(texts []string, substr string) int {
	n := 0
	for _, s := range texts {
		if strings.Contains(s, substr) {
			n++
		}
	}
	return n
}

func TestShortcutInlineEditorShowsValidationErrorsWhileRecording(t *testing.T) {
	t.Run("conflict-error", func(t *testing.T) {
		writes := 0
		e := shortcuts.NewEditor(nil, nil, func(map[string]string) error {
			writes++
			return nil
		})
		e.SetDescribe(func(id, raw string) string {
			if id == "settings.open" && raw != "" {
				return "已被「新建会话」占用"
			}
			return ""
		})
		tt := shortcutDialogFixture(t, e, 900, 800)
		if err := tt.Click("shortcut-settings.open"); err != nil {
			t.Fatal(err)
		}
		tt.PhysicalKeyDown("F9", ui.KeyF9, ui.Cmd, false, false, false)
		tt.PhysicalKeyUp("F9", ui.KeyF9, ui.Cmd, false)
		tt.Frame()

		if e.Recording != "settings.open" {
			t.Fatalf("recording cleared on conflict: %q", e.Recording)
		}
		if writes != 0 {
			t.Fatalf("conflict persisted: %d", writes)
		}
		if got := countTextOccurrences(tt.Texts(), "已被「新建会话」占用"); got != 1 {
			t.Fatalf("expected conflict error rendered once while recording, got %d in %v", got, tt.Texts())
		}
		if _, ok := tt.Find("review-shortcuts"); ok {
			t.Fatal("validation error should not render review-shortcuts")
		}
		if _, ok := tt.Find("retry-shortcuts"); ok {
			t.Fatal("validation error should not render retry-shortcuts")
		}
		if tt.HasText("没能保存这个快捷键，请重试。") {
			t.Fatal("validation error should not render settingsFailureLine")
		}
	})

	t.Run("unsupported-key-and-too-many-keys", func(t *testing.T) {
		writes := 0
		e := shortcuts.NewEditor(nil, nil, func(map[string]string) error {
			writes++
			return nil
		})
		tt := shortcutDialogFixture(t, e, 900, 800)
		if err := tt.Click("shortcut-settings.open"); err != nil {
			t.Fatal(err)
		}
		// Missing key code -> unsupported key error shown inline while recording.
		tt.PhysicalKeyDown("", ui.KeyF10, ui.Cmd, false, false, false)
		tt.Frame()
		if e.Recording != "settings.open" {
			t.Fatalf("recording cleared on unsupported key: %q", e.Recording)
		}
		if got := countTextOccurrences(tt.Texts(), "暂不支持这个按键。"); got != 1 {
			t.Fatalf("expected unsupported key error once, got %d in %v", got, tt.Texts())
		}
		if _, ok := tt.Find("retry-shortcuts"); ok {
			t.Fatal("unsupported key error should not render retry-shortcuts")
		}

		// Hold 3 non-modifier keys -> >2 keys error shown inline while recording.
		tt.PhysicalKeyDown("F9", ui.KeyF9, ui.Cmd, false, false, false)
		tt.PhysicalKeyDown("F10", ui.KeyF10, ui.Cmd, false, false, false)
		tt.PhysicalKeyDown("F11", ui.KeyF11, ui.Cmd, false, false, false)
		tt.Frame()
		if got := countTextOccurrences(tt.Texts(), "最多同时按下两个非修饰键。请松开后重试。"); got != 1 {
			t.Fatalf("expected >2 keys error once, got %d in %v", got, tt.Texts())
		}
		if _, ok := tt.Find("retry-shortcuts"); ok {
			t.Fatal(">2 keys error should not render retry-shortcuts")
		}
		if writes != 0 {
			t.Fatalf("invalid keys persisted: %d", writes)
		}
	})
}

func TestShortcutInlineEditorShowsPersistenceFailureWithReviewAndRetry(t *testing.T) {
	failWrite := true
	writes := 0
	e := shortcuts.NewEditor(nil, nil, func(map[string]string) error {
		writes++
		if failWrite {
			return errors.New("stale revision")
		}
		return nil
	})
	tt := shortcutDialogFixture(t, e, 900, 800)
	if err := tt.Click("shortcut-settings.open"); err != nil {
		t.Fatal(err)
	}
	tt.PhysicalKeyDown("F9", ui.KeyF9, ui.Cmd, false, false, false)
	tt.PhysicalKeyUp("F9", ui.KeyF9, ui.Cmd, false)
	tt.Frame()

	if e.Recording != "settings.open" || writes != 1 {
		t.Fatalf("expected recording to remain active after failed write: recording=%q writes=%d", e.Recording, writes)
	}
	if !tt.HasText("没能保存这个快捷键，请重试。") {
		t.Fatalf("expected settingsFailureLine while recording, got %v", tt.Texts())
	}
	if _, ok := tt.Find("review-shortcuts"); !ok {
		t.Fatalf("expected review-shortcuts button on persistence failure, got %v", tt.Texts())
	}
	if _, ok := tt.Find("retry-shortcuts"); !ok {
		t.Fatalf("expected retry-shortcuts button on persistence failure, got %v", tt.Texts())
	}

	// Retry succeeds once persistence recovers.
	failWrite = false
	if err := tt.Click("retry-shortcuts"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if writes != 2 || e.Recording != "" || e.Err != "" {
		t.Fatalf("retry did not save cleanly: writes=%d recording=%q err=%q", writes, e.Recording, e.Err)
	}
}

func TestShortcutRecorderTabMovesFocusWithoutPersisting(t *testing.T) {
	writes := 0
	e := shortcuts.NewEditor(map[string]string{"session.new": "Mod+N"}, nil, func(map[string]string) error {
		writes++
		return nil
	})
	tt := shortcutDialogFixture(t, e, 900, 800)
	if err := tt.Click("shortcut-settings.open"); err != nil {
		t.Fatal(err)
	}
	if !tt.Focused("capture-settings.open") {
		t.Fatalf("recorder did not take focus: %v", tt.Texts())
	}

	// Tab moves focus away from the recorder without saving bare Tab.
	tt.PhysicalKeyDown("Tab", ui.KeyTab, 0, false, false, false)
	tt.PhysicalKeyUp("Tab", ui.KeyTab, 0, false)
	tt.Frame()
	if tt.Focused("capture-settings.open") {
		t.Fatal("Tab did not move focus out of the recorder")
	}
	if writes != 0 || e.Err != "" {
		t.Fatalf("Tab triggered persistence or error: writes=%d err=%q", writes, e.Err)
	}

	// Shift+Tab moves focus back to the recorder without saving Shift+Tab.
	tt.PhysicalKeyDown("Tab", ui.KeyTab, ui.Shift, false, false, false)
	tt.PhysicalKeyUp("Tab", ui.KeyTab, ui.Shift, false)
	tt.Frame()
	if !tt.Focused("capture-settings.open") {
		t.Fatal("Shift+Tab did not return focus to the recorder")
	}
	if writes != 0 || e.Err != "" {
		t.Fatalf("Shift+Tab triggered persistence or error: writes=%d err=%q", writes, e.Err)
	}
}
