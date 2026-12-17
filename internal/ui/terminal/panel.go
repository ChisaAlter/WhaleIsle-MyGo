// Package terminal embeds native MyGo Ghostty PTYs in the workspace bottom pane.
package terminal

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync/atomic"
	"time"
	"whaleisle/internal/desktop/terminalruntime"
	"whaleisle/internal/errcopy"
	"whaleisle/internal/ui/widgets"

	"github.com/egoist/mygo"
	myterm "github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"

	"whaleisle/internal/ui/chrome"
	"whaleisle/internal/ui/design"
	"whaleisle/internal/ui/i18n"
	"whaleisle/internal/ui/theme"
)

// Panel owns a workspace's independent PTYs and split groups. Term and Err
// mirror the active pane for existing callers. Hiding never closes a process.
type Panel struct {
	Term *myterm.Terminal
	Err  error
	cwd  string
	// Maximized uses 75% of the center column without overwriting its saved size.
	Maximized bool

	panes         []*terminalPane
	groups        []*terminalGroup
	active        uint64
	focused       uint64
	focusPending  uint64
	chromeFocus   uint64
	nextID        uint64
	notice        string
	onOpenTarget  func(string) error
	returnFocusFn func()
	// pendingClose holds the pane whose close is waiting for confirmation.
	pendingClose         uint64
	defaultShell         terminalruntime.ShellOption
	shellIntegration     bool
	shellIntegrationRoot string
	invalidate           atomic.Pointer[func()]
	renamingID           uint64
	renameDraft          string
	renameSeed           string
}

var newNativeTerminal = myterm.New

// Open starts the first shell in a nonempty, existing workspace directory.
func Open(workspaceRoot string, dark bool) *Panel {
	return OpenWithShell(workspaceRoot, dark, terminalruntime.ShellOption{})
}

// OpenWithShell starts the first shell using shell as the panel's default shell.
func OpenWithShell(workspaceRoot string, dark bool, shell terminalruntime.ShellOption) *Panel {
	return openPanel(workspaceRoot, dark, shell, false, "")
}

func openPanel(workspaceRoot string, dark bool, shell terminalruntime.ShellOption, shellIntegration bool, shellIntegrationRoot string) *Panel {
	p := &Panel{cwd: strings.TrimSpace(workspaceRoot)}
	p.SetDefaultShell(shell)
	p.SetShellIntegration(shellIntegration, shellIntegrationRoot)
	_ = p.createPane(dark, false, false)
	return p
}

func openNativeTerminal(root string, dark bool, command []string, env []string, onLink ...func(string) bool) (*myterm.Terminal, error) {
	if err := terminalruntime.ValidateWorkspaceDir(root); err != nil {
		return nil, err
	}
	if err := prepareNativeRuntime(); err != nil {
		return nil, err
	}
	// Open before the first frame has a theme id: the default palette of the
	// half; View refines it once the workspace's theme is known.
	themed := terminalTheme(theme.Default().Active(dark), dark)
	opts := myterm.Options{
		Dir: root, Theme: themed, DarkTheme: themed, Transparent: true,
		PTYResizeDelay: 150 * time.Millisecond,
		Font:           terminalFont(theme.RenderPreferences().Terminal),
	}
	if len(command) > 0 {
		opts.Command = append([]string(nil), command...)
	}
	if len(env) > 0 {
		opts.Env = append([]string(nil), env...)
	}
	opts.LinkAt = TargetAt
	if len(onLink) > 0 {
		opts.OnLinkActivate = onLink[0]
	}
	return newNativeTerminal(opts)
}

func (p *Panel) Workspace() string {
	if p == nil {
		return ""
	}
	return p.cwd
}

// RunningCount counts live PTYs, including hidden panes, without counting
// retained output from an exited process. The caller serializes panel access.
func (p *Panel) RunningCount() int {
	if p == nil {
		return 0
	}
	running := func(term *myterm.Terminal) bool {
		if term == nil || term.Done() == nil {
			return false
		}
		select {
		case <-term.Done():
			return false
		default:
			return true
		}
	}
	if len(p.panes) == 0 {
		if running(p.Term) {
			return 1
		}
		return 0
	}
	count := 0
	for _, pane := range p.panes {
		if running(pane.term) {
			count++
		}
	}
	return count
}

