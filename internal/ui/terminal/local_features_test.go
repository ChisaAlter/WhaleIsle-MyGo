package terminal

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	myterm "github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"

	"whaleisle/internal/desktop/terminalruntime"
	"whaleisle/internal/ui/i18n"
)

func stubNativeTerminalOpen(t *testing.T, fn func(myterm.Options) (*myterm.Terminal, error)) {
	t.Helper()
	prevNew := newNativeTerminal
	prevClose := closeNativeTerminal
	nativeRuntime.Lock()
	prevLoaded := nativeRuntime.loaded
	nativeRuntime.loaded = true
	nativeRuntime.Unlock()
	newNativeTerminal = fn
	closeNativeTerminal = func(*myterm.Terminal) error { return nil }
	t.Cleanup(func() {
		newNativeTerminal = prevNew
		closeNativeTerminal = prevClose
		nativeRuntime.Lock()
		nativeRuntime.loaded = prevLoaded
		nativeRuntime.Unlock()
	})
}

func TestOpenNativeTerminalForwardsCommandAndRestartPreservesShellAndCustomTitle(t *testing.T) {
	dir := t.TempDir()
	var captured []myterm.Options
	stubNativeTerminalOpen(t, func(opts myterm.Options) (*myterm.Terminal, error) {
		captured = append(captured, opts)
		return &myterm.Terminal{}, nil
	})

	zsh := terminalruntime.ShellOption{ID: "zsh", Name: "zsh", Path: "/bin/zsh", Args: []string{"-l"}}
	bash := terminalruntime.ShellOption{ID: "bash", Name: "bash", Path: "/bin/bash", Args: []string{"-l"}}

	p := OpenWithShell(dir, true, zsh)
	if p.Err != nil || len(p.panes) != 1 {
		t.Fatalf("OpenWithShell failed: err=%v panes=%d", p.Err, len(p.panes))
	}
	if len(captured) != 1 || !reflect.DeepEqual(captured[0].Command, []string{"/bin/zsh", "-l"}) {
		t.Fatalf("first pane Options.Command = %v, want [/bin/zsh -l]", captured)
	}

	// Set a custom title and switch default shell; existing pane keeps its shell
	// and custom title across Restart, while a new pane uses the new default shell.
	p.panes[0].customTitle = "API Server"
	p.SetDefaultShell(bash)
	if !reflect.DeepEqual(p.panes[0].shellCommand, []string{"/bin/zsh", "-l"}) {
		t.Fatalf("changing default shell mutated existing pane command: %v", p.panes[0].shellCommand)
	}

	p.Restart(true)
	if len(captured) != 2 || !reflect.DeepEqual(captured[1].Command, []string{"/bin/zsh", "-l"}) {
		t.Fatalf("Restart Options.Command = %v, want [/bin/zsh -l]", captured[1].Command)
	}
	if p.panes[0].customTitle != "API Server" {
		t.Fatalf("Restart lost customTitle: %q", p.panes[0].customTitle)
	}

	if err := p.createPane(true, false, false); err != nil {
		t.Fatalf("createPane failed: %v", err)
	}
	if len(captured) != 3 || !reflect.DeepEqual(captured[2].Command, []string{"/bin/bash", "-l"}) {
		t.Fatalf("new pane Options.Command = %v, want [/bin/bash -l]", captured[2].Command)
	}
}

