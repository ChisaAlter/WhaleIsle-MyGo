package settings

import (
	"context"
	"fmt"
	"strings"
	"time"
	"whaleisle/internal/dsh"
)

// NamespaceBinding captures one namespace and Host generation without changing
// the settings rail selection. All field and Save callbacks retain this owner.
type NamespaceBinding struct {
	store         *Store
	namespace     string
	generation    uint64
	client        *dsh.Client
	owner         string
	providerDraft *providerDraft
	pub           bindingViewPtr
}

// Owner is an ephemeral UI cache identity. It contains no endpoint credentials.
func (b *NamespaceBinding) Owner() string {
	if b.owner != "" {
		return b.owner
	}
	return fmt.Sprintf("%p/%d/%s", b.client, b.generation, b.namespace)
}

// SetForm stores transient structured-editor input without marking settings
// dirty. The binding keeps a late UI callback on its original Host/namespace.
func (b *NamespaceBinding) SetForm(key, value string) {
	if b.providerDraft != nil {
		b.setProviderForm(key, value)
		return
	}
	if !strings.HasPrefix(key, "@") {
		return
	}
	s := b.store
	s.mu.Lock()
	defer s.unlockPublish()
	if !b.currentLocked() {
		return
	}
	s.ensureDraftsLocked(b.namespace)
	s.drafts[b.namespace][key] = value
	s.bindingsDirty = true
}

func (s *Store) BindNamespace(namespace string) *NamespaceBinding {
	s.mu.Lock()
	defer s.unlockPublish()
	if s.findNamespaceLocked(namespace) == nil {
		return nil
	}
	s.ensureDraftsLocked(namespace)
	return &NamespaceBinding{store: s, namespace: namespace, generation: s.generation, client: s.client, owner: fmt.Sprintf("%p/%d/%s", s.client, s.generation, namespace)}
}
func (b *NamespaceBinding) currentLocked() bool {
	return b.store.generation == b.generation && b.store.client == b.client && b.store.findNamespaceLocked(b.namespace) != nil && (b.providerDraft == nil || b.providerDraft.page == b.store.providerPageLocked())
}

// View returns an immutable snapshot of this binding without acquiring s.mu.
func (b *NamespaceBinding) View() ViewState {
	st := ViewState{SelectedNS: b.namespace, Drafts: map[string]string{}}
	pb := b.store.loadBindingsPublished()
	if pb == nil || pb.generation != b.generation || pb.client != b.client {
		return st
	}
	base, exists := pb.namespaces[b.namespace]
	if !exists {
		return st
	}
	if b.providerDraft != nil {
		if pb.providerPage != b.providerDraft.page {
			return st
		}
		pv := b.pub.Load()
		if pv == nil {
			return st
		}
		out := cloneBindingViewState(*pv)
		out.ClientReady = pb.client != nil
		out.Loading = pb.loading
		out.Writable = pb.writable
		return out
	}
	return cloneBindingViewState(base)
}

// Snapshot returns the current view of this binding. Retained for
// compatibility; UI views should call View.
func (b *NamespaceBinding) Snapshot() ViewState {
	return b.View()
}
func (b *NamespaceBinding) SetDraft(key, value string) {
	if b.providerDraft != nil {
		b.setProviderDraft(key, value, false)
		return
	}
	s := b.store
	s.mu.Lock()
	if !b.currentLocked() || !s.writable || s.loading || s.saving || s.themeWriteInFlightLocked(b.namespace) {
		s.unlockPublish()
		return
	}
	ns := s.findNamespaceLocked(b.namespace)
	known := false
	for _, f := range ns.Fields {
		if f.Key == key {
			known = true
			break
		}
	}
	if !known {
		s.unlockPublish()
		return
	}
	s.beginDraftLocked(b.namespace)
	s.ensureDraftsLocked(b.namespace)
	if s.dirty[b.namespace] == nil {
		s.dirty[b.namespace] = map[string]bool{}
	}
	s.drafts[b.namespace][key] = value
	s.dirty[b.namespace][key] = true
	delete(s.resets[b.namespace], key)
	s.err, s.lastAction = nil, ""
	s.bindingsDirty = true
	s.unlockPublish()
	s.fire()
}
func (b *NamespaceBinding) Reset(key string) {
	if b.providerDraft != nil {
		b.setProviderDraft(key, "", true)
		return
	}
	s := b.store
	s.mu.Lock()
	if !b.currentLocked() || !s.writable || s.loading || s.saving || s.themeWriteInFlightLocked(b.namespace) {
		s.unlockPublish()
		return
	}
	ns := s.findNamespaceLocked(b.namespace)
	for _, field := range ns.Fields {
		if field.Key == key {
			s.beginDraftLocked(b.namespace)
			s.ensureDraftsLocked(b.namespace)
			if s.resets == nil {
				s.resets = map[string]map[string]bool{}
			}
			if s.resets[b.namespace] == nil {
				s.resets[b.namespace] = map[string]bool{}
			}
			if s.dirty[b.namespace] == nil {
				s.dirty[b.namespace] = map[string]bool{}
			}
			s.resets[b.namespace][key] = true
			s.dirty[b.namespace][key] = true
			s.drafts[b.namespace][key] = ValueDraft(ns.Base, key, field.Kind)
			s.err, s.lastAction = nil, ""
			s.bindingsDirty = true
			break
		}
	}
	s.unlockPublish()
	s.fire()
}
func (b *NamespaceBinding) Discard() {
	if b.providerDraft != nil {
		b.discardProviderDraft()
		return
	}
	s := b.store
	s.mu.Lock()
	if !b.currentLocked() || s.saving || s.themeWriteInFlightLocked(b.namespace) {
		s.unlockPublish()
		return
	}
	delete(s.drafts, b.namespace)
	delete(s.dirty, b.namespace)
	delete(s.resets, b.namespace)
	delete(s.draftRevisions, b.namespace)
	s.ensureDraftsLocked(b.namespace)
	s.bindingsDirty = true
	s.unlockPublish()
	s.fire()
}

// Save uses the existing field diff, secret-preservation guard and namespace
// revision. Its reply acknowledges only the drafts that were actually sent.
func (b *NamespaceBinding) Save(ctx context.Context) {
	if b.providerDraft != nil {
		go func() {
			ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
			defer cancel()
			_, _ = b.SaveProviderSettings(ctx)
		}()
		return
	}
	b.SaveSequence(ctx)
}
