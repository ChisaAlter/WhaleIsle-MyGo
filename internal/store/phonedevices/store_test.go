package phonedevices

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"whaleisle/internal/credentials"
)

func writeCredentialsFixture(t *testing.T, dir string, doc string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, credentials.FileName), []byte(doc), 0o600); err != nil {
		t.Fatal(err)
	}
}

func updatePlaintextFixtureNamespace(dir, key string, fn func(json.RawMessage) (json.RawMessage, error)) error {
	path := filepath.Join(dir, credentials.FileName)
	raw := map[string]json.RawMessage{}
	if data, err := os.ReadFile(path); err == nil {
		if err := json.Unmarshal(data, &raw); err != nil {
			return err
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	next, err := fn(bytes.Clone(raw[key]))
	if err != nil {
		return err
	}
	trimmed := bytes.TrimSpace(next)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		delete(raw, key)
	} else {
		raw[key] = bytes.Clone(trimmed)
	}
	data, err := json.Marshal(raw)
	if err != nil {
		return err
	}
	return os.WriteFile(path, data, 0o600)
}

func TestPublicProjectionDropsCredentialFieldsAndMarksRevoked(t *testing.T) {
	devices, err := ProjectPublicDevices(json.RawMessage(`[
		{"id":"phone-one","name":"Pixel","deviceSecret":"secret-one","token":"token-one"},
		{"id":"phone-two","name":"Revoked phone","deviceSecret":"secret-two","revokedAt":"2026-01-02T03:04:05Z"},
		{"id":"phone-three","deviceSecret":"secret-three","token":"token-three"}
	]`))
	if err != nil {
		t.Fatal(err)
	}
	if len(devices) != 3 {
		t.Fatalf("len(devices) = %d, want 3", len(devices))
	}
	if devices[0].ID != "phone-one" || devices[0].Name != "Pixel" || devices[0].Revoked {
		t.Fatalf("unexpected first projection: %+v", devices[0])
	}
	if !devices[1].Revoked {
		t.Fatal("revokedAt did not mark the projection revoked")
	}
	if devices[2].Name != "" {
		t.Fatal("missing name did not stay empty for the UI fallback")
	}
	projection := fmt.Sprintf("%+v", devices)
	for _, secret := range []string{"secret-one", "secret-two", "secret-three", "token-one", "token-three", "deviceSecret", "token"} {
		if bytes.Contains([]byte(projection), []byte(secret)) {
			t.Fatalf("public projection contains credential material %q: %s", secret, projection)
		}
	}
}

func TestStatusWithLeftoversIsUnavailableLivePairing(t *testing.T) {
	status := StatusWithLeftovers([]PublicPhoneDevice{{ID: "phone-one", Name: "Pixel"}})
	if status.Kind != PhonePairingLiveUnavailable {
		t.Fatalf("kind = %v, want unavailable live pairing", status.Kind)
	}
	status.Leftovers[0].Name = "mutated"
	again := StatusWithLeftovers([]PublicPhoneDevice{{ID: "phone-one", Name: "Pixel"}})
	if again.Leftovers[0].Name != "Pixel" {
		t.Fatal("status construction did not copy leftovers")
	}
}

func TestForgetLocalDropsOneRecordAndKeepsAnother(t *testing.T) {
	dir := t.TempDir()
	writeCredentialsFixture(t, dir, `{
		"apiKey":"fixture-api-key",
		"remoteDevices":[
			{"id":"phone-one","name":"Pixel","token":"token-one"},
			{"id":"phone-two","name":"Fold","deviceSecret":"secret-two"}
		],
		"unknownTop":"kept"
	}`)
	s := newStore(dir, credentials.LoadNamespace, updatePlaintextFixtureNamespace)
	if err := s.Reload(); err != nil {
		t.Fatal(err)
	}
	if got := len(s.Snapshot().Status.Leftovers); got != 2 {
		t.Fatalf("loaded leftovers = %d, want 2", got)
	}
	if err := s.ForgetLocal("phone-one"); err != nil {
		t.Fatal(err)
	}
	snap := s.Snapshot()
	if snap.ForgottenID != "phone-one" || snap.Error != nil {
		t.Fatalf("unexpected forget result: %+v", snap)
	}
	leftovers := snap.Status.Leftovers
	if len(leftovers) != 1 || leftovers[0].ID != "phone-two" || leftovers[0].Name != "Fold" {
		t.Fatalf("wrong remaining leftovers: %+v", leftovers)
	}

	var raw map[string]json.RawMessage
	data, err := os.ReadFile(filepath.Join(dir, credentials.FileName))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		t.Fatal(err)
	}
	if string(raw["unknownTop"]) != `"kept"` || string(raw["apiKey"]) != `"fixture-api-key"` {
		t.Fatal("forgetting a phone record dropped sibling credential fields")
	}
	var remaining []struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(raw[Namespace], &remaining); err != nil {
		t.Fatal(err)
	}
	if len(remaining) != 1 || remaining[0].ID != "phone-two" {
		t.Fatalf("wrong namespace remainder: %+v", remaining)
	}
}

func TestRevokedRecordsAreNotActiveLeftovers(t *testing.T) {
	dir := t.TempDir()
	writeCredentialsFixture(t, dir, `{"remoteDevices":[
		{"id":"active","name":"Active"},
		{"id":"revoked","name":"Revoked","revokedAt":"2026-01-02T03:04:05Z"}
	]}`)
	s := newStore(dir, credentials.LoadNamespace, updatePlaintextFixtureNamespace)
	if err := s.Reload(); err != nil {
		t.Fatal(err)
	}
	leftovers := s.Snapshot().Status.Leftovers
	if len(leftovers) != 1 || leftovers[0].ID != "active" {
		t.Fatalf("revoked record was presented as active: %+v", leftovers)
	}
}

func TestForgetLocalFailedWriteDoesNotReportSuccess(t *testing.T) {
	dir := t.TempDir()
	writeCredentialsFixture(t, dir, `{"remoteDevices":[
		{"id":"phone-one","name":"Pixel"},
		{"id":"phone-two","name":"Fold"}
	]}`)
	injected := errors.New("injected fixture write failure")
	s := newStore(dir, credentials.LoadNamespace, func(string, string, func(json.RawMessage) (json.RawMessage, error)) error {
		return injected
	})
	if err := s.Reload(); err != nil {
		t.Fatal(err)
	}
	if err := s.ForgetLocal("phone-one"); !errors.Is(err, injected) {
		t.Fatalf("ForgetLocal error = %v, want injected failure", err)
	}
	snap := s.Snapshot()
	if snap.ForgottenID != "" || snap.Error == nil {
		t.Fatalf("failed write reported success or hid error: %+v", snap)
	}
	if got := len(snap.Status.Leftovers); got != 2 {
		t.Fatalf("failed write changed active leftovers to %d, want 2", got)
	}
}
