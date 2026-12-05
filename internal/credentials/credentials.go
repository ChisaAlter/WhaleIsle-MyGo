// Package credentials reads and writes credentials.json, the secrets file
// the Electron shell keeps next to config.json in the user data directory.
//
// The Electron shell (reference/electron/src/main/config.js, writeCredentials)
// persists exactly these keys:
//
//	{"apiKey", "baseUrl", "githubToken"}
//
// When the OS keychain is available it wraps them in a safeStorage envelope:
//
//	{"version": "safeStorage-v1", "payload": "<base64>"}
//
// On Windows the decoded payload is the payload of Electron's os_crypt
// AES-256-GCM scheme: an ASCII "v10" prefix, a 12-byte nonce, and the
// AES-256-GCM ciphertext with its 16-byte tag appended. The key is the
// DPAPI-protected "os_crypt.encrypted_key" from "Local State", a file in the
// same directory: base64-decode it, strip the leading "DPAPI" marker, then
// CryptUnprotectData. Save writes that same envelope via CryptProtectData.
// macOS reads and writes Electron's safeStorage v10 format using the original
// Whale Isle Keychain item. Earlier MyGo native envelopes remain readable and
// are backed up before a save migrates them. Load never rewrites files. Linux
// secure storage is unsupported; Save never falls back to plaintext.
package credentials

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"whaleisle/internal/rootio"
)

// FileName is the secrets file inside the user data directory.
const FileName = "credentials.json"

// Load errors. They are stable so callers can branch with errors.Is.
var (
	// ErrUnsupportedEnvelopeVersion marks a safeStorage envelope whose
	// version this package does not implement.
	ErrUnsupportedEnvelopeVersion = errors.New("credentials: unsupported envelope version")
	// ErrInvalidCredentialsFormat marks a document that is neither a valid
	// plaintext credentials object nor a well-formed supported envelope.
	ErrInvalidCredentialsFormat = errors.New("credentials: invalid credentials format")
)

// LocalStateName is Chromium's key database next to credentials.json.
const LocalStateName = "Local State"

// EnvelopeVersion marks a safeStorage-wrapped credentials.json.
const EnvelopeVersion = "safeStorage-v1"

// v10Prefix is the well-known Windows os_crypt AEAD version tag.
const v10Prefix = "v10"

// nonceSize and tagSize are the AES-GCM parameters os_crypt uses.
const (
	nonceSize = 12
	tagSize   = 16
)

// Credentials holds the exact fields the Electron shell writes to
// credentials.json (config.js saveConfig / writeCredentials).
type Credentials struct {
	APIKey      string `json:"apiKey"`
	BaseURL     string `json:"baseUrl"`
	GithubToken string `json:"githubToken"`
}

type envelope struct {
	Version string `json:"version"`
	Payload string `json:"payload"`
}

type localState struct {
	OsCrypt struct {
		EncryptedKey string `json:"encrypted_key"`
	} `json:"os_crypt"`
}

// Load reads credentials.json from dir. A missing file yields the zero
// Credentials and no error. A safeStorage envelope is decrypted with the
// DPAPI-protected key from Local State; a plaintext file is read as-is.
//
// A document that carries envelope markers but is not a well-formed,
// supported envelope is rejected with ErrInvalidCredentialsFormat or
// ErrUnsupportedEnvelopeVersion; it is never reinterpreted as plaintext.
// Loading never writes and never returns partial credentials with an error.
func Load(dir string) (Credentials, error) {
	return LoadInRoot(dir, nil)
}

// LoadInRoot reads credentials.json bound strictly inside root when non-nil.
func LoadInRoot(dir string, root *os.Root) (Credentials, error) {
	dir, root, err := resolveCredentialsRoot(dir, root)
	if err != nil {
		return Credentials{}, err
	}
	var creds Credentials
	err = withDirLockInRoot(dir, root, false, func() error {
		var loadErr error
		_, creds, loadErr = loadRawUnlockedInRoot(dir, root)
		return loadErr
	})
	if err != nil {
		return Credentials{}, err
	}
	return creds, nil
}

