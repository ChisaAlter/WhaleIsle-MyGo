package terminal

import (
	"testing"

	myterm "github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"

	"whaleisle/internal/store/hostterminal"
	"whaleisle/internal/ui/design"
	"whaleisle/internal/ui/i18n"
	"whaleisle/internal/ui/theme"
)

func TestTerminalThemeInjectsSearchHighlightTokens(t *testing.T) {
	for _, dark := range []bool{false, true} {
		colors := theme.Default().Active(dark)
		th := terminalTheme(colors, dark)
		if !sameColor(th.SearchMatch, design.TerminalSearchMatch(dark)) {
			t.Fatalf("dark=%v SearchMatch=%v, want %v", dark, th.SearchMatch, design.TerminalSearchMatch(dark))
		}
		if !sameColor(th.SearchActiveMatch, design.TerminalSearchActiveMatch(dark)) {
			t.Fatalf("dark=%v SearchActiveMatch=%v, want %v", dark, th.SearchActiveMatch, design.TerminalSearchActiveMatch(dark))
		}
		if sameColor(th.SearchMatch, th.Selection) || sameColor(th.SearchActiveMatch, th.Selection) {
			t.Fatalf("dark=%v search highlights must be visually distinct from selection", dark)
		}
	}
}

func TestLocalTerminalToolbarAndFindBarLifecycle(t *testing.T) {
	old := i18n.Locale()
	i18n.SetLocale(i18n.LocaleEN)
	defer i18n.SetLocale(old)

	term := new(myterm.Terminal)
	pane := &terminalPane{id: 1, term: term}
	p := &Panel{
		cwd:    "workspace",
		panes:  []*terminalPane{pane},
		groups: []*terminalGroup{{id: 1, panes: []uint64{1}}},
		active: 1,
		Term:   term,
	}

	tt := ui.NewTester(func(c *ui.Context) {
		View(c, Model{Panel: p, ThemeID: theme.IDDeepseekDark, SystemDark: true})
	}, 760, 360)

	// Toolbar search button opens the find bar and focuses the input.
	if err := tt.Click("Find output"); err != nil {
		t.Fatalf("click toolbar find button: %v", err)
	}
	tt.Frame()
	if !pane.find.open {
		t.Fatal("find bar did not open after clicking toolbar button")
	}
	if !tt.Focused("Find in terminal") {
		t.Fatal("find input did not receive focus on open")
	}

	// Typing updates query and syncs with terminal search state.
	tt.Type("ERR")
	tt.Frame()
	if pane.find.query != "ERR" {
		t.Fatalf("find query = %q, want ERR", pane.find.query)
	}
	if st := term.SearchState(); st.Query != "ERR" {
		t.Fatalf("terminal SearchState.Query = %q, want ERR", st.Query)
	}

	// Toggle Match case (Aa) and Regular expression (.*).
	if err := tt.Click("Match case"); err != nil {
		t.Fatalf("click Match case: %v", err)
	}
	tt.Frame()
	if !pane.find.caseSensitive || !term.SearchState().Options.CaseSensitive {
		t.Fatal("Match case toggle did not update search options")
	}

	if err := tt.Click("Regular expression"); err != nil {
		t.Fatalf("click Regular expression: %v", err)
	}
	tt.Frame()
	if !pane.find.regex || !term.SearchState().Options.Regex {
		t.Fatal("Regular expression toggle did not update search options")
	}

	// Invalid regex displays controlled bilingual message without crashing.
	pane.find.query = "[unclosed"
	tt.Frame()
	if !term.SearchState().InvalidRegex {
		t.Fatal("expected InvalidRegex=true for [unclosed")
	}
	if !tt.HasText("Invalid regular expression") {
		t.Fatal("missing controlled invalid regex message")
	}

	// Close button dismisses find bar, clears terminal search, and returns focus.
	if err := tt.Click("Close find"); err != nil {
		t.Fatalf("click Close find: %v", err)
	}
	tt.Frame()
	if pane.find.open {
		t.Fatal("find bar stayed open after clicking Close find")
	}
	if st := term.SearchState(); st.Query != "" {
		t.Fatalf("terminal search was not cleared on close: %+v", st)
	}
}

