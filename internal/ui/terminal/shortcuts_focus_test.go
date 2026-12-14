package terminal

import (
	"strings"
	"testing"

	myterm "github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"

	"whaleisle/internal/ui/i18n"
)

func TestPanelHasFocusGuards(t *testing.T) {
	var nilPanel *Panel
	if nilPanel.HasFocus() {
		t.Fatal("nil panel must not report HasFocus")
	}

	p := &Panel{
		cwd:    "workspace",
		panes:  []*terminalPane{{id: 1}},
		groups: []*terminalGroup{{id: 1, panes: []uint64{1}}},
		active: 1,
	}
	if p.HasFocus() {
		t.Fatal("unfocused panel must not report HasFocus")
	}

	p.focused = 1
	if !p.HasFocus() {
		t.Fatal("focused panel must report HasFocus")
	}

	p.renamingID = 1
	if p.HasFocus() {
		t.Fatal("renaming panel must not report HasFocus")
	}
	p.renamingID = 0

	p.pendingClose = 1
	if p.HasFocus() {
		t.Fatal("pendingClose panel must not report HasFocus")
	}
	p.pendingClose = 0

	p.OpenFind()
	if p.HasFocus() {
		t.Fatal("panel with pending find bar focus must not report HasFocus")
	}
	p.panes[0].find.focusPending = false
	if !p.HasFocus() {
		t.Fatal("panel should report HasFocus again once find focusPending clears")
	}
}

func TestPanelFocusNextPaneAndGroupNavigation(t *testing.T) {
	p := &Panel{
		cwd: "workspace",
		panes: []*terminalPane{
			{id: 1}, {id: 2}, {id: 3},
			{id: 4}, {id: 5},
		},
		groups: []*terminalGroup{
			{id: 1, panes: []uint64{1, 2, 3}},
			{id: 4, panes: []uint64{4, 5}},
		},
		active:  1,
		focused: 1,
	}

	if p.FocusNextPane(0) {
		t.Fatal("FocusNextPane(0) should return false")
	}

	// Cycle forward within group 1: 1 -> 2 -> 3 -> 1.
	for _, want := range []uint64{2, 3, 1} {
		if !p.FocusNextPane(1) {
			t.Fatalf("FocusNextPane(1) returned false, want active=%d", want)
		}
		if p.active != want || p.focusPending != want || p.focused != want {
			t.Fatalf("after FocusNextPane(1): active=%d focusPending=%d focused=%d, want %d", p.active, p.focusPending, p.focused, want)
		}
	}

	// Cycle backward within group 1: 1 -> 3 -> 2.
	for _, want := range []uint64{3, 2} {
		if !p.FocusNextPane(-1) {
			t.Fatalf("FocusNextPane(-1) returned false, want active=%d", want)
		}
		if p.active != want || p.focusPending != want || p.focused != want {
			t.Fatalf("after FocusNextPane(-1): active=%d focusPending=%d focused=%d, want %d", p.active, p.focusPending, p.focused, want)
		}
	}

	// Cycle across groups: group 0 -> group 1 (pane 4) -> group 0 (pane 1).
	if !p.FocusNextGroup(1) || p.active != 4 || p.focusPending != 4 || p.focused != 4 {
		t.Fatalf("FocusNextGroup(1): active=%d focusPending=%d focused=%d, want 4", p.active, p.focusPending, p.focused)
	}
	if !p.FocusNextGroup(-1) || p.active != 1 || p.focusPending != 1 || p.focused != 1 {
		t.Fatalf("FocusNextGroup(-1): active=%d focusPending=%d focused=%d, want 1", p.active, p.focusPending, p.focused)
	}

	// Single pane / single group returns false.
	single := &Panel{
		cwd:    "workspace",
		panes:  []*terminalPane{{id: 1}},
		groups: []*terminalGroup{{id: 1, panes: []uint64{1}}},
		active: 1,
	}
	if single.FocusNextPane(1) {
		t.Fatal("FocusNextPane on single-pane group should return false")
	}
	if single.FocusNextGroup(1) {
		t.Fatal("FocusNextGroup on single group should return false")
	}
}