func loadRawUnlocked(dir string) (map[string]json.RawMessage, Credentials, error) {
	return loadRawUnlockedInRoot(dir, nil)
}

func loadRawUnlockedInRoot(dir string, root *os.Root) (map[string]json.RawMessage, Credentials, error) {
	path := filepath.Join(dir, FileName)
	data, _, err := readBytesAndBaselineInRoot(root, dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, Credentials{}, nil
	}
	if err != nil {
		return nil, Credentials{}, err
	}
	raw, creds, _, err := decodeDocumentBytesInRoot(dir, root, path, data)
	return raw, creds, err
}

func decodeDocumentBytesInRoot(dir string, root *os.Root, path string, data []byte) (map[string]json.RawMessage, Credentials, bool, error) {
	kind, err := classifyDocument(data)
	if err != nil {
		return nil, Credentials{}, false, fmt.Errorf("credentials: %s: %w", path, err)
	}
	if kind == docEnvelope {
		return decryptEnvelopeRawInRoot(dir, root, data)
	}
	raw, creds, err := decodeCredentialsRaw(data)
	if err != nil {
		return nil, Credentials{}, false, fmt.Errorf("credentials: %s: %w", path, err)
	}
	return raw, creds, false, nil
}

// documentKind is how a credentials.json document must be decoded.
type documentKind int

const (
	docPlaintext documentKind = iota
	docEnvelope
)

// classifyDocument decides how a credentials.json document should be decoded.
// It inspects structure only, so it never needs the Local State key and its
// result does not depend on DPAPI availability.
func classifyDocument(data []byte) (documentKind, error) {
	var doc json.RawMessage
	if err := json.Unmarshal(data, &doc); err != nil {
		return docPlaintext, ErrInvalidCredentialsFormat
	}
	trimmed := bytes.TrimSpace(doc)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return docPlaintext, ErrInvalidCredentialsFormat
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &raw); err != nil {
		return docPlaintext, ErrInvalidCredentialsFormat
	}
	versionRaw, hasVersion := raw["version"]
	payloadRaw, hasPayload := raw["payload"]
	if !hasVersion && !hasPayload {
		return docPlaintext, nil
	}
	// Envelope markers are present: the document must be a well-formed
	// supported envelope, even if ordinary credential fields also appear.
	var version string
	if !hasVersion || json.Unmarshal(versionRaw, &version) != nil || version == "" {
		return docPlaintext, fmt.Errorf("%w: version", ErrInvalidCredentialsFormat)
	}
	if version != EnvelopeVersion && version != KeychainEnvelopeVersion {
		return docPlaintext, ErrUnsupportedEnvelopeVersion
	}
	var payload string
	if !hasPayload || json.Unmarshal(payloadRaw, &payload) != nil || payload == "" {
		return docPlaintext, fmt.Errorf("%w: payload", ErrInvalidCredentialsFormat)
	}
	if _, err := base64.StdEncoding.DecodeString(payload); err != nil {
		return docPlaintext, fmt.Errorf("%w: payload is not base64", ErrInvalidCredentialsFormat)
	}
	return docEnvelope, nil
}

func decodeCredentialsRaw(data []byte) (map[string]json.RawMessage, Credentials, error) {
	var doc json.RawMessage
	if err := json.Unmarshal(data, &doc); err != nil {
		return nil, Credentials{}, ErrInvalidCredentialsFormat
	}
	trimmed := bytes.TrimSpace(doc)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return nil, Credentials{}, ErrInvalidCredentialsFormat
	}
	var creds Credentials
	if err := json.Unmarshal(trimmed, &creds); err != nil {
		return nil, Credentials{}, ErrInvalidCredentialsFormat
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &raw); err != nil {
		return nil, Credentials{}, ErrInvalidCredentialsFormat
	}
	if raw == nil {
		raw = map[string]json.RawMessage{}
	}
	return raw, creds, nil
}

