package terminal

import (
	"errors"
	"strings"
	"whaleisle/internal/desktop/terminalruntime"
	"whaleisle/internal/errcopy"
	"whaleisle/internal/state"
	"whaleisle/internal/ui/theme"

	myterm "github.com/egoist/mygo/plugins/terminal"
)

const (
	maxPanesPerGroup      = 4
	maxTerminalTitleRunes = 120
	clearScreenSequence   = "\x1b[2J\x1b[3J\x1b[H"
)

var clearTerminal = func(term *myterm.Terminal) {
	term.ClearSelection()
	term.Feed([]byte(clearScreenSequence))
}

var closeNativeTerminal = func(term *myterm.Terminal) error {
	return term.Close()
}

type terminalPane struct {
	appearanceFont   theme.FontPreference
	appearanceColors theme.Colors
	id               uint64
	term             *myterm.Terminal
	err              error
	find             terminalFindState
	shellPath        string
	shellName        string
	shellCommand     []string
	customTitle      string
	remoteTarget     *RemoteShellTarget
	remote           *state.AsyncConn
}

type terminalGroup struct {
	id       uint64
	panes    []uint64
	vertical bool
}

func (p *Panel) pane(id uint64) *terminalPane {
	for _, pane := range p.panes {
		if pane.id == id {
			return pane
		}
	}
	return nil
}

func (p *Panel) activeGroup() *terminalGroup {
	for _, group := range p.groups {
		for _, id := range group.panes {
			if id == p.active {
				return group
			}
		}
	}
	return nil
}

func (p *Panel) activate(id uint64) {
	if pane := p.pane(id); pane != nil {
		if old, next := p.activeGroup(), p.groupFor(id); old != nil && old != next {
			for _, member := range old.panes {
				if hidden := p.pane(member); hidden != nil && hidden.term != nil {
					hidden.term.FlushPTYResize()
				}
			}
		}
		p.active = id
		p.Term, p.Err = pane.term, pane.err
	}
}

func (p *Panel) groupFor(id uint64) *terminalGroup {
	for _, group := range p.groups {
		for _, member := range group.panes {
			if member == id {
				return group
			}
		}
	}
	return nil
}

// FlushResize preserves final PTY dimensions when the drawer is hidden.
func (p *Panel) FlushResize() {
	if p == nil {
		return
	}
	for _, pane := range p.panes {
		if pane.term != nil {
			pane.term.FlushPTYResize()
		}
	}
}

// SetDefaultShell sets the shell used for future New and Split panes.
// Existing panes keep their running shell.
func (p *Panel) SetDefaultShell(shell terminalruntime.ShellOption) {
	if p == nil {
		return
	}
	shell.Args = append([]string(nil), shell.Args...)
	p.defaultShell = shell
}

// SetShellIntegration controls OSC 133 shell integration for future and
// restarted panes. userDataRoot is the app-owned user-data directory; empty
// leaves spawning unchanged even when enabled.
func (p *Panel) SetShellIntegration(enabled bool, userDataRoot string) {
	if p == nil {
		return
	}
	p.shellIntegration = enabled
	p.shellIntegrationRoot = strings.TrimSpace(userDataRoot)
}

func (p *Panel) integratedShellCommand(command []string) ([]string, []string, error) {
	if p == nil || !p.shellIntegration {
		return append([]string(nil), command...), nil, nil
	}
	root := p.shellIntegrationRoot
	if root == "" {
		return append([]string(nil), command...), nil, nil
	}
	argv, env, ok, err := terminalruntime.IntegratedCommand(command, root)
	if err != nil || !ok {
		return append([]string(nil), command...), nil, nil
	}
	return argv, env, nil
}

func (p *Panel) openShellTerminal(dark bool, command []string, onLink func(string) bool) (*myterm.Terminal, error) {
	argv, env, err := p.integratedShellCommand(command)
	if err != nil {
		return nil, err
	}
	return openNativeTerminal(p.cwd, dark, argv, env, onLink)
}

// DefaultShell returns the shell preference used for future New and Split panes.
func (p *Panel) DefaultShell() terminalruntime.ShellOption {
	if p == nil {
		return terminalruntime.ShellOption{}
	}
	sh := p.defaultShell
	sh.Args = append([]string(nil), sh.Args...)
	return sh
}

// ClearActive clears the active terminal's viewport and scrollback buffer
// without injecting text commands into the foreground process.
func (p *Panel) ClearActive() bool {
	if p == nil || p.active == 0 {
		return false
	}
	return p.ClearPane(p.active)
}

// ClearPane clears the specified terminal pane's viewport and scrollback
// buffer. Returns false safely if the pane is missing, closed, or exited.
func (p *Panel) ClearPane(id uint64) bool {
	if p == nil || id == 0 {
		return false
	}
	pane := p.pane(id)
	if pane == nil || pane.term == nil || !runningPane(pane) {
		return false
	}
	clearTerminal(pane.term)
	return true
}