// closeTerminalWait is a package seam so unit tests can verify concurrent
// bounded teardown without spawning native Ghostty terminals.
var closeTerminalWait = func(ctx context.Context, term *myterm.Terminal) error {
	return term.CloseWait(ctx)
}

func closeTerminalsWait(ctx context.Context, terms []*myterm.Terminal) {
	if len(terms) == 0 {
		return
	}
	terminalruntime.CloseConcurrently(ctx, len(terms), func(ctx context.Context, i int) {
		if terms[i] != nil {
			_ = closeTerminalWait(ctx, terms[i])
		}
	})
}

func (p *Panel) detachTerminals() []*myterm.Terminal {
	if p == nil {
		return nil
	}
	var terms []*myterm.Terminal
	if len(p.panes) == 0 {
		if p.Term != nil {
			terms = append(terms, p.Term)
		}
	} else {
		for _, pane := range p.panes {
			if pane == nil {
				continue
			}
			if pane.remote != nil {
				pane.remote.Cancel()
			}
			if pane.term != nil {
				terms = append(terms, pane.term)
			}
		}
	}
	p.panes, p.groups = nil, nil
	p.active, p.focused, p.focusPending = 0, 0, 0
	p.pendingClose = 0
	p.renamingID, p.renameDraft, p.renameSeed = 0, "", ""
	p.Term, p.Err = nil, nil
	p.notice = ""
	return terms
}

// Close releases every process in this workspace without waiting for exit.
func (p *Panel) Close() {
	for _, term := range p.detachTerminals() {
		_ = term.Close()
	}
}

// CloseWait detaches every pane in this workspace and closes all terminals
// concurrently under ctx.
func (p *Panel) CloseWait(ctx context.Context) {
	closeTerminalsWait(ctx, p.detachTerminals())
}

// FocusActive arms a one-shot focus request for the active terminal pane
// when explicitly opening or switching into the terminal drawer.
func (p *Panel) FocusActive() {
	if p == nil || len(p.panes) == 0 {
		return
	}
	if p.active == 0 || p.pane(p.active) == nil {
		p.activate(p.panes[0].id)
	}
	if p.active != 0 {
		p.focusPending = p.active
	}
}

// OpenFind opens and focuses the inline find bar on the active terminal pane.
func (p *Panel) OpenFind() {
	if p == nil {
		return
	}
	pane := p.pane(p.active)
	if pane == nil && len(p.panes) > 0 {
		pane = p.panes[0]
		p.activate(pane.id)
	}
	if pane == nil {
		return
	}
	pane.find.openBar()
}

// CanFind reports whether this local terminal panel currently owns keyboard
// focus or already has an open inline find bar on its active pane.
func (p *Panel) CanFind() bool {
	if p == nil || len(p.panes) == 0 {
		return false
	}
	if p.focused != 0 {
		return true
	}
	if pane := p.pane(p.active); pane != nil && pane.find.open {
		return true
	}
	return false
}

// HasFocus reports whether a local terminal pane currently owns keyboard focus
// and is not blocked by tab renaming, a close confirmation prompt, or a pending
// inline find bar focus transition.
func (p *Panel) HasFocus() bool {
	if p == nil || len(p.panes) == 0 || p.focused == 0 {
		return false
	}
	if p.renamingID != 0 || p.pendingClose != 0 {
		return false
	}
	pane := p.pane(p.focused)
	if pane == nil || pane.find.focusPending {
		return false
	}
	return true
}

// ClearFocus cancels any pending one-shot focus request so collapsing and
// reopening the terminal drawer never steals focus from the composer, and
// returns focus if a terminal pane currently held it.
func (p *Panel) ClearFocus() {
	if p == nil {
		return
	}
	hadFocus := p.focused != 0
	p.focusPending = 0
	p.focused = 0
	if hadFocus && p.returnFocusFn != nil {
		p.returnFocusFn()
	}
}

// CloseDrawer collapses focus ownership and runs optional focus restoration when
// the terminal drawer held focus.
func (p *Panel) CloseDrawer(returnFocus ...func()) {
	if p == nil {
		return
	}
	if len(returnFocus) > 0 && returnFocus[0] != nil {
		p.returnFocusFn = returnFocus[0]
	}
	p.FlushResize()
	p.ClearFocus()
}

// ShellOption describes a locally discovered shell choice rendered in the
// terminal toolbar without exposing runtime discovery internals to shell frames.
type ShellOption struct {
	ID   string
	Name string
	Path string
	Args []string
}

