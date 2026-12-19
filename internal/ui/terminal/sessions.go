package terminal

import (
	"context"
	"path/filepath"
	"runtime"
	"strings"

	myterm "github.com/egoist/mygo/plugins/terminal"

	"whaleisle/internal/desktop/terminalruntime"
)

// Sessions keeps each workspace's PTYs and split groups together. Switching or
// hiding never kills a shell. CloseWorkspace removes a workspace; Close is for exit.
// Access is serialized by the main state's lock.
type Sessions struct {
	panels               map[string]*Panel
	detachedTerms        []*myterm.Terminal
	sealed               bool
	open                 func(string, bool) *Panel
	shells               []terminalruntime.ShellOption
	defaultShell         terminalruntime.ShellOption
	shellIntegration     bool
	shellIntegrationSet  bool
	shellIntegrationRoot string
}

// Seal permanently rejects future Get and Restart calls on s so exit paths
// cannot recreate PTYs after teardown has begun.
func (s *Sessions) Seal() {
	if s == nil {
		return
	}
	s.sealed = true
}

// Sealed reports whether s has been sealed for exit.
func (s *Sessions) Sealed() bool {
	return s != nil && s.sealed
}

// HasPanels reports whether s currently holds any attached panels or
// pre-detached terminals awaiting teardown.
func (s *Sessions) HasPanels() bool {
	return s != nil && (len(s.panels) > 0 || len(s.detachedTerms) > 0)
}

// ConfigureShells installs discovered local shells and resolves the persisted
// default shell preference. Existing panes keep their running shell; only new
// panes and splits use the updated default.
func (s *Sessions) ConfigureShells(shells []terminalruntime.ShellOption, preferred string) string {
	s.shells = cloneShellOptions(shells)
	return s.SetDefaultShell(preferred)
}

// SetDefaultShell updates the default shell for future panes across workspaces.
// Returns the resolved shell path (empty if system default).
func (s *Sessions) SetDefaultShell(preferred string) string {
	resolved, ok := terminalruntime.ResolvePreferredShell(s.shells, preferred)
	if !ok {
		s.defaultShell = terminalruntime.ShellOption{}
	} else {
		s.defaultShell = resolved
	}
	for _, p := range s.panels {
		if p != nil {
			p.SetDefaultShell(s.defaultShell)
		}
	}
	return s.defaultShell.Path
}

// SetShellIntegration controls OSC 133 injection for future panes. Existing
// panes keep their running shell; restarts use the updated setting.
func (s *Sessions) SetShellIntegration(enabled bool, userDataRoot string) {
	if s == nil {
		return
	}
	s.shellIntegration = enabled
	s.shellIntegrationSet = true
	s.shellIntegrationRoot = strings.TrimSpace(userDataRoot)
	for _, p := range s.panels {
		if p != nil {
			p.SetShellIntegration(enabled, userDataRoot)
		}
	}
}

func (s *Sessions) applyShellIntegration(p *Panel) {
	if p == nil {
		return
	}
	enabled := true
	if s != nil && s.shellIntegrationSet {
		enabled = s.shellIntegration
	}
	root := ""
	if s != nil {
		root = s.shellIntegrationRoot
	}
	p.SetShellIntegration(enabled, root)
}

// ShellOptions returns a cloned UI-safe list of configured shell options.
func (s *Sessions) ShellOptions() []ShellOption {
	if s == nil || len(s.shells) == 0 {
		return nil
	}
	out := make([]ShellOption, len(s.shells))
	for i, item := range s.shells {
		out[i] = ShellOption{
			ID:   item.ID,
			Name: item.Name,
			Path: item.Path,
			Args: append([]string(nil), item.Args...),
		}
	}
	return out
}

func cloneShellOptions(items []terminalruntime.ShellOption) []terminalruntime.ShellOption {
	if len(items) == 0 {
		return nil
	}
	out := make([]terminalruntime.ShellOption, len(items))
	for i, item := range items {
		item.Args = append([]string(nil), item.Args...)
		out[i] = item
	}
	return out
}