func TestPanelLifecycleNewSplitMaximizeAndRequestClose(t *testing.T) {
	dir := t.TempDir()
	stubNativeTerminalOpen(t, func(opts myterm.Options) (*myterm.Terminal, error) {
		return &myterm.Terminal{}, nil
	})
	prevRunning := runningPane
	running := false
	runningPane = func(*terminalPane) bool { return running }
	t.Cleanup(func() { runningPane = prevRunning })

	p := Open(dir, true)
	if p.Err != nil || len(p.panes) != 1 {
		t.Fatalf("Open failed: err=%v panes=%d", p.Err, len(p.panes))
	}
	p.focused = p.active

	// Split horizontally and vertically up to 4 panes.
	if err := p.SplitActivePane(true, false); err != nil {
		t.Fatalf("SplitActivePane(horizontal) failed: %v", err)
	}
	if p.activeGroup().vertical || len(p.activeGroup().panes) != 2 || p.focusPending != p.active {
		t.Fatalf("horizontal split state invalid: panes=%d vertical=%v pending=%d", len(p.activeGroup().panes), p.activeGroup().vertical, p.focusPending)
	}
	if err := p.SplitActivePane(true, true); err != nil {
		t.Fatalf("SplitActivePane(vertical) failed: %v", err)
	}
	if !p.activeGroup().vertical || len(p.activeGroup().panes) != 3 {
		t.Fatalf("vertical split state invalid: panes=%d vertical=%v", len(p.activeGroup().panes), p.activeGroup().vertical)
	}
	if err := p.SplitActivePane(true, false); err != nil {
		t.Fatalf("4th pane split failed: %v", err)
	}

	// 5th pane in the same group must fail and set a bilingual notice.
	oldLocale := i18n.Locale()
	i18n.SetLocale(i18n.LocaleZH)
	t.Cleanup(func() { i18n.SetLocale(oldLocale) })
	if err := p.SplitActivePane(true, false); err == nil {
		t.Fatal("5th split pane should fail")
	}
	if !strings.Contains(p.notice, "四个") {
		t.Fatalf("expected ZH split limit notice, got %q", p.notice)
	}
	i18n.SetLocale(i18n.LocaleEN)
	if err := p.SplitActivePane(true, false); err == nil {
		t.Fatal("5th split pane should fail in EN")
	}
	if !strings.Contains(strings.ToLower(p.notice), "four") {
		t.Fatalf("expected EN split limit notice, got %q", p.notice)
	}

	// NewLocalPane creates a second independent group.
	if err := p.NewLocalPane(true); err != nil {
		t.Fatalf("NewLocalPane failed: %v", err)
	}
	if len(p.groups) != 2 || p.focusPending != p.active {
		t.Fatalf("NewLocalPane state invalid: groups=%d active=%d pending=%d", len(p.groups), p.active, p.focusPending)
	}

	// ToggleMaximized flips and returns the new state.
	if !p.ToggleMaximized() || !p.Maximized {
		t.Fatal("ToggleMaximized should return true")
	}
	if p.ToggleMaximized() || p.Maximized {
		t.Fatal("second ToggleMaximized should return false")
	}

	// RequestCloseActivePane prompts when process is running.
	running = true
	activeBefore := p.active
	p.RequestCloseActivePane(nil, nil)
	if p.pendingClose != activeBefore || p.pane(activeBefore) == nil {
		t.Fatalf("running pane close should set pendingClose=%d without closing, got pending=%d", activeBefore, p.pendingClose)
	}
	p.pendingClose = 0

	// RequestCloseActivePane closes immediately when exited, and invokes callbacks on final pane.
	running = false
	closedCount, returnCount := 0, 0
	for len(p.panes) > 0 {
		p.RequestCloseActivePane(func() { closedCount++ }, func() { returnCount++ })
	}
	if closedCount != 1 || returnCount != 1 {
		t.Fatalf("closing final pane callbacks: closed=%d returned=%d, want 1, 1", closedCount, returnCount)
	}
}

func TestTerminalActionTooltipAndSplitFocusRingRender(t *testing.T) {
	if got := terminalActionTooltip("左右分屏", "Ctrl+Alt+S"); got != "左右分屏 (Ctrl+Alt+S)" {
		t.Fatalf("terminalActionTooltip bound = %q, want %q", got, "左右分屏 (Ctrl+Alt+S)")
	}
	if got := terminalActionTooltip("左右分屏", ""); got != "左右分屏" {
		t.Fatalf("terminalActionTooltip unbound = %q, want %q", got, "左右分屏")
	}

	old := i18n.Locale()
	i18n.SetLocale(i18n.LocaleZH)
	t.Cleanup(func() { i18n.SetLocale(old) })

	p := &Panel{
		cwd:     "workspace",
		panes:   []*terminalPane{{id: 1}, {id: 2}},
		groups:  []*terminalGroup{{id: 1, panes: []uint64{1, 2}}},
		active:  2,
		focused: 2,
	}
	hints := map[string]string{
		"terminal.find":             "Ctrl+Shift+F",
		"terminal.local.splitRight": "Ctrl+Alt+S",
		"terminal.local.splitDown":  "Ctrl+Alt+V",
		"terminal.local.clear":      "Ctrl+Alt+K",
		"terminal.local.maximize":   "Ctrl+Alt+M",
		"terminal.local.new":        "Ctrl+Shift+T",
		"terminal.local.close":      "Ctrl+Shift+W",
	}

	tt := ui.NewTester(func(c *ui.Context) {
		View(c, Model{
			Panel:         p,
			SystemDark:    true,
			ShortcutHints: hints,
		})
	}, 960, 320)
	tt.Frame()

	// Switch focus to pane 1 and re-render to ensure zero panic and stable layout.
	if !p.FocusNextPane(-1) {
		t.Fatal("FocusNextPane(-1) returned false")
	}
	tt.Frame()
	if p.active != 1 {
		t.Fatalf("active after FocusNextPane(-1) = %d, want 1", p.active)
	}
}
