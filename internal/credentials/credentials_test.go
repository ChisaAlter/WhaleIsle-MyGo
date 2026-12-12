package credentials

import (
	"bytes"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"

	"whaleisle/internal/paths"
	"whaleisle/internal/rootio"
)

func sampleCreds() Credentials {
	return Credentials{
		APIKey:      "sk-test-123",
		BaseURL:     "http://127.0.0.1:3080",
		GithubToken: "ghp_test",
	}
}

// writeLocalState synthesizes a Local State whose os_crypt.encrypted_key is
// a fresh random key protected with the real DPAPI.
func writeLocalState(t *testing.T, dir string) {
	t.Helper()
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		t.Fatal(err)
	}
	protected, err := dpapiProtect(key)
	if err != nil {
		t.Skipf("DPAPI protect unavailable in this environment: %v", err)
	}
	blob := append([]byte("DPAPI"), protected...)
	state := map[string]any{
		"os_crypt": map[string]any{
			"encrypted_key": base64.StdEncoding.EncodeToString(blob),
		},
	}
	data, err := json.Marshal(state)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, LocalStateName), data, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestDpapiRoundTrip(t *testing.T) {
	plain := []byte("whaleisle dpapi round trip")
	protected, err := dpapiProtect(plain)
	if err != nil {
		t.Skipf("DPAPI protect unavailable in this environment: %v", err)
	}
	got, err := dpapiUnprotect(protected)
	if err != nil {
		t.Fatalf("unprotect: %v", err)
	}
	if string(got) != string(plain) {
		t.Fatalf("round trip mismatch: %q", got)
	}
}

func TestLoadMissingFile(t *testing.T) {
	creds, err := Load(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(creds, Credentials{}) {
		t.Fatalf("missing file must give zero credentials, got %+v", creds)
	}
}

func TestLoadPlainJSON(t *testing.T) {
	dir := t.TempDir()
	want := sampleCreds()
	data, err := json.Marshal(want)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, FileName), data, 0o600); err != nil {
		t.Fatal(err)
	}
	creds, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(creds, want) {
		t.Fatalf("got %+v, want %+v", creds, want)
	}
}

func TestEnvelopeSaveLoadRoundTrip(t *testing.T) {
	dir := t.TempDir()
	writeLocalState(t, dir)
	want := sampleCreds()

	if err := Save(dir, want); err != nil {
		t.Fatalf("save: %v", err)
	}

	// On disk: envelope only, no plaintext secrets.
	raw, err := os.ReadFile(filepath.Join(dir, FileName))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "sk-test-123") || strings.Contains(string(raw), "ghp_test") {
		t.Fatalf("plaintext leaked to disk: %s", raw)
	}
	var env envelope
	if err := json.Unmarshal(raw, &env); err != nil {
		t.Fatal(err)
	}
	if env.Version != EnvelopeVersion || env.Payload == "" {
		t.Fatalf("bad envelope on disk: %s", raw)
	}
	blob, err := base64.StdEncoding.DecodeString(env.Payload)
	if err != nil {
		t.Fatalf("payload not base64: %v", err)
	}
	if string(blob[:3]) != v10Prefix {
		t.Fatalf("payload lacks %q prefix: %q", v10Prefix, blob[:3])
	}

	creds, err := Load(dir)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if !reflect.DeepEqual(creds, want) {
		t.Fatalf("got %+v, want %+v", creds, want)
	}
}

func TestSaveEnvelopeDecryptsWithSyntheticKey(t *testing.T) {
	// Decrypt the saved payload by hand with the key the test put into
	// Local State, proving the format matches the os_crypt scheme.
	dir := t.TempDir()
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		t.Fatal(err)
	}
	protected, err := dpapiProtect(key)
	if err != nil {
		t.Skipf("DPAPI protect unavailable: %v", err)
	}
	state, _ := json.Marshal(map[string]any{
		"os_crypt": map[string]any{
			"encrypted_key": base64.StdEncoding.EncodeToString(append([]byte("DPAPI"), protected...)),
		},
	})
	if err := os.WriteFile(filepath.Join(dir, LocalStateName), state, 0o600); err != nil {
		t.Fatal(err)
	}
	want := sampleCreds()
	if err := Save(dir, want); err != nil {
		t.Fatal(err)
	}

	data, err := os.ReadFile(filepath.Join(dir, FileName))
	if err != nil {
		t.Fatal(err)
	}
	var env envelope
	if err := json.Unmarshal(data, &env); err != nil {
		t.Fatal(err)
	}
	blob, err := base64.StdEncoding.DecodeString(env.Payload)
	if err != nil {
		t.Fatal(err)
	}
	plaintext, err := open(key, blob)
	if err != nil {
		t.Fatalf("hand decryption with the Local State key failed: %v", err)
	}
	var creds Credentials
	if err := json.Unmarshal(plaintext, &creds); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(creds, want) {
		t.Fatalf("got %+v, want %+v", creds, want)
	}
}

