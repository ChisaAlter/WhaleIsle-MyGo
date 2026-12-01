// Package phonedevices reads leftover phone-pairing records from the shared
// credentials profile without exposing their credential fields.
package phonedevices

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
	"sync"

	"whaleisle/internal/credentials"
	"whaleisle/internal/state"
)

// Namespace is the unmodeled credentials.json key left by the removed phone
// pairing surface. Ordinary credentials saves continue to preserve it as an
// unknown key; only ForgetLocal rewrites this one namespace.
const Namespace = "remoteDevices"

// ErrDeviceNotFound means the requested local record was not present when the
// namespace update was attempted.
var ErrDeviceNotFound = errors.New("phone device local record not found")

// ErrInvalidDevices means the leftover namespace is not a device array this
// projection can read. The JSON detail stays out of view state.
var ErrInvalidDevices = errors.New("phone devices: invalid remoteDevices records")

// PhonePairingKind discriminates the phone-pairing states this desktop can
// represent. There is intentionally no online or connected-phone kind: MyGo
// does not run the pairing daemon needed to observe such a session.
type PhonePairingKind int

const (
	// PhonePairingLiveUnavailable is always the live-pairing state here.
	PhonePairingLiveUnavailable PhonePairingKind = iota
)

// PublicPhoneDevice is the safe projection of one leftover record. It must
// never gain token, deviceSecret, secret, or other credential fields.
type PublicPhoneDevice struct {
	ID      string
	Name    string
	Revoked bool
}

// PhonePairingStatus is the only phone-pairing status the native desktop can
// honestly show: live pairing is unavailable, plus zero or more local leftover
// records read from credentials.
type PhonePairingStatus struct {
	Kind      PhonePairingKind
	Leftovers []PublicPhoneDevice
}

// StatusWithLeftovers constructs the immutable status value handed to views.
func StatusWithLeftovers(devices []PublicPhoneDevice) PhonePairingStatus {
	return PhonePairingStatus{
		Kind:      PhonePairingLiveUnavailable,
		Leftovers: append([]PublicPhoneDevice(nil), devices...),
	}
}

// Snapshot is the store's immutable view. Error is classified for display; it
// never carries the raw credentials or I/O error text.
type Snapshot struct {
	Loaded      bool
	Status      PhonePairingStatus
	Error       *state.Fault
	ForgottenID string
}

type readNamespaceFunc func(dir, key string, out any) (bool, error)
type updateNamespaceFunc func(dir, key string, fn func(existing json.RawMessage) (json.RawMessage, error)) error

// Store owns the local leftover-record view. It does not contact a pairing
// daemon and cannot revoke a phone on the wire.
type Store struct {
	mu              sync.RWMutex
	dir             string
	readNamespace   readNamespaceFunc
	updateNamespace updateNamespaceFunc
	view            Snapshot
}

// NewShared creates a store over the desktop's shared credentials profile.
// Reads do not claim the profile write lease; ForgetLocal does.
func NewShared(dir string) *Store {
	return newStore(dir, credentials.ReadSharedProfileNamespace, credentials.UpdateSharedProfileNamespace)
}

func newStore(dir string, read readNamespaceFunc, update updateNamespaceFunc) *Store {
	return &Store{
		dir:             dir,
		readNamespace:   read,
		updateNamespace: update,
		view: Snapshot{
			Status: StatusWithLeftovers(nil),
		},
	}
}

// Snapshot returns a copy-safe view of the current local records.
func (s *Store) Snapshot() Snapshot {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return Snapshot{
		Loaded:      s.view.Loaded,
		Status:      StatusWithLeftovers(s.view.Status.Leftovers),
		Error:       s.view.Error,
		ForgottenID: s.view.ForgottenID,
	}
}

// Reload rereads the credentials namespace. Missing or empty remoteDevices is
// a valid empty result, not an error.
func (s *Store) Reload() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.reloadLocked()
}