func (s ShellOption) runtimeOption() terminalruntime.ShellOption {
	return terminalruntime.ShellOption{
		ID:   s.ID,
		Name: s.Name,
		Path: s.Path,
		Args: append([]string(nil), s.Args...),
	}
}

type Model struct {
	Panel      *Panel
	ThemeID    string
	SystemDark bool
	// ShellsNote is an optional read-only environment note.
	ShellsNote string
	// Shells lists locally discovered shells for the toolbar picker and menus.
	Shells []ShellOption
	// RemoteShell is the SSH target offered only for SSH-mirror workspaces.
	RemoteShell *RemoteShellTarget
	// DefaultShell is the currently persisted default shell path (empty = system default).
	DefaultShell string
	// OnSelectDefaultShell persists a new default shell path; returning an error
	// displays a notice without blocking the active session.
	OnSelectDefaultShell func(path string) error
	OnRestart            func()
	// OnClose hides/removes the workspace panel once its last PTY is closed.
	OnClose       func()
	OnReturnFocus func()
	// OnOpenShortcuts opens the settings shortcuts page; nil keeps the menu
	// entry disabled because this build cannot navigate there.
	OnOpenShortcuts func()
	OnAddToChat     func(string) error
	CanAddToChat    bool
	// TargetBinding identifies the painted Host/session for pointer ownership.
	TargetBinding string
	OnOpenTarget  func(selection string) error
	// ShortcutHints maps command IDs to platform-formatted display strings
	// rendered in toolbar button tooltips.
	ShortcutHints map[string]string
}

func terminalLabel(zh, en string) string {
	return i18n.Pick(zh, en)
}

func terminalTitle(pane *terminalPane) string {
	name := fmt.Sprintf("%s %d", i18n.T(i18n.KeyTerminalTitle), pane.id)
	if custom := strings.TrimSpace(pane.customTitle); custom != "" {
		return name + ": " + truncateRunes(custom, 40)
	}
	if pane.term != nil {
		title := strings.TrimSpace(pane.term.Title())
		if title != "" {
			name += ": " + truncateRunes(title, 40)
		}
	}
	return name
}

func closePaneFromView(m Model, id uint64) {
	m.Panel.closePane(id)
	if len(m.Panel.panes) == 0 {
		if m.OnReturnFocus != nil {
			m.OnReturnFocus()
		}
		if m.OnClose != nil {
			m.OnClose()
		}
	}
}