func TestTamperedPayloadFailsClearly(t *testing.T) {
	dir := t.TempDir()
	writeLocalState(t, dir)
	if err := Save(dir, sampleCreds()); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, FileName)

	// Keep the pristine envelope so every case mutates a fresh copy rather
	// than compounding the previous mutation.
	pristine, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}

	cases := map[string]func(payload []byte) []byte{
		"truncated":    func(p []byte) []byte { return p[:10] },
		"wrong prefix": func(p []byte) []byte { p[0] = 'v'; p[1] = '9'; return p },
		"flipped byte": func(p []byte) []byte { p[len(p)-1] ^= 0xff; return p },
	}
	for name, mutate := range cases {
		var env envelope
		if err := json.Unmarshal(pristine, &env); err != nil {
			t.Fatal(err)
		}
		payload, err := base64.StdEncoding.DecodeString(env.Payload)
		if err != nil {
			t.Fatal(err)
		}
		env.Payload = base64.StdEncoding.EncodeToString(mutate(payload))
		data, err := json.Marshal(env)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, data, 0o600); err != nil {
			t.Fatal(err)
		}
		_, err = Load(dir)
		if err == nil {
			t.Fatalf("%s: tampered payload loaded without error", name)
		}
	}
}

func TestLoadNotBase64Payload(t *testing.T) {
	dir := t.TempDir()
	writeLocalState(t, dir)
	env, _ := json.Marshal(envelope{Version: EnvelopeVersion, Payload: "!!!not base64!!!"})
	if err := os.WriteFile(filepath.Join(dir, FileName), env, 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := Load(dir)
	if err == nil {
		t.Fatal("non-base64 payload loaded without error")
	}
}

// TestLoadClassifiesCredentialDocuments pins how Load tells a plaintext
// credentials object, a supported envelope and a rejected document apart.
// Every rejected load must return zero credentials, leave the file
// byte-for-byte untouched, and never echo secret-looking values in its error.
func TestLoadClassifiesCredentialDocuments(t *testing.T) {
	const marker = "MARKER-SECRET-9f2c"
	// A payload that decodes to a short v10 blob: the envelope is structurally
	// valid, so classification reaches the (missing) Local State key.
	validBlob := base64.StdEncoding.EncodeToString([]byte(v10Prefix + "0123456789ab" + "0123456789abcdef"))

	cases := []struct {
		name      string
		doc       string
		wantOK    bool
		wantErrIs error // errors.Is target; nil means "rejected, class not pinned"
		want      Credentials
	}{
		{
			name:   "valid plaintext object",
			doc:    `{"apiKey":"` + marker + `","baseUrl":"http://127.0.0.1:3080"}`,
			wantOK: true,
			want:   Credentials{APIKey: marker, BaseURL: "http://127.0.0.1:3080"},
		},
		{
			name:      "unknown envelope version",
			doc:       `{"version":"safeStorage-v2","payload":"AAAA"}`,
			wantErrIs: ErrUnsupportedEnvelopeVersion,
		},
		{
			name:      "missing version",
			doc:       `{"payload":"AAAA"}`,
			wantErrIs: ErrInvalidCredentialsFormat,
		},
		{
			name:      "missing payload",
			doc:       `{"version":"safeStorage-v1"}`,
			wantErrIs: ErrInvalidCredentialsFormat,
		},
		{
			name:      "version wrong type",
			doc:       `{"version":123,"payload":"AAAA"}`,
			wantErrIs: ErrInvalidCredentialsFormat,
		},
		{
			name:      "payload wrong type",
			doc:       `{"version":"safeStorage-v1","payload":123}`,
			wantErrIs: ErrInvalidCredentialsFormat,
		},
		{
			name:      "empty version",
			doc:       `{"version":"","payload":"AAAA"}`,
			wantErrIs: ErrInvalidCredentialsFormat,
		},
		{
			name:      "empty payload",
			doc:       `{"version":"safeStorage-v1","payload":""}`,
			wantErrIs: ErrInvalidCredentialsFormat,
		},
		{
			name:      "payload not base64",
			doc:       `{"version":"safeStorage-v1","payload":"!!` + marker + `!!"}`,
			wantErrIs: ErrInvalidCredentialsFormat,
		},
		{
			name:      "null document",
			doc:       `null`,
			wantErrIs: ErrInvalidCredentialsFormat,
		},
		{
			name:      "array document",
			doc:       `[1,2,3]`,
			wantErrIs: ErrInvalidCredentialsFormat,
		},
		{
			name:      "string document",
			doc:       `"` + marker + `"`,
			wantErrIs: ErrInvalidCredentialsFormat,
		},
		{
			name:      "invalid json",
			doc:       `{"apiKey":`,
			wantErrIs: ErrInvalidCredentialsFormat,
		},
		{
			name:      "envelope markers with malformed payload and credential fields",
			doc:       `{"version":"safeStorage-v1","payload":"!!` + marker + `!!","apiKey":"` + marker + `"}`,
			wantErrIs: ErrInvalidCredentialsFormat,
		},
		{
			// Structurally a valid envelope, so it is decrypted, not treated
			// as plaintext; the missing Local State rejects it without ever
			// exposing the credential fields riding along in the document.
			name: "envelope markers with credential fields",
			doc:  `{"version":"safeStorage-v1","payload":"` + validBlob + `","apiKey":"` + marker + `"}`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, FileName)
			original := []byte(tc.doc)
			if err := os.WriteFile(path, original, 0o600); err != nil {
				t.Fatal(err)
			}

			creds, err := Load(dir)

			after, readErr := os.ReadFile(path)
			if readErr != nil {
				t.Fatal(readErr)
			}
			if !bytes.Equal(original, after) {
				t.Fatalf("Load modified the file: %q -> %q", original, after)
			}

			if tc.wantOK {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				if !reflect.DeepEqual(creds, tc.want) {
					t.Fatalf("got %+v, want %+v", creds, tc.want)
				}
				return
			}

			if err == nil {
				t.Fatal("document was accepted but must be rejected")
			}
			if tc.wantErrIs != nil && !errors.Is(err, tc.wantErrIs) {
				t.Fatalf("error %v does not match %v", err, tc.wantErrIs)
			}
			if !reflect.DeepEqual(creds, Credentials{}) {
				t.Fatalf("rejected load returned partial credentials: %+v", creds)
			}
			if strings.Contains(err.Error(), marker) {
				t.Fatalf("error leaked a secret-looking value: %v", err)
			}
		})
	}
}

