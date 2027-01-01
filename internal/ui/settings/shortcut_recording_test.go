package settings

import (
	"errors"
	"fmt"
	"runtime"
	"strings"
	"testing"

	"whaleisle/internal/shortcutprefs"
	"whaleisle/internal/shortcuts"
	"whaleisle/internal/ui/i18n"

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

func TestShortcutInlineExitPathsRollbackFailedDraftAndRestoreBadgeAndCount(t *testing.T) {
	exitModes := []struct {
		name   string
		cancel func(t *testing.T, tt *ui.Tester)
	}{
		{
			name: "close-button",
			cancel: func(t *testing.T, tt *ui.Tester) {
				t.Helper()
				if err := tt.Click(providerCopy("关闭快捷键", "Close keyboard shortcuts")); err != nil {
					t.Fatal(err)
				}
			},
		},
		{
			name: "escape",
			cancel: func(t *testing.T, tt *ui.Tester) {
				t.Helper()
				tt.Key(0, ui.KeyEscape)
			},
		},
		{
			name: "row-label",
			cancel: func(t *testing.T, tt *ui.Tester) {
				t.Helper()
				if _, ok := tt.Find("review-shortcuts"); ok {
					if err := tt.Click("review-shortcuts"); err != nil {
						t.Fatal(err)
					}
					tt.Frame()
				}
				if err := tt.Click("shortcut-settings.open"); err != nil {
					t.Fatal(err)
				}
			},
		},
		{
			name: "switch-row",
			cancel: func(t *testing.T, tt *ui.Tester) {
				t.Helper()
				if err := tt.Click("shortcut-session.new"); err != nil {
					t.Fatal(err)
				}
			},
		},
		{
			name: "reset-all",
			cancel: func(t *testing.T, tt *ui.Tester) {
				t.Helper()
				if err := tt.Click("reset-shortcuts"); err != nil {
					t.Fatal(err)
				}
			},
		},
	}

	for _, mode := range exitModes {
		t.Run("persistence-failure-"+mode.name, func(t *testing.T) {
			e := shortcuts.NewEditor(map[string]string{"session.new": "Mod+Alt+F12"}, nil, func(map[string]string) error {
				return errors.New("stale revision")
			})
			e.SetReload(func() (map[string]string, error) {
				return e.Active(), nil
			})
			tt := shortcutDialogFixture(t, e, 900, 800)
			if shortcutModifiedCount(e) != 1 {
				t.Fatalf("unexpected initial modified count: %d", shortcutModifiedCount(e))
			}

			if err := tt.Click("shortcut-settings.open"); err != nil {
				t.Fatal(err)
			}
			tt.PhysicalKeyDown("F9", ui.KeyF9, ui.Cmd, false, false, false)
			tt.PhysicalKeyUp("F9", ui.KeyF9, ui.Cmd, false)
			tt.Frame()

			if shortcutModifiedCount(e) != 2 || !tt.HasText("2 项已自定义") {
				t.Fatalf("failed persistence draft did not bump count while armed: count=%d texts=%v", shortcutModifiedCount(e), tt.Texts())
			}

			mode.cancel(t, tt)
			for range 2 {
				tt.Frame()
			}

			if *e.Draft("settings.open") != e.Active()["settings.open"] {
				t.Fatalf("%s did not roll back draft: got %q, want %q", mode.name, *e.Draft("settings.open"), e.Active()["settings.open"])
			}
			if e.Err != "" {
				t.Fatalf("%s left error set: %q", mode.name, e.Err)
			}
			if shortcutModifiedCount(e) != 1 || !tt.HasText("1 项已自定义") {
				t.Fatalf("%s did not restore customized count: count=%d texts=%v", mode.name, shortcutModifiedCount(e), tt.Texts())
			}
			if !tt.HasText(shortcuts.FormatDisplay(e.Active()["settings.open"])) {
				t.Fatalf("%s did not restore original key badge: texts=%v", mode.name, tt.Texts())
			}
			if mode.name != "switch-row" && mode.name != "reset-all" && e.Dirty() {
				t.Fatalf("%s left editor dirty after rollback", mode.name)
			}
		})

		t.Run("validation-conflict-"+mode.name, func(t *testing.T) {
			e := shortcuts.NewEditor(map[string]string{"session.new": "Mod+Alt+F12"}, nil, func(map[string]string) error {
				return nil
			})
			e.SetDescribe(func(id, raw string) string {
				if id == "settings.open" && raw != "" {
					return "已被「新建对话」占用"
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

			// Validation rejection must not pollute draft or customized count even before cancelling.
			if *e.Draft("settings.open") != e.Active()["settings.open"] {
				t.Fatalf("validation conflict mutated draft: got %q, want %q", *e.Draft("settings.open"), e.Active()["settings.open"])
			}
			if shortcutModifiedCount(e) != 1 || !tt.HasText("1 项已自定义") {
				t.Fatalf("validation conflict polluted customized count: count=%d", shortcutModifiedCount(e))
			}

			mode.cancel(t, tt)
			for range 2 {
				tt.Frame()
			}
			if e.Err != "" {
				t.Fatalf("%s left validation error set: %q", mode.name, e.Err)
			}
			if shortcutModifiedCount(e) != 1 {
				t.Fatalf("%s changed customized count: %d", mode.name, shortcutModifiedCount(e))
			}
			if mode.name != "switch-row" && mode.name != "reset-all" && e.Dirty() {
				t.Fatalf("%s left editor dirty", mode.name)
			}
		})
	}
}

func TestShortcutInlineRestoreDefaultFailureKeepsEditorAndSupportsRetryOrRollback(t *testing.T) {
	t.Run("retry-succeeds-with-reset-sentinel", func(t *testing.T) {
		failWrite := true
		patches := []map[string]string{}
		e := shortcuts.NewEditor(map[string]string{"settings.open": "Mod+Alt+F12"}, nil, func(p map[string]string) error {
			cp := map[string]string{}
			for k, v := range p {
				cp[k] = v
			}
			patches = append(patches, cp)
			if failWrite {
				return errors.New("stale revision")
			}
			return nil
		})
		e.UseShared(nil)
		tt := shortcutDialogFixture(t, e, 900, 800)

		if err := tt.Click("shortcut-settings.open"); err != nil {
			t.Fatal(err)
		}
		if err := tt.Click("default-settings.open"); err != nil {
			t.Fatal(err)
		}
		tt.Frame()

		if _, ok := tt.Find("capture-settings.open"); !ok {
			t.Fatalf("restore-default failure closed inline editor: %v", tt.Texts())
		}
		if !tt.HasText("没能保存这个快捷键，请重试。") {
			t.Fatalf("restore-default failure hid settingsFailureLine: %v", tt.Texts())
		}
		if _, ok := tt.Find("retry-shortcuts"); !ok {
			t.Fatalf("restore-default failure hid retry-shortcuts: %v", tt.Texts())
		}
		if len(patches) != 1 || patches[0]["settings.open"] != "\x00reset" {
			t.Fatalf("expected initial reset sentinel, got %v", patches)
		}

		failWrite = false
		if err := tt.Click("retry-shortcuts"); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
		if len(patches) != 2 || patches[1]["settings.open"] != "\x00reset" {
			t.Fatalf("retry did not preserve reset sentinel: %v", patches)
		}
		if _, ok := tt.Find("capture-settings.open"); ok {
			t.Fatal("successful retry did not close inline editor")
		}
		if e.Err != "" || e.Dirty() {
			t.Fatalf("successful retry left err=%q dirty=%v", e.Err, e.Dirty())
		}
	})

	t.Run("cancel-rolls-back-failed-restore-default", func(t *testing.T) {
		saved := shortcuts.SharedDefaults()
		saved["settings.open"] = "Mod+Alt+F12"
		e := shortcuts.NewEditor(saved, nil, func(map[string]string) error {
			return errors.New("stale revision")
		})
		e.UseShared(nil)
		tt := shortcutDialogFixture(t, e, 900, 800)
		if shortcutModifiedCount(e) != 1 || !tt.HasText("1 项已自定义") {
			t.Fatalf("unexpected initial customized count: %d", shortcutModifiedCount(e))
		}

		if err := tt.Click("shortcut-settings.open"); err != nil {
			t.Fatal(err)
		}
		if err := tt.Click("default-settings.open"); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
		if shortcutModifiedCount(e) != 0 {
			t.Fatalf("failed restore-default did not temporarily show default draft: count=%d", shortcutModifiedCount(e))
		}

		tt.Key(0, ui.KeyEscape)
		for range 2 {
			tt.Frame()
		}
		if *e.Draft("settings.open") != "Mod+Alt+F12" || e.Dirty() || e.Err != "" {
			t.Fatalf("cancel did not roll back failed restore-default: draft=%q dirty=%v err=%q", *e.Draft("settings.open"), e.Dirty(), e.Err)
		}
		if shortcutModifiedCount(e) != 1 || !tt.HasText("1 项已自定义") {
			t.Fatalf("cancel did not restore customized count: %v", tt.Texts())
		}
	})
}

func TestShortcutInlineRemoveFailureKeepsEditorAndHandlesValidationAndPersistence(t *testing.T) {
	t.Run("validation-failure-restores-draft-and-keeps-remove-button", func(t *testing.T) {
		writes := 0
		e := shortcuts.NewEditor(nil, nil, func(map[string]string) error {
			writes++
			return nil
		})
		e.SetDescribe(func(id, raw string) string {
			if id == "settings.open" && raw == "" {
				return "不允许移除此快捷键"
			}
			return ""
		})
		orig := *e.Draft("settings.open")
		tt := shortcutDialogFixture(t, e, 900, 800)

		if err := tt.Click("shortcut-settings.open"); err != nil {
			t.Fatal(err)
		}
		if err := tt.Click("unbind-settings.open"); err != nil {
			t.Fatal(err)
		}
		tt.Frame()

		if writes != 0 {
			t.Fatalf("rejected remove persisted: %d", writes)
		}
		if *e.Draft("settings.open") != orig {
			t.Fatalf("rejected remove left draft mutated: got %q, want %q", *e.Draft("settings.open"), orig)
		}
		if _, ok := tt.Find("unbind-settings.open"); !ok {
			t.Fatal("rejected remove hid the Remove button")
		}
		if !tt.HasText("不允许移除此快捷键") {
			t.Fatalf("rejected remove hid validation error: %v", tt.Texts())
		}
		if _, ok := tt.Find("retry-shortcuts"); ok {
			t.Fatal("validation rejection should not render retry-shortcuts")
		}
	})

	t.Run("persistence-failure-clears-reset-draft-and-supports-retry-or-cancel", func(t *testing.T) {
		failWrite := true
		patches := []map[string]string{}
		e := shortcuts.NewEditor(map[string]string{"settings.open": "Mod+Alt+F12"}, nil, func(p map[string]string) error {
			cp := map[string]string{}
			for k, v := range p {
				cp[k] = v
			}
			patches = append(patches, cp)
			if failWrite {
				return errors.New("stale revision")
			}
			return nil
		})
		e.UseShared(nil)
		tt := shortcutDialogFixture(t, e, 900, 800)

		if err := tt.Click("shortcut-settings.open"); err != nil {
			t.Fatal(err)
		}
		// Trigger a failed Restore default first so resetDrafts is populated.
		if err := tt.Click("default-settings.open"); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
		// Now click Remove; it must clear resetDrafts and send "" (not "\x00reset").
		if err := tt.Click("unbind-settings.open"); err != nil {
			t.Fatal(err)
		}
		tt.Frame()

		if _, ok := tt.Find("capture-settings.open"); !ok {
			t.Fatalf("remove persistence failure closed inline editor: %v", tt.Texts())
		}
		if !tt.HasText("没能保存这个快捷键，请重试。") {
			t.Fatalf("remove persistence failure hid settingsFailureLine: %v", tt.Texts())
		}
		if len(patches) != 2 || patches[1]["settings.open"] != "" {
			t.Fatalf("remove after failed reset sent wrong patch: %v", patches)
		}

		// Cancel rolls back to active binding.
		tt.Key(0, ui.KeyEscape)
		for range 2 {
			tt.Frame()
		}
		if *e.Draft("settings.open") != "Mod+Alt+F12" || e.Dirty() || e.Err != "" {
			t.Fatalf("cancel did not roll back failed remove: draft=%q dirty=%v err=%q", *e.Draft("settings.open"), e.Dirty(), e.Err)
		}

		// Re-open, fail remove, then retry and succeed with "".
		if err := tt.Click("shortcut-settings.open"); err != nil {
			t.Fatal(err)
		}
		if err := tt.Click("unbind-settings.open"); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
		failWrite = false
		if err := tt.Click("retry-shortcuts"); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
		if last := patches[len(patches)-1]; last["settings.open"] != "" {
			t.Fatalf("retry remove sent wrong patch: %v", last)
		}
		if e.Active()["settings.open"] != "" || e.Err != "" || e.Dirty() {
			t.Fatalf("retry remove did not commit cleanly: active=%q err=%q dirty=%v", e.Active()["settings.open"], e.Err, e.Dirty())
		}
	})
}

func newRealStoreShortcutEditor(t *testing.T) (*shortcutprefs.Store, *shortcuts.Editor) {
	t.Helper()
	platform := runtime.GOOS
	if platform == "darwin" {
		platform = "macos"
	}
	profile := "desktop:" + platform

	var data []byte
	prefs := shortcutprefs.New(
		profile,
		func() ([]byte, error) {
			if data == nil {
				return nil, nil
			}
			return append([]byte(nil), data...), nil
		},
		func(v []byte) error {
			data = append([]byte(nil), v...)
			return nil
		},
	)
	snap := prefs.SetDefinitions("native", shortcuts.SharedDefinitions(profile))
	if snap.Status != "ready" {
		t.Fatalf("store not ready: %+v", snap)
	}

	formatConflict := func(issue string, conflicts []string) string {
		if issue != "" {
			return i18n.T(i18n.KeyCmdShortcutIssueReserved)
		}
		names := make([]string, 0, len(conflicts))
		for _, id := range conflicts {
			if cmd, ok := shortcuts.LookupCommand(id); ok {
				names = append(names, i18n.Pick(cmd.ZH, cmd.EN))
			} else {
				names = append(names, id)
			}
		}
		return fmt.Sprintf(i18n.T(i18n.KeyCmdShortcutConflicts), strings.Join(names, i18n.T(i18n.KeyCmdShortcutConflictListSep)))
	}

	rev := snap.Revision
	values := shortcuts.SharedDefaults()
	e := shortcuts.NewEditor(values, nil, func(patch map[string]string) error {
		var edits []shortcutprefs.Edit
		for id, raw := range patch {
			if raw == "\x00reset" {
				edits = append(edits, shortcutprefs.Edit{Type: "reset", ID: shortcuts.CanonicalID(id)})
				continue
			}
			b, err := shortcuts.SharedBinding(raw)
			if err != nil {
				return err
			}
			edits = append(edits, shortcutprefs.Edit{Type: "set", ID: shortcuts.CanonicalID(id), Binding: b})
		}
		res := prefs.Apply("native", rev, edits)
		if res.Status == "conflict" {
			return &shortcuts.ConflictError{
				Issue:     res.Issue,
				Conflicts: append([]string(nil), res.Conflicts...),
				Message:   formatConflict(res.Issue, res.Conflicts),
			}
		}
		if res.Status != "saved" {
			return errors.New(res.Status)
		}
		rev = res.Snapshot.Revision
		return nil
	})
	e.UseShared(func() error {
		var edits []shortcutprefs.Edit
		for _, row := range prefs.Effective("native") {
			edits = append(edits, shortcutprefs.Edit{Type: "reset", ID: row.ID})
		}
		res := prefs.Apply("native", rev, edits)
		if res.Status == "conflict" {
			return &shortcuts.ConflictError{
				Issue:     res.Issue,
				Conflicts: append([]string(nil), res.Conflicts...),
				Message:   formatConflict(res.Issue, res.Conflicts),
			}
		}
		if res.Status != "saved" {
			return errors.New(res.Status)
		}
		rev = res.Snapshot.Revision
		return nil
	})
	e.SetDescribe(func(id, raw string) string {
		b, err := shortcuts.SharedBinding(raw)
		if err != nil {
			return err.Error()
		}
		issue, conflicts := prefs.Describe("native", shortcuts.CanonicalID(id), b)
		if issue != "" || len(conflicts) > 0 {
			return formatConflict(issue, conflicts)
		}
		return ""
	})
	e.SetDescribeReset(func(id string) string {
		issue, conflicts := prefs.DescribeReset("native", shortcuts.CanonicalID(id))
		if issue != "" || len(conflicts) > 0 {
			return formatConflict(issue, conflicts)
		}
		return ""
	})
	return prefs, e
}

func TestShortcutInlineRestoreDefaultConflictWithRealStoreShowsConflictWithoutRetryLoop(t *testing.T) {
	for _, tc := range []struct {
		locale      string
		wantText    string
		forbidAlert string
	}{
		{
			locale:      i18n.LocaleZH,
			wantText:    "已被「新建对话」占用",
			forbidAlert: "没能保存这个快捷键，请重试。",
		},
		{
			locale:      i18n.LocaleEN,
			wantText:    "Already used by “New conversation”",
			forbidAlert: "This shortcut was not saved. Try again.",
		},
	} {
		t.Run(tc.locale, func(t *testing.T) {
			prev := i18n.Locale()
			i18n.SetLocale(tc.locale)
			t.Cleanup(func() { i18n.SetLocale(prev) })

			_, e := newRealStoreShortcutEditor(t)
			defaultSettings := e.Default("settings.open")
			*e.Draft("settings.open") = "Mod+Alt+F12"
			if !e.SaveRow("settings.open", false) {
				t.Fatalf("customize settings.open failed: %s", e.Err)
			}
			*e.Draft("session.new") = defaultSettings
			if !e.SaveRow("session.new", false) {
				t.Fatalf("bind session.new to settings.open default failed: %s", e.Err)
			}

			tt := shortcutDialogFixture(t, e, 900, 800)
			i18n.SetLocale(tc.locale)
			tt.Frame()
			if err := tt.Click("shortcut-settings.open"); err != nil {
				t.Fatal(err)
			}
			if err := tt.Click("default-settings.open"); err != nil {
				t.Fatal(err)
			}
			tt.Frame()

			if got := countTextOccurrences(tt.Texts(), tc.wantText); got != 1 {
				t.Fatalf("expected conflict message %q rendered once, got %d in %v", tc.wantText, got, tt.Texts())
			}
			if tt.HasText(tc.forbidAlert) {
				t.Fatalf("restore-default conflict rendered settingsFailureLine: %v", tt.Texts())
			}
			if _, ok := tt.Find("review-shortcuts"); ok {
				t.Fatal("restore-default conflict should not render review-shortcuts")
			}
			if _, ok := tt.Find("retry-shortcuts"); ok {
				t.Fatal("restore-default conflict should not render retry-shortcuts")
			}
			if *e.Draft("settings.open") != "Mod+Alt+F12" {
				t.Fatalf("draft not rolled back: got %q, want Mod+Alt+F12", *e.Draft("settings.open"))
			}
			if shortcutModifiedCount(e) != 2 {
				t.Fatalf("restore-default conflict polluted customized count: got %d, want 2", shortcutModifiedCount(e))
			}

			// Dismissing the armed row leaves the editor clean and non-dirty.
			tt.Key(0, ui.KeyEscape)
			for range 2 {
				tt.Frame()
			}
			if e.Dirty() || e.Err != "" {
				t.Fatalf("dismissing after conflict left dirty=%v err=%q", e.Dirty(), e.Err)
			}
		})
	}
}

func TestShortcutResetAllConflictShowsConflictCopyWithoutGenericRestoreFailure(t *testing.T) {
	prev := i18n.Locale()
	i18n.SetLocale(i18n.LocaleZH)
	t.Cleanup(func() { i18n.SetLocale(prev) })

	prefs, e := newRealStoreShortcutEditor(t)
	*e.Draft("settings.open") = "Mod+Alt+F12"
	if !e.SaveRow("settings.open", false) {
		t.Fatalf("customize settings.open failed: %s", e.Err)
	}
	// Register a cross-owner fixed reservation on settings.open's default (Mod+,) and advance the reset callback revision.
	snap := prefs.SetDefinitions("product", []shortcutprefs.Definition{
		{
			ID:       "product.fixed.comma",
			Defaults: map[string]shortcutprefs.Binding{},
			Fixed:    []shortcutprefs.Binding{{Code: "Comma", Modifiers: []string{"primary"}}},
		},
	})
	if snap.Status != "ready" {
		t.Fatalf("SetDefinitions(product) failed: %+v", snap)
	}
	e.UseShared(func() error {
		var edits []shortcutprefs.Edit
		for _, row := range prefs.Effective("native") {
			edits = append(edits, shortcutprefs.Edit{Type: "reset", ID: row.ID})
		}
		res := prefs.Apply("native", snap.Revision, edits)
		if res.Status == "conflict" {
			return &shortcuts.ConflictError{
				Issue:     res.Issue,
				Conflicts: append([]string(nil), res.Conflicts...),
				Message:   fmt.Sprintf(i18n.T(i18n.KeyCmdShortcutConflicts), strings.Join(res.Conflicts, i18n.T(i18n.KeyCmdShortcutConflictListSep))),
			}
		}
		if res.Status != "saved" {
			return errors.New(res.Status)
		}
		return nil
	})

	tt := shortcutDialogFixture(t, e, 900, 800)
	if err := tt.Click("reset-shortcuts"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("confirm-reset-shortcuts"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()

	if !tt.HasText("已被「product.fixed.comma」占用") {
		t.Fatalf("reset-all dialog missing conflict copy: %v", tt.Texts())
	}
	if tt.HasText("没能恢复默认快捷键，请重试。") {
		t.Fatalf("reset-all conflict rendered generic restore failure banner: %v", tt.Texts())
	}
	if e.Active()["settings.open"] != "Mod+Alt+F12" {
		t.Fatalf("accepted snapshot changed after reset-all conflict: %q", e.Active()["settings.open"])
	}
	if err := tt.Click("cancel-reset-shortcuts"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if e.ResetPending || e.Err != "" {
		t.Fatalf("cancel did not clear reset dialog state: pending=%v err=%q", e.ResetPending, e.Err)
	}
}
