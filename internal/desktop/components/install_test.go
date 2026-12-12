package components

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"whaleisle/internal/desktop/update"
)

func setupSignedBridgeTestTrust(t *testing.T) func([]byte) []byte {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(update.SetCatalogPublicKeysForTest(base64.StdEncoding.EncodeToString(pub)))
	t.Cleanup(update.SetAuthenticodeProbeForTest(func(context.Context, string) (update.SignatureInfo, error) {
		return update.SignatureInfo{Status: update.SignatureValid, Publisher: "CN=WhaleIsle Inc"}, nil
	}))
	return func(body []byte) []byte {
		return []byte(base64.StdEncoding.EncodeToString(ed25519.Sign(priv, body)))
	}
}

func TestBridgeFirstInstallFixture(t *testing.T) {
	sign := setupSignedBridgeTestTrust(t)
	payload := []byte("fixture bytes, never executable")
	digest := fmt.Sprintf("%x", sha256.Sum256(payload))
	var base string
	bad := false
	hits := 0
	manifestBytes := func() []byte {
		hash := digest
		if bad {
			hash = strings.Repeat("0", 64)
		}
		b, err := json.Marshal(bridgeReleaseManifest{ID: "whalebridge", Version: "1.2.3", License: "MIT License", Platforms: map[string]bridgeSpec{"win32-x64": {Asset: bridgeAsset, SHA256: hash, Size: int64(len(payload))}}})
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		switch r.URL.Path {
		case "/releases":
			json.NewEncoder(w).Encode([]bridgeRelease{{Tag: "whalebridge-v1.2.3", Assets: []bridgeReleaseAsset{{Name: bridgeManifest, URL: base + "/manifest"}, {Name: bridgeAsset, URL: base + "/payload", Size: int64(len(payload))}}}})
		case "/manifest":
			_, _ = w.Write(manifestBytes())
		case "/manifest.sig":
			_, _ = w.Write(sign(manifestBytes()))
		case "/payload":
			w.Write(payload)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	base = srv.URL
	dir := t.TempDir()
	root := filepath.Join(dir, "components", "whalebridge")
	bad = true
	if err := installBridge(context.Background(), dir, base+"/releases", srv.Client(), true); err == nil {
		t.Fatal("accepted corrupt checksum")
	}
	if _, err := os.Stat(filepath.Join(root, "installed.json")); !os.IsNotExist(err) {
		t.Fatal("published failed install")
	}
	rows := ListUserData(dir)
	if len(rows) != 1 || rows[0].InstalledVersion != "" {
		t.Fatalf("false installed state: %+v", rows)
	}
	bad = false
	if err := installBridge(context.Background(), dir, base+"/releases", srv.Client(), true); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(filepath.Join(root, "versions", "1.2.3", bridgeAsset))
	if err != nil || string(got) != string(payload) {
		t.Fatalf("binary: %q %v", got, err)
	}
	rows = ListUserData(dir)
	if rows[0].InstalledVersion != "1.2.3" || rows[0].State != "stopped" {
		t.Fatalf("row: %+v", rows[0])
	}
	before := hits
	if err := installBridge(context.Background(), dir, base+"/releases", srv.Client(), true); err == nil {
		t.Fatal("allowed replacement")
	}
	if hits != before {
		t.Fatal("replacement fetched before refusal")
	}
	if _, err := os.Stat(filepath.Join(root, "data", "state.json")); !os.IsNotExist(err) {
		t.Fatal("unexpected runtime execution")
	}
}

func TestBridgeInstallAndUpdateRejectUnsignedOrTamperedArtifacts(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	pin := base64.StdEncoding.EncodeToString(pub)
	validProbe := func(context.Context, string) (update.SignatureInfo, error) {
		return update.SignatureInfo{Status: update.SignatureValid, Publisher: "CN=WhaleIsle Inc"}, nil
	}
	unsignedProbe := func(context.Context, string) (update.SignatureInfo, error) {
		return update.SignatureInfo{Status: update.SignatureNone, Detail: "NotSigned"}, nil
	}

	v1Payload := []byte("signed-whalebridge-v1.0.0")
	v1Digest := fmt.Sprintf("%x", sha256.Sum256(v1Payload))
	v2Payload := []byte("signed-whalebridge-v1.1.0")
	v2Digest := fmt.Sprintf("%x", sha256.Sum256(v2Payload))

	var (
		serveVersion   = "1.0.0"
		servePayload   = v1Payload
		serveDigest    = v1Digest
		sigMode        = "valid" // valid, missing, tampered, tampered-manifest
		sigRequestSeen bool
	)

	buildManifest := func(ver, digest string, size int64) []byte {
		b, err := json.Marshal(bridgeReleaseManifest{
			ID:      "whalebridge",
			Version: ver,
			License: "MIT License",
			Platforms: map[string]bridgeSpec{
				"win32-x64": {Asset: bridgeAsset, SHA256: digest, Size: size},
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		return b
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mBytes := buildManifest(serveVersion, serveDigest, int64(len(servePayload)))
		switch r.URL.Path {
		case "/latest/download/" + bridgeManifest:
			if sigMode == "tampered-manifest" {
				_, _ = w.Write(append(mBytes, ' '))
				return
			}
			_, _ = w.Write(mBytes)
		case "/latest/download/" + bridgeManifestSig:
			sigRequestSeen = true
			if sigMode == "missing" {
				http.NotFound(w, r)
				return
			}
			rawSig := ed25519.Sign(priv, mBytes)
			if sigMode == "tampered" {
				rawSig[0] ^= 0xff
			}
			_, _ = w.Write([]byte(base64.StdEncoding.EncodeToString(rawSig)))
		case "/download/whalebridge-v" + serveVersion + "/" + bridgeAsset:
			_, _ = w.Write(servePayload)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	endpoint := srv.URL + "/latest/download/" + bridgeManifest

	t.Cleanup(update.SetCatalogPublicKeysForTest(pin))
	t.Cleanup(update.SetAuthenticodeProbeForTest(validProbe))
	t.Setenv("WHALEISLE_UPDATE_PUBLISHER", "")

	// 1. Missing .sig (404) must fail closed on installBridge.
	sigMode = "missing"
	dirMissing := t.TempDir()
	if err := installBridge(context.Background(), dirMissing, endpoint, srv.Client(), true); err == nil {
		t.Fatal("installBridge accepted manifest without .sig")
	}
	if _, err := os.Stat(filepath.Join(dirMissing, "components", "whalebridge", "versions", "1.0.0", bridgeAsset)); !os.IsNotExist(err) {
		t.Fatal("installBridge staged binary despite missing .sig")
	}

	// 2. Missing compiled-in Ed25519 keys must fail closed.
	sigMode = "valid"
	restoreEmpty := update.SetCatalogPublicKeysForTest("")
	if err := installBridge(context.Background(), t.TempDir(), endpoint, srv.Client(), true); err == nil {
		t.Fatal("installBridge accepted manifest without compiled-in public keys")
	}
	restoreEmpty()

	// 3. Tampered signature must fail closed.
	sigMode = "tampered"
	if err := installBridge(context.Background(), t.TempDir(), endpoint, srv.Client(), true); err == nil {
		t.Fatal("installBridge accepted tampered .sig")
	}

	// 4. Tampered manifest bytes must fail closed.
	sigMode = "tampered-manifest"
	if err := installBridge(context.Background(), t.TempDir(), endpoint, srv.Client(), true); err == nil {
		t.Fatal("installBridge accepted tampered manifest bytes")
	}

	// 5. Unsigned binary (Authenticode NotSigned) must fail closed and leave no binary on disk.
	sigMode = "valid"
	restoreUnsigned := update.SetAuthenticodeProbeForTest(unsignedProbe)
	dirUnsigned := t.TempDir()
	if err := installBridge(context.Background(), dirUnsigned, endpoint, srv.Client(), true); err == nil {
		t.Fatal("installBridge accepted unsigned binary")
	}
	if _, err := os.Stat(filepath.Join(dirUnsigned, "components", "whalebridge", "versions", "1.0.0", bridgeAsset)); !os.IsNotExist(err) {
		t.Fatal("installBridge left unsigned binary on disk")
	}
	restoreUnsigned()

	// 6. Publisher mismatch must fail closed.
	t.Setenv("WHALEISLE_UPDATE_PUBLISHER", "CN=Other Publisher")
	if err := installBridge(context.Background(), t.TempDir(), endpoint, srv.Client(), true); err == nil {
		t.Fatal("installBridge accepted binary with mismatched ExpectedPublisher")
	}
	t.Setenv("WHALEISLE_UPDATE_PUBLISHER", "CN=WhaleIsle Inc")

	// 7. Valid Ed25519 signature + valid Authenticode + matching publisher succeeds.
	userData := t.TempDir()
	sigRequestSeen = false
	if err := installBridge(context.Background(), userData, endpoint, srv.Client(), true); err != nil {
		t.Fatalf("installBridge valid: %v", err)
	}
	if !sigRequestSeen {
		t.Fatal("expected .sig request during installBridge")
	}

	// 8. prepareBridgeUpdate to v1.1.0 must reject missing .sig, tampered .sig, tampered manifest, and unsigned binary.
	serveVersion = "1.1.0"
	servePayload = v2Payload
	serveDigest = v2Digest
	v2Bin := filepath.Join(userData, "components", "whalebridge", "versions", "1.1.0", bridgeAsset)

	for _, mode := range []string{"missing", "tampered", "tampered-manifest"} {
		sigMode = mode
		if _, err := prepareBridgeUpdate(context.Background(), userData, endpoint, srv.Client(), true); err == nil {
			t.Fatalf("prepareBridgeUpdate accepted mode=%s", mode)
		}
		if _, err := os.Stat(v2Bin); !os.IsNotExist(err) {
			t.Fatalf("prepareBridgeUpdate wrote binary for mode=%s", mode)
		}
	}

	sigMode = "valid"
	restoreUnsigned2 := update.SetAuthenticodeProbeForTest(unsignedProbe)
	if _, err := prepareBridgeUpdate(context.Background(), userData, endpoint, srv.Client(), true); err == nil {
		t.Fatal("prepareBridgeUpdate accepted unsigned binary")
	}
	if _, err := os.Stat(v2Bin); !os.IsNotExist(err) {
		t.Fatal("prepareBridgeUpdate left unsigned binary on disk")
	}
	restoreUnsigned2()

	// 9. prepareBridgeUpdate with valid signatures succeeds.
	change, err := prepareBridgeUpdate(context.Background(), userData, endpoint, srv.Client(), true)
	if err != nil {
		t.Fatalf("prepareBridgeUpdate valid: %v", err)
	}
	if change.Version() != "1.1.0" {
		t.Fatalf("change.Version() = %q, want 1.1.0", change.Version())
	}
	if got, err := os.ReadFile(v2Bin); err != nil || string(got) != string(v2Payload) {
		t.Fatalf("staged v1.1.0 binary: %q err=%v", got, err)
	}
}