func TestFindBarEscapeAndIMEGuard(t *testing.T) {
	old := i18n.Locale()
	i18n.SetLocale(i18n.LocaleZH)
	defer i18n.SetLocale(old)

	term := new(myterm.Terminal)
	st := &terminalFindState{}
	st.openBar()
	returned := 0
	colors := theme.Resolve(theme.IDDeepseekDark).Active(true)

	tt := ui.NewTester(func(c *ui.Context) {
		ui.Column(c).Fill().Children(func() {
			paintTerminalFindBar(c, "test-find-bar", st, term, colors, true, func() {
				returned++
			})
		})
	}, 640, 120)

	if !tt.Focused("查找终端输出") {
		t.Fatal("find input not focused")
	}
	// Verify Chinese invalid-regex copy.
	st.regex = true
	st.query = "("
	tt.Frame()
	if !tt.HasText("正则表达式语法无效") {
		t.Fatal("missing Chinese invalid regex copy")
	}

	// Pressing Escape closes the find bar and triggers return focus.
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if st.open {
		t.Fatal("Escape did not close find bar")
	}
	if returned != 1 {
		t.Fatalf("returnFocus calls = %d, want 1", returned)
	}
}

func TestFindBarIMEComposingIgnoresEnterAndEscape(t *testing.T) {
	term := new(myterm.Terminal)
	st := &terminalFindState{}
	st.openBar()
	returned := 0
	colors := theme.Resolve(theme.IDDeepseekDark).Active(true)

	tt := ui.NewTester(func(c *ui.Context) {
		ui.Column(c).Fill().Children(func() {
			paintTerminalFindBar(c, "ime-find-bar", st, term, colors, true, func() {
				returned++
			})
		})
	}, 640, 120)

	tt.Compose("zhong", 5)
	tt.Frame()
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if !st.open || returned != 0 {
		t.Fatalf("Escape while IME composing closed find bar: open=%v returned=%d", st.open, returned)
	}
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	if !st.open {
		t.Fatal("Enter while IME composing unexpectedly closed find bar")
	}
}

func TestHostTerminalReadOnlyCanOpenFindAndDropResetsState(t *testing.T) {
	old := i18n.Locale()
	i18n.SetLocale(i18n.LocaleEN)
	defer i18n.SetLocale(old)

	term := new(myterm.Terminal)
	h := &HostState{terminal: term}
	store := &hostterminal.Store{}
	v := hostLayoutView()
	v.Writable = false // Read-only Host terminal

	tt := ui.NewTester(func(c *ui.Context) {
		hostSurface(c, h, store, "ro-session", theme.Resolve(theme.IDDeepseekDark).Active(true), v, HostActions{})
	}, 720, 360)

	// Open find via HostResourceMenu even when read-only.
	if err := tt.RightClick("Terminal"); err != nil {
		t.Fatalf("right click terminal: %v", err)
	}
	if err := tt.ChooseMenuItem("Find output"); err != nil {
		t.Fatalf("choose Find output menu item: %v", err)
	}
	tt.Frame()
	if !h.find.open {
		t.Fatal("Host read-only terminal did not open find bar from menu")
	}
	if !h.CanFind() {
		t.Fatal("HostState.CanFind() should be true while find bar is open")
	}

	tt.Type("panic")
	tt.Frame()
	if h.find.query != "panic" {
		t.Fatalf("Host find query = %q, want panic", h.find.query)
	}

	// Dropping attachment resets find state cleanly.
	h.drop()
	if h.find.open || h.CanFind() {
		t.Fatal("HostState.drop() did not reset find state")
	}
}