func View(c *ui.Context, m Model) {
	colors := theme.Resolve(m.ThemeID).ActiveFor(c, m.SystemDark)
	fg := chrome.Color(colors.FG)
	muted := chrome.Color(colors.Muted)
	border := chrome.Color(colors.Border)
	p := m.Panel
	if p != nil {
		invalidate := c.Invalidate
		p.invalidate.Store(&invalidate)
		p.onOpenTarget = m.OnOpenTarget
		if m.OnReturnFocus != nil {
			p.returnFocusFn = m.OnReturnFocus
		}
		hadPanes := len(p.panes) > 0
		for _, pane := range append([]*terminalPane(nil), p.panes...) {
			if pane.term != nil {
				select {
				case <-pane.term.Done():
					p.closePane(pane.id)
				default:
				}
			}
		}
		if hadPanes && len(p.panes) == 0 {
			if m.OnReturnFocus != nil {
				m.OnReturnFocus()
			}
			if m.OnClose != nil {
				m.OnClose()
			}
		}
		for _, pane := range p.panes {
			p.pollRemotePane(pane, m.SystemDark)
		}
	}
	selection := ""
	if p != nil && p.Term != nil {
		if text, ok := p.Term.SelectionText(); ok {
			selection = text
		}
	}

	selectionKey := captureSelectionKey(m, selection)

	root := chrome.GlassSurface(ui.Column(c).Fill().MinHeight(0).MinWidth(0), chrome.Color(colors.BG), chrome.MaterialTerminal)
	root.ContextMenu(func(menu *ui.Menu) {
		if p != nil && menu.Item(terminalLabel("查找输出", "Find output")).Disabled(p.active == 0).Chosen() {
			p.OpenFind()
		}
		if p != nil && menu.Item(i18n.T(i18n.KeyTerminalRename)).Disabled(p.active == 0).Chosen() {
			p.beginRenameByID(p.active)
		}
		if p != nil && menu.Item(i18n.T(i18n.KeyTerminalClear)).Disabled(p.active == 0).Chosen() {
			p.ClearActive()
		}
		if p != nil && (len(m.Shells) > 0 || m.RemoteShell != nil) {
			menu.Submenu(i18n.T(i18n.KeyTerminalNewWithShell), func(sub *ui.Menu) {
				if m.RemoteShell != nil {
					target := *m.RemoteShell
					if sub.Item(target.label()).Disabled(p.cwd == "").Chosen() {
						if p.createRemotePane(m.SystemDark, false, false, target) == nil {
							p.focusPending = p.active
						}
					}
				}
				for _, sh := range m.Shells {
					if sub.Item(shellDisplayName(sh)).Disabled(p.cwd == "").Chosen() {
						if p.createPaneWithShell(m.SystemDark, false, false, sh.runtimeOption()) == nil {
							p.focusPending = p.active
						}
					}
				}
			})
		}
		menu.Separator()
		if p != nil && menu.Item(i18n.T(i18n.KeyTerminalCopyCwd)).Disabled(p.cwd == "").Chosen() {
			mygo.Clipboard.WriteText(p.currentDirectory())
		}
		if m.OnRestart != nil && menu.Item(i18n.T(i18n.KeyTerminalRestart)).Chosen() {
			m.OnRestart()
		}
		menu.Separator()
		if m.OnOpenShortcuts == nil {
			menu.Item(i18n.T(i18n.KeySurfacesTerminalShortcuts)).Disabled(true)
		} else if menu.Item(i18n.T(i18n.KeySurfacesTerminalShortcuts)).Chosen() {
			m.OnOpenShortcuts()
		}
	})
	root.Children(func() {
		if note := strings.TrimSpace(m.ShellsNote); note != "" {
			ui.Text(c, note).FontSize(11).TextColor(muted).Padding(design.Sp(1), design.Sp(3), design.Sp(1), design.Sp(3))
		}
		if p == nil {
			ui.Text(c, i18n.T(i18n.KeyTerminalUnavailable)).FontSize(12).TextColor(muted).Padding(design.Sp(2), design.Sp(3), design.Sp(2), design.Sp(3))
			return
		}
		if p.notice != "" && len(p.panes) > 0 {
			ui.Row(c).Absolute().Top(design.Sp(1)).Right(design.Sp(3)).Gap(design.Sp(1.5)).AlignItems(ui.Center).Padding(design.Sp(0.5), design.Sp(2)).Radius(design.RadiusMD).Background(c.Theme().Surface).Border(design.BorderWidth/2, c.Theme().Border).Children(func() {
				ui.Text(c, p.notice).FontSize(11).TextColor(muted)
				if widgets.Button(c, colors, terminalLabel("关闭提示", "Dismiss"), widgets.ButtonSpec{Variant: widgets.ButtonGhost, Size: widgets.ButtonSmall}).Clicked() {
					p.notice = ""
				}
			})
		}
		if len(p.panes) == 0 {
			message := terminalLabel("终端已关闭。", "Terminal closed.")
			if p.Err != nil {
				message = errcopy.Sentence(p.Err)
			}
			ui.Text(c, message).FontSize(12).TextColor(muted).Padding(design.Sp(2), design.Sp(3), design.Sp(2), design.Sp(3))
			return
		}
		group := p.activeGroup()
		if group == nil {
			return
		}
		paint := func() {
			multiPane := len(group.panes) > 1
			for _, id := range append([]uint64(nil), group.panes...) {
				shell := p.pane(id)
				if shell == nil {
					continue
				}
				paneBox := ui.Column(c).Key(shell.id).Fill().Grow(1).MinWidth(0).MinHeight(0).Padding(design.Sp(1), design.Sp(2), design.Sp(2), design.Sp(2))
				if multiPane {
					paneBox.Radius(design.RadiusMD).Border(design.BorderWidth, c.Theme().Border)
				}
				paneBox.Children(func() {
					if shell.remote.Pending() && shell.term == nil && shell.err == nil {
						ui.Text(c, terminalLabel("正在连接远程终端…", "Connecting to the remote terminal…")).FontSize(12).TextColor(muted)
						return
					}
					if shell.err != nil {
						ui.Text(c, remoteErrorText(shell.err)).FontSize(12).TextColor(muted)
						if shell.remoteTarget != nil {
							if widgets.Button(c, colors, terminalLabel("重试", "Retry"), widgets.ButtonSpec{Variant: widgets.ButtonOutline, Size: widgets.ButtonSmall}).Clicked() {
								p.retryRemotePane(shell.id)
							}
						}
						return
					}
					if shell.term == nil {
						return
					}
					select {
					case <-shell.term.Done():
						ui.Text(c, fmt.Sprintf(terminalLabel("进程已退出（code %d），重启可新建当前终端", "Process exited (code %d). Restart reopens this terminal."), shell.term.ExitCode())).FontSize(11).TextColor(muted)
					default:
					}
					font := theme.RenderPreferences().Terminal
					if shell.appearanceFont != font {
						shell.term.SetFont(terminalFont(font))
						shell.appearanceFont = font
					}
					colors := theme.Resolve(m.ThemeID).ActiveFor(c, m.SystemDark)
					if shell.appearanceColors != colors {
						native := terminalTheme(colors, m.SystemDark)
						shell.term.SetTheme(native, native)
						shell.appearanceColors = colors
					}
					paneID := shell.id
					paintTerminalFindBar(c, fmt.Sprintf("terminal-find-bar-%d", paneID), &shell.find, shell.term, colors, m.SystemDark, func() {
						p.focusPending = paneID
					})
					shell.term.SetContextMenu(func(menu *ui.Menu) {
						if menu.Item(terminalLabel("查找输出", "Find output")).Chosen() {
							p.activate(paneID)
							shell.find.openBar()
						}
					})
					surface := myterm.View(c, shell.term).Fill().Grow(1).Margin(design.Sp(1), design.Sp(2), design.Sp(1), design.Sp(2))
					if p.focusPending == shell.id && p.renamingID == 0 {
						surface.Focus()
						p.focused = shell.id
						p.focusPending = 0
					} else if p.focusPending == 0 && surface.Focused() {
						p.focused = shell.id
						if shell.id != p.active {
							p.activate(shell.id)
							c.Invalidate()
						}
					} else if p.focused == shell.id && p.focusPending == 0 {
						p.focused = 0
					}
					if fragment := FormatSelection(selection); shell.id == p.active && fragment != "" {
						paintSelectionActionBar(c, m, p, shell, colors, border, surface.Bounds(), selection, fragment, selectionKey)
					}
				})
				if multiPane && shell.id == p.active && p.focused == shell.id {
					paneBox.BorderColor(design.For(c).Ring)
				}
			}
			p.focusPending = 0
		}
		terminalTabs(c, m, fg, muted)
		terminalClosePrompt(c, m, fg, muted)
		ui.Row(c).Fill().Grow(1).MinWidth(0).MinHeight(0).Children(func() {
			if group.vertical {
				ui.Column(c).Key(group.id).Fill().Grow(1).MinHeight(0).Gap(design.BorderWidth / 2).Children(paint)
			} else {
				ui.Row(c).Key(group.id).Fill().Grow(1).MinHeight(0).MinWidth(0).Gap(design.BorderWidth / 2).Children(paint)
			}
		})
	})
}

