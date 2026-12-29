package session

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"whaleisle/internal/dsh"
	"whaleisle/internal/dsh/api"
	"whaleisle/internal/store/storelocale"
)

// PermissionOption is one row in the composer permission preset picker.
type PermissionOption struct {
	Label                string
	Value                string
	Description          string
	RequiresConfirmation bool
}

func flattenPermissionCatalog(cat api.PermissionCatalog) []PermissionOption {
	var out []PermissionOption
	seen := map[string]struct{}{}
	appendItems := func(items []api.PermissionCatalogOptionsItem) {
		for _, it := range items {
			if it.Value == "" {
				continue
			}
			if _, ok := seen[it.Value]; ok {
				continue
			}
			seen[it.Value] = struct{}{}
			label := it.Name
			if label == "" {
				label = it.Value
			}
			option := PermissionOption{Label: label, Value: it.Value}
			option.RequiresConfirmation = it.RequiresConfirmation != nil && *it.RequiresConfirmation
			if it.Description != nil {
				option.Description = *it.Description
			}
			out = append(out, option)
		}
	}
	// Current-session choices come from options. defaultOptions belongs to
	// the independent new-session Settings editor, not this picker.
	appendItems(cat.Options)
	return out
}

func labelForPresetValue(value string, options []PermissionOption) string {
	for _, o := range options {
		if o.Value == value {
			return o.Label
		}
	}
	if value != "" {
		return value
	}
	return ""
}

func permissionOptionByLabel(label string, options []PermissionOption) (PermissionOption, bool) {
	var match PermissionOption
	found := false
	for _, o := range options {
		if o.Label == label {
			if found {
				return PermissionOption{}, false
			}
			match, found = o, true
		}
	}
	return match, found
}

func (s *Store) clearPermissionErrorLocked() {
	if s.permissionsErr == nil && s.permissionsFault == nil {
		return
	}
	if s.permissionsFault != nil && s.lastAction == s.permissionsFault.SentenceText() {
		s.lastAction = ""
	}
	s.setPermissionsErrLocked(nil)
	s.invalidateViewLocked()
}

// RefreshPermissionCatalog reads process-level choices only. The catalog's
// defaultPreset belongs to future sessions, never the composer's active value.
func (s *Store) RefreshPermissionCatalog(ctx context.Context) {
	s.mu.Lock()
	run := s.beginPermissionCatalogLocked(ctx)
	s.mu.Unlock()
	if run != nil {
		go run()
	}
}

// The events callback must retain its actual delivery owner through admission;
// an old notification cannot begin a read against a replacement Host.
func (s *Store) RefreshPermissionCatalogForEvents(owner *EventsOwner) {
	s.mu.Lock()
	if !s.eventsOwnerCurrentLocked(owner) {
		s.mu.Unlock()
		return
	}
	run := s.beginPermissionCatalogLocked(owner.ctx)
	s.mu.Unlock()
	if run != nil {
		go run()
	}
}

func (s *Store) beginPermissionCatalogLocked(ctx context.Context) func() {
	s.permissionCatalogRevision++
	s.invalidateViewLocked()
	revision := s.permissionCatalogRevision
	client, generation := s.client, s.eventsGeneration
	if client == nil || ctx.Err() != nil {
		return nil
	}
	return func() {
		s.fire()
		var cat api.PermissionCatalog
		err := client.Call(ctx, "permissionPresets/catalog", map[string]any{}, &cat)
		s.mu.Lock()
		if s.client != client || s.eventsGeneration != generation || s.permissionCatalogRevision != revision || ctx.Err() != nil {
			s.mu.Unlock()
			return
		}
		var options []PermissionOption
		if err == nil {
			options = flattenPermissionCatalog(cat)
		}
		if s.setPermissionsErrLocked(err) || !slices.Equal(s.permissionOptions, options) {
			s.invalidateViewLocked()
		}
		s.permissionOptions = options
		s.mu.Unlock()
		beforeSnapshotNotification("permission-catalog")
		s.fire()
	}
}

// SelectPermissionPreset switches the captured current session through
// permissionPresets/set. The permissions projection is the only value
// committed to the picker; a command acknowledgement is not a projected value.
// Future-session defaults remain in the independent Settings namespace editor.
func (s *Store) SelectPermissionPreset(ctx context.Context, label string) {
	s.mu.Lock()
	opt, ok := permissionOptionByLabel(label, s.permissionOptions)
	id := s.selectedID
	s.mu.Unlock()
	if ok {
		s.SelectPermissionValueForSession(ctx, id, opt.Value)
	}
}

