package session

import (
	"context"
	"slices"
	"strings"

	"whaleisle/internal/config"
	"whaleisle/internal/dsh"
	"whaleisle/internal/dsh/api"
)

// WorkspaceFileSearch is a read capability for the exact selected session,
// together with its desktop-only preferences. Its Host is never re-resolved
// after a worker starts.
type WorkspaceFileSearch struct {
	store               *Store
	client              *dsh.Client
	endpoint            dsh.Endpoint
	host, follow        uint64
	session, path, root string
	scope, prefsKey     string
}

func (s *Store) CaptureWorkspaceFileSearch(selected, root string, host uint64) *WorkspaceFileSearch {
	if s == nil || selected == "" || root == "" {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.client == nil || !s.workspaceReady || s.workspaceErr != nil || s.eventsGeneration != host || s.selectedID != selected {
		return nil
	}
	path := hostPathKey(root)
	if !s.selectedFileSearchPathLocked(path) {
		return nil
	}
	return &WorkspaceFileSearch{store: s, client: s.client, endpoint: s.client.Endpoint,
		host: host, follow: s.followGeneration, session: selected, path: path, root: root,
		scope: s.workspacePreferences.scope, prefsKey: preferenceHash("workspace-file-search", path)}
}

func (s *Store) selectedFileSearchPathLocked(path string) bool {
	for _, item := range s.items {
		if item.SessionID == s.selectedID {
			return item.Cwd != "" && hostPathKey(item.Cwd) == path
		}
	}
	return false
}

func (r *WorkspaceFileSearch) Generation() uint64 { return r.follow }

func (r *WorkspaceFileSearch) currentLocked() bool {
	s := r.store
	return s.client == r.client && r.client.Endpoint == r.endpoint && s.eventsGeneration == r.host &&
		s.followGeneration == r.follow && s.selectedID == r.session && s.workspaceReady && s.workspaceErr == nil &&
		s.selectedFileSearchPathLocked(r.path)
}

func (r *WorkspaceFileSearch) Search(ctx context.Context, request api.WorkspaceFileSearchRequest) (api.WorkspaceFileSearchResult, error) {
	s := r.store
	s.mu.Lock()
	active := r.currentLocked()
	client := *r.client
	s.mu.Unlock()
	if !active {
		return api.WorkspaceFileSearchResult{}, context.Canceled
	}
	var result api.WorkspaceFileSearchResult
	if err := client.Call(ctx, "workspaceFiles/search", map[string]any{"workspaceFileScopeId": r.session, "location": api.WorkspaceLocation{Path: r.root}, "request": request}, &result); err != nil {
		return api.WorkspaceFileSearchResult{}, err
	}
	s.mu.Lock()
	active = r.currentLocked()
	s.mu.Unlock()
	if !active {
		return api.WorkspaceFileSearchResult{}, context.Canceled
	}
	return result, nil
}

func (r *WorkspaceFileSearch) Preferences() config.WorkspaceFileSearchPreferences {
	s := r.store
	s.mu.Lock()
	defer s.mu.Unlock()
	if r.scope == "" || s.workspacePreferences.scope != r.scope || !r.currentLocked() {
		return config.WorkspaceFileSearchPreferences{}
	}
	return s.workspacePreferences.cache[r.scope].FileSearch[r.prefsKey].Canonical()
}

func (r *WorkspaceFileSearch) CanSavePreferences() bool {
	s := r.store
	s.mu.Lock()
	defer s.mu.Unlock()
	return r.canSavePreferencesLocked()
}

func (r *WorkspaceFileSearch) canSavePreferencesLocked() bool {
	b := &r.store.workspacePreferences
	return r.scope != "" && r.scope == b.scope && b.store != nil && !b.readFailed[r.scope] && r.currentLocked()
}

func (r *WorkspaceFileSearch) SavePreferences(next config.WorkspaceFileSearchPreferences) bool {
	s := r.store
	s.mu.Lock()
	if !r.canSavePreferencesLocked() {
		s.mu.Unlock()
		return false
	}
	b := &s.workspacePreferences
	old := b.cache[r.scope].FileSearch[r.prefsKey].Canonical()
	next = next.Canonical()
	if old.IncludeHidden == next.IncludeHidden && old.IgnoreGitignore == next.IgnoreGitignore &&
		(old.Rules == nil) == (next.Rules == nil) && slices.Equal(old.Rules, next.Rules) {
		s.mu.Unlock()
		return true
	}
	e := b.edits[r.scope]
	if e == nil {
		e = &workspacePreferenceEdits{}
		b.edits[r.scope] = e
	}
	if e.fileSearch == nil {
		e.fileSearch = map[string]config.WorkspaceFileSearchPreferences{}
	}
	e.fileSearch[r.prefsKey] = next
	b.cache[r.scope] = e.overlay(b.cache[r.scope])
	b.dirty[r.scope] = true
	s.saveWorkspacePreferencesLocked()
	s.mu.Unlock()
	s.fire()
	return true
}

// WorkspaceFileSearchRequest keeps the Host's mandatory exclusions in the Host.
// Only literal user-selected exclusions and search display preferences travel.
func WorkspaceFileSearchRequest(query string, p config.WorkspaceFileSearchPreferences) api.WorkspaceFileSearchRequest {
	excluded := make([]string, 0, len(p.Rules))
	for _, rule := range p.RuleList() {
		if rule.Enabled {
			excluded = append(excluded, rule.Path)
		}
	}
	return api.WorkspaceFileSearchRequest{Query: strings.TrimSpace(query), ExcludedPaths: excluded, IncludeHidden: p.IncludeHidden, RespectGitignore: !p.IgnoreGitignore}
}