func TestSessionsConfigureShellsAppliesToNewWorkspacesAndPanels(t *testing.T) {
	dirA := t.TempDir()
	dirB := t.TempDir()
	var captured [][]string
	stubNativeTerminalOpen(t, func(opts myterm.Options) (*myterm.Terminal, error) {
		captured = append(captured, append([]string(nil), opts.Command...))
		return &myterm.Terminal{}, nil
	})

	shells := []terminalruntime.ShellOption{
		{ID: "zsh", Name: "zsh", Path: "/bin/zsh", Args: []string{"-l"}},
		{ID: "fish", Name: "fish", Path: "/usr/local/bin/fish", Args: []string{"-l"}},
	}
	var s Sessions
	if got := s.ConfigureShells(shells, "/bin/zsh"); got != "/bin/zsh" {
		t.Fatalf("ConfigureShells resolved %q, want /bin/zsh", got)
	}
	s.SetShellIntegration(false, "")
	uiShells := s.ShellOptions()
	if len(uiShells) != 2 || uiShells[0].Path != "/bin/zsh" || uiShells[1].Path != "/usr/local/bin/fish" {
		t.Fatalf("ShellOptions = %+v, want zsh and fish", uiShells)
	}
	uiShells[0].Args[0] = "mutated"
	if s.ShellOptions()[0].Args[0] != "-l" {
		t.Fatalf("ShellOptions returned aliased Args slice")
	}
	pA := s.Get(dirA, false)
	if len(captured) != 1 || !reflect.DeepEqual(captured[0], []string{"/bin/zsh", "-l"}) {
		t.Fatalf("workspace A command = %v, want [/bin/zsh -l]", captured)
	}

	// Switch default to fish: existing pane in A is untouched, new pane in A and
	// new workspace B both use fish.
	if got := s.SetDefaultShell("/usr/local/bin/fish"); got != "/usr/local/bin/fish" {
		t.Fatalf("SetDefaultShell resolved %q, want /usr/local/bin/fish", got)
	}
	if !reflect.DeepEqual(pA.panes[0].shellCommand, []string{"/bin/zsh", "-l"}) {
		t.Fatalf("existing pane shell changed: %v", pA.panes[0].shellCommand)
	}
	if err := pA.createPane(false, false, false); err != nil {
		t.Fatal(err)
	}
	_ = s.Get(dirB, false)
	if len(captured) != 3 || !reflect.DeepEqual(captured[1], []string{"/usr/local/bin/fish", "-l"}) || !reflect.DeepEqual(captured[2], []string{"/usr/local/bin/fish", "-l"}) {
		t.Fatalf("subsequent commands = %v, want fish", captured)
	}

	// Invalid preference falls back to system default (nil Command).
	if got := s.SetDefaultShell("/nonexistent/shell"); got != "" {
		t.Fatalf("invalid preference resolved to %q, want empty", got)
	}
}

func TestTerminalTabLabelPriority(t *testing.T) {
	old := i18n.Locale()
	i18n.SetLocale(i18n.LocaleEN)
	t.Cleanup(func() { i18n.SetLocale(old) })

	pane := &terminalPane{id: 1, customTitle: "  API Server  "}
	if got := terminalTabLabel(pane, 1); got != "API Server" {
		t.Fatalf("customTitle priority failed: got %q", got)
	}

	// Clearing customTitle falls back to ordinal when no OSC title is set.
	pane.customTitle = "   "
	if got := terminalTabLabel(pane, 2); got != "Terminal 2" {
		t.Fatalf("fallback ordinal failed: got %q, want Terminal 2", got)
	}
}

