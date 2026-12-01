package settings

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"sync/atomic"
	"time"

	"whaleisle/internal/dsh/api"
	"whaleisle/internal/store/storelocale"
)

// ThemeBinding follows the original ui-theme service's 300ms continuous-control
// queue over the one served namespace. It contains no desktop config mirror.
type ThemeBinding struct {
	*NamespaceBinding
	pending         map[string]json.RawMessage
	inFlightFields  map[string]json.RawMessage
	timer           *time.Timer
	ready, inFlight bool
	queueRevision   uint64
	writeError      string
	pub             atomic.Pointer[publishedTheme]
}

// The theme queue owns only ui-theme. Other forms must not inherit its busy
// state, while a second writer for that namespace must wait for settlement.
func (s *Store) themeWriteInFlightLocked(namespace string) bool {
	return namespace == "ui-theme" && s.themeBinding != nil && s.themeBinding.currentLocked() && s.themeBinding.inFlight
}

// View returns an immutable view of the theme binding without acquiring s.mu.
func (t *ThemeBinding) View() ViewState {
	pb := t.store.loadBindingsPublished()
	if pb != nil && pb.generation == t.generation && pb.client == t.client {
		if _, ok := pb.namespaces[t.namespace]; ok && pb.themeOwner == t && pb.theme != nil {
			return cloneBindingViewState(pb.theme.view)
		}
	}
	pt := t.pub.Load()
	st := ViewState{SelectedNS: t.namespace, Drafts: map[string]string{}}
	if pt != nil {
		st.Err = pt.writeError
		st.Saving = pt.inFlight
	}
	if st.Err == "" && pb != nil && pb.describedClient != t.client && pb.storeErr != "" {
		st.Err = pb.storeErr
	}
	return st
}

// Snapshot returns the current view of the theme binding. Retained for
// compatibility; UI views should call View.
func (t *ThemeBinding) Snapshot() ViewState {
	return t.View()
}

func (s *Store) BindTheme() *ThemeBinding {
	s.mu.Lock()
	defer s.unlockPublish()
	if s.findNamespaceLocked("ui-theme") == nil {
		return nil
	}
	if s.themeBinding != nil && s.themeBinding.client == s.client && s.themeBinding.generation == s.generation {
		return s.themeBinding
	}
	s.ensureDraftsLocked("ui-theme")
	b := &NamespaceBinding{store: s, namespace: "ui-theme", generation: s.generation, client: s.client, owner: fmt.Sprintf("%p/%d/ui-theme", s.client, s.generation)}
	s.themeBinding = &ThemeBinding{NamespaceBinding: b, pending: map[string]json.RawMessage{}}
	s.bindingsDirty = true
	return s.themeBinding
}

func (t *ThemeBinding) ReadOnlyThemeView() (ready, writable, loading, saving, pending bool, owner, errStr string, revision float64, value json.RawMessage, fields []Field) {
	s := t.store
	s.mu.Lock()
	defer s.unlockPublish()
	owner = t.Owner()
	if !t.currentLocked() {
		return
	}
	ns := s.findNamespaceLocked("ui-theme")
	if ns == nil {
		return
	}
	ready = s.client != nil
	writable, loading, saving = s.writable, s.loading, t.inFlight
	pending = len(t.pending) > 0 || t.inFlight
	if t.writeError != "" {
		errStr = t.writeError
	} else if s.describedClient != t.client && s.err != nil {
		errStr = s.errTextLocked()
	}
	revision = ns.Revision
	value = ns.Value
	fields = ns.Fields
	return
}

func (t *ThemeBinding) Pending() bool {
	s := t.store
	s.mu.Lock()
	defer s.unlockPublish()
	return t.currentLocked() && (len(t.pending) > 0 || t.inFlight)
}

func (t *ThemeBinding) Flush() {
	s := t.store
	s.mu.Lock()
	if !t.currentLocked() {
		s.unlockPublish()
		return
	}
	if t.timer != nil {
		t.timer.Stop()
	}
	t.ready = true
	s.unlockPublish()
	s.fire()
}

