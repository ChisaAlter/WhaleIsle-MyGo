package terminal

import (
	"fmt"
	"runtime"
	"unicode/utf8"

	myterm "github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"

	"whaleisle/internal/ui/chrome"
	"whaleisle/internal/ui/coss"
	"whaleisle/internal/ui/design"
	"whaleisle/internal/ui/theme"
	"whaleisle/internal/ui/widgets"
)

// terminalFindState holds persistent find-bar state owned by a terminalPane or
// HostState so coss.Input always binds a stable heap string pointer.
type terminalFindState struct {
	open          bool
	focusPending  bool
	selectPending bool
	query         string
	lastQuery     string
	caseSensitive bool
	lastCase      bool
	regex         bool
	lastRegex     bool
}

func (s *terminalFindState) openBar() {
	if s == nil {
		return
	}
	s.open = true
	s.focusPending = true
	s.selectPending = true
}

func (s *terminalFindState) closeBar(term *myterm.Terminal) {
	if s == nil {
		return
	}
	s.open = false
	s.focusPending = false
	s.selectPending = false
	s.lastQuery = ""
	s.lastCase = false
	s.lastRegex = false
	if term != nil {
		term.ClearSearch()
	}
}

func (s *terminalFindState) reset(term *myterm.Terminal) {
	if s == nil {
		return
	}
	s.closeBar(term)
}

func (s *terminalFindState) syncSearch(term *myterm.Terminal) myterm.SearchState {
	if s == nil || term == nil {
		return myterm.SearchState{Active: -1}
	}
	if s.query != s.lastQuery || s.caseSensitive != s.lastCase || s.regex != s.lastRegex {
		s.lastQuery = s.query
		s.lastCase = s.caseSensitive
		s.lastRegex = s.regex
		return term.SetSearch(s.query, myterm.SearchOptions{
			CaseSensitive: s.caseSensitive,
			Regex:         s.regex,
		})
	}
	return term.SearchState()
}

func terminalFindToggleVariant(active bool) widgets.ButtonVariant {
	if active {
		return widgets.ButtonPrimary
	}
	return widgets.ButtonGhost
}

func terminalFindShortcutMods() ui.Modifiers {
	if runtime.GOOS == "darwin" {
		return ui.Cmd
	}
	return ui.Ctrl | ui.Shift
}