func selectionActionBarLayout(bounds ui.Rect, winW, winH float32) (availLeft, availRight, pad, maxW, initialTop float32) {
	availLeft = max(float32(0), bounds.X)
	availRight = bounds.X + bounds.W
	if winW > 0 && winW < availRight {
		availRight = winW
	}
	availW := max(float32(0), availRight-availLeft)
	pad = min(design.Sp(2), availW/4)
	maxW = max(float32(0), availW-2*pad)
	maxBottom := bounds.Y + bounds.H
	if winH > 0 && winH < maxBottom {
		maxBottom = winH
	}
	initialTop = max(float32(0), max(bounds.Y, maxBottom-design.Sp(8.5)))
	return availLeft, availRight, pad, maxW, initialTop
}

func paintSelectionActionBar(c *ui.Context, m Model, p *Panel, shell *terminalPane, colors theme.Colors, border ui.Color, bounds ui.Rect, selection, fragment string, selectionKey terminalSelectionKey) {
	winW, winH := c.Size()
	availLeft, availRight, pad, maxW, initialTop := selectionActionBarLayout(bounds, winW, winH)
	ui.Overlay(c, func() {
		bar := ui.Row(c.Key("terminal-selection-bar")).Absolute().Left(availLeft+pad).Top(initialTop).MaxWidth(maxW).MinHeight(design.Sp(6.5)).Wrap().AlignItems(ui.Center).Gap(0).Padding(0, design.Sp(1)).Border(design.BorderWidth/2, border).Radius(design.RadiusMD).Background(chrome.FrostInset(colors, m.SystemDark, c.Theme().Surface)).Label(terminalLabel("终端选区操作", "Terminal selection actions"))
		bar.Children(func() {
			if widgets.Button(c, colors, terminalLabel("复制", "Copy"), widgets.ButtonSpec{Variant: widgets.ButtonGhost, Size: widgets.ButtonSmall}).Clicked() {
				mygo.Clipboard.WriteText(selection)
			}
			if widgets.Button(c, colors, terminalLabel("加入对话", "Add to chat"), widgets.ButtonSpec{Variant: widgets.ButtonPrimary, Size: widgets.ButtonSmall}).Disabled(m.OnAddToChat == nil || !m.CanAddToChat).Clicked() {
				if err := m.OnAddToChat(fragment); err != nil {
					p.notice = errcopy.Sentence(err)
				} else {
					p.notice = terminalLabel("已加入对话草稿", "Added to the chat draft")
					if shell != nil && shell.term != nil {
						shell.term.ClearSelection()
					}
				}
			}
			paintSelectionTarget(c, m, selectionKey)
		})
		bar.OffsetAfterLayout(func(r ui.Rect) ui.Point {
			desiredX := max(availLeft+pad, availRight-pad-r.W)
			if winW > 0 && desiredX+r.W > winW {
				desiredX = max(float32(0), winW-r.W)
			}
			if desiredX < availLeft {
				desiredX = availLeft
			}
			maxBottom := bounds.Y + bounds.H
			if winH > 0 && winH < maxBottom {
				maxBottom = winH
			}
			desiredY := max(bounds.Y, maxBottom-r.H-pad)
			if desiredY < 0 {
				desiredY = 0
			}
			return ui.Point{X: desiredX - r.X, Y: desiredY - r.Y}
		})
	})
}