var modeledCredentialKeys = [3]string{
	"apiKey",
	"baseUrl",
	"githubToken",
}

func cloneRawMap(src map[string]json.RawMessage) map[string]json.RawMessage {
	out := make(map[string]json.RawMessage, len(src))
	for k, v := range src {
		out[k] = bytes.Clone(v)
	}
	return out
}

func mergeCredentialsIntoRaw(base map[string]json.RawMessage, creds Credentials) (map[string]json.RawMessage, error) {
	credsJSON, err := json.Marshal(creds)
	defer clear(credsJSON)
	if err != nil {
		return nil, err
	}
	var credsMap map[string]json.RawMessage
	if err := json.Unmarshal(credsJSON, &credsMap); err != nil {
		return nil, err
	}
	merged := cloneRawMap(base)
	for _, k := range modeledCredentialKeys {
		if v, ok := credsMap[k]; ok {
			merged[k] = bytes.Clone(v)
		}
	}
	return merged, nil
}

// Save writes an encrypted envelope using the platform storage key. Windows
// retains safeStorage-v1; macOS writes the same shared envelope with its Keychain format. The write is atomic (temp file +
// Sync + Close + retry rename in the same directory) and preserves unmodeled fields.
// This entry is for private stores; shared desktop callers use SaveSharedProfile.
func Save(dir string, creds Credentials) error {
	return saveProfileInRoot(dir, nil, creds, false)
}

// SaveInRoot writes an encrypted envelope strictly inside root when non-nil.
func SaveInRoot(dir string, root *os.Root, creds Credentials) error {
	return saveProfileInRoot(dir, root, creds, false)
}

// SaveSharedProfile writes the file shared with Electron only while the caller
// owns the platform's common profile lease. Reading does not need that lease.
func SaveSharedProfile(dir string, creds Credentials) error {
	return saveProfileInRoot(dir, nil, creds, true)
}

// SaveSharedProfileInRoot writes the shared desktop credentials file strictly inside root.
func SaveSharedProfileInRoot(dir string, root *os.Root, creds Credentials) error {
	return saveProfileInRoot(dir, root, creds, true)
}

func saveProfileInRoot(dir string, root *os.Root, creds Credentials, shared bool) error {
	dir, root, err := resolveCredentialsRoot(dir, root)
	if err != nil {
		return err
	}
	return withProfileDirLockInRoot(dir, root, true, shared, func() error {
		existingRaw, create, _, err := readExistingRawForSaveInRoot(dir, root)
		if err != nil {
			return err
		}
		defer clearRawMap(existingRaw)
		merged, err := mergeCredentialsIntoRaw(existingRaw, creds)
		if err != nil {
			return err
		}
		defer clearRawMap(merged)
		return sealAndWriteRawInRoot(dir, root, merged, create, nil, nil)
	})
}

func clearRawMap(m map[string]json.RawMessage) {
	for k, v := range m {
		clear(v)
		delete(m, k)
	}
}

func readExistingRawForSaveInRoot(dir string, root *os.Root) (map[string]json.RawMessage, bool, fileBaseline, error) {
	path := filepath.Join(dir, FileName)
	data, baseline, err := readBytesAndBaselineInRoot(root, dir)
	if errors.Is(err, fs.ErrNotExist) {
		return map[string]json.RawMessage{}, true, fileBaseline{}, nil
	}
	if err != nil {
		return nil, false, fileBaseline{}, err
	}
	kind, err := classifyDocument(data)
	if err != nil {
		return nil, false, fileBaseline{}, fmt.Errorf("credentials: %s: %w", path, err)
	}
	create := true
	if kind == docEnvelope {
		var env envelope
		if err := json.Unmarshal(data, &env); err != nil {
			return nil, false, fileBaseline{}, fmt.Errorf("credentials: %s: %w", path, ErrInvalidCredentialsFormat)
		}
		if env.Version == EnvelopeVersion || env.Version == credentialOS.version && credentialOS.seal == nil && credentialOS.sealInRoot == nil {
			create = false
		}
	}
	raw, _, usedLegacy, err := decodeDocumentBytesInRoot(dir, root, path, data)
	if err != nil {
		return nil, false, fileBaseline{}, err
	}
	if usedLegacy {
		create = true
	}
	return raw, create, baseline, nil
}