func paintTerminalFindBar(
	c *ui.Context,
	key string,
	st *terminalFindState,
	term *myterm.Terminal,
	colors theme.Colors,
	dark bool,
	onReturnFocus func(),
) {
	if st == nil || !st.open {
		return
	}
	muted := chrome.Color(colors.Muted)
	border := chrome.Color(colors.Border)
	danger := chrome.Color(colors.Danger)

	bar := chrome.FrostSurface(
		ui.Row(c.Key(key)).
			FillWidth().
			MinHeight(design.Sp(8.5)).
			Shrink(0).
			Gap(design.Sp(1.5)).
			Padding(design.Sp(1), design.Sp(2), design.Sp(1), design.Sp(2)).
			AlignItems(ui.Center),
		colors,
		dark,
		c.Theme().Surface,
		design.RadiusSM,
	).DrawOver(func(p *ui.Painter, r ui.Rect) {
		p.Fill(ui.Rect{X: r.X, Y: r.Y + r.H - design.BorderWidth/2, W: r.W, H: design.BorderWidth / 2}, border, 0)
	})

	bar.Children(func() {
		var input ui.Element
		ui.Box(c).Grow(1).Shrink(1).MinWidth(design.Sp(20)).MaxWidth(design.Sp(64)).Children(func() {
			input = coss.Input(c, &st.query, coss.InputOptions{
				Key:         key + "-input",
				Size:        coss.InputSM,
				Label:       terminalLabel("查找终端输出", "Find in terminal"),
				Placeholder: terminalLabel("查找输出…", "Find output…"),
			})
		})
		if st.focusPending {
			input.Focus()
			st.focusPending = false
		}
		if st.selectPending && input.Focused() {
			if n := utf8.RuneCountInString(st.query); n > 0 {
				input.SetTextSelection(0, n)
			}
			st.selectPending = false
		}
		if !input.Composing() && input.Shortcut(terminalFindShortcutMods(), ui.KeyF) {
			if n := utf8.RuneCountInString(st.query); n > 0 {
				input.SetTextSelection(0, n)
			}
		}

		state := st.syncSearch(term)

		matchCaseLabel := terminalLabel("区分大小写", "Match case")
		if widgets.Button(c, colors, "Aa", widgets.ButtonSpec{
			Variant: terminalFindToggleVariant(st.caseSensitive),
			Size:    widgets.ButtonSmall,
		}).Shrink(0).Label(matchCaseLabel).Tooltip(matchCaseLabel).Clicked() {
			st.caseSensitive = !st.caseSensitive
			state = st.syncSearch(term)
		}

		regexLabel := terminalLabel("正则表达式", "Regular expression")
		if widgets.Button(c, colors, ".*", widgets.ButtonSpec{
			Variant: terminalFindToggleVariant(st.regex),
			Size:    widgets.ButtonSmall,
		}).Shrink(0).Label(regexLabel).Tooltip(regexLabel).Clicked() {
			st.regex = !st.regex
			state = st.syncSearch(term)
		}

		switch {
		case state.InvalidRegex:
			ui.Text(c, terminalLabel("正则表达式语法无效", "Invalid regular expression")).
				FontSize(theme.InterfaceSize(11)).
				TextColor(danger).
				Shrink(0)
		case state.AltScreen:
			ui.Text(c, terminalLabel("备用屏幕不支持回溯查找", "Alternate screen")).
				FontSize(theme.InterfaceSize(11)).
				TextColor(muted).
				Shrink(0)
		default:
			counter := "0/0"
			if state.Total > 0 && state.Active >= 0 {
				if state.Capped {
					counter = fmt.Sprintf("%d/%d+", state.Active+1, state.Total)
				} else {
					counter = fmt.Sprintf("%d/%d", state.Active+1, state.Total)
				}
			}
			ui.Text(c, counter).
				FontSize(theme.InterfaceSize(11)).
				TextColor(muted).
				Shrink(0)
		}

		navDisabled := term == nil || state.Total == 0 || state.InvalidRegex || state.AltScreen
		if !input.Composing() {
			if input.Shortcut(ui.Shift, ui.KeyEnter) {
				if !navDisabled {
					term.SearchPrev()
				}
			} else if input.Submitted() {
				if !navDisabled {
					term.SearchNext()
				}
			}
		}

		prevLabel := terminalLabel("上一个匹配", "Previous match")
		if widgets.Button(c, colors, "↑", widgets.ButtonSpec{
			Variant:  widgets.ButtonGhost,
			Size:     widgets.ButtonSmall,
			Disabled: navDisabled,
		}).Shrink(0).Label(prevLabel).Tooltip(prevLabel).Clicked() {
			term.SearchPrev()
		}

		nextLabel := terminalLabel("下一个匹配", "Next match")
		if widgets.Button(c, colors, "↓", widgets.ButtonSpec{
			Variant:  widgets.ButtonGhost,
			Size:     widgets.ButtonSmall,
			Disabled: navDisabled,
		}).Shrink(0).Label(nextLabel).Tooltip(nextLabel).Clicked() {
			term.SearchNext()
		}

		closeLabel := terminalLabel("关闭查找", "Close find")
		closeClicked := widgets.Button(c, colors, "×", widgets.ButtonSpec{
			Variant: widgets.ButtonGhost,
			Size:    widgets.ButtonSmall,
		}).Shrink(0).Label(closeLabel).Tooltip(closeLabel).Clicked()
		escapePressed := !input.Composing() && (input.Shortcut(0, ui.KeyEscape) || c.PageShortcut(0, ui.KeyEscape))
		if escapePressed || closeClicked {
			st.closeBar(term)
			if onReturnFocus != nil {
				onReturnFocus()
			}
		}
	})
}