func TestLoadMissingLocalState(t *testing.T) {
	dir := t.TempDir()
	env, _ := json.Marshal(envelope{Version: EnvelopeVersion, Payload: base64.StdEncoding.EncodeToString([]byte(v10Prefix + "short"))})
	if err := os.WriteFile(filepath.Join(dir, FileName), env, 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := Load(dir)
	if runtime.GOOS == "darwin" {
		// macOS safeStorage uses Keychain rather than Chromium's Local State file,
		// and rejects truncated v10 payloads before querying Keychain.
		if err == nil || !strings.Contains(err.Error(), "macOS safeStorage") {
			t.Fatalf("want macOS safeStorage error, got: %v", err)
		}
		return
	}
	if err == nil || !strings.Contains(err.Error(), "Local State") {
		t.Fatalf("want missing-Local-State error, got: %v", err)
	}
}

func TestSaveIfAbsentNeverReplacesAnExistingFile(t *testing.T) {
	dir := t.TempDir()
	first := sampleCreds()
	created, err := SaveIfAbsent(dir, first)
	if err != nil {
		if strings.Contains(err.Error(), "DPAPI") {
			t.Skipf("DPAPI protect unavailable in this environment: %v", err)
		}
		t.Fatalf("SaveIfAbsent: %v", err)
	}
	if !created {
		t.Fatal("SaveIfAbsent did not create on a fresh directory")
	}
	before, err := os.ReadFile(filepath.Join(dir, FileName))
	if err != nil {
		t.Fatal(err)
	}
	second := sampleCreds()
	second.APIKey = "sk-replacement-marker"
	created, err = SaveIfAbsent(dir, second)
	if err != nil {
		t.Fatalf("SaveIfAbsent over existing: %v", err)
	}
	if created {
		t.Fatal("SaveIfAbsent reported creation over an existing file")
	}
	after, err := os.ReadFile(filepath.Join(dir, FileName))
	if err != nil {
		t.Fatal(err)
	}
	if string(before) != string(after) {
		t.Fatal("existing credentials file bytes changed under SaveIfAbsent")
	}
	loaded, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.APIKey == "sk-replacement-marker" {
		t.Fatal("replacement credentials reached the store")
	}
}

func TestCredentialsInRootLockWriteAndLocalStatePreserveHardLinks(t *testing.T) {
	base := t.TempDir()
	dir := filepath.Join(base, "profile")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" {
		old := credentialOS
		t.Cleanup(func() { credentialOS = old })
		key := bytes.Repeat([]byte{0x42}, 32)
		credentialOS = credentialProvider{
			version:   EnvelopeVersion,
			backend:   "fixture",
			supported: true,
			key:       func(string, bool) ([]byte, error) { return bytes.Clone(key), nil },
			keyInRoot: func(string, *os.Root, bool) ([]byte, error) { return bytes.Clone(key), nil },
		}
	}

	credSentinel := filepath.Join(base, "cred-sentinel.json")
	if err := os.WriteFile(credSentinel, []byte(`{"sentinel":"cred"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	lockSentinel := filepath.Join(base, "lock-sentinel.json")
	if err := os.WriteFile(lockSentinel, []byte(`{"pid":99999999,"token":"stale","createdAt":1}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(credSentinel, filepath.Join(dir, FileName)); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(lockSentinel, filepath.Join(dir, lockFileName)); err != nil {
		t.Fatal(err)
	}

	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = root.Close() })

	// Loading, locking, or inspecting hard-linked credentials.json or .credentials.lock inside a bound root must be rejected without mutating sentinels.
	if _, err := LoadInRoot(dir, root); !errors.Is(err, rootio.ErrMultipleHardLinks) {
		t.Fatalf("LoadInRoot accepted hard-linked credentials.json: err=%v, want ErrMultipleHardLinks", err)
	}
	if st := InspectStorageInRoot(dir, root); st.Mode == "encrypted" || st.Error == "" {
		t.Fatalf("InspectStorageInRoot did not reject hard-linked credentials.json: %+v", st)
	}
	_ = root.Remove(FileName)
	want := sampleCreds()
	if runtime.GOOS == "windows" {
		if err := SaveSharedProfileInRoot(dir, root, want); !errors.Is(err, rootio.ErrMultipleHardLinks) {
			t.Fatalf("SaveSharedProfileInRoot did not reject hard-linked lockfile: err=%v", err)
		}
	} else {
		if err := SaveInRoot(dir, root, want); !errors.Is(err, rootio.ErrMultipleHardLinks) {
			t.Fatalf("SaveInRoot did not reject hard-linked lockfile: err=%v", err)
		}
	}
	_ = root.Remove(lockFileName)
	if raw, err := os.ReadFile(credSentinel); err != nil || string(raw) != `{"sentinel":"cred"}` {
		t.Fatalf("external credentials hard-link sentinel mutated: %q err=%v", string(raw), err)
	}
	if raw, err := os.ReadFile(lockSentinel); err != nil || string(raw) != `{"pid":99999999,"token":"stale","createdAt":1}` {
		t.Fatalf("external lock hard-link sentinel mutated: %q err=%v", string(raw), err)
	}

	if runtime.GOOS == "windows" {
		lsStage := filepath.Join(base, "ls-stage")
		if err := os.MkdirAll(lsStage, 0o700); err != nil {
			t.Fatal(err)
		}
		writeLocalState(t, lsStage)
		lsSentinel := filepath.Join(lsStage, LocalStateName)
		lsBefore, err := os.ReadFile(lsSentinel)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Link(lsSentinel, filepath.Join(dir, LocalStateName)); err != nil {
			t.Fatal(err)
		}
		if err := SaveSharedProfileInRoot(dir, root, want); err != nil && !errors.Is(err, rootio.ErrMultipleHardLinks) {
			if strings.Contains(err.Error(), "DPAPI") {
				t.Skipf("DPAPI unavailable: %v", err)
			}
			t.Fatalf("SaveSharedProfileInRoot with hard-linked Local State = %v, want ErrMultipleHardLinks", err)
		} else if err == nil {
			t.Fatal("SaveSharedProfileInRoot accepted hard-linked Local State")
		}
		if lsAfter, err := os.ReadFile(lsSentinel); err != nil || !bytes.Equal(lsAfter, lsBefore) {
			t.Fatalf("Local State hard-link sentinel mutated")
		}
		_ = root.Remove(LocalStateName)

		if err := SaveSharedProfileInRoot(dir, root, want); err != nil {
			if strings.Contains(err.Error(), "DPAPI") {
				t.Skipf("DPAPI unavailable: %v", err)
			}
			t.Fatalf("SaveSharedProfileInRoot: %v", err)
		}
		if _, err := root.Lstat(LocalStateName); err != nil {
			t.Fatalf("Local State not written through root: %v", err)
		}
	} else {
		if err := SaveInRoot(dir, root, want); err != nil {
			t.Fatalf("SaveInRoot: %v", err)
		}
	}

	got, err := LoadInRoot(dir, root)
	if err != nil {
		t.Fatalf("LoadInRoot after save: %v", err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v, want %+v", got, want)
	}

	var store *Store
	if runtime.GOOS == "windows" {
		store, err = OpenSharedProfileInRoot(dir, root)
	} else {
		store, err = OpenInRoot(dir, root)
	}
	if err != nil {
		t.Fatalf("Open*InRoot: %v", err)
	}
	edited, err := store.CommitFields(Fields{APIKey: "sk-updated-root", BaseURL: want.BaseURL, GithubToken: want.GithubToken})
	if err != nil {
		t.Fatalf("CommitFields in root: %v", err)
	}
	if edited.APIKey != "sk-updated-root" {
		t.Fatalf("unexpected updated key: %q", edited.APIKey)
	}
	if st := InspectStorageInRoot(dir, root); st.Mode != "encrypted" {
		t.Fatalf("InspectStorageInRoot mode = %q, want encrypted", st.Mode)
	}

	// Symlink credentials.json inside a bound root must be rejected without mutating link target.
	symDir := filepath.Join(base, "sym-profile")
	if err := os.MkdirAll(symDir, 0o700); err != nil {
		t.Fatal(err)
	}
	extCred := filepath.Join(base, "outside-cred.json")
	if err := os.WriteFile(extCred, []byte(`{"apiKey":"keep"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if symErr := os.Symlink(extCred, filepath.Join(symDir, FileName)); symErr == nil {
		symRoot, err := os.OpenRoot(symDir)
		if err != nil {
			t.Fatal(err)
		}
		defer symRoot.Close()
		if _, loadErr := LoadInRoot(symDir, symRoot); loadErr == nil {
			t.Fatal("LoadInRoot accepted symlink credentials.json")
		}
		if raw, err := os.ReadFile(extCred); err != nil || string(raw) != `{"apiKey":"keep"}` {
			t.Fatalf("symlink target mutated: %q err=%v", string(raw), err)
		}
	}
}

func TestIsolatedDesktopModeAutoBindsAndFailsClosedWithoutRoot(t *testing.T) {
	base := t.TempDir()
	isoDir := filepath.Join(base, "iso-profile")
	otherDir := filepath.Join(base, "unrelated-profile")
	if err := os.MkdirAll(isoDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(otherDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" {
		old := credentialOS
		t.Cleanup(func() { credentialOS = old })
		key := bytes.Repeat([]byte{0x33}, 32)
		credentialOS = credentialProvider{
			version:   EnvelopeVersion,
			backend:   "fixture",
			supported: true,
			key:       func(string, bool) ([]byte, error) { return bytes.Clone(key), nil },
			keyInRoot: func(string, *os.Root, bool) ([]byte, error) { return bytes.Clone(key), nil },
		}
	}

	paths.ClearBoundIsolatedUserData()
	t.Cleanup(paths.ClearBoundIsolatedUserData)
	t.Setenv("WHALEISLE_ISOLATED", "1")
	t.Setenv(paths.EnvUserData, isoDir)

	want := sampleCreds()
	var nsOut map[string]string
	checkUnboundErr := func(name string, err error) {
		t.Helper()
		if err == nil || !strings.Contains(err.Error(), "bound user data handle unavailable") {
			t.Fatalf("%s: expected fail-closed bound-handle error, got %v", name, err)
		}
	}
	_, loadErr := Load(isoDir)
	checkUnboundErr("Load", loadErr)
	checkUnboundErr("Save", Save(isoDir, want))
	checkUnboundErr("SaveSharedProfile", SaveSharedProfile(isoDir, want))
	_, saveAbsentErr := SaveIfAbsent(isoDir, want)
	checkUnboundErr("SaveIfAbsent", saveAbsentErr)
	_, openErr := Open(isoDir)
	checkUnboundErr("Open", openErr)
	_, openSharedErr := OpenSharedProfile(isoDir)
	checkUnboundErr("OpenSharedProfile", openSharedErr)
	_, loadNSErr := LoadNamespace(isoDir, "ns_check", &nsOut)
	checkUnboundErr("LoadNamespace", loadNSErr)
	_, readSharedNSErr := ReadSharedProfileNamespace(isoDir, "ns_check", &nsOut)
	checkUnboundErr("ReadSharedProfileNamespace", readSharedNSErr)
	checkUnboundErr("UpdateNamespace", UpdateNamespace(isoDir, "ns_check", func(json.RawMessage) (json.RawMessage, error) {
		return json.RawMessage(`{"k":"v"}`), nil
	}))
	checkUnboundErr("UpdateSharedProfileNamespace", UpdateSharedProfileNamespace(isoDir, "ns_check", func(json.RawMessage) (json.RawMessage, error) {
		return json.RawMessage(`{"k":"v"}`), nil
	}))
	if st := InspectStorage(isoDir); st.Mode != "unknown" || !strings.Contains(st.Error, "bound user data handle unavailable") {
		t.Fatalf("InspectStorage unbound = %+v, want unknown + bound handle error", st)
	}
	if stAsync := InspectStorageAsync(isoDir, nil); stAsync.Mode != "unknown" || !strings.Contains(stAsync.Error, "bound user data handle unavailable") {
		t.Fatalf("InspectStorageAsync unbound = %+v, want unknown + bound handle error", stAsync)
	}

	// Non-isolated unrelated directory (e.g. import source) remains unaffected.
	if err := Save(otherDir, want); err != nil {
		if strings.Contains(err.Error(), "DPAPI") {
			t.Skipf("DPAPI unavailable: %v", err)
		}
		t.Fatalf("Save(otherDir): %v", err)
	}
	if gotOther, err := Load(otherDir); err != nil || !reflect.DeepEqual(gotOther, want) {
		t.Fatalf("Load(otherDir) = %+v, %v", gotOther, err)
	}

	// Once isolated profile root is bound, legacy non-InRoot entry points route through boundRoot automatically.
	credSentinel := filepath.Join(base, "iso-sentinel.json")
	if err := os.WriteFile(credSentinel, []byte(`{"sentinel":"iso"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(credSentinel, filepath.Join(isoDir, FileName)); err != nil {
		t.Fatal(err)
	}
	isoRoot, err := os.OpenRoot(isoDir)
	if err != nil {
		t.Fatal(err)
	}
	isoInfo, err := isoRoot.Stat(".")
	if err != nil {
		_ = isoRoot.Close()
		t.Fatal(err)
	}
	paths.SetBoundIsolatedUserData(isoDir, isoDir, isoRoot, isoInfo, nil)

	// Shared hard links inside the isolated profile must be rejected even via legacy entry points.
	if _, err := Load(isoDir); !errors.Is(err, rootio.ErrMultipleHardLinks) {
		t.Fatalf("legacy Load(isoDir) accepted hard-linked credentials.json: err=%v", err)
	}
	if runtime.GOOS == "windows" {
		if err := SaveSharedProfile(isoDir, want); !errors.Is(err, rootio.ErrMultipleHardLinks) {
			t.Fatalf("SaveSharedProfile(isoDir) accepted hard-linked credentials.json: err=%v", err)
		}
	} else {
		if err := Save(isoDir, want); !errors.Is(err, rootio.ErrMultipleHardLinks) {
			t.Fatalf("Save(isoDir) accepted hard-linked credentials.json: err=%v", err)
		}
	}
	if raw, err := os.ReadFile(credSentinel); err != nil || string(raw) != `{"sentinel":"iso"}` {
		t.Fatalf("isolated sentinel mutated via non-InRoot entry: %q err=%v", string(raw), err)
	}
	if st := InspectStorage(isoDir); st.Mode == "encrypted" || st.Error == "" {
		t.Fatalf("InspectStorage(isoDir) did not reject hard-linked credentials.json: %+v", st)
	}
	_ = isoRoot.Remove(FileName)

	if runtime.GOOS == "windows" {
		if err := SaveSharedProfile(isoDir, want); err != nil {
			t.Fatalf("SaveSharedProfile(isoDir) bound: %v", err)
		}
		if err := UpdateSharedProfileNamespace(isoDir, "test_ns", func(json.RawMessage) (json.RawMessage, error) {
			return json.RawMessage(`{"mode":"bound"}`), nil
		}); err != nil {
			t.Fatalf("UpdateSharedProfileNamespace(isoDir) bound: %v", err)
		}
	} else {
		if err := Save(isoDir, want); err != nil {
			t.Fatalf("Save(isoDir) bound: %v", err)
		}
		if err := UpdateNamespace(isoDir, "test_ns", func(json.RawMessage) (json.RawMessage, error) {
			return json.RawMessage(`{"mode":"bound"}`), nil
		}); err != nil {
			t.Fatalf("UpdateNamespace(isoDir) bound: %v", err)
		}
	}
	if got, err := Load(isoDir); err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("Load(isoDir) after bound save = %+v, %v", got, err)
	}
	if ok, err := ReadSharedProfileNamespace(isoDir, "test_ns", &nsOut); err != nil || !ok || nsOut["mode"] != "bound" {
		t.Fatalf("ReadSharedProfileNamespace(isoDir) = ok=%v out=%v err=%v", ok, nsOut, err)
	}
	if st := InspectStorage(isoDir); st.Mode != "encrypted" {
		t.Fatalf("InspectStorage(isoDir) bound = %+v, want encrypted", st)
	}

	// "." and "" resolved from isoDir both route by directory identity rather than literal spelling.
	t.Chdir(isoDir)
	for _, spelling := range []string{".", ""} {
		if gotDot, err := Load(spelling); err != nil || !reflect.DeepEqual(gotDot, want) {
			t.Fatalf("Load(%q) while cwd=isoDir = %+v, %v", spelling, gotDot, err)
		}
		if stDot := InspectStorage(spelling); stDot.Mode != "encrypted" {
			t.Fatalf("InspectStorage(%q) while cwd=isoDir = %+v, want encrypted", spelling, stDot)
		}
	}

	// Ancestor symlink parents cannot escape to unrelated root=nil or silently bypass isolated containment.
	for _, tc := range []struct {
		name   string
		target string
		sub    string
	}{
		{name: "ancestor-to-unrelated", target: otherDir, sub: "sub"},
		{name: "ancestor-to-isolated", target: isoDir, sub: "sub"},
	} {
		linkParent := filepath.Join(base, tc.name)
		if symErr := os.Symlink(tc.target, linkParent); symErr == nil {
			nested := filepath.Join(linkParent, tc.sub)
			if _, err := Load(nested); err == nil {
				t.Fatalf("legacy Load(%q) accepted user symlink ancestor in isolated mode", nested)
			}
			if stNested := InspectStorage(nested); stNested.Mode == "encrypted" || stNested.Error == "" {
				t.Fatalf("InspectStorage(%q) did not fail closed on user symlink ancestor: %+v", nested, stNested)
			}
		}
	}

	// Symlink directory alias cannot silently downgrade to root=nil in isolated mode.
	aliasDir := filepath.Join(base, "alias-iso")
	if symDirErr := os.Symlink(isoDir, aliasDir); symDirErr == nil {
		if _, err := Load(aliasDir); err == nil {
			t.Fatal("legacy Load accepted symlink directory alias in isolated mode")
		}
		if stAlias := InspectStorage(aliasDir); stAlias.Mode == "encrypted" || stAlias.Error == "" {
			t.Fatalf("InspectStorage(aliasDir) did not fail closed on symlink dir: %+v", stAlias)
		}
	}

	// Replacing credentials.json inside bound isoDir with a symlink is rejected without mutating the target.
	_ = isoRoot.Remove(FileName)
	extTarget := filepath.Join(base, "iso-outside.json")
	if err := os.WriteFile(extTarget, []byte(`{"apiKey":"keep-outside"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if symErr := os.Symlink(extTarget, filepath.Join(isoDir, FileName)); symErr == nil {
		if _, loadErr := Load(isoDir); loadErr == nil {
			t.Fatal("legacy Load accepted symlink inside bound isolated dir")
		}
		if raw, err := os.ReadFile(extTarget); err != nil || string(raw) != `{"apiKey":"keep-outside"}` {
			t.Fatalf("symlink target mutated: %q err=%v", string(raw), err)
		}
	}
}
