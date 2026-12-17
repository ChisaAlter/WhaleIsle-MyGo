package terminal

import (
	"testing"

	myterm "github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"
	"whaleisle/internal/store/hostterminal"
	"whaleisle/internal/ui/theme"
)

func TestHostTerminalLeaveKeyboardFocusClearsRootTerminalFocus(t *testing.T) {
	h := &HostState{terminal: new(myterm.Terminal)}
	store := &hostterminal.Store{}
	v := hostLayoutView()
	tt := ui.NewTester(func(c *ui.Context) {
		hostSurface(c, h, store, "focus-leave-session", theme.Resolve(theme.IDDeepseekDark).Active(true), v, HostActions{})
	}, 720, 360)
	if err := tt.Click("Terminal"); err != nil {
		t.Fatalf("focus Host terminal: %v", err)
	}
	tt.Frame()
	if !h.focused {
		t.Fatal("fixture click did not focus Host terminal")
	}
	if !h.LeaveKeyboardFocus() {
		t.Fatal("LeaveKeyboardFocus rejected a focused Host terminal")
	}
	tt.Frame()
	if h.focused {
		t.Fatal("Host terminal kept keyboard focus after LeaveKeyboardFocus")
	}
	if key, target := h.FocusedOccurrence(); key != "" || target != nil {
		t.Fatalf("FocusedOccurrence after leave = %q, %v; want none", key, target)
	}
}