func (s *Store) reloadLocked() error {
	var raw json.RawMessage
	found, err := s.readNamespace(s.dir, Namespace, &raw)
	if err != nil {
		s.setErrorLocked(err)
		return err
	}
	devices := []PublicPhoneDevice{}
	if found {
		devices, err = ProjectPublicDevices(raw)
		if err != nil {
			s.setErrorLocked(err)
			return err
		}
	}
	s.view.Loaded = true
	s.view.Status = StatusWithLeftovers(activeDevices(devices))
	s.view.Error = nil
	s.view.ForgottenID = ""
	return nil
}

// ForgetLocal drops exactly one matching entry from the local credentials
// namespace. This is not a daemon or wire revoke: a phone still bound to
// another desktop's pairing service is not disconnected by it.
func (s *Store) ForgetLocal(id string) error {
	id = strings.TrimSpace(id)
	if id == "" {
		return ErrDeviceNotFound
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	var next json.RawMessage
	err := s.updateNamespace(s.dir, Namespace, func(existing json.RawMessage) (json.RawMessage, error) {
		next = nil
		found := false
		if len(bytes.TrimSpace(existing)) == 0 {
			return nil, ErrDeviceNotFound
		}
		var entries []json.RawMessage
		if err := json.Unmarshal(existing, &entries); err != nil {
			return nil, ErrInvalidDevices
		}
		kept := make([]json.RawMessage, 0, len(entries))
		for _, entry := range entries {
			var probe struct {
				ID string `json:"id"`
			}
			if err := json.Unmarshal(entry, &probe); err == nil && probe.ID == id && !found {
				found = true
				continue
			}
			kept = append(kept, entry)
		}
		if !found {
			return nil, ErrDeviceNotFound
		}
		if len(kept) == 0 {
			return nil, nil
		}
		out, err := json.Marshal(kept)
		if err != nil {
			return nil, err
		}
		next = append(next[:0], out...)
		return out, nil
	})
	if err != nil {
		s.setErrorLocked(err)
		return err
	}

	devices, err := ProjectPublicDevices(next)
	if err != nil {
		s.setErrorLocked(err)
		return err
	}
	s.view.Loaded = true
	s.view.Status = StatusWithLeftovers(activeDevices(devices))
	s.view.Error = nil
	s.view.ForgottenID = id
	return nil
}

func (s *Store) setErrorLocked(err error) {
	s.view.Error = state.FaultOf(err)
	s.view.ForgottenID = ""
}

func activeDevices(devices []PublicPhoneDevice) []PublicPhoneDevice {
	out := make([]PublicPhoneDevice, 0, len(devices))
	for _, device := range devices {
		if !device.Revoked {
			out = append(out, device)
		}
	}
	return out
}

type rawDevice struct {
	ID        json.RawMessage `json:"id"`
	Name      json.RawMessage `json:"name"`
	RevokedAt json.RawMessage `json:"revokedAt"`
}

// ProjectPublicDevices decodes remoteDevices and returns only public fields.
// Credential fields are ignored by the decoder and never copied into the
// result.
func ProjectPublicDevices(raw json.RawMessage) ([]PublicPhoneDevice, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil, nil
	}
	var entries []rawDevice
	if err := json.Unmarshal(trimmed, &entries); err != nil {
		return nil, ErrInvalidDevices
	}
	out := make([]PublicPhoneDevice, 0, len(entries))
	for _, entry := range entries {
		out = append(out, PublicPhoneDevice{
			ID:      rawString(entry.ID),
			Name:    rawString(entry.Name),
			Revoked: rawPresent(entry.RevokedAt),
		})
	}
	return out, nil
}

func rawString(raw json.RawMessage) string {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return ""
	}
	var s string
	if err := json.Unmarshal(trimmed, &s); err == nil {
		return s
	}
	return ""
}

func rawPresent(raw json.RawMessage) bool {
	trimmed := bytes.TrimSpace(raw)
	return len(trimmed) != 0 && !bytes.Equal(trimmed, []byte("null")) && !bytes.Equal(trimmed, []byte(`""`))
}