func sealAndWriteRawInRoot(
	dir string,
	root *os.Root,
	raw map[string]json.RawMessage,
	create bool,
	rename func(string, string) error,
	renameInRoot func(*os.Root, string) error,
) error {
	plaintext, err := json.Marshal(raw)
	defer clear(plaintext)
	if err != nil {
		return err
	}
	version := credentialOS.version
	var payload []byte
	switch {
	case root != nil && credentialOS.sealInRoot != nil:
		version, payload, err = credentialOS.sealInRoot(dir, root, plaintext, create)
	case credentialOS.seal != nil:
		version, payload, err = credentialOS.seal(dir, plaintext, create)
	default:
		var key []byte
		if root != nil && credentialOS.keyInRoot != nil {
			key, err = credentialOS.keyInRoot(dir, root, create)
		} else {
			key, err = credentialOS.key(dir, create)
		}
		defer clear(key)
		if err == nil {
			payload, err = seal(key, plaintext)
		}
	}
	if err != nil {
		return err
	}
	data, err := json.MarshalIndent(envelope{Version: version, Payload: base64.StdEncoding.EncodeToString(payload)}, "", "  ")
	if err != nil {
		return err
	}
	if credentialOS.sealInRoot != nil || credentialOS.seal != nil {
		if err := preserveMigratedEnvelopeInRoot(dir, root, version); err != nil {
			return err
		}
	}
	if root != nil {
		if err := writeAtomicInRoot(root, FileName, data, renameInRoot); err != nil {
			return err
		}
	} else {
		if err := writeAtomic(filepath.Join(dir, FileName), data, rename); err != nil {
			return err
		}
	}
	InvalidateStorageStatusCache(dir)
	return nil
}

