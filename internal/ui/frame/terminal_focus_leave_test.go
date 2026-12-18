package frame

import (
	"testing"

	"github.com/egoist/mygo/ui"
	"whaleisle/internal/ui/i18n"
	termui "whaleisle/internal/ui/terminal"
)

func TestTerminalFocusLeaveMovesToTerminalChipWithoutDeliveringInput(t *testing.T) {
	prior := i18n.Locale()
	i18n.SetLocale(i18n.LocaleEN)
	defer i18n.SetLocale(prior)
	panel := termui.FocusLeaveTestPanel()
	keys := 0
	model := Model{Terminal: panel}
	focusTerminal := true
	tt := ui.NewTester(func(c *ui.Context) {
		registerPageCommands(c, model)
		ui.Column(c).Fill().Children(func() {
			termBox := ui.Box(c).Focusable().Label("PTY surface")
			ui.TerminalShortcutScope(termBox)
			termBox.HandleInput(func(ev ui.InputEvent) bool {
				if ev.Kind == ui.InputKeyDown {
					keys++
				}
				return false
			})
			if focusTerminal {
				termBox.Focus()
				focusTerminal = false
			}
			termui.View(c, termui.Model{Panel: panel})
		})
	}, 640, 360)
	tt.Frame()
	if !tt.Focused("PTY surface") {
		t.Fatal("fixture terminal surface did not own focus")
	}

	pressFramePhysicalKey(tt, 0, ui.KeyF6, "F6")
	if keys != 0 {
		t.Fatalf("F6 reached terminal input %d times", keys)
	}
	if !tt.Focused("Terminal 1") {
		t.Fatalf("F6 did not move focus to the terminal chip: focused terminal=%v", tt.Focused("PTY surface"))
	}

	panel.ClearFocus()
	focusTerminal = true
	tt.Frame()
	pressFramePhysicalKey(tt, 0, ui.KeyF6, "F6")
	if keys == 0 {
		t.Fatal("F6 was consumed when no terminal was focused")
	}
}
