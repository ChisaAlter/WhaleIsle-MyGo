package components

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"whaleisle/internal/desktop/update"
)

func TestWriteJSONAtomicPreservesExistingFileOnRenameFailure(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "installed.json")
	orig := WhaleBridgeInstalled{Version: "1.0.0"}
	if err := writeJSONAtomic(path, orig); err != nil {
		t.Fatalf("initial writeJSONAtomic: %v", err)
	}

	// Destination turned into a non-empty directory so os.Rename cannot replace it.
	dirTarget := filepath.Join(dir, "locked-dir")
	if err := os.MkdirAll(filepath.Join(dirTarget, "child"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := writeJSONAtomic(dirTarget, orig); err == nil {
		t.Fatal("expected writeJSONAtomic onto directory to fail")
	}
	leftover, err := filepath.Glob(filepath.Join(dir, ".*.tmp"))
	if err != nil || len(leftover) != 0 {
		t.Fatalf("expected temp files cleaned up, got %v err=%v", leftover, err)
	}
}

func TestAcquireOperationLockDeadAndLivePIDs(t *testing.T) {
	root := t.TempDir()
	svc := NewWhaleBridgeService(ServiceOptions{Root: root, DshHome: filepath.Join(t.TempDir(), "dsh")})

	lockPath := filepath.Join(root, "operation.lock")
	deadLock := operationLockPayload{
		PID:       99999999,
		Token:     "dead-token",
		CreatedAt: time.Now().Add(-time.Minute).UTC().Format(time.RFC3339Nano),
	}
	rawDead, _ := json.Marshal(deadLock)
	if err := os.WriteFile(lockPath, rawDead, 0o600); err != nil {
		t.Fatal(err)
	}

	release, err := svc.acquireOperationLock()
	if err != nil {
		t.Fatalf("expected stale dead-PID lock to be reclaimed, got %v", err)
	}
	if _, err := svc.acquireOperationLock(); err == nil || !strings.Contains(err.Error(), "busy") {
		t.Fatalf("expected live same-process lock to block second acquire, got %v", err)
	}
	release()
	if _, err := os.Stat(lockPath); !os.IsNotExist(err) {
		t.Fatalf("expected release to remove lock file, err=%v", err)
	}
}

func TestWhaleBridgeRollbackVerifiesManifestAndChecksum(t *testing.T) {
	root := t.TempDir()
	dsh := filepath.Join(t.TempDir(), "dsh")
	svc := NewWhaleBridgeService(ServiceOptions{
		Root:         root,
		DshHome:      dsh,
		StartRuntime: func(context.Context, string, string) error { return nil },
		StopRuntime:  func(context.Context, string) error { return nil },
		Disconnect:   func(context.Context, string, string) error { return nil },
	})

	prevPayload := []byte("valid-whalebridge-1.0.0")
	prevSum := sha256.Sum256(prevPayload)
	prevDir := filepath.Join(root, "versions", "1.0.0")
	if err := os.MkdirAll(prevDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(prevDir, whaleBridgeAsset), prevPayload, 0o700); err != nil {
		t.Fatal(err)
	}
	manifest := WhaleBridgeManifest{
		ID:      whaleBridgeID,
		Version: "1.0.0",
		License: "MIT License",
		Platforms: map[string]PlatformSpec{
			"win32-x64": {
				Asset:  whaleBridgeAsset,
				Size:   int64(len(prevPayload)),
				SHA256: hex.EncodeToString(prevSum[:]),
			},
		},
	}
	if err := writeJSONAtomic(filepath.Join(prevDir, whaleBridgeManifest), manifest); err != nil {
		t.Fatal(err)
	}
	if err := writeJSONAtomic(filepath.Join(root, "installed.json"), WhaleBridgeInstalled{
		Version:  "1.1.0",
		Previous: "1.0.0",
	}); err != nil {
		t.Fatal(err)
	}

	// Corrupt previous binary and verify rollback refuses to switch.
	if err := os.WriteFile(filepath.Join(prevDir, whaleBridgeAsset), []byte("tampered-binary-1.0.0"), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Rollback(context.Background(), nil); err == nil {
		t.Fatal("expected Rollback to reject corrupted previous payload")
	}
	rec, err := svc.Installed()
	if err != nil || rec == nil || rec.Version != "1.1.0" {
		t.Fatalf("expected installed version unchanged at 1.1.0, got %+v err=%v", rec, err)
	}

	// Restore valid binary and verify Rollback succeeds.
	if err := os.WriteFile(filepath.Join(prevDir, whaleBridgeAsset), prevPayload, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Rollback(context.Background(), nil); err != nil {
		t.Fatalf("expected verified Rollback to succeed, got %v", err)
	}
	rec, err = svc.Installed()
	if err != nil || rec == nil || rec.Version != "1.0.0" {
		t.Fatalf("expected version rolled back to 1.0.0, got %+v err=%v", rec, err)
	}
}

func TestWhaleBridgeUninstallTempDirAndComponentDataRoot(t *testing.T) {
	root := t.TempDir()
	dataFile := filepath.Join(root, "data", "config.json")
	if err := os.MkdirAll(filepath.Dir(dataFile), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dataFile, []byte(`{"keep":true}`), 0o600); err != nil {
		t.Fatal(err)
	}
	vDir := filepath.Join(root, "versions", "1.0.0")
	if err := os.MkdirAll(vDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(vDir, whaleBridgeAsset), []byte("bin"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := writeJSONAtomic(filepath.Join(root, "installed.json"), WhaleBridgeInstalled{Version: "1.0.0"}); err != nil {
		t.Fatal(err)
	}

	var seenDisconnectRoot string
	svc := NewWhaleBridgeService(ServiceOptions{
		Root:    root,
		DshHome: filepath.Join(t.TempDir(), "dsh"),
		Disconnect: func(_ context.Context, stagedRoot, version string) error {
			seenDisconnectRoot = stagedRoot
			if version != "1.0.0" {
				t.Fatalf("unexpected version %q", version)
			}
			return nil
		},
	})
	if _, err := svc.Uninstall(context.Background(), false, nil); err != nil {
		t.Fatalf("Uninstall failed: %v", err)
	}
	if got := disconnectComponentRoot(seenDisconnectRoot); got != root {
		t.Fatalf("disconnectComponentRoot(%q) = %q, want %q", seenDisconnectRoot, got, root)
	}
	if _, err := os.Stat(dataFile); err != nil {
		t.Fatalf("expected component data retained on removeData=false: %v", err)
	}
	leftover, err := filepath.Glob(filepath.Join(root, ".uninstall-*"))
	if err != nil || len(leftover) != 0 {
		t.Fatalf("expected .uninstall-* cleaned up, got %v err=%v", leftover, err)
	}
}

func TestSanitizeComponentEnv(t *testing.T) {
	base := []string{
		"PATH=/usr/bin",
		"DSH_DESKTOP_INSTALL_SECRET=top-secret",
		"NODE_OPTIONS=--require=/evil.js",
		"NODE_EXTRA_CA_CERTS=/bad.pem",
		"ELECTRON_RUN_AS_NODE=1",
		"MAGPIE_WEB_KEY=abc",
		"MAGPIE_WEB_RUNKEY=def",
		"WHALEISLE_CONTROL_TOKEN=tok1",
		"DSH_AUTH_TOKEN=tok2",
		"MY_CUSTOM_CONTROL_TOKEN=tok3",
		"SAFE_VAR=keep-me",
		"UNDECLARED_PROVIDER_KEY=example",
	}
	got := sanitizeComponentEnv(base, "LAUNCHER_COMPONENT_ID=whalebridge", "SAFE_VAR=overridden")
	joined := "\n" + strings.Join(got, "\n") + "\n"
	for _, forbidden := range []string{
		"UNDECLARED_PROVIDER_KEY=",
		"DSH_DESKTOP_INSTALL_SECRET=",
		"NODE_OPTIONS=",
		"NODE_EXTRA_CA_CERTS=",
		"ELECTRON_RUN_AS_NODE=",
		"MAGPIE_WEB_KEY=",
		"MAGPIE_WEB_RUNKEY=",
		"WHALEISLE_CONTROL_TOKEN=",
		"DSH_AUTH_TOKEN=",
		"MY_CUSTOM_CONTROL_TOKEN=",
	} {
		if strings.Contains(joined, "\n"+forbidden) {
			t.Fatalf("sensitive env key %q leaked into child env: %v", forbidden, got)
		}
	}
	if !strings.Contains(joined, "\nPATH=/usr/bin\n") ||
		!strings.Contains(joined, "\nLAUNCHER_COMPONENT_ID=whalebridge\n") ||
		!strings.Contains(joined, "\nSAFE_VAR=overridden\n") ||
		strings.Contains(joined, "\nSAFE_VAR=keep-me\n") {
		t.Fatalf("unexpected sanitized env: %v", got)
	}
}

func TestBridgeHardenedHTTPClientRedirects(t *testing.T) {
	httpTarget := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("plain"))
	}))
	defer httpTarget.Close()

	tlsDowngrade := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, httpTarget.URL+"/asset.exe", http.StatusFound)
	}))
	defer tlsDowngrade.Close()

	client := bridgeHardenedHTTPClient(tlsDowngrade.Client(), 5*time.Second)
	if _, err := client.Get(tlsDowngrade.URL + "/asset.exe"); err == nil || !strings.Contains(err.Error(), "downgrade") {
		t.Fatalf("expected redirect downgrade error, got %v", err)
	}
}