func TestInlineTabRenameEnterEscBlurIMEAndEmptyFallback(t *testing.T) {
	old := i18n.Locale()
	i18n.SetLocale(i18n.LocaleEN)
	t.Cleanup(func() { i18n.SetLocale(old) })

	p := paneStripPanel(1)
	m := Model{Panel: p}
	tt := ui.NewTester(func(c *ui.Context) {
		ui.Column(c).Fill().Children(func() {
			terminalTabs(c, m, ui.RGB(24, 24, 24), ui.RGB(120, 120, 120))
		})
	}, 720, 140)

	// Measure normal tab height before entering rename mode.
	beforeRect, ok := tt.Find("Terminal 1")
	if !ok {
		t.Fatalf("missing Terminal 1 tab: %v", tt.Texts())
	}

	// Start rename and verify 24px fixed input height (zero layout jitter).
	p.beginRename(1, 1)
	tt.Frame()
	inputRect, ok := tt.Find("Terminal name")
	if !ok {
		t.Fatalf("inline rename input not rendered")
	}
	if inputRect.H != 24 {
		t.Fatalf("inline rename input height = %v, want 24 (before=%+v)", inputRect.H, beforeRect)
	}

	// IME composition guard: Enter while composing must NOT commit rename.
	tt.Compose("服务", 2)
	tt.Key(0, ui.KeyEnter)
	if p.renamingID != 1 {
		t.Fatalf("Enter during IME composition unexpectedly committed rename")
	}
	tt.Compose("", 0)

	// Esc cancels without mutating customTitle.
	tt.Type("Temp")
	tt.Key(0, ui.KeyEscape)
	if p.renamingID != 0 {
		t.Fatalf("Esc did not cancel rename: renamingID=%d", p.renamingID)
	}
	if p.panes[0].customTitle != "" {
		t.Fatalf("Esc mutated customTitle to %q", p.panes[0].customTitle)
	}

	// Enter commits trimmed custom title.
	p.beginRename(1, 1)
	tt.Frame()
	if err := tt.SetValue("Terminal name", "  API Service  "); err != nil {
		t.Fatalf("SetValue failed: %v", err)
	}
	tt.Key(0, ui.KeyEnter)
	if p.renamingID != 0 || p.panes[0].customTitle != "API Service" {
		t.Fatalf("Enter commit failed: renamingID=%d customTitle=%q", p.renamingID, p.panes[0].customTitle)
	}
	if !tt.HasText("API Service") {
		t.Fatalf("renamed tab label not rendered: %v", tt.Texts())
	}

	// Clearing customTitle and committing falls back to Terminal 1.
	p.beginRename(1, 1)
	tt.Frame()
	if err := tt.SetValue("Terminal name", "   "); err != nil {
		t.Fatalf("SetValue clear failed: %v", err)
	}
	tt.Key(0, ui.KeyEnter)
	if p.panes[0].customTitle != "" {
		t.Fatalf("clearing name left customTitle=%q", p.panes[0].customTitle)
	}
	if !tt.HasText("Terminal 1") {
		t.Fatalf("empty fallback did not restore Terminal 1: %v", tt.Texts())
	}

	// 120-rune length cap.
	p.beginRename(1, 1)
	p.editRename(strings.Repeat("a", 150))
	p.commitRename()
	if got := len([]rune(p.panes[0].customTitle)); got != maxTerminalTitleRunes {
		t.Fatalf("customTitle length = %d, want %d", got, maxTerminalTitleRunes)
	}
}

func TestClearActiveTriggersClearAndSafeNoOpWhenInactiveOrExited(t *testing.T) {
	prevClear := clearTerminal
	prevRunning := runningPane
	t.Cleanup(func() {
		clearTerminal = prevClear
		runningPane = prevRunning
	})

	cleared := 0
	clearTerminal = func(term *myterm.Terminal) {
		cleared++
	}
	isRunning := true
	runningPane = func(pane *terminalPane) bool { return isRunning }

	// Nil panel is a safe no-op.
	var nilPanel *Panel
	if nilPanel.ClearActive() {
		t.Fatal("nil panel ClearActive should return false")
	}

	// Empty panel is a safe no-op.
	p := &Panel{cwd: "workspace"}
	if p.ClearActive() {
		t.Fatal("empty panel ClearActive should return false")
	}

	// Active pane with nil term is a safe no-op.
	p.panes = []*terminalPane{{id: 1}}
	p.groups = []*terminalGroup{{id: 1, panes: []uint64{1}}}
	p.active = 1
	if p.ClearActive() {
		t.Fatal("nil term ClearActive should return false")
	}

	// Active running pane clears once.
	p.panes[0].term = &myterm.Terminal{}
	if !p.ClearActive() || cleared != 1 {
		t.Fatalf("running ClearActive failed: cleared=%d", cleared)
	}

	// Exited pane is a safe no-op.
	isRunning = false
	if p.ClearActive() || cleared != 1 {
		t.Fatalf("exited ClearActive should be no-op: cleared=%d", cleared)
	}
}

