package main

import (
	"context"
	"encoding/json"
	"time"

	"whaleisle/internal/desktop/provideroauth"
	desktopwebview "whaleisle/internal/desktop/webview"
	"whaleisle/internal/ui/settings"
)

type providerOAuthSystemBrowser struct{}
type providerOAuthExternalSession struct{ done chan struct{} }

func (providerOAuthSystemBrowser) Open(raw string) (provideroauth.Session, error) {
	if err := desktopwebview.OpenExternal(raw); err != nil {
		return nil, err
	}
	// OpenExternal cannot observe an already-running system browser. The Host's
	// settlement stream and the explicit cancel control remain the stop path.
	return providerOAuthExternalSession{done: make(chan struct{})}, nil
}
func (s providerOAuthExternalSession) Done() <-chan struct{} { return s.done }

func (s *mainState) syncProviderOAuthProviders() bool {
	s.mu.Lock()
	set := s.settings
	s.mu.Unlock()
	if set == nil {
		return false
	}
	directory, _, _ := set.ConfigurableProviders()
	specs := make([]provideroauth.ProviderSpec, 0, len(directory))
	for _, entry := range directory {
		specs = append(specs, provideroauth.ProviderSpec{
			ID: entry.Provider, Label: entry.DisplayName,
			NativeOAuth: entry.NativeAuth != nil && entry.NativeAuth.Oauth,
		})
	}
	return s.settingsProviderOAuth.SetProviders(specs)
}

// activateProviderOAuth writes the empty profile object Wisle uses to make an
// OAuth-only route active. It never replaces an existing profile: endpoint,
// model, and key-reference settings are user data even when sign-in is retried.
func (s *mainState) activateProviderOAuth(key provideroauth.Key) {
	provider, ok := provideroauth.ProviderFromKey(key)
	if !ok {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		s.mu.Lock()
		set := s.settings
		s.mu.Unlock()
		if set == nil {
			return
		}
		directory, _, _ := set.ConfigurableProviders()
		var entryNS string
		var path []string
		for _, entry := range directory {
			if entry.Provider == provider {
				entryNS, path = entry.SettingsNs, append([]string(nil), entry.SettingsPath...)
				break
			}
		}
		if entryNS == "" || len(path) < 2 {
			return
		}
		binding := set.BindProviderEditor(entryNS, provider, path)
		if binding == nil {
			return
		}
		snap := binding.Snapshot()
		if len(snap.Namespaces) == 0 || !snap.ClientReady || !snap.Writable {
			return
		}
		root := path[0]
		raw := snap.Drafts[root]
		if raw == "" {
			raw = "{}"
		}
		var value any
		if json.Unmarshal([]byte(raw), &value) != nil {
			return
		}
		cursor, ok := value.(map[string]any)
		if !ok {
			return
		}
		exists := true
		probe := any(cursor)
		for _, part := range path[1:] {
			obj, isObject := probe.(map[string]any)
			if !isObject {
				exists = false
				break
			}
			probe, exists = obj[part]
			if !exists {
				break
			}
		}
		if exists {
			return
		}
		for _, part := range path[1 : len(path)-1] {
			next, _ := cursor[part].(map[string]any)
			if next == nil {
				next = map[string]any{}
				cursor[part] = next
			}
			cursor = next
		}
		cursor[path[len(path)-1]] = map[string]any{}
		encoded, err := json.Marshal(value)
		if err != nil {
			return
		}
		binding.SetDraft(root, string(encoded))
		if _, err := binding.SaveProviderSettings(ctx); err == nil {
			set.RefreshProviderDirectory(context.Background())
		}
		s.updateProviderProfilesUI()
	}()
}

func (s *mainState) refreshProviderOAuth() {
	s.syncProviderOAuthProviders()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		s.settingsProviderOAuth.Refresh(ctx)
		s.updateProviderProfilesUI()
	}()
}

func (s *mainState) ensureProviderOAuthLoaded() {
	snap := s.settingsProviderOAuth.Snapshot()
	if !snap.Connected || snap.Ready || snap.Unavailable || snap.Err != "" {
		return
	}
	s.mu.Lock()
	seq := s.providerOAuthAttachSeq
	if seq != 0 && s.providerOAuthRequestedSeq == seq {
		s.mu.Unlock()
		return
	}
	if seq == 0 {
		s.providerOAuthAttachSeq = 1
		seq = 1
	}
	s.providerOAuthRequestedSeq = seq
	s.mu.Unlock()
	s.refreshProviderOAuth()
}

func (s *mainState) providerOAuthAccess() *settings.ProviderOAuthAccess {
	s.settingsProviderOAuth.SetBrowser(providerOAuthSystemBrowser{})
	s.settingsProviderOAuth.SetOnChange(s.updateProviderProfilesUI)
	s.settingsProviderOAuth.SetOnAuthorized(s.activateProviderOAuth)
	if s.syncProviderOAuthProviders() {
		s.mu.Lock()
		if s.providerOAuthAttachSeq == 0 {
			s.providerOAuthAttachSeq = 1
		}
		s.providerOAuthRequestedSeq = s.providerOAuthAttachSeq
		s.mu.Unlock()
		s.refreshProviderOAuth()
	} else {
		s.ensureProviderOAuthLoaded()
	}
	return &settings.ProviderOAuthAccess{
		Snapshot:      s.settingsProviderOAuth.Snapshot(),
		OnStart:       s.settingsProviderOAuth.Start,
		OnCancel:      s.settingsProviderOAuth.Cancel,
		OnOpenBrowser: s.settingsProviderOAuth.OpenBrowser,
		OnRespond:     s.settingsProviderOAuth.Respond,
		OnSignOut:     s.settingsProviderOAuth.SignOut,
		OnManageUsage: func(provider string) {
			if provider == "openai" || provider == "openai-codex" {
				_ = desktopwebview.OpenExternal("https://chatgpt.com/settings/usage")
			}
		},
	}
}