// FocusNextPane cycles focus within the active split group by delta.
// Returns false when the active group has at most one pane or delta is zero.
func (p *Panel) FocusNextPane(delta int) bool {
	if p == nil || delta == 0 {
		return false
	}
	group := p.activeGroup()
	if group == nil || len(group.panes) <= 1 {
		return false
	}
	idx := 0
	for i, id := range group.panes {
		if id == p.active {
			idx = i
			break
		}
	}
	n := len(group.panes)
	nextIdx := ((idx+delta)%n + n) % n
	targetID := group.panes[nextIdx]
	p.activate(targetID)
	p.focusPending = targetID
	if p.focused != 0 {
		p.focused = targetID
	}
	return true
}

// FocusNextGroup cycles across terminal tab groups by delta, flushing hidden
// group PTY sizes via activate and arming focus on the target group's first pane.
func (p *Panel) FocusNextGroup(delta int) bool {
	if p == nil || len(p.groups) <= 1 || delta == 0 {
		return false
	}
	active := p.activeGroup()
	idx := 0
	for i, group := range p.groups {
		if group == active {
			idx = i
			break
		}
	}
	n := len(p.groups)
	nextIdx := ((idx+delta)%n + n) % n
	nextGroup := p.groups[nextIdx]
	if nextGroup == nil || len(nextGroup.panes) == 0 {
		return false
	}
	targetID := nextGroup.panes[0]
	p.activate(targetID)
	p.focusPending = targetID
	if p.focused != 0 {
		p.focused = targetID
	}
	return true
}

// NewLocalPane creates a new independent terminal tab group in the workspace
// directory and arms focus on the new pane.
func (p *Panel) NewLocalPane(dark bool) error {
	if p == nil {
		return errors.New(terminalLabel("本地终端暂不可用", "Local terminal is unavailable"))
	}
	if err := p.createPane(dark, false, false); err != nil {
		return err
	}
	p.focusPending = p.active
	if p.focused != 0 {
		p.focused = p.active
	}
	return nil
}

// SplitActivePane splits the active terminal group horizontally (vertical=false)
// or vertically (vertical=true), capped at maxPanesPerGroup panes.
func (p *Panel) SplitActivePane(dark, vertical bool) error {
	if p == nil {
		return errors.New(terminalLabel("本地终端暂不可用", "Local terminal is unavailable"))
	}
	if err := p.createPane(dark, true, vertical); err != nil {
		return err
	}
	p.focusPending = p.active
	if p.focused != 0 {
		p.focused = p.active
	}
	return nil
}

// ToggleMaximized toggles the terminal drawer's maximized height state.
func (p *Panel) ToggleMaximized() bool {
	if p == nil {
		return false
	}
	p.Maximized = !p.Maximized
	return p.Maximized
}

// RequestCloseActivePane closes the active pane, prompting first if its process
// is still running. When closing the final pane, onReturnFocus and onClose are invoked.
func (p *Panel) RequestCloseActivePane(onClose, onReturnFocus func()) {
	if p == nil || p.active == 0 {
		return
	}
	pane := p.pane(p.active)
	if pane == nil {
		return
	}
	if runningPane(pane) {
		p.pendingClose = pane.id
		return
	}
	p.closePane(pane.id)
	if len(p.panes) == 0 {
		if onReturnFocus != nil {
			onReturnFocus()
		} else if p.returnFocusFn != nil {
			p.returnFocusFn()
		}
		if onClose != nil {
			onClose()
		}
	}
}

func (p *Panel) paneOrdinal(id uint64) int {
	for i, pane := range p.panes {
		if pane.id == id {
			return i + 1
		}
	}
	return 1
}

func (p *Panel) beginRenameByID(id uint64) {
	if p == nil || id == 0 {
		return
	}
	p.beginRename(id, p.paneOrdinal(id))
}

func (p *Panel) beginRename(id uint64, ordinal int) {
	if p == nil || id == 0 {
		return
	}
	pane := p.pane(id)
	if pane == nil {
		return
	}
	p.renamingID = id
	p.focusPending = 0
	if custom := strings.TrimSpace(pane.customTitle); custom != "" {
		p.renameDraft = custom
		p.renameSeed = ""
		return
	}
	seed := terminalTabLabel(pane, ordinal)
	p.renameDraft = seed
	p.renameSeed = seed
}

func (p *Panel) editRename(draft string) {
	if p == nil || p.renamingID == 0 {
		return
	}
	if runes := []rune(draft); len(runes) > maxTerminalTitleRunes {
		draft = string(runes[:maxTerminalTitleRunes])
	}
	p.renameDraft = draft
}

func (p *Panel) commitRename() {
	if p == nil || p.renamingID == 0 {
		return
	}
	pane := p.pane(p.renamingID)
	draft := strings.TrimSpace(p.renameDraft)
	if runes := []rune(draft); len(runes) > maxTerminalTitleRunes {
		draft = string(runes[:maxTerminalTitleRunes])
	}
	if pane != nil {
		switch {
		case draft == "":
			pane.customTitle = ""
		case strings.TrimSpace(pane.customTitle) == "" && p.renameSeed != "" && draft == p.renameSeed:
			pane.customTitle = ""
		default:
			pane.customTitle = draft
		}
	}
	p.renamingID = 0
	p.renameDraft = ""
	p.renameSeed = ""
}

