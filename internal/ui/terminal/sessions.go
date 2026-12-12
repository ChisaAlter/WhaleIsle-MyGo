package terminal

import (
	"context"
	"path/filepath"
	"runtime"
	"strings"

	myterm "github.com/egoist/mygo/plugins/terminal"
)

// Sessions keeps each workspace's PTYs and split groups together. Switching or
// hiding never kills a shell. CloseWorkspace removes a workspace; Close is for exit.
// Access is serialized by the main state's lock.
type Sessions struct {
	panels map[string]*Panel
	open   func(string, bool) *Panel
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
	key := workspaceKey(root)
	if s.panels == nil {
		s.panels = make(map[string]*Panel)
	}
	if p := s.panels[key]; p != nil {
		return p
	}
	open := s.open
	if open == nil {
		open = Open
	}
	p := open(strings.TrimSpace(root), dark)
	s.panels[key] = p
	return p
}

// Restart replaces the active shell only, or opens the first for a new workspace.
func (s *Sessions) Restart(root string, dark bool) *Panel {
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
// Access is serialized by the main state's lock, like the other session methods.
func (s *Sessions) RunningCount() int {
	count := 0
	for _, panel := range s.panels {
		count += panel.RunningCount()
	}
	return count
}

// Detach moves all active panels out of s into a detached snapshot so callers
// can release state locks before calling CloseWait.
func (s *Sessions) Detach() *Sessions {
	if s == nil || len(s.panels) == 0 {
		return nil
	}
	detached := &Sessions{panels: s.panels}
	s.panels = nil
	return detached
}

func (s *Sessions) Close() {
	for key, p := range s.panels {
		p.Close()
		delete(s.panels, key)
	}
}

// CloseWait detaches all panels across workspaces and closes every terminal
// concurrently under one shared deadline.
func (s *Sessions) CloseWait(ctx context.Context) {
	if s == nil || len(s.panels) == 0 {
		return
	}
	var terms []*myterm.Terminal
	for key, p := range s.panels {
		terms = append(terms, p.detachTerminals()...)
		delete(s.panels, key)
	}
	closeTerminalsWait(ctx, terms)
}