func (t *ThemeBinding) EffectiveValue() json.RawMessage {
	s := t.store
	s.mu.Lock()
	defer s.unlockPublish()
	if !t.currentLocked() {
		return nil
	}
	if s.findNamespaceLocked("ui-theme") == nil {
		return nil
	}
	var values map[string]json.RawMessage
	_ = json.Unmarshal(s.findNamespaceLocked("ui-theme").Value, &values)
	if values == nil {
		values = map[string]json.RawMessage{}
	}
	for key, value := range t.inFlightFields {
		values[key] = value
	}
	for key, value := range t.pending {
		values[key] = value
	}
	data, _ := json.Marshal(values)
	return data
}

// Queue updates only explicitly edited, actually served fields. Host schema
// authority determines availability; no offline values are copied into it.
func (t *ThemeBinding) Queue(values map[string]any) error {
	s := t.store
	s.mu.Lock()
	if !t.currentLocked() || s.client == nil || s.describedClient != s.client || !s.writable {
		s.unlockPublish()
		return fmt.Errorf("Host appearance is unavailable or read-only")
	}
	ns := s.findNamespaceLocked("ui-theme")
	known := map[string]bool{}
	for _, field := range ns.Fields {
		known[field.Key] = true
	}
	for key := range values {
		if !known[key] {
			s.unlockPublish()
			return fmt.Errorf("Host does not expose appearance field %s", key)
		}
	}
	for key, value := range values {
		raw, err := json.Marshal(value)
		if err != nil {
			s.unlockPublish()
			return err
		}
		t.pending[key] = raw
	}
	t.ready = false
	t.queueRevision++
	queuedRevision := t.queueRevision
	if t.timer != nil {
		t.timer.Stop()
	}
	t.timer = time.AfterFunc(300*time.Millisecond, func() {
		s.mu.Lock()
		if !t.currentLocked() || t.queueRevision != queuedRevision {
			s.unlockPublish()
			return
		}
		t.ready = true
		s.unlockPublish()
		s.fire()
	})
	s.unlockPublish()
	s.fire()
	return nil
}

func (s *Store) flushQueuedTheme() {
	s.mu.Lock()
	t := s.themeBinding
	if t == nil || !t.currentLocked() || !t.ready || t.inFlight || len(t.pending) == 0 || s.saving || s.preferenceWrites["ui-theme"] != nil || s.loading || !s.writable {
		s.unlockPublish()
		return
	}
	ns := s.findNamespaceLocked("ui-theme")
	revision := ns.Revision
	fields := t.pending
	t.pending = map[string]json.RawMessage{}
	t.ready = false
	t.inFlight = true
	t.inFlightFields = fields
	t.writeError = ""
	s.viewStale = true
	keys := make([]string, 0, len(fields))
	for key := range fields {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	ops := []json.RawMessage{}
	for _, key := range keys {
		ops = append(ops, fieldOperation("set", []string{key}, fields[key]))
	}
	s.unlockPublish()
	go func() {
		var out api.SettingsNamespaceView
		err := t.client.Call(context.Background(), "settings/mutate", map[string]any{"ns": "ui-theme", "ops": ops, "expectedRevision": revision}, &out)
		s.mu.Lock()
		if s.client != t.client || s.generation != t.generation {
			s.unlockPublish()
			return
		}
		t.inFlight = false
		t.inFlightFields = nil
		if s.findNamespaceLocked("ui-theme") == nil {
			t.writeError = "Host appearance is no longer available"
			s.bindingsDirty = true
			s.unlockPublish()
			s.fire()
			return
		}
		if err == nil {
			current := s.findNamespaceLocked("ui-theme")
			current.Revision = out.Revision
			current.Value = append(json.RawMessage(nil), out.Value...)
			current.Base = append(json.RawMessage(nil), out.Base...)
			current.User = append(json.RawMessage(nil), out.User...)
			current.HasSecrets = hasSetSecrets(out.Secrets)
			current.SecretPaths = configuredSecretPaths(out.Secrets)
			s.acknowledgeDraftsLocked(*current, map[string]string{})
			if !namespaceWriteLanded(out, nil, ops) {
				err = storelocale.Authored("Host did not accept the appearance values")
			}
		}
		if err != nil {
			t.writeError = settingsFaultText("theme.write", err)
			t.pending = map[string]json.RawMessage{}
			t.ready = false
			s.viewStale = true
		} else {
			s.viewStale = true
		}
		s.unlockPublish()
		if err != nil {
			s.RefreshDescribe(context.Background())
		} else {
			s.fire()
		}
	}()
}