func workspaceKey(root string) string {
	root = strings.TrimSpace(root)
	if root == "" {
		return ""
	}
	if abs, err := filepath.Abs(root); err == nil {
		root = abs
	}
	root = filepath.Clean(root)
	if resolved, err := filepath.EvalSymlinks(root); err == nil {
		root = resolved
	}
	if runtime.GOOS == "windows" {
		root = strings.ToLower(root)
	}
	return root
}
func (s *Sessions) Get(root string, dark bool) *Panel {
	if s == nil || s.sealed {
		return nil
	}
	key := workspaceKey(root)
	if s.panels == nil {
		s.panels = make(map[string]*Panel)
	}
	if p := s.panels[key]; p != nil {
		return p
	}
	var p *Panel
	if s.open != nil {
		p = s.open(strings.TrimSpace(root), dark)
		if p != nil {
			p.SetDefaultShell(s.defaultShell)
		}
	} else {
		enabled := true
		if s.shellIntegrationSet {
			enabled = s.shellIntegration
		}
		p = openPanel(strings.TrimSpace(root), dark, s.defaultShell, enabled, s.shellIntegrationRoot)
	}
	s.applyShellIntegration(p)
	s.panels[key] = p
	return p
}

// Restart replaces the active shell only, or opens the first for a new workspace.
func (s *Sessions) Restart(root string, dark bool) *Panel {
	if s == nil || s.sealed {
		return nil
	}
	if p := s.panels[workspaceKey(root)]; p != nil {
		p.Restart(dark)
		return p
	}
	return s.Get(root, dark)
}

func (s *Sessions) CloseWorkspace(root string) {
	key := workspaceKey(root)
	if p := s.panels[key]; p != nil {
		p.Close()
		delete(s.panels, key)
	}
}

// RunningCount includes live PTYs in every workspace, including hidden tabs.
// Access to Sessions.panels is serialized by the main state's lock, while each
// Panel.RunningCount reads an immutable atomic terminal-handle snapshot so it
// is safe to call concurrently with UI-thread panel mutations.
func (s *Sessions) RunningCount() int {
	count := 0
	for _, panel := range s.panels {
		count += panel.RunningCount()
	}
	return count
}

// Detach moves all active panels out of s into a detached snapshot so callers
// can release state locks before calling DetachTerminals and CloseWait.
func (s *Sessions) Detach() *Sessions {
	if s == nil || len(s.panels) == 0 {
		return nil
	}
	detached := &Sessions{panels: s.panels}
	s.panels = nil
	return detached
}

// DetachTerminals extracts raw terminal handles from every panel in s and
// clears panel UI state. Callers should run this on the UI thread before
// passing s to CloseWait on a background goroutine.
func (s *Sessions) DetachTerminals() []*myterm.Terminal {
	if s == nil || len(s.panels) == 0 {
		return nil
	}
	var terms []*myterm.Terminal
	for key, p := range s.panels {
		terms = append(terms, p.detachTerminals()...)
		delete(s.panels, key)
	}
	s.detachedTerms = append(s.detachedTerms, terms...)
	return terms
}

func (s *Sessions) Close() {
	for key, p := range s.panels {
		p.Close()
		delete(s.panels, key)
	}
}

// CloseWait detaches any remaining panels across workspaces and closes every
// terminal concurrently under one shared deadline. When DetachTerminals has
// already run on the UI thread, CloseWait only touches the detached terminal
// handles and never accesses Panel fields.
func (s *Sessions) CloseWait(ctx context.Context) {
	if s == nil {
		return
	}
	terms := s.detachedTerms
	s.detachedTerms = nil
	for key, p := range s.panels {
		terms = append(terms, p.detachTerminals()...)
		delete(s.panels, key)
	}
	closeTerminalsWait(ctx, terms)
}