// preserveMigratedEnvelope keeps the earlier encrypted bytes once, beside the
// shared file. A previous migration backup is never replaced with newer data.
func preserveMigratedEnvelopeInRoot(dir string, root *os.Root, targetVersion string) error {
	backupName := FileName + ".mygo-keychain-backup"
	var (
		data []byte
		err  error
	)
	if root != nil {
		var f *os.File
		f, err = rootio.OpenVerifiedExclusiveRegularLeaf(root, FileName, os.O_RDONLY, 0)
		if err == nil {
			data, err = io.ReadAll(f)
			_ = f.Close()
		}
	} else {
		data, err = os.ReadFile(filepath.Join(dir, FileName))
	}
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var env envelope
	if json.Unmarshal(data, &env) != nil || env.Version != KeychainEnvelopeVersion || env.Version == targetVersion {
		return nil
	}
	var (
		backup     *os.File
		backupPath string
		removeTmp  func()
	)
	if root != nil {
		backup, err = root.OpenFile(backupName, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if errors.Is(err, fs.ErrExist) {
			pf, rErr := rootio.OpenVerifiedExclusiveRegularLeaf(root, backupName, os.O_RDONLY, 0)
			if rErr != nil {
				return rErr
			}
			previous, readErr := io.ReadAll(pf)
			_ = pf.Close()
			if readErr != nil {
				return readErr
			}
			if bytes.Equal(previous, data) {
				return nil
			}
			backup, backupPath, err = rootio.CreateTemp(root, FileName+".mygo-keychain-backup-", "", 0o600)
		} else {
			backupPath = backupName
		}
		removeTmp = func() { _ = root.Remove(backupPath) }
	} else {
		backupPath = filepath.Join(dir, backupName)
		backup, err = os.OpenFile(backupPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if errors.Is(err, fs.ErrExist) {
			previous, readErr := os.ReadFile(backupPath)
			if readErr != nil {
				return readErr
			}
			if bytes.Equal(previous, data) {
				return nil
			}
			backup, err = os.CreateTemp(dir, FileName+".mygo-keychain-backup-*")
		}
		removeTmp = func() {
			if backup != nil {
				_ = os.Remove(backup.Name())
			}
		}
	}
	if err != nil {
		return err
	}
	complete := false
	defer func() {
		if !complete && removeTmp != nil {
			removeTmp()
		}
	}()
	if _, err = backup.Write(data); err == nil {
		err = backup.Sync()
	}
	closeErr := backup.Close()
	if err != nil {
		return err
	}
	complete = closeErr == nil
	return closeErr
}

func decryptEnvelopeRawInRoot(dir string, root *os.Root, data []byte) (map[string]json.RawMessage, Credentials, bool, error) {
	path := filepath.Join(dir, FileName)
	var env envelope
	if err := json.Unmarshal(data, &env); err != nil {
		return nil, Credentials{}, false, fmt.Errorf("credentials: %s: %w", path, ErrInvalidCredentialsFormat)
	}
	blob, err := base64.StdEncoding.DecodeString(env.Payload)
	if err != nil {
		return nil, Credentials{}, false, fmt.Errorf("credentials: %s: %w", path, ErrInvalidCredentialsFormat)
	}
	var (
		key, plaintext        []byte
		usedLegacy, decrypted bool
	)
	if env.Version == credentialOS.version {
		if root != nil && credentialOS.keyInRoot != nil {
			key, err = credentialOS.keyInRoot(dir, root, false)
		} else if credentialOS.key != nil {
			key, err = credentialOS.key(dir, false)
		} else {
			plaintext, usedLegacy, err = decryptSafeStorageInRoot(dir, root, blob)
			decrypted = true
		}
	} else if env.Version == EnvelopeVersion {
		plaintext, usedLegacy, err = decryptSafeStorageInRoot(dir, root, blob)
		decrypted = true
	} else {
		return nil, Credentials{}, false, ErrUnsupportedEnvelopeVersion
	}
	defer clear(key)
	if err != nil {
		return nil, Credentials{}, false, err
	}
	if !decrypted {
		plaintext, err = open(key, blob)
	}
	if err != nil {
		return nil, Credentials{}, false, err
	}
	defer clear(plaintext)
	raw, creds, err := decodeCredentialsRaw(plaintext)
	if err != nil {
		return nil, Credentials{}, false, fmt.Errorf("credentials: %s: decrypted envelope: %w", path, err)
	}
	return raw, creds, usedLegacy, nil
}

// loadLocalStateKey reads Local State next to credentials.json and returns
// the DPAPI-unprotected os_crypt AES-256 key.
func loadLocalStateKey(dir string) ([]byte, error) {
	return loadOrCreateLocalStateKeyInRoot(dir, nil, false)
}

func loadLocalStateKeyInRoot(dir string, root *os.Root) ([]byte, error) {
	return loadOrCreateLocalStateKeyInRoot(dir, root, false)
}

func loadOrCreateLocalStateKey(dir string, create bool) ([]byte, error) {
	return loadOrCreateLocalStateKeyInRoot(dir, nil, create)
}

func loadOrCreateLocalStateKeyInRoot(dir string, root *os.Root, create bool) ([]byte, error) {
	path := filepath.Join(dir, LocalStateName)
	var (
		data []byte
		err  error
	)
	if root != nil {
		var f *os.File
		f, err = rootio.OpenVerifiedExclusiveRegularLeaf(root, LocalStateName, os.O_RDONLY, 0)
		if err == nil {
			data, err = io.ReadAll(f)
			_ = f.Close()
		}
	} else {
		data, err = os.ReadFile(path)
	}
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) && create {
			return createLocalStateKeyInRoot(path, root)
		}
		return nil, fmt.Errorf("credentials: %s: %w", path, err)
	}
	var state localState
	if err := json.Unmarshal(data, &state); err != nil {
		return nil, fmt.Errorf("credentials: %s: %w", path, err)
	}
	if state.OsCrypt.EncryptedKey == "" {
		return nil, fmt.Errorf("credentials: %s: os_crypt.encrypted_key missing", path)
	}
	blob, err := base64.StdEncoding.DecodeString(state.OsCrypt.EncryptedKey)
	if err != nil {
		return nil, fmt.Errorf("credentials: %s: encrypted_key is not base64: %w", path, err)
	}
	const dpapiMarker = "DPAPI"
	if len(blob) <= len(dpapiMarker) || string(blob[:len(dpapiMarker)]) != dpapiMarker {
		return nil, fmt.Errorf("credentials: %s: encrypted_key lacks the DPAPI marker", path)
	}
	key, err := dpapiUnprotect(blob[len(dpapiMarker):])
	if err != nil {
		return nil, fmt.Errorf("credentials: %s: %w", path, err)
	}
	return key, nil
}

