package frame

import (
	"runtime"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
	termui "whaleisle/internal/ui/terminal"
)

func TestLocalTerminalShortcutsEnablementAndDispatch(t *testing.T) {
	allIDs := []string{
		"terminal.pane.prev",
		"terminal.pane.next",
		"terminal.group.prev",
		"terminal.group.next",
		"terminal.local.new",
		"terminal.local.splitRight",
		"terminal.local.splitDown",
		"terminal.local.clear",
		"terminal.local.maximize",
		"terminal.local.close",
	}

	// Nil terminal: all local terminal commands must be disabled.
	emptyModel := &Model{}
	for _, id := range allIDs {
		if pageCommandEnabled(emptyModel, false, id) {
			t.Fatalf("command %s enabled with nil Terminal", id)
		}
	}

	// Unfocused terminal: all local terminal commands must be disabled.
	p := termui.Open("", false) // error panel with 0 panes -> HasFocus() == false
	unfocusedModel := &Model{Terminal: p}
	for _, id := range allIDs {
		if pageCommandEnabled(unfocusedModel, false, id) {
			t.Fatalf("command %s enabled with unfocused Terminal", id)
		}
	}

	// Custom remapping updates resolvedMenuShortcutLabels used by terminal ShortcutHints.
	labels := resolvedMenuShortcutLabels(map[string]string{
		"terminal.local.splitRight": "Mod+Alt+H",
		"terminal.local.clear":      "",
	})
	wantPrefix := "Ctrl+"
	if runtime.GOOS == "darwin" {
		wantPrefix = "Cmd+"
	}
	if got := labels["terminal.local.splitRight"]; got != wantPrefix+"Alt+H" {
		t.Fatalf("remapped terminal.local.splitRight label = %q, want %q", got, wantPrefix+"Alt+H")
	}
	if got := labels["terminal.local.clear"]; got != "" {
		t.Fatalf("unbound terminal.local.clear label = %q, want empty", got)
	}
	if got := labels["terminal.pane.next"]; !strings.HasPrefix(got, wantPrefix) || !strings.Contains(got, "ArrowRight") {
		t.Fatalf("default terminal.pane.next label = %q, want %s...ArrowRight", got, wantPrefix)
	}
}

func TestLocalTerminalShortcutsDoNotFireWhenTextInputFocused(t *testing.T) {
	p := termui.Open("", false)
	text := ""
	model := Model{Terminal: p}
	tt := ui.NewTester(func(c *ui.Context) {
		registerPageCommands(c, model)
		ui.TextInput(c, &text).Label("Composer").Focus()
	}, 600, 320)

	// Pressing terminal.local.maximize while composer is focused must not toggle Maximized.
	pressFramePhysicalKey(tt, ui.Cmd|ui.Alt, ui.KeyM, "KeyM")
	if p.Maximized {
		t.Fatal("terminal.local.maximize fired while composer text input had focus")
	}
}
