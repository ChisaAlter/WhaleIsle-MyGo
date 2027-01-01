package settings

import (
	"fmt"
	"runtime"
	"sort"
	"whaleisle/internal/shortcuts"
	"whaleisle/internal/ui/coss"
	fonttheme "whaleisle/internal/ui/theme"

	"github.com/egoist/mygo/ui"
	"whaleisle/internal/ui/design"
)

// shortcutRecorder is the reference inline recorder: a 26 DIP key field that
// arms physical recording when clicked, then reads the keys while focused until
// they are released and the row saves.
func shortcutRecorder(c *ui.Context, e *shortcuts.Editor, id string, onSaved func()) {
	desktopChords := runtime.GOOS == "windows" || runtime.GOOS == "darwin" || runtime.GOOS == "linux"
	t := c.Theme()
	if e.Recording != id {
		button := coss.Button(c, providerCopy("按下快捷键", "Press a shortcut"), coss.ButtonOptions{
			Variant:  coss.ButtonOutline,
			Size:     coss.ButtonSM,
			Disabled: e.ReadError != "" || e.ResetPending,
		}).Label("record-" + id).Height(shortcutBadgeHeight).MinWidth(shortcutRecorderWidth).Shrink(0)
		if button.Clicked() {
			e.BeginRecording(id)
		}
		return
	}
	anchor := ui.Text(c, providerCopy("按下快捷键…", "Press a shortcut…")).Key("capture-"+id).Label("capture-"+id).
		Tooltip(providerCopy("松开组合键即保存。Tab 切换操作，Esc 退出录键。", "Release the keys to save. Tab moves between actions; Esc cancels.")).
		Height(shortcutBadgeHeight).MinWidth(shortcutRecorderWidth).Padding(design.Sp(0.75), design.Sp(3.5)).Radius(design.RadiusLG).
		Border(.5, t.Border).Background(t.Surface).FontSize(fonttheme.InterfaceSize(12)).TextColor(t.TextMuted).
		Focusable().AutoFocus()
	state := ui.Local(anchor, "physical-recording", func() physicalRecording { return physicalRecording{} })
	reset := func() { state.held = nil; state.pending = nil; state.blocked = false }
	capture := func() {
		if state.pending == nil {
			return
		}
		binding := *state.pending
		state.pending = nil
		state.blocked = true
		if e.RecordAndSave(binding.String()) && onSaved != nil {
			onSaved()
		}
	}
	anchor.HandleInput(func(ev ui.InputEvent) bool {
		if ev.Kind == ui.InputBlur || ev.Kind == ui.InputCompose || ev.ShortcutBlocked {
			reset()
			return true
		}
		if ev.Kind == ui.InputText || ev.Kind == ui.InputCommand {
			return true
		}
		if ev.Kind == ui.InputModifiers {
			if state.pending != nil && ev.Mods&state.mods != state.mods {
				capture()
			} else {
				reset()
			}
			state.mods = ev.Mods
			return true
		}
		if ev.Kind == ui.InputKeyUp {
			delete(state.held, ev.Code)
			if state.pending != nil && (shortcuts.PhysicalCode(state.pending.Key) == ev.Code || shortcuts.PhysicalCode(state.pending.SecondKey) == ev.Code) {
				capture()
			}
			if len(state.held) == 0 {
				state.blocked = false
			}
			return true
		}
		if ev.Kind != ui.InputKeyDown {
			return false
		}
		if ev.Repeat {
			return true
		}
		if ev.Key == ui.KeyEscape && ev.Mods == 0 {
			reset()
			return false // Let the dialog dismiss the armed editor first.
		}
		if ev.Key == ui.KeyTab && (ev.Mods == 0 || ev.Mods == ui.Shift) {
			reset()
			return false // Let MyGo focus traversal move between row actions.
		}
		if ev.Code == "" {
			reset()
			e.SetValidationError(providerCopy("暂不支持这个按键。", "This key is not supported."))
			return true
		}
		if state.held == nil {
			state.held = map[string]bool{}
		}
		state.held[ev.Code] = true
		if state.blocked {
			return true
		}
		if len(state.held) > 2 {
			state.pending = nil
			state.blocked = true
			e.SetValidationError(providerCopy("最多同时按下两个非修饰键。请松开后重试。", "Hold at most two non-modifier keys. Release the keys to try again."))
			return true
		}
		mods := []string{}
		for _, m := range []struct {
			bit  ui.Modifiers
			name string
		}{{ui.Ctrl, "Control"}, {ui.Alt, "Alt"}, {ui.Shift, "Shift"}, {ui.Super, "Meta"}} {
			if ev.Mods&m.bit != 0 {
				mods = append(mods, m.name)
			}
		}
		keys := []string{}
		for code := range state.held {
			keys = append(keys, code)
		}
		sort.Strings(keys)
		if !desktopChords {
			keys = []string{ev.Code}
		}
		chord := shortcuts.Chord{Key: shortcuts.PhysicalKey(keys[0]), Modifiers: mods}
		if len(keys) == 2 {
			chord.SecondKey = shortcuts.PhysicalKey(keys[1])
		}
		state.pending = &chord
		state.mods = ev.Mods
		e.ClearError()
		return true
	})
	if !anchor.Focused() {
		reset()
	}
	if e.IsPersistenceError() {
		ui.Row(c).Gap(design.Sp(2)).Children(func() {
			if kButton(c, providerCopy("审阅当前配置，保留录制", "Review current settings; keep recording")).Label("review-shortcuts").Clicked() {
				reset()
				e.Review()
			}
			if kPrimary(c, providerCopy("重试保存", "Retry save"), false).Label("retry-shortcuts").Clicked() {
				if e.SaveRow(id, false) && onSaved != nil {
					onSaved()
				}
			}
		})
	}
}