// FocusedPane reports which pane owns keyboard focus, zero when none does.
func (p *Panel) FocusedPane() uint64 {
	if p == nil {
		return 0
	}
	return p.focused
}

// ScrollPrompt scrolls the focused terminal pane to its previous or next
// shell command prompt. It reports whether a focused terminal exists.
func (p *Panel) ScrollPrompt(previous bool) bool {
	if p == nil || p.focused == 0 {
		return false
	}
	pane := p.pane(p.focused)
	if pane == nil || pane.term == nil {
		return false
	}
	pane.term.ScrollToPrompt(previous)
	return true
}

// LeaveFocus moves keyboard focus to the focused pane's chip on the next frame.
func (p *Panel) LeaveFocus() bool {
	if p == nil || p.focused == 0 || p.pane(p.focused) == nil {
		return false
	}
	p.chromeFocus = p.focused
	return true
}

// FocusLeaveTestPanel builds the focus strip fixture used by frame shortcut tests.
func FocusLeaveTestPanel() *Panel {
	return &Panel{
		cwd:     "workspace",
		panes:   []*terminalPane{{id: 1}},
		groups:  []*terminalGroup{{id: 1, panes: []uint64{1}}},
		active:  1,
		focused: 1,
	}
}

// openRemoteTerminal builds a Conn-backed terminal for one established remote
// shell. Local shell integration never applies: there is no spawned command.
func openRemoteTerminal(root string, dark bool, conn io.ReadWriteCloser) (*myterm.Terminal, error) {
	if conn == nil {
		return nil, errors.New("remote shell connection required")
	}
	if err := terminalruntime.ValidateWorkspaceDir(root); err != nil {
		return nil, err
	}
	if err := prepareNativeRuntime(); err != nil {
		return nil, err
	}
	themed := terminalTheme(theme.Default().Active(dark), dark)
	return newNativeTerminal(myterm.Options{
		Dir: root, Theme: themed, DarkTheme: themed, Transparent: true,
		PTYResizeDelay: 150 * time.Millisecond,
		Font:           terminalFont(theme.RenderPreferences().Terminal),
		Conn:           conn,
		LinkAt:         TargetAt,
	})
}
