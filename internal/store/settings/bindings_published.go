package settings

import (
	"encoding/json"
	"sync/atomic"

	"whaleisle/internal/dsh"
)

// publishedBindings is an immutable, lock-free snapshot of store-owned binding
// metadata and per-namespace views published on every mutating unlockPublish.
type publishedBindings struct {
	generation      uint64
	client          *dsh.Client
	describedClient *dsh.Client
	providerPage    uint64
	loading         bool
	writable        bool
	storeErr        string
	namespaces      map[string]ViewState
	themeOwner      *ThemeBinding
	theme           *publishedTheme
	webSearchOwner  *WebSearchCredential
	webSearch       WebSearchCredentialView
}

type publishedTheme struct {
	view       ViewState
	writeError string
	inFlight   bool
}

func (s *Store) publishBindingsLocked() {
	var webSearchOwner *WebSearchCredential
	var webSearchView WebSearchCredentialView
	if k := s.webSearchKey; k != nil && k.store == s && k.currentLocked() {
		ref := s.webSearchReferenceLocked()
		if ref != k.state.Ref {
			k.read++
			k.state.Ref = ref
			k.state.Known = false
			k.state.Configured = false
			k.state.Writable = false
			k.state.Loading = false
		}
		v := k.state
		k.pub.Store(&v)
		webSearchOwner = k
		webSearchView = v
	} else if k != nil {
		v := WebSearchCredentialView{}
		k.pub.Store(&v)
	}

	errText := ""
	if s.err != nil {
		errText = s.errTextLocked()
	}
	nsViews := make(map[string]ViewState, len(s.namespaces))
	for i := range s.namespaces {
		src := s.namespaces[i]
		ns := src
		ns.DraftRevision, ns.HasDraftRevision = s.draftRevisions[src.NS]
		ns.Fields = append([]Field{}, src.Fields...)
		ns.Value = append(json.RawMessage{}, src.Value...)
		ns.Base = append(json.RawMessage{}, src.Base...)
		ns.User = append(json.RawMessage{}, src.User...)
		ns.Schema = append(json.RawMessage{}, src.Schema...)
		ns.SecretPaths = cloneSecretPaths(src.SecretPaths)
		nsViews[src.NS] = ViewState{
			ClientReady: s.client != nil,
			Loading:     s.loading,
			Saving:      s.saving || s.themeWriteInFlightLocked(src.NS),
			Writable:    s.writable,
			LastAction:  s.lastAction,
			Resets:      copyFlags(s.resets[src.NS]),
			Dirty:       len(s.dirty[src.NS]) > 0,
			Err:         errText,
			SelectedNS:  src.NS,
			Namespaces:  []Namespace{ns},
			Drafts:      copyDrafts(s.drafts[src.NS]),
		}
	}

	var themeOwner *ThemeBinding
	var themeSnap *publishedTheme
	if t := s.themeBinding; t != nil && t.NamespaceBinding != nil && t.store == s {
		tv := ViewState{SelectedNS: t.namespace, Drafts: map[string]string{}}
		if t.currentLocked() {
			if base, ok := nsViews[t.namespace]; ok {
				tv = cloneBindingViewState(base)
			}
		}
		tv.Err = t.writeError
		if tv.Err == "" && s.describedClient != t.client && s.err != nil {
			tv.Err = errText
		}
		tv.Saving = t.inFlight
		pt := &publishedTheme{
			view:       tv,
			writeError: t.writeError,
			inFlight:   t.inFlight,
		}
		// Publish t.pub strictly before bindingsPub so retired readers always
		// observe the frozen theme error/saving fields once bindingsPub advances.
		t.pub.Store(pt)
		themeOwner = t
		themeSnap = pt
	}

	pb := &publishedBindings{
		generation:      s.generation,
		client:          s.client,
		describedClient: s.describedClient,
		providerPage:    s.providerPage,
		loading:         s.loading,
		writable:        s.writable,
		storeErr:        errText,
		namespaces:      nsViews,
		themeOwner:      themeOwner,
		theme:           themeSnap,
		webSearchOwner:  webSearchOwner,
		webSearch:       webSearchView,
	}
	s.bindingsPub.Store(pb)
}

func (s *Store) loadBindingsPublished() *publishedBindings {
	if pb := s.bindingsPub.Load(); pb != nil {
		return pb
	}
	_ = s.Published()
	return s.bindingsPub.Load()
}

func cloneBindingViewState(in ViewState) ViewState {
	out := in
	out.Drafts = copyDrafts(in.Drafts)
	if in.Resets != nil {
		out.Resets = copyFlags(in.Resets)
	}
	if len(in.Namespaces) > 0 {
		out.Namespaces = make([]Namespace, len(in.Namespaces))
		for i, src := range in.Namespaces {
			ns := src
			ns.Fields = append([]Field{}, src.Fields...)
			ns.Value = append(json.RawMessage{}, src.Value...)
			ns.Base = append(json.RawMessage{}, src.Base...)
			ns.User = append(json.RawMessage{}, src.User...)
			ns.Schema = append(json.RawMessage{}, src.Schema...)
			ns.SecretPaths = cloneSecretPaths(src.SecretPaths)
			out.Namespaces[i] = ns
		}
	}
	return out
}

// bindingViewPtr is a helper alias so NamespaceBinding / ThemeBinding /
// WebSearchCredential share one consistent atomic publication pattern.
type bindingViewPtr = atomic.Pointer[ViewState]