// SelectPermissionValueForSession accepts an opaque catalog value, never a caption.
// The captured visible session must still own the permission projection.
func (s *Store) SelectPermissionValueForSession(ctx context.Context, targetID, value string) {
	s.mu.Lock()
	opt, ok := permissionOptionByValue(value, s.permissionOptions)
	client, sessionID, generation := s.client, s.selectedID, s.followGeneration
	if sessionID != targetID {
		s.mu.Unlock()
		return
	}
	if !ok || client == nil || sessionID == "" || ctx.Err() != nil ||
		!s.permissionProjectionCurrentLocked() || s.permissionProjection.Pending ||
		opt.Value == s.permissionProjection.Value {
		s.mu.Unlock()
		return
	}
	s.resetPermissionRiskLocked()
	if opt.needsConfirmation() {
		s.permissionRisk = &permissionRiskOperation{view: PermissionRiskConfirmation{Token: s.permissionRiskToken, SessionID: sessionID, Label: opt.Label, Value: opt.Value}, client: client, generation: generation, catalogRevision: s.permissionCatalogRevision}
		s.mu.Unlock()
		s.fire()
		return
	}
	s.permissionProjection.Pending = true
	s.clearPermissionErrorLocked()
	s.mu.Unlock()
	s.fire()
	go s.runPermissionPreset(ctx, client, sessionID, generation, opt)
}

func (s *Store) runPermissionPreset(ctx context.Context, client *dsh.Client, sessionID string, generation uint64, opt PermissionOption) {
	_ = s.settlePermissionPreset(ctx, client, sessionID, generation, opt, nil)
}

func (s *Store) settlePermissionPreset(ctx context.Context, client *dsh.Client, sessionID string, generation uint64, opt PermissionOption, owner *NativeCommandOwner) error {
	s.mu.Lock()
	current := s.sessionResultCurrentLocked(ctx, client, sessionID, generation) && (owner == nil || s.nativeCommandCurrentLocked(*owner, "permission"))
	s.mu.Unlock()
	var err error
	var out api.SessionProjectionsValue
	if current {
		err = client.Call(ctx, "permissionPresets/set", map[string]any{
			"request": api.PermissionPresetSetRequest{SessionId: sessionID, Preset: opt.Value},
		}, nil)
		s.mu.Lock()
		current = s.sessionResultCurrentLocked(ctx, client, sessionID, generation) && (owner == nil || s.nativeCommandCurrentLocked(*owner, "permission"))
		s.mu.Unlock()
		if err == nil && current {
			err = client.Call(ctx, "session/projections", map[string]any{"request": map[string]any{"sessionId": sessionID}}, &out)
			if err == nil {
				err = out.RequireSequenced()
			}
		}
	}
	s.mu.Lock()
	if s.client != client || s.selectedID != sessionID || s.followGeneration != generation {
		s.mu.Unlock()
		return fmt.Errorf("Permission selection owner changed")
	}
	wasPending := s.permissionProjection.Pending
	s.permissionProjection.Pending = false
	if wasPending {
		s.invalidateViewLocked()
	}
	if !current || ctx.Err() != nil || (owner != nil && !s.nativeCommandCurrentLocked(*owner, "permission")) {
		s.mu.Unlock()
		s.fire()
		return fmt.Errorf("Permission selection owner changed")
	}
	if err == nil {
		s.applyPermissionValuesLocked(out.Values, out.AsOfSeq)
		if !s.permissionProjectionCurrentLocked() || s.permissionProjection.Value != opt.Value {
			err = errors.New(storelocale.T(storelocale.KeyStoreSessionTheHostDidNotConfirmTheCurrentSession))
		}
	}
	prevFault := s.permissionsFault
	if s.setPermissionsErrLocked(err) {
		s.invalidateViewLocked()
	}
	// The confirmed projection updates the chip in place. A configuration
	// command is not a conversation or a permanent shell success notice.
	if err != nil {
		msg := s.permissionsFault.SentenceText()
		if s.lastAction != msg {
			s.invalidateViewLocked()
		}
		s.lastAction = msg
	} else if prevFault != nil && s.lastAction == prevFault.SentenceText() {
		s.lastAction = ""
		s.invalidateViewLocked()
	}
	s.mu.Unlock()
	beforeSnapshotNotification("permission-settled")
	s.fire()
	return err
}

// ExecuteSessionCommand runs one slash command line in one session through
// the same commands/execute wire call the store uses internally, exported
// for non-store callers with their own session ownership (the captain
// worker runner narrowing a worker session's access mode).
func ExecuteSessionCommand(ctx context.Context, client *dsh.Client, sessionID, line string) error {
	return executeCommand(ctx, client, sessionID, line, nil)
}

// ReadPermissionCatalog reads the process-level permission preset catalog
// exactly as the composer picker does, flattened to its options.
func ReadPermissionCatalog(ctx context.Context, client *dsh.Client) ([]PermissionOption, error) {
	var cat api.PermissionCatalog
	if err := client.Call(ctx, "permissionPresets/catalog", map[string]any{}, &cat); err != nil {
		return nil, err
	}
	return flattenPermissionCatalog(cat), nil
}