type physicalRecording struct {
	held    map[string]bool
	pending *shortcuts.Chord
	mods    ui.Modifiers
	blocked bool
}

func recordedShortcutChord(ev ui.InputEvent) (string, bool) {
	if ev.Kind != ui.InputKeyDown || ev.Repeat || ev.Mods&ui.Cmd == 0 || ev.Mods & ^(ui.Cmd|ui.Shift|ui.Alt) != 0 {
		return "", false
	}
	keys := map[ui.Key]string{ui.KeyEnter: "ENTER", ui.KeyComma: ",", ui.KeyBackslash: "\\", ui.KeyBackquote: "`", ui.KeyPeriod: ".", ui.KeySemicolon: ";", ui.KeyQuote: "'", ui.KeyBracketLeft: "[", ui.KeyBracketRight: "]", ui.KeyMinus: "-", ui.KeyEqual: "=", ui.KeySlash: "/"}
	letters := []ui.Key{ui.KeyA, ui.KeyB, ui.KeyC, ui.KeyD, ui.KeyE, ui.KeyF, ui.KeyG, ui.KeyH, ui.KeyI, ui.KeyJ, ui.KeyK, ui.KeyL, ui.KeyM, ui.KeyN, ui.KeyO, ui.KeyP, ui.KeyQ, ui.KeyR, ui.KeyS, ui.KeyT, ui.KeyU, ui.KeyV, ui.KeyW, ui.KeyX, ui.KeyY, ui.KeyZ}
	digits := []ui.Key{ui.Key0, ui.Key1, ui.Key2, ui.Key3, ui.Key4, ui.Key5, ui.Key6, ui.Key7, ui.Key8, ui.Key9}
	fs := []ui.Key{ui.KeyF1, ui.KeyF2, ui.KeyF3, ui.KeyF4, ui.KeyF5, ui.KeyF6, ui.KeyF7, ui.KeyF8, ui.KeyF9, ui.KeyF10, ui.KeyF11, ui.KeyF12}
	for i, key := range letters {
		keys[key] = string(rune('A' + i))
	}
	for i, key := range digits {
		keys[key] = fmt.Sprint(i)
	}
	for i, key := range fs {
		keys[key] = fmt.Sprintf("F%d", i+1)
	}
	key, ok := keys[ev.Key]
	if !ok {
		return "", false
	}
	return (shortcuts.Chord{Key: key, Shift: ev.Mods&ui.Shift != 0, Alt: ev.Mods&ui.Alt != 0}).String(), true
}