func createLocalStateKeyInRoot(path string, root *os.Root) ([]byte, error) {
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		clear(key)
		return nil, err
	}
	protected, err := dpapiProtect(key)
	if err != nil {
		clear(key)
		return nil, err
	}
	blob := append([]byte("DPAPI"), protected...)
	state := map[string]any{
		"os_crypt": map[string]any{
			"encrypted_key": base64.StdEncoding.EncodeToString(blob),
		},
	}
	data, err := json.MarshalIndent(state, "", "  ")
	if err != nil {
		clear(key)
		return nil, err
	}
	if root != nil {
		err = writeAtomicInRoot(root, LocalStateName, append(data, '\n'), nil)
	} else {
		err = writeAtomic(path, append(data, '\n'), nil)
	}
	if err != nil {
		clear(key)
		return nil, err
	}
	return key, nil
}

// seal encrypts with the os_crypt Windows scheme: "v10" + 12-byte nonce +
// AES-256-GCM ciphertext (tag appended).
func seal(key, plaintext []byte) ([]byte, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, fmt.Errorf("credentials: %w", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("credentials: %w", err)
	}
	nonce := make([]byte, nonceSize)
	if _, err := rand.Read(nonce); err != nil {
		return nil, fmt.Errorf("credentials: nonce: %w", err)
	}
	out := make([]byte, 0, len(v10Prefix)+nonceSize+len(plaintext)+tagSize)
	out = append(out, v10Prefix...)
	out = append(out, nonce...)
	return gcm.Seal(out, nonce, plaintext, nil), nil
}

// open decrypts the os_crypt scheme produced by seal, with clear errors for
// short, mistagged or tampered payloads.
func open(key, blob []byte) ([]byte, error) {
	prefix := len(v10Prefix)
	if len(blob) < prefix+nonceSize+tagSize {
		return nil, errors.New("credentials: envelope payload is too short for v10 + nonce + tag")
	}
	if string(blob[:prefix]) != v10Prefix {
		return nil, fmt.Errorf("credentials: envelope payload lacks the %q prefix", v10Prefix)
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, fmt.Errorf("credentials: %w", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("credentials: %w", err)
	}
	plaintext, err := gcm.Open(nil, blob[prefix:prefix+nonceSize], blob[prefix+nonceSize:], nil)
	if err != nil {
		return nil, fmt.Errorf("credentials: envelope payload failed AES-GCM authentication: %w", err)
	}
	return plaintext, nil
}

func writeTempFileAndRetryPublish(tmp *os.File, data []byte, removeTmp func(), publish func() error) error {
	defer removeTmp()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	var errRename error
	for attempt := 0; attempt < 8; attempt++ {
		errRename = publish()
		if errRename == nil {
			return nil
		}
		if errors.Is(errRename, ErrConflict) {
			return errRename
		}
		time.Sleep(jitteredDuration(time.Duration(attempt+1) * 5 * time.Millisecond))
	}
	return errRename
}

func writeAtomic(path string, data []byte, rename func(oldpath, newpath string) error) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".credentials-*.json")
	if err != nil {
		return err
	}
	if rename == nil {
		rename = os.Rename
	}
	return writeTempFileAndRetryPublish(tmp, data, func() { _ = os.Remove(tmp.Name()) }, func() error {
		return rename(tmp.Name(), path)
	})
}

