package update

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"runtime/debug"
	"slices"
	"strings"
	"time"
)

// Compiled-in trust roots, standard-base64 Ed25519 public keys separated by
// commas. Rotation ships both old/new keys in a bridging client. Never read
// these keys from the catalog, a URL, user settings, or the environment.
var nativeCatalogPublicKeys string

// Set by the candidate build. This identifies the build across platform signing;
// it is not a trust root and is never consulted when checking an update.
var nativeCatalogCandidateID string

// NativeCatalogTrustProbe is handled before the desktop touches its profile.
const NativeCatalogTrustProbe = "--print-native-catalog-trust"

const maxNativeCatalogBytes = 2 << 20

func nativeCatalogKeys(pins string) ([]ed25519.PublicKey, error) {
	if strings.TrimSpace(pins) == "" {
		return nil, errors.New("no trusted update publisher key in this build; use a publisher-verified installer")
	}
	var keys []ed25519.PublicKey
	for _, value := range strings.Split(pins, ",") {
		key, err := base64.StdEncoding.Strict().DecodeString(strings.TrimSpace(value))
		if err != nil || len(key) != ed25519.PublicKeySize {
			return nil, errors.New("invalid built-in update publisher key")
		}
		keys = append(keys, ed25519.PublicKey(key))
	}
	return keys, nil
}

// WriteNativeCatalogTrustReport reports an offline fingerprint of the exact
// key set the updater uses. It does not read environment, files or use the network.
func WriteNativeCatalogTrustReport(w io.Writer, version string) error {
	keys, err := nativeCatalogKeys(nativeCatalogPublicKeys)
	if err != nil {
		return err
	}
	canonical := make([]string, 0, len(keys))
	for _, key := range keys {
		canonical = append(canonical, base64.StdEncoding.EncodeToString(key))
	}
	slices.Sort(canonical)
	canonical = slices.Compact(canonical)
	sum := sha256.Sum256([]byte("whaleisle-native-catalog-keyring-v1\n" + strings.Join(canonical, "\n") + "\n"))
	report := struct {
		SchemaVersion      int    `json:"schemaVersion"`
		Version            string `json:"version"`
		CatalogTrustSHA256 string `json:"catalogTrustSHA256"`
		CandidateBuildID   string `json:"candidateBuildID"`
		SourceCommit       string `json:"sourceCommit"`
		CleanSource        bool   `json:"cleanSource"`
	}{SchemaVersion: 1, Version: version, CatalogTrustSHA256: fmt.Sprintf("%x", sum), CandidateBuildID: nativeCatalogCandidateID}
	if info, ok := debug.ReadBuildInfo(); ok {
		for _, kv := range info.Settings {
			switch kv.Key {
			case "vcs.revision":
				report.SourceCommit = kv.Value
			case "vcs.modified":
				report.CleanSource = kv.Value == "false"
			}
		}
	}
	return json.NewEncoder(w).Encode(report)
}

func verifyNativeCatalog(body, signature []byte, keys []ed25519.PublicKey) error {
	sig, err := base64.StdEncoding.Strict().DecodeString(strings.TrimSpace(string(signature)))
	if err != nil || len(sig) != ed25519.SignatureSize {
		return errors.New("release catalog has no valid Ed25519 signature")
	}
	for _, key := range keys {
		if len(key) == ed25519.PublicKeySize && ed25519.Verify(key, body, sig) {
			return nil
		}
	}
	return errors.New("release catalog signature does not match any trusted publisher")
}

func readCatalogAsset(ctx context.Context, client *http.Client, address, accept string, limit int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", accept)
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, &CatalogHTTPError{StatusCode: resp.StatusCode}
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("release catalog asset exceeds %d bytes", limit)
	}
	return data, nil
}

func fetchSignedNativeCatalog(ctx context.Context, client *http.Client, address, pins string) ([]byte, error) {
	keys, err := nativeCatalogKeys(pins)
	if err != nil {
		return nil, err
	}
	u, err := nativeHTTPS(address)
	if err != nil {
		return nil, err
	}
	body, err := readCatalogAsset(ctx, client, address, "application/json", maxNativeCatalogBytes)
	if err != nil {
		return nil, err
	}
	u.Path += ".sig"
	if u.RawPath != "" {
		u.RawPath += ".sig"
	}
	signature, err := readCatalogAsset(ctx, client, u.String(), "application/octet-stream, text/plain", 1024)
	if err != nil {
		return nil, fmt.Errorf("release catalog signature unavailable: %w", err)
	}
	if err := verifyNativeCatalog(body, signature, keys); err != nil {
		return nil, err
	}
	return body, nil
}

// VerifySignedCatalogBytes verifies body against a base64-encoded Ed25519
// signature using the compiled-in publisher trust roots. It fails closed when
// no trusted public keys are compiled into the build.
func VerifySignedCatalogBytes(body, signature []byte) error {
	keys, err := nativeCatalogKeys(nativeCatalogPublicKeys)
	if err != nil {
		return err
	}
	return verifyNativeCatalog(body, signature, keys)
}

// SignatureURL derives the detached .sig URL for a signed JSON metadata URL.
// It validates the URL scheme and rejects embedded credentials.
func SignatureURL(address string) (string, error) {
	u, err := validateDownloadURL(address)
	if err != nil {
		return "", err
	}
	u.Fragment = ""
	u.Path += ".sig"
	if u.RawPath != "" {
		u.RawPath += ".sig"
	}
	return u.String(), nil
}

// FetchSignedJSON fetches a JSON document and its detached .sig file, verifies
// the raw bytes against the compiled-in Ed25519 publisher trust roots, and
// returns the verified bytes. Missing keys, missing .sig, or invalid signatures
// fail closed.
func FetchSignedJSON(ctx context.Context, client *http.Client, address string) ([]byte, error) {
	keys, err := nativeCatalogKeys(nativeCatalogPublicKeys)
	if err != nil {
		return nil, err
	}
	sigURL, err := SignatureURL(address)
	if err != nil {
		return nil, err
	}
	if client == nil {
		client = hardenDownloadClient(ctx, nil, 30*time.Second)
	}
	body, err := readCatalogAsset(ctx, client, address, "application/json", maxNativeCatalogBytes)
	if err != nil {
		return nil, err
	}
	signature, err := readCatalogAsset(ctx, client, sigURL, "application/octet-stream, text/plain", 1024)
	if err != nil {
		return nil, fmt.Errorf("release catalog signature unavailable: %w", err)
	}
	if err := verifyNativeCatalog(body, signature, keys); err != nil {
		return nil, err
	}
	return body, nil
}

// SetCatalogPublicKeysForTest overrides the compiled-in Ed25519 catalog public
// keys for unit tests in other packages and returns a restore function.
func SetCatalogPublicKeysForTest(pins string) func() {
	prev := nativeCatalogPublicKeys
	nativeCatalogPublicKeys = pins
	return func() {
		nativeCatalogPublicKeys = prev
	}
}