func TestHostBundleExtractionLimitsAndJunctionRejection(t *testing.T) {
	buildTarGz := func(entries []struct {
		name     string
		typeflag byte
		body     []byte
		linkname string
	}) string {
		t.Helper()
		archive := filepath.Join(t.TempDir(), "bundle.tar.gz")
		f, err := os.Create(archive)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		gz := gzip.NewWriter(f)
		tw := tar.NewWriter(gz)
		for _, e := range entries {
			hdr := &tar.Header{
				Name:     e.name,
				Typeflag: e.typeflag,
				Mode:     0o644,
				Size:     int64(len(e.body)),
				Linkname: e.linkname,
			}
			if e.typeflag == tar.TypeDir {
				hdr.Mode = 0o755
			}
			if err := tw.WriteHeader(hdr); err != nil {
				t.Fatal(err)
			}
			if len(e.body) > 0 {
				if _, err := tw.Write(e.body); err != nil {
					t.Fatal(err)
				}
			}
		}
		if err := tw.Close(); err != nil {
			t.Fatal(err)
		}
		if err := gz.Close(); err != nil {
			t.Fatal(err)
		}
		return archive
	}

	oversizeArchive := buildTarGz([]struct {
		name     string
		typeflag byte
		body     []byte
		linkname string
	}{
		{name: "runtime", typeflag: tar.TypeDir},
		{name: "runtime/big.bin", typeflag: tar.TypeReg, body: bytes.Repeat([]byte("A"), 2048)},
	})
	if err := extractHostBundleWithLimits(context.Background(), oversizeArchive, t.TempDir(), 64, 1024, 4096); err == nil {
		t.Fatal("expected single-file size limit rejection")
	}

	totalBombArchive := buildTarGz([]struct {
		name     string
		typeflag byte
		body     []byte
		linkname string
	}{
		{name: "runtime", typeflag: tar.TypeDir},
		{name: "runtime/a.bin", typeflag: tar.TypeReg, body: bytes.Repeat([]byte("A"), 600)},
		{name: "runtime/b.bin", typeflag: tar.TypeReg, body: bytes.Repeat([]byte("B"), 600)},
	})
	if err := extractHostBundleWithLimits(context.Background(), totalBombArchive, t.TempDir(), 64, 1024, 1000); err == nil {
		t.Fatal("expected total extracted size limit rejection")
	}

	manyFilesArchive := buildTarGz([]struct {
		name     string
		typeflag byte
		body     []byte
		linkname string
	}{
		{name: "runtime", typeflag: tar.TypeDir},
		{name: "runtime/1.txt", typeflag: tar.TypeReg, body: []byte("1")},
		{name: "runtime/2.txt", typeflag: tar.TypeReg, body: []byte("2")},
	})
	if err := extractHostBundleWithLimits(context.Background(), manyFilesArchive, t.TempDir(), 2, 1024, 4096); err == nil {
		t.Fatal("expected file count limit rejection")
	}

	escapeLinkArchive := buildTarGz([]struct {
		name     string
		typeflag byte
		body     []byte
		linkname string
	}{
		{name: "runtime", typeflag: tar.TypeDir},
		{name: "runtime/bad-link", typeflag: tar.TypeSymlink, linkname: "../../outside"},
	})
	if err := extractHostBundleWithLimits(context.Background(), escapeLinkArchive, t.TempDir(), 64, 1024, 4096); err == nil {
		t.Fatal("expected escaping symlink rejection")
	}

	// Verify Windows NTFS junction detection in validateBridgeRemovalPaths.
	if runtime.GOOS == "windows" {
		base := t.TempDir()
		realDir := filepath.Join(base, "real-versions")
		if err := os.MkdirAll(realDir, 0o755); err != nil {
			t.Fatal(err)
		}
		comp := filepath.Join(base, "components", "whalebridge")
		if err := os.MkdirAll(comp, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(comp, "installed.json"), []byte(`{"version":"1.0.0"}`), 0o600); err != nil {
			t.Fatal(err)
		}
		junction := filepath.Join(comp, "versions")
		if out, err := exec.Command("cmd", "/c", "mklink", "/J", junction, realDir).CombinedOutput(); err == nil {
			if err := validateBridgeRemovalPaths(comp); err == nil {
				t.Fatalf("expected validateBridgeRemovalPaths to reject NTFS junction")
			}
		} else {
			t.Logf("mklink /J unavailable: %v (%s)", err, out)
		}
	}
}