func writeAtomicInRoot(root *os.Root, name string, data []byte, renameInRoot func(*os.Root, string) error) error {
	if root == nil {
		return errors.New("credentials: root handle is required")
	}
	leaf, err := rootio.ValidateSingleName(name)
	if err != nil {
		return err
	}
	tmp, tmpName, err := rootio.CreateTemp(root, ".credentials-", ".json", 0o600)
	if err != nil {
		return err
	}
	if renameInRoot == nil {
		renameInRoot = func(r *os.Root, src string) error {
			return r.Rename(src, leaf)
		}
	}
	return writeTempFileAndRetryPublish(tmp, data, func() { _ = root.Remove(tmpName) }, func() error {
		return renameInRoot(root, tmpName)
	})
}

// SaveIfAbsent writes creds only when the destination has no credentials file
// at all, reporting whether this call created it. The existence decision and
// the publish both happen inside the profile directory lock, and the publish
// itself never replaces an existing file: a concurrent creator always keeps
// its own bytes. First-run import uses this so the "never overwrite" contract
// is a fact of the write path rather than a caller precheck.
func SaveIfAbsent(dir string, creds Credentials) (bool, error) {
	return SaveIfAbsentInRoot(dir, nil, creds)
}

// SaveIfAbsentInRoot performs SaveIfAbsent bound strictly inside root when non-nil.
func SaveIfAbsentInRoot(dir string, root *os.Root, creds Credentials) (bool, error) {
	dir, root, err := resolveCredentialsRoot(dir, root)
	if err != nil {
		return false, err
	}
	created := false
	err = withProfileDirLockInRoot(dir, root, true, false, func() error {
		if root != nil {
			if _, err := root.Lstat(FileName); err == nil {
				return nil
			} else if !errors.Is(err, fs.ErrNotExist) {
				return err
			}
		} else {
			path := filepath.Join(dir, FileName)
			if _, err := os.Lstat(path); err == nil {
				return nil
			} else if !errors.Is(err, fs.ErrNotExist) {
				return err
			}
		}
		merged, err := mergeCredentialsIntoRaw(map[string]json.RawMessage{}, creds)
		if err != nil {
			return err
		}
		defer clearRawMap(merged)
		if err := sealAndWriteRawInRoot(dir, root, merged, true, linkCreateOnly, linkCreateOnlyInRoot); err != nil {
			if errors.Is(err, errCreateOnlyExists) {
				return nil
			}
			return err
		}
		created = true
		return nil
	})
	return created, err
}

// errCreateOnlyExists marks a create-only publish that lost to a concurrent
// creator. It is internal because callers only care whether they created.
var errCreateOnlyExists = errors.New("credentials: destination appeared during create-only publish")

// linkCreateOnly is a writeAtomic rename primitive that never replaces an
// existing file: the hard link fails when newpath exists, and the temporary
// file is unlinked by writeAtomic's deferred remove, leaving only the
// destination name. Hard links always resolve inside one directory, so the
// same-volume requirement is met by construction. On a filesystem without
// hard-link support the link fails while no destination exists; falling back
// to os.Rename keeps the best atomicity that filesystem offers rather than
// failing the write outright.
func linkCreateOnly(oldpath, newpath string) error {
	if err := os.Link(oldpath, newpath); err != nil {
		if _, statErr := os.Lstat(newpath); statErr == nil {
			return errCreateOnlyExists
		}
		if renameErr := os.Rename(oldpath, newpath); renameErr == nil {
			return nil
		}
		return err
	}
	return nil
}

func linkCreateOnlyInRoot(root *os.Root, tmpName string) error {
	if err := root.Link(tmpName, FileName); err != nil {
		if _, statErr := root.Lstat(FileName); statErr == nil {
			return errCreateOnlyExists
		}
		if renameErr := root.Rename(tmpName, FileName); renameErr == nil {
			return nil
		}
		return err
	}
	return nil
}