func TestToolbarClearButtonAndShellPreferencePersistenceFailureNotice(t *testing.T) {
	old := i18n.Locale()
	i18n.SetLocale(i18n.LocaleEN)
	t.Cleanup(func() { i18n.SetLocale(old) })

	prevClear := clearTerminal
	prevRunning := runningPane
	t.Cleanup(func() {
		clearTerminal = prevClear
		runningPane = prevRunning
	})
	cleared := 0
	clearTerminal = func(term *myterm.Terminal) { cleared++ }
	runningPane = func(pane *terminalPane) bool { return true }

	p := paneStripPanel(1)
	p.panes[0].term = &myterm.Terminal{}
	zsh := ShellOption{ID: "zsh", Name: "zsh", Path: "/bin/zsh", Args: []string{"-l"}}
	persistErr := errors.New("disk full")
	m := Model{
		Panel:  p,
		Shells: []ShellOption{zsh},
		OnSelectDefaultShell: func(path string) error {
			return persistErr
		},
	}

	tt := ui.NewTester(func(c *ui.Context) {
		ui.Column(c).Fill().Children(func() {
			terminalTabs(c, m, ui.RGB(24, 24, 24), ui.RGB(120, 120, 120))
		})
	}, 720, 140)

	if err := tt.Click("Clear screen"); err != nil {
		t.Fatalf("Clear screen button not reachable: %v", err)
	}
	if cleared != 1 {
		t.Fatalf("Clear screen click cleared=%d, want 1", cleared)
	}

	// Selecting default shell updates panel default even when persistence fails,
	// and reports a user-facing notice.
	applyDefaultShell(m, zsh)
	if p.DefaultShell().Path != "/bin/zsh" {
		t.Fatalf("DefaultShell = %q, want /bin/zsh", p.DefaultShell().Path)
	}
	if strings.TrimSpace(p.notice) == "" {
		t.Fatal("expected persistence failure notice on panel")
	}
}

func TestShellIntegrationSettingControlsInjectedCommandAndEnv(t *testing.T) {
	dir := t.TempDir()
	data := t.TempDir()
	var captured []myterm.Options
	stubNativeTerminalOpen(t, func(opts myterm.Options) (*myterm.Terminal, error) {
		captured = append(captured, opts)
		return &myterm.Terminal{}, nil
	})
	shells := []terminalruntime.ShellOption{{ID: "bash", Name: "bash", Path: "/bin/bash", Args: []string{"-l"}}}
	var s Sessions
	s.ConfigureShells(shells, "/bin/bash")
	s.SetShellIntegration(true, data)
	_ = s.Get(dir, false)
	if len(captured) != 1 {
		t.Fatalf("%d opens", len(captured))
	}
	if got := captured[0].Command; len(got) != 3 || got[0] != "/bin/bash" || got[1] != "--posix" || got[2] != "-l" {
		t.Fatalf("integrated command = %#v", got)
	}
	if len(captured[0].Env) != 1 || !strings.HasPrefix(captured[0].Env[0], "ENV=") {
		t.Fatalf("integrated env = %#v", captured[0].Env)
	}

	offDir := t.TempDir()
	s.SetShellIntegration(false, data)
	_ = s.Get(offDir, false)
	if len(captured) != 2 {
		t.Fatalf("%d opens after disabling", len(captured))
	}
	if got := captured[1].Command; !reflect.DeepEqual(got, []string{"/bin/bash", "-l"}) {
		t.Fatalf("command with integration off = %#v", got)
	}
	if len(captured[1].Env) != 0 {
		t.Fatalf("env with integration off = %#v", captured[1].Env)
	}
}

func TestShellIntegrationPrepareFailureFallsBackToUnmodifiedCommand(t *testing.T) {
	workspace := t.TempDir()
	blocker := filepath.Join(t.TempDir(), "not-a-directory")
	if err := os.WriteFile(blocker, []byte("file"), 0o644); err != nil {
		t.Fatal(err)
	}
	var captured []myterm.Options
	stubNativeTerminalOpen(t, func(opts myterm.Options) (*myterm.Terminal, error) {
		captured = append(captured, opts)
		return &myterm.Terminal{}, nil
	})
	shells := []terminalruntime.ShellOption{{ID: "bash", Name: "bash", Path: "/bin/bash", Args: []string{"-l"}}}
	var s Sessions
	s.ConfigureShells(shells, "/bin/bash")
	s.SetShellIntegration(true, blocker)
	p := s.Get(workspace, false)
	if p == nil || p.Err != nil {
		t.Fatalf("pane failed despite best-effort integration: p=%p err=%v", p, p.Err)
	}
	if len(captured) != 1 {
		t.Fatalf("%d opens", len(captured))
	}
	if got := captured[0].Command; !reflect.DeepEqual(got, []string{"/bin/bash", "-l"}) {
		t.Fatalf("fallback command = %#v", got)
	}
	if len(captured[0].Env) != 0 {
		t.Fatalf("fallback env = %#v", captured[0].Env)
	}
}