type bridgeRewriteTransport struct {
	target *url.URL
	base   http.RoundTripper
}

func (rt *bridgeRewriteTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	clone := req.Clone(req.Context())
	clone.URL.Scheme = rt.target.Scheme
	clone.URL.Host = rt.target.Host
	clone.Host = rt.target.Host
	return rt.base.RoundTrip(clone)
}

func TestWhaleBridgeServiceSignatureEnforcement(t *testing.T) {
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

	v1Payload := []byte("whalebridge-service-v1.0.0")
	v1Sum := sha256.Sum256(v1Payload)
	v2Payload := []byte("whalebridge-service-v1.1.0")
	v2Sum := sha256.Sum256(v2Payload)

	var (
		serveVersion = "1.0.0"
		servePayload = v1Payload
		serveDigest  = hex.EncodeToString(v1Sum[:])
		sigMode      = "valid"
	)

	buildManifest := func(ver, digest string, size int64) []byte {
		b, err := json.Marshal(WhaleBridgeManifest{
			ID:      whaleBridgeID,
			Version: ver,
			License: "MIT License",
			Platforms: map[string]PlatformSpec{
				"win32-x64": {Asset: whaleBridgeAsset, Size: size, SHA256: digest},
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
		case "/ChisaAlter/WhaleBridge/releases/latest/download/" + whaleBridgeManifest:
			if sigMode == "tampered-manifest" {
				_, _ = w.Write(append(mBytes, '\n'))
				return
			}
			_, _ = w.Write(mBytes)
		case "/ChisaAlter/WhaleBridge/releases/latest/download/" + whaleBridgeManifestSig:
			if sigMode == "missing" {
				http.NotFound(w, r)
				return
			}
			rawSig := ed25519.Sign(priv, mBytes)
			if sigMode == "tampered" {
				rawSig[0] ^= 0x55
			}
			_, _ = w.Write([]byte(base64.StdEncoding.EncodeToString(rawSig)))
		case "/ChisaAlter/WhaleBridge/releases/download/whalebridge-v" + serveVersion + "/" + whaleBridgeAsset:
			_, _ = w.Write(servePayload)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	targetURL, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	client := &http.Client{
		Transport: &bridgeRewriteTransport{target: targetURL, base: srv.Client().Transport},
	}

	t.Cleanup(update.SetCatalogPublicKeysForTest(pin))
	t.Cleanup(update.SetAuthenticodeProbeForTest(validProbe))
	t.Setenv("WHALEISLE_UPDATE_PUBLISHER", "")

	newSvc := func(root string, started *int) *WhaleBridgeService {
		return NewWhaleBridgeService(ServiceOptions{
			Root:       root,
			DshHome:    filepath.Join(t.TempDir(), "dsh"),
			Platform:   "windows",
			Arch:       "amd64",
			HTTPClient: client,
			StartRuntime: func(context.Context, string, string) error {
				*started++
				return nil
			},
			StopRuntime: func(context.Context, string) error { return nil },
			Disconnect:  func(context.Context, string, string) error { return nil },
		})
	}

	// 1. Missing .sig, tampered .sig, tampered manifest must reject Install and never start runtime.
	for _, mode := range []string{"missing", "tampered", "tampered-manifest"} {
		sigMode = mode
		root := t.TempDir()
		started := 0
		svc := newSvc(root, &started)
		if _, err := svc.Install(context.Background(), nil); err == nil {
			t.Fatalf("WhaleBridgeService.Install accepted mode=%s", mode)
		}
		if started != 0 {
			t.Fatalf("StartRuntime called for mode=%s", mode)
		}
		if _, err := os.Stat(filepath.Join(root, "versions", "1.0.0", whaleBridgeAsset)); !os.IsNotExist(err) {
			t.Fatalf("binary staged for mode=%s", mode)
		}
	}

	// 2. Unsigned binary must reject Install and never write versions/1.0.0 or call StartRuntime.
	sigMode = "valid"
	restoreUnsigned := update.SetAuthenticodeProbeForTest(unsignedProbe)
	rootUnsigned := t.TempDir()
	startedUnsigned := 0
	if _, err := newSvc(rootUnsigned, &startedUnsigned).Install(context.Background(), nil); err == nil {
		t.Fatal("WhaleBridgeService.Install accepted unsigned binary")
	}
	if startedUnsigned != 0 {
		t.Fatal("StartRuntime called for unsigned binary")
	}
	if _, err := os.Stat(filepath.Join(rootUnsigned, "versions", "1.0.0", whaleBridgeAsset)); !os.IsNotExist(err) {
		t.Fatal("unsigned binary left in versions directory")
	}
	restoreUnsigned()

	// 3. Valid Ed25519 + valid Authenticode succeeds on Install.
	root := t.TempDir()
	started := 0
	svc := newSvc(root, &started)
	row, err := svc.Install(context.Background(), nil)
	if err != nil {
		t.Fatalf("WhaleBridgeService.Install valid: %v", err)
	}
	if row.InstalledVersion != "1.0.0" || started != 1 {
		t.Fatalf("unexpected install result: row=%+v started=%d", row, started)
	}

	// 4. Update to v1.1.0 must reject missing .sig and unsigned binary.
	serveVersion = "1.1.0"
	servePayload = v2Payload
	serveDigest = hex.EncodeToString(v2Sum[:])
	v2Bin := filepath.Join(root, "versions", "1.1.0", whaleBridgeAsset)

	sigMode = "missing"
	if _, err := svc.Update(context.Background(), nil); err == nil {
		t.Fatal("WhaleBridgeService.Update accepted missing .sig")
	}
	if _, err := os.Stat(v2Bin); !os.IsNotExist(err) {
		t.Fatal("Update staged binary despite missing .sig")
	}

	sigMode = "valid"
	restoreUnsignedUpdate := update.SetAuthenticodeProbeForTest(unsignedProbe)
	if _, err := svc.Update(context.Background(), nil); err == nil {
		t.Fatal("WhaleBridgeService.Update accepted unsigned binary")
	}
	if _, err := os.Stat(v2Bin); !os.IsNotExist(err) {
		t.Fatal("Update left unsigned binary on disk")
	}
	restoreUnsignedUpdate()

	// 5. Update with valid signatures succeeds.
	row, err = svc.Update(context.Background(), nil)
	if err != nil {
		t.Fatalf("WhaleBridgeService.Update valid: %v", err)
	}
	if row.InstalledVersion != "1.1.0" || started != 2 {
		t.Fatalf("unexpected update result: row=%+v started=%d", row, started)
	}
}

func TestWhaleBridgeServiceDevPackageBypassesRemoteSignature(t *testing.T) {
	// Even with no compiled-in Ed25519 keys and an unsigned-binary probe,
	// an explicit local DevPackage development directory remains supported.
	t.Cleanup(update.SetCatalogPublicKeysForTest(""))
	t.Cleanup(update.SetAuthenticodeProbeForTest(func(context.Context, string) (update.SignatureInfo, error) {
		return update.SignatureInfo{Status: update.SignatureNone, Detail: "NotSigned"}, nil
	}))

	devDir := t.TempDir()
	payload := []byte("local-dev-whalebridge")
	sum := sha256.Sum256(payload)
	if err := os.WriteFile(filepath.Join(devDir, whaleBridgeAsset), payload, 0o700); err != nil {
		t.Fatal(err)
	}
	manifest := WhaleBridgeManifest{
		ID:      whaleBridgeID,
		Version: "1.0.0",
		License: "MIT License",
		Platforms: map[string]PlatformSpec{
			"win32-x64": {Asset: whaleBridgeAsset, Size: int64(len(payload)), SHA256: hex.EncodeToString(sum[:])},
		},
	}
	if err := writeJSONAtomic(filepath.Join(devDir, whaleBridgeManifest), manifest); err != nil {
		t.Fatal(err)
	}

	started := 0
	svc := NewWhaleBridgeService(ServiceOptions{
		Root:       t.TempDir(),
		DshHome:    filepath.Join(t.TempDir(), "dsh"),
		DevPackage: devDir,
		Platform:   "windows",
		Arch:       "amd64",
		StartRuntime: func(context.Context, string, string) error {
			started++
			return nil
		},
	})
	row, err := svc.Install(context.Background(), nil)
	if err != nil {
		t.Fatalf("DevPackage Install failed: %v", err)
	}
	if row.InstalledVersion != "1.0.0" || started != 1 {
		t.Fatalf("unexpected DevPackage install result: row=%+v started=%d", row, started)
	}
}

type countingReadCloser struct {
	r    io.Reader
	read int64
}

func (c *countingReadCloser) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.read += int64(n)
	return n, err
}

func (c *countingReadCloser) Close() error { return nil }

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestValidateWhaleBridgeReleaseURLAndCNBRejectsSSRF(t *testing.T) {
	allowed := []string{
		"https://github.com/ChisaAlter/WhaleBridge/releases/latest/download/WhaleBridge-component.json.sig",
		"https://objects.githubusercontent.com/release/WhaleBridge-component.json.sig",
		"https://cnb.cool/ayasealter/WhaleIsle/-/releases/download/whalebridge-v1.0.0/WhaleBridge-component.json.sig",
		"https://assets.cnb.cool/ayasealter/WhaleIsle/WhaleBridge-component.json.sig",
	}
	for _, raw := range allowed {
		if err := validateWhaleBridgeReleaseURL(raw); err != nil {
			t.Fatalf("validateWhaleBridgeReleaseURL(%q) unexpectedly failed: %v", raw, err)
		}
	}

	rejected := []string{
		"",
		"http://cnb.cool/ayasealter/WhaleIsle/WhaleBridge-component.json.sig",
		"http://github.com/ChisaAlter/WhaleBridge/releases/latest/download/WhaleBridge-component.json.sig",
		"https://user:pass@cnb.cool/WhaleBridge-component.json.sig",
		"https://169.254.169.254/latest/meta-data/",
		"https://127.0.0.1/WhaleBridge-component.json.sig",
		"https://evil.example/WhaleBridge-component.json.sig",
		"https://evil-cnb.cool/WhaleBridge-component.json.sig",
		"https://github.com.evil.example/WhaleBridge-component.json.sig",
	}
	for _, raw := range rejected {
		if err := validateWhaleBridgeReleaseURL(raw); err == nil {
			t.Fatalf("validateWhaleBridgeReleaseURL(%q) unexpectedly succeeded", raw)
		}
	}

	// Verify refreshCNB rejects a malicious sigURL before issuing any fetch to it.
	for _, badSigURL := range []string{
		"http://cnb.cool/ayasealter/WhaleIsle/WhaleBridge-component.json.sig",
		"https://169.254.169.254/latest/meta-data/",
		"https://evil.example/WhaleBridge-component.json.sig",
	} {
		fetched := []string{}
		releasesJSON, err := json.Marshal([]whaleRelease{{
			TagName: "whalebridge-v1.0.0",
			Assets: []whaleAsset{
				{Name: whaleBridgeManifest, URL: "https://cnb.cool/ayasealter/WhaleIsle/-/releases/download/whalebridge-v1.0.0/" + whaleBridgeManifest, Size: 128},
				{Name: whaleBridgeManifestSig, URL: badSigURL, Size: 88},
				{Name: whaleBridgeAsset, URL: "https://cnb.cool/ayasealter/WhaleIsle/-/releases/download/whalebridge-v1.0.0/" + whaleBridgeAsset, Size: 1024},
			},
		}})
		if err != nil {
			t.Fatal(err)
		}
		svc := NewWhaleBridgeService(ServiceOptions{
			Root:    t.TempDir(),
			DshHome: filepath.Join(t.TempDir(), "dsh"),
			Route:   "cnb",
			FetchJSON: func(_ context.Context, rawURL string, _ http.Header) ([]byte, error) {
				fetched = append(fetched, rawURL)
				if strings.Contains(rawURL, "/releases?page_size=100") {
					return releasesJSON, nil
				}
				t.Fatalf("unexpected fetch to disallowed/unvalidated URL: %s", rawURL)
				return nil, nil
			},
		})
		if _, err := svc.refreshCNB(context.Background()); err == nil {
			t.Fatalf("refreshCNB accepted disallowed sigURL %q", badSigURL)
		}
		if len(fetched) != 1 {
			t.Fatalf("expected only releases index fetch before rejecting sigURL %q, got %v", badSigURL, fetched)
		}
	}
}

func TestWhaleBridgeFetchManifestCapsSignatureStreamRead(t *testing.T) {
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(update.SetCatalogPublicKeysForTest(base64.StdEncoding.EncodeToString(pub)))

	manifestBytes, err := json.Marshal(WhaleBridgeManifest{
		ID:      whaleBridgeID,
		Version: "1.0.0",
		License: "MIT License",
		Platforms: map[string]PlatformSpec{
			"win32-x64": {Asset: whaleBridgeAsset, Size: 16, SHA256: strings.Repeat("a", 64)},
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	var sigBody *countingReadCloser
	client := &http.Client{
		Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			if strings.HasSuffix(req.URL.Path, whaleBridgeManifestSig) {
				sigBody = &countingReadCloser{r: bytes.NewReader(bytes.Repeat([]byte("A"), 1<<20))}
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     make(http.Header),
					Body:       sigBody,
					Request:    req,
				}, nil
			}
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     make(http.Header),
				Body:       io.NopCloser(bytes.NewReader(manifestBytes)),
				Request:    req,
			}, nil
		}),
	}

	svc := NewWhaleBridgeService(ServiceOptions{
		Root:       t.TempDir(),
		DshHome:    filepath.Join(t.TempDir(), "dsh"),
		HTTPClient: client,
	})
	manifestURL := "https://github.com/ChisaAlter/WhaleBridge/releases/latest/download/" + whaleBridgeManifest
	_, err = svc.fetchManifest(context.Background(), manifestURL, "")
	if err == nil || !strings.Contains(err.Error(), "exceeds 1024 bytes") {
		t.Fatalf("expected signature size limit error, got %v", err)
	}
	if sigBody == nil {
		t.Fatal("signature stream was never requested")
	}
	if sigBody.read > maxWhaleBridgeSignatureBytes+1 {
		t.Fatalf("signature stream read %d bytes, want <= %d", sigBody.read, maxWhaleBridgeSignatureBytes+1)
	}
}