func (p *Panel) cancelRename() {
	if p == nil {
		return
	}
	p.renamingID = 0
	p.renameDraft = ""
	p.renameSeed = ""
}

// createPane starts a shell only for an explicit New or Split action.
// New gets a separate group; Split adds to the active group, capped at four.
func (p *Panel) createPane(dark, split, vertical bool) error {
	return p.createPaneWithShell(dark, split, vertical, p.defaultShell)
}

func (p *Panel) createPaneWithShell(dark, split, vertical bool, shell terminalruntime.ShellOption) error {
	group := p.activeGroup()
	if split && (group == nil || len(group.panes) >= maxPanesPerGroup) {
		msg := terminalLabel("每组最多四个终端", "A split group supports up to four terminals")
		p.notice = msg
		return errors.New(msg)
	}
	p.nextID++
	cmd := shell.Command()
	pane := &terminalPane{
		id:           p.nextID,
		shellPath:    strings.TrimSpace(shell.Path),
		shellName:    strings.TrimSpace(shell.Name),
		shellCommand: cmd,
	}
	term, err := p.openShellTerminal(dark, cmd, p.linkActivator(pane))
	if err != nil {
		p.notice = errcopy.Sentence(err)
		if len(p.panes) == 0 {
			p.Err = err
		}
		return err
	}
	pane.term = term
	p.panes = append(p.panes, pane)
	if split {
		group.panes = append(group.panes, pane.id)
		group.vertical = vertical
	} else {
		p.groups = append(p.groups, &terminalGroup{id: pane.id, panes: []uint64{pane.id}})
	}
	p.notice = ""
	p.activate(pane.id)
	return nil
}

// Restart replaces only the active process, keeping other tabs, split panes,
// the pane's shell command, and its custom title.
func (p *Panel) Restart(dark bool) {
	if p == nil {
		return
	}
	pane := p.pane(p.active)
	if pane == nil {
		_ = p.createPane(dark, false, false)
		return
	}
	if pane.term != nil {
		_ = closeNativeTerminal(pane.term)
		pane.term = nil
	}
	pane.find.reset(nil)
	if pane.remoteTarget != nil {
		pane.term = nil
		p.startRemoteOpen(pane)
	} else {
		pane.term, pane.err = p.openShellTerminal(dark, pane.shellCommand, p.linkActivator(pane))
	}
	p.notice = ""
	p.activate(pane.id)
}

func (p *Panel) closePane(id uint64) {
	pane := p.pane(id)
	if pane == nil {
		return
	}
	if p.renamingID == id {
		p.cancelRename()
	}
	wasFocused := p.focused == id || (p.focused != 0 && p.active == id)
	pane.find.reset(nil)
	if pane.remote != nil {
		pane.remote.Cancel()
	}
	if pane.term != nil {
		_ = closeNativeTerminal(pane.term)
	}
	next := uint64(0)
	for i := 0; i < len(p.groups); i++ {
		group := p.groups[i]
		for j, member := range group.panes {
			if member != id {
				continue
			}
			group.panes = append(group.panes[:j], group.panes[j+1:]...)
			if len(group.panes) > 0 {
				next = group.panes[min(j, len(group.panes)-1)]
			} else {
				p.groups = append(p.groups[:i], p.groups[i+1:]...)
			}
			break
		}
	}
	for i, member := range p.panes {
		if member.id == id {
			p.panes = append(p.panes[:i], p.panes[i+1:]...)
			if next == 0 && len(p.panes) > 0 {
				next = p.panes[min(i, len(p.panes)-1)].id
			}
			break
		}
	}
	if p.active == id {
		p.active, p.focused, p.focusPending = 0, 0, 0
		p.Term, p.Err = nil, nil
		if next == 0 && len(p.panes) > 0 {
			next = p.panes[len(p.panes)-1].id
		}
		p.activate(next)
		if next != 0 && wasFocused {
			p.focusPending = next
			p.focused = next
		}
	} else if wasFocused && p.active != 0 {
		p.focusPending = p.active
		p.focused = p.active
	}
	p.notice = ""
}

func (p *Panel) currentDirectory() string {
	if p.Term != nil {
		if dir := strings.TrimSpace(p.Term.Dir()); dir != "" {
			return dir
		}
	}
	return p.cwd
}

// Links use exactly the same workspace/Host router as the selection toolbar.
// Always consume the event: an unavailable/stale route must not fall through to
// the SDK system opener and reinterpret a path or loopback service as a URL.
func (p *Panel) linkActivator(pane *terminalPane) func(string) bool {
	return func(target string) bool {
		if p.pane(pane.id) != pane || pane.term == nil {
			return true
		}
		if p.onOpenTarget == nil {
			p.notice = terminalLabel("此终端没有可用的打开方式。", "Nothing is set up to open terminal targets here.")
			return true
		}
		if err := p.onOpenTarget(target); err != nil {
			p.notice = errcopy.Sentence(err)
		} else {
			p.notice = ""
		}
		return true
	}
}
