package settings

import (
	"context"
	"errors"
	"strings"

	"whaleisle/internal/dsh"
	"whaleisle/internal/dsh/api"
)

// DocumentOpenState is independent of the settings form's read and write status.
type DocumentOpenState struct {
	Opening bool
	Failed  bool
}

const settingsDocumentOpenedAction = "settings document opened"

// BindSettingsDocument captures the Host that advertised a local document.
// It returns nil until describe confirms availability. Rendering this action
// never opens the document, and a callback retained across a Host change is inert.
func (s *Store) BindSettingsDocument() func() {
	s.mu.Lock()
	defer s.mu.Unlock()
	client, generation := s.client, s.generation
	if client == nil || s.describedClient != client || !s.hasDocument {
		return nil
	}
	return func() { s.openSettingsDocument(client, generation) }
}

func (s *Store) openSettingsDocument(client *dsh.Client, generation uint64) {
	s.mu.Lock()
	if s.client != client || s.generation != generation || s.describedClient != client || !s.hasDocument || s.documentOpen.Opening {
		s.unlockPublish()
		return
	}
	ownerCtx := s.genCtx
	s.documentOpen = DocumentOpenState{Opening: true}
	s.unlockPublish()
	s.fire()

	go func() {
		ctx, cancel := withDefaultRPCTimeout(ownerCtx)
		defer cancel()
		// The Host owns the file and its native opener. No path or URL crosses
		// this boundary from the UI.
		var out api.SettingsDocumentOpenValue
		err := client.Call(ctx, "settings/openSettingsDocument", nil, &out)
		if err == nil && !out.Opened {
			err = errors.New("the Host did not confirm opening the settings document")
		}
		s.mu.Lock()
		if s.client != client || s.generation != generation {
			s.unlockPublish()
			return
		}
		s.documentOpen = DocumentOpenState{Failed: err != nil}
		if err == nil {
			s.lastAction = settingsDocumentOpenedAction
		}
		s.unlockPublish()
		s.fire()
		if err != nil {
			settingsFaultText("openDocument", err)
			return
		}
		s.refreshDescribeOwned(ownerCtx, true, client, generation)
	}()
}

func (s *Store) resetSettingsDocumentLocked() {
	s.documentOpen = DocumentOpenState{}
	if s.lastAction == settingsDocumentOpenedAction {
		s.lastAction = ""
	}
}

// IsDocumentUpdatedEmit reports whether a $events emit likely signals that the
// settings document changed (Electron parity: settings/document-updated).
func IsDocumentUpdatedEmit(event string, argsPreview string) bool {
	e := strings.ToLower(strings.TrimSpace(event))
	blob := e + " " + strings.ToLower(argsPreview)
	return strings.Contains(blob, "document-updated") ||
		strings.Contains(blob, "settings/document") ||
		strings.Contains(blob, "settings.document") ||
		(strings.Contains(blob, "settings") && strings.Contains(blob, "updated"))
}

// OnEmitMaybeRefresh refreshes describe when emit looks like a settings document update.
func (s *Store) OnEmitMaybeRefresh(ctx context.Context, emit dsh.EventsEmit) {
	if emit.Event == "credentials/reference-updated" || emit.Event == "llm/adapters-updated" {
		s.mu.Lock()
		s.onboardingCredentialEpoch++
		s.unlockPublish()
	}
	if emit.Event == "llm/adapters-updated" {
		s.mu.Lock()
		s.providerDirectoryLoaded = false
		s.providerDirectoryErr = ""
		s.unlockPublish()
		s.InvalidateModelConfigurationCatalog(ctx)
	}
	if emit.Event == "credentials/reference-updated" || emit.Event == "credentials/record-updated" {
		s.mu.Lock()
		key := s.webSearchKey
		if key != nil && key.currentLocked() {
			key.state.Known = false
			key.state.Error = ""
			s.bindingsDirty = true
		}
		s.unlockPublish()
		if key != nil {
			key.Refresh(ctx)
		}
	}
	preview := ""
	if len(emit.Args) > 0 {
		preview = string(emit.Args[0])
		if len(preview) > 200 {
			preview = preview[:200]
		}
	}
	if !IsDocumentUpdatedEmit(emit.Event, preview) {
		return
	}
	s.InvalidateModelConfigurationCatalog(ctx)
	s.mu.Lock()
	s.lastAction = "settings document updated"
	s.unlockPublish()
	s.refreshDescribe(ctx, true)
}
