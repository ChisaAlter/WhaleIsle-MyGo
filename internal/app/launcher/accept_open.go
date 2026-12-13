package launcherctl

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"time"

	"whaleisle/internal/store/session"
)

// AcceptOpenHookPath returns the one-shot acceptance driver trigger file path.
func AcceptOpenHookPath() string {
	return filepath.Join(os.TempDir(), "whaleisle-accept-open")
}

// ReadAcceptOpenCommand reads and consumes the one-shot acceptance open command.
// It always returns ("", false) under isolated desktop runs.
func ReadAcceptOpenCommand() (string, bool) {
	if IsolatedDesktopRun() {
		return "", false
	}
	path := AcceptOpenHookPath()
	b, err := os.ReadFile(path)
	if err != nil {
		return "", false
	}
	_ = os.Remove(path)
	cmd := strings.TrimSpace(strings.ToLower(string(b)))
	if cmd == "" {
		return "", false
	}
	return cmd, true
}

// WatchAcceptOpenHook polls the acceptance open hook when explicitly enabled by
// WHALEISLE_ACCEPT_OPEN_HOOK=1 outside isolated runs.
func WatchAcceptOpenHook(ctx context.Context, onPoll func() bool, onUpdated func()) {
	if IsolatedDesktopRun() || os.Getenv("WHALEISLE_ACCEPT_OPEN_HOOK") != "1" || onPoll == nil {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	go func() {
		ticker := time.NewTicker(200 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if onPoll() && onUpdated != nil {
					onUpdated()
				}
			}
		}
	}()
}

// ResolveAcceptSessionAsync waits up to 10s for sessions to populate, resolves
// target by session ID or title substring, expands a collapsed workspace group
// if needed, selects the session, and invokes onSelected.
func ResolveAcceptSessionAsync(ctx context.Context, target string, getSessions func() *session.Store, onSelected func()) {
	if getSessions == nil || strings.TrimSpace(target) == "" {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	go func() {
		var sessions *session.Store
		var snap session.ViewState
		poll := time.NewTimer(100 * time.Millisecond)
		defer poll.Stop()
		for i := 0; i < 100; i++ {
			if ctx.Err() != nil {
				return
			}
			sessions = getSessions()
			if sessions != nil {
				snap = sessions.Published().Value
				if len(snap.Items) > 0 {
					break
				}
			}
			poll.Reset(100 * time.Millisecond)
			select {
			case <-ctx.Done():
				return
			case <-poll.C:
			}
		}
		if sessions == nil {
			return
		}
		resolved := target
		for _, it := range snap.Items {
			if strings.EqualFold(it.SessionID, target) ||
				strings.EqualFold(strings.TrimPrefix(it.SessionID, "session-"), strings.TrimPrefix(target, "session-")) ||
				strings.Contains(strings.ToLower(it.Title), target) {
				resolved = it.SessionID
				break
			}
		}
		owners := session.WorkspaceSessionOwners(snap.Workspaces, snap.Items)
		if wsID := owners[resolved]; wsID != "" && session.WorkspaceGroupCollapsed(snap, wsID) {
			sessions.ToggleWorkspaceGroup(wsID)
		}
		sessions.Select(resolved)
		if onSelected != nil {
			onSelected()
		}
	}()
}
