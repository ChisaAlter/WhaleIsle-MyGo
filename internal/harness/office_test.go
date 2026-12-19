package harness

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"whaleisle/internal/paths"
	"whaleisle/internal/startuptrace"
)

func TestEnsureOfficeOverlaySkipsWithoutPayload(t *testing.T) {
	t.Setenv("DSH_PRIMARY_RUNTIME", "")
	profile := t.TempDir()
	p, err := EnsureOfficeOverlay(PrepareOptions{ProfileDir: profile, DshHome: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	if p != "" {
		t.Fatalf("expected skip, got %s", p)
	}
}

func TestEnsureOfficeOverlayWritesWhenPresent(t *testing.T) {
	o, _ := syntheticOfficePayload(t)
	p, err := EnsureOfficeOverlay(o)
	if err != nil || p == "" {
		t.Fatalf("expected verified Office overlay: path=%q: %v", p, err)
	}
}

// The existing startup fixture exercises the real candidate's data-only stage
// and then the Go Prepare → extraOverlays path in safe recovery. The PE headers
// are deliberately inert; neither verifier launches or installs anything.
func TestPrepareIncludesOfficeOverlayWhenPayloadPresent(t *testing.T) {
	o, _ := syntheticOfficePayload(t)
	o.SkipUserPlugins = true
	for _, name := range []string{"dsh-task-control", "dsh-platform-session", "dsh-usage-panel", "dsh-im"} {
		pkg := name
		if name == "dsh-im" {
			pkg = "@xmanrui/dsh-im"
		}
		officeFixtureFile(t, filepath.Join(o.VendorDir, name, "package.json"), []byte(`{"name":"`+pkg+`"}`))
	}
	patches, err := Prepare(o)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.Join(patches, "\n"), officeOverlayFile) {
		t.Fatalf("safe-recovery patches omit Office: %v", patches)
	}
	officePath := filepath.Join(o.ProfileDir, "desktop-plugins", officeOverlayDir, officeOverlayFile)
	data, err := os.ReadFile(officePath)
	if err != nil {
		t.Fatal(err)
	}
	body := string(data)
	for _, want := range []string{"workspace-dependencies", "skill-office", "dsh-primary-runtime", "pythonEnvironment: workspace-dependencies",
		filepath.ToSlash(filepath.Join(o.officeRuntimeDir, "primary-runtime")),
		filepath.ToSlash(filepath.Join(o.HarnessRoot, "packages", "skill", "skill-office", "assets"))} {
		if !strings.Contains(body, want) {
			t.Fatalf("missing %q in verified Office overlay", want)
		}
	}
	// One supported Host-owned row already exists; configure it rather than
	// duplicating it. Never pass legacy rc.2/unrecognized keys to rc.5.
	if !strings.Contains(body, "\n- id: skill-office\n") || strings.Contains(body, "        node:") || strings.Contains(body, "        cli:") {
		t.Fatal("Office overlay did not use the pinned Host schema")
	}
	// An arbitrary external directory cannot supersede the same verified
	// installed payload, even when it is present, or write a new overlay.
	t.Setenv("DSH_PRIMARY_RUNTIME", t.TempDir())
	if p, err := EnsureOfficeOverlay(o); p != "" || err == nil || !strings.Contains(err.Error(), "arbitrary") {
		t.Fatalf("unexpected external Office override accepted: path=%q: %v", p, err)
	}
	if err := os.Unsetenv("DSH_PRIMARY_RUNTIME"); err != nil {
		t.Fatal(err)
	}
	officeFixtureFile(t, filepath.Join(o.officeRuntimeDir, "primary-runtime", "dependencies", "python", "python.exe"), []byte("changed"))
	if p, err := EnsureOfficeOverlay(o); p != "" || err == nil || !strings.Contains(err.Error(), "build receipt") {
		t.Fatalf("changed payload was not rejected: path=%q: %v", p, err)
	}
	// Rewriting the sibling receipt to match a changed tree must not defeat
	// the independent compiled pin used by the native launcher.
	stamp := filepath.Join(o.officeRuntimeDir, officeReceiptFile)
	var receipt officeReceipt
	if _, err := officeReadSmall(stamp, &receipt); err != nil {
		t.Fatal(err)
	}
	receipt.TreeSHA256, err = officeTreeSHA256(filepath.Join(o.officeRuntimeDir, "primary-runtime"))
	if err != nil {
		t.Fatal(err)
	}
	bytes, err := json.Marshal(receipt)
	if err != nil {
		t.Fatal(err)
	}
	officeFixtureFile(t, stamp, bytes)
	if p, err := EnsureOfficeOverlay(o); p != "" || err == nil || !strings.Contains(err.Error(), "build receipt") {
		t.Fatalf("tampering with the payload and its receipt was accepted: path=%q: %v", p, err)
	}
	if _, err := os.Stat(filepath.Join(o.DshHome, "dsh-runtimes")); !os.IsNotExist(err) {
		t.Fatalf("data-only preflight created or changed a user runtime: %v", err)
	}
}

func syntheticOfficePayload(t *testing.T) (PrepareOptions, string) {
	t.Helper()
	if runtime.GOOS != "windows" || runtime.GOARCH != "amd64" {
		t.Skip("independent Office carrier is supplied only for Windows x64")
	}
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("the existing Windows packager data-only preflight requires developer Node")
	}
	t.Setenv("DSH_PRIMARY_RUNTIME", "")
	if err := os.Unsetenv("DSH_PRIMARY_RUNTIME"); err != nil {
		t.Fatal(err)
	}
	t.Setenv("WHALEISLE_USER_DATA", t.TempDir())
	payload, dir := t.TempDir(), t.TempDir()
	vendor := filepath.Join(dir, "vendor")
	harness := filepath.Join(vendor, "deepseek-harness")
	o := PrepareOptions{
		VendorDir: vendor, ProfileDir: t.TempDir(), DshHome: t.TempDir(), HarnessRoot: harness,
		RemoteSet: true, officeRuntimeDir: dir,
	}

	write := func(base, rel string, content []byte) {
		t.Helper()
		officeFixtureFile(t, filepath.Join(base, filepath.FromSlash(rel)), content)
	}
	manifest := []byte(`{"platform":"win32","arch":"x64","desktopVersion":"1.2.3","payloadDigest":"` +
		strings.Repeat("1", 64) + `","python":"3.12.2","node":"24.10.0","pythonPackages":{"fixture":"1.0.0"}}`)
	write(payload, "runtime.json", manifest)
	write(payload, "dependencies/python/python.exe", officeFixturePE())
	write(payload, "dependencies/python/Lib/site-packages/test-order.txt", []byte("fixture"))
	write(payload, "dependencies/node/bin/node.exe", officeFixturePE())
	write(payload, "dependencies/node/node_modules/README", []byte("fixture"))
	// Include names whose file order differs from a globally sorted Windows
	// listing to catch drift in the hash order between the packager and Go.
	write(payload, "d-folder.txt", []byte("first"))
	write(payload, "d-folder/child.txt", []byte("second"))

	for _, spec := range []struct{ dir, name string }{
		{"packages/skill/tool-workspace-dependencies", "dsh-tool-workspace-dependencies"},
		{"packages/skill/skill-office", "dsh-skill-office"},
		{"packages/document/office-kit", "dsh-office-kit"},
	} {
		write(harness, spec.dir+"/package.json", []byte(`{"name":"@deepseek-ai/`+spec.name+`","version":"0.2.2-rc.5"}`))
		write(harness, spec.dir+"/lib/index.js", []byte("// inert fixture\n"))
	}
	write(harness, "packages/bundle/base/cordis.patch.yml", []byte("- insert:\n    - id: skill-office\n"))
	for _, skill := range []string{"office", "office-docx", "office-pptx", "office-xlsx"} {
		write(harness, "packages/skill/skill-office/assets/"+skill+"/SKILL.md", []byte("# inert fixture\n"))
	}
	const kit = "packages/document/office-kit/node_modules/@deepseek-ai/libreoffice-kit"
	const engine = kit + "/node_modules/@deepseek-ai/libreoffice-kit-win32-x64"
	write(harness, kit+"/package.json", []byte(`{"name":"@deepseek-ai/libreoffice-kit","version":"0.2.3"}`))
	write(harness, engine+"/package.json", []byte(`{"name":"@deepseek-ai/libreoffice-kit-win32-x64","version":"0.2.3"}`))
	write(harness, engine+"/prebuilds.json", []byte(`{"status":"built","platform":"win32-x64","version":"0.2.3","engine":{"kind":"native","executable":"program/fixture.exe","programDirectory":"program"}}`))
	write(harness, engine+"/program/fixture.exe", officeFixturePE())

	pin, err := officeTreeSHA256(payload)
	if err != nil {
		t.Fatal(err)
	}
	script := filepath.Join("..", "..", "scripts", "office-runtime-carrier.mjs")
	wrong := exec.Command(node, script, "stage", payload, strings.Repeat("0", 64), dir)
	if out, err := wrong.CombinedOutput(); err == nil || !strings.Contains(string(out), "independently trusted digest") {
		t.Fatalf("stage accepted an independently mismatching input: %v: %s", err, out)
	}
	o.officeRuntimeDigest = pin
	stage := exec.Command(node, script, "stage", payload, pin, dir)
	if out, err := stage.CombinedOutput(); err != nil {
		t.Fatalf("data-only Office preflight rejected the inert fixture: %v: %s", err, out)
	}
	return o, payload
}

func officeFixtureFile(t *testing.T, target string, content []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target, content, 0o644); err != nil {
		t.Fatal(err)
	}
}

func officeFixturePE() []byte {
	b := make([]byte, 90)
	binary.LittleEndian.PutUint16(b, 0x5a4d)
	binary.LittleEndian.PutUint32(b[60:], 64)
	binary.LittleEndian.PutUint32(b[64:], 0x4550)
	binary.LittleEndian.PutUint16(b[68:], 0x8664)
	binary.LittleEndian.PutUint16(b[88:], 0x20b)
	return b
}

func resetOfficeRuntimeTestCaches() {
	waitOfficeBackgroundAudits()
	verifiedOfficeRuntimeCache.Range(func(k, _ any) bool {
		verifiedOfficeRuntimeCache.Delete(k)
		return true
	})
	officeTreeDiskMu.Lock()
	officeTreeDiskPath = ""
	officeTreeDiskEntries = nil
	officeTreeDiskMu.Unlock()
	officeBgAuditMu.Lock()
	clear(officeBgAuditScheduled)
	officeBgAuditMu.Unlock()
}

// buildSyntheticOfficePayloadCrossPlatform builds a complete inert Office
// carrier fixture that exercises inspectOfficeRuntime and EnsureOfficeOverlay
// on Windows, macOS, and Linux via the private o.officeRuntimeDir seam.
func buildSyntheticOfficePayloadCrossPlatform(t testing.TB, userDataDir string) (PrepareOptions, string) {
	t.Helper()
	t.Setenv("DSH_PRIMARY_RUNTIME", "")
	if err := os.Unsetenv("DSH_PRIMARY_RUNTIME"); err != nil {
		t.Fatal(err)
	}
	t.Setenv(envOfficeVerifyStrict, "")
	if err := os.Unsetenv(envOfficeVerifyStrict); err != nil {
		t.Fatal(err)
	}
	if userDataDir != "" {
		t.Setenv(paths.EnvUserData, userDataDir)
	} else {
		t.Setenv(paths.EnvUserData, "")
	}
	dir := t.TempDir()
	payload := filepath.Join(dir, "primary-runtime")
	vendor := filepath.Join(dir, "vendor")
	harness := filepath.Join(vendor, "deepseek-harness")
	o := PrepareOptions{
		VendorDir:        vendor,
		ProfileDir:       t.TempDir(),
		DshHome:          t.TempDir(),
		HarnessRoot:      harness,
		RemoteSet:        true,
		officeRuntimeDir: dir,
	}

	write := func(base, rel string, content []byte) {
		t.Helper()
		target := filepath.Join(base, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(target, content, 0o644); err != nil {
			t.Fatal(err)
		}
	}

	manifest := []byte(`{"platform":"win32","arch":"x64","desktopVersion":"1.2.3","payloadDigest":"` +
		strings.Repeat("1", 64) + `","python":"3.12.2","node":"24.10.0","pythonPackages":{"fixture":"1.0.0"}}`)
	write(payload, "runtime.json", manifest)
	write(payload, "dependencies/python/python.exe", officeFixturePE())
	write(payload, "dependencies/python/Lib/site-packages/test-order.txt", []byte("fixture"))
	write(payload, "dependencies/node/bin/node.exe", officeFixturePE())
	write(payload, "dependencies/node/node_modules/README", []byte("fixture"))
	write(payload, "d-folder.txt", []byte("first"))
	write(payload, "d-folder/child.txt", []byte("second"))

	for _, spec := range []struct{ dir, name string }{
		{"packages/skill/tool-workspace-dependencies", "dsh-tool-workspace-dependencies"},
		{"packages/skill/skill-office", "dsh-skill-office"},
		{"packages/document/office-kit", "dsh-office-kit"},
	} {
		write(harness, spec.dir+"/package.json", []byte(`{"name":"@deepseek-ai/`+spec.name+`","version":"0.2.2-rc.5"}`))
		write(harness, spec.dir+"/lib/index.js", []byte("// inert fixture\n"))
	}
	write(harness, "packages/bundle/base/cordis.patch.yml", []byte("- insert:\n    - id: skill-office\n"))
	for _, skill := range []string{"office", "office-docx", "office-pptx", "office-xlsx"} {
		write(harness, "packages/skill/skill-office/assets/"+skill+"/SKILL.md", []byte("# inert fixture\n"))
	}
	const kit = "packages/document/office-kit/node_modules/@deepseek-ai/libreoffice-kit"
	const engine = kit + "/node_modules/@deepseek-ai/libreoffice-kit-win32-x64"
	write(harness, kit+"/package.json", []byte(`{"name":"@deepseek-ai/libreoffice-kit","version":"0.2.3"}`))
	write(harness, engine+"/package.json", []byte(`{"name":"@deepseek-ai/libreoffice-kit-win32-x64","version":"0.2.3"}`))
	write(harness, engine+"/prebuilds.json", []byte(`{"status":"built","platform":"win32-x64","version":"0.2.3","engine":{"kind":"native","executable":"program/fixture.exe","programDirectory":"program"}}`))
	write(harness, engine+"/program/fixture.exe", officeFixturePE())

	pin, err := officeTreeSHA256(payload)
	if err != nil {
		t.Fatal(err)
	}
	manifestSum := sha256.Sum256(manifest)
	receiptBytes, err := json.Marshal(officeReceipt{
		SchemaVersion:         1,
		Platform:              "win32",
		Arch:                  "x64",
		TreeSHA256:            pin,
		RuntimeManifestSHA256: hex.EncodeToString(manifestSum[:]),
		KitVersion:            "0.2.3",
	})
	if err != nil {
		t.Fatal(err)
	}
	write(dir, officeReceiptFile, receiptBytes)
	o.officeRuntimeDigest = pin
	return o, payload
}

// officeTreeSHA256SerialRef preserves the original single-threaded reference
// algorithm for equivalence testing and benchmark comparison.
func officeTreeSHA256SerialRef(source string) (string, error) {
	link, err := os.Lstat(source)
	if err != nil || !link.IsDir() || link.Mode()&os.ModeSymlink != 0 {
		return "", errors.New("Office primary-runtime must be a plain directory")
	}
	r, err := os.OpenRoot(source)
	if err != nil {
		return "", err
	}
	defer r.Close()
	h := sha256.New()
	_, _ = io.WriteString(h, officeHashDomain)
	seen := make(map[string]bool)
	err = fs.WalkDir(r.FS(), ".", func(name string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if name == "." {
			return nil
		}
		lower := strings.ToLower(name)
		if strings.ContainsAny(name, ":\\\x00\r\n") || seen[lower] || len(seen) >= officeTreeMaxEntries ||
			!filepath.IsLocal(filepath.FromSlash(name)) || entry.Type()&os.ModeSymlink != 0 {
			return errors.New("unsafe or ambiguous path in Office primary-runtime")
		}
		seen[lower] = true
		if entry.IsDir() {
			return nil
		}
		info, err := entry.Info()
		if err != nil || !info.Mode().IsRegular() {
			return errors.New("non-regular file in Office primary-runtime")
		}
		file, err := r.Open(name)
		if err != nil {
			return err
		}
		defer file.Close()
		if actual, err := file.Stat(); err != nil || !os.SameFile(info, actual) || actual.Size() != info.Size() {
			return errors.New("Office payload changed during verification")
		}
		_, _ = fmt.Fprintf(h, "%s\x00%d\x00", name, info.Size())
		n, err := io.Copy(h, file)
		if err != nil || n != info.Size() {
			return errors.New("Office payload changed during hashing")
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func TestOfficeRuntimeCacheL1L2AndInvalidation(t *testing.T) {
	resetOfficeRuntimeTestCaches()
	t.Cleanup(resetOfficeRuntimeTestCaches)

	userData := t.TempDir()
	o, payload := buildSyntheticOfficePayloadCrossPlatform(t, userData)

	var hashCalls atomic.Int32
	cb := func(string) { hashCalls.Add(1) }
	onOfficeTreeHashCall.Store(&cb)
	t.Cleanup(func() { onOfficeTreeHashCall.Store(nil) })

	// 1. Cold miss: hashes full tree and populates L1 + L2 caches.
	p, err := EnsureOfficeOverlay(o)
	if err != nil || p == "" {
		t.Fatalf("cold EnsureOfficeOverlay failed: path=%q err=%v", p, err)
	}
	if got := hashCalls.Load(); got != 1 {
		t.Fatalf("cold miss hashCalls = %d, want 1", got)
	}
	cacheFile := filepath.Join(userData, "cache", "office-runtime-tree-v1.json")
	if _, err := os.Stat(cacheFile); err != nil {
		t.Fatalf("expected persisted office tree cache at %s: %v", cacheFile, err)
	}

	// 2. Second call: hits L1 in-process cache (0 full hashes).
	p, err = EnsureOfficeOverlay(o)
	if err != nil || p == "" {
		t.Fatalf("L1 EnsureOfficeOverlay failed: path=%q err=%v", p, err)
	}
	if got := hashCalls.Load(); got != 1 {
		t.Fatalf("L1 hit triggered full hash: hashCalls = %d, want 1", got)
	}

	// 3. Clear L1 & in-memory disk map to simulate fresh cold process -> L2 disk hit (0 full hashes).
	resetOfficeRuntimeTestCaches()
	p, err = EnsureOfficeOverlay(o)
	if err != nil || p == "" {
		t.Fatalf("L2 EnsureOfficeOverlay failed: path=%q err=%v", p, err)
	}
	if got := hashCalls.Load(); got != 1 {
		t.Fatalf("L2 disk hit triggered full hash: hashCalls = %d, want 1", got)
	}

	// 4. Touching an anchor file's mtime synchronously invalidates cache and triggers full re-hash (still succeeds since content matches).
	pythonExe := filepath.Join(payload, "dependencies", "python", "python.exe")
	future := time.Now().Add(2 * time.Minute)
	if err := os.Chtimes(pythonExe, future, future); err != nil {
		t.Fatal(err)
	}
	p, err = EnsureOfficeOverlay(o)
	if err != nil || p == "" {
		t.Fatalf("EnsureOfficeOverlay after mtime change failed: path=%q err=%v", p, err)
	}
	if got := hashCalls.Load(); got != 2 {
		t.Fatalf("mtime change did not invalidate cache: hashCalls = %d, want 2", got)
	}

	// 5. Adding an unexpected file invalidates cache and rejects mounting.
	extraFile := filepath.Join(payload, "unexpected.txt")
	officeFixtureFile(t, extraFile, []byte("rogue"))
	if p, err := EnsureOfficeOverlay(o); p != "" || err == nil || !strings.Contains(err.Error(), "build receipt") {
		t.Fatalf("added file was not rejected: path=%q err=%v", p, err)
	}
	if err := os.Remove(extraFile); err != nil {
		t.Fatal(err)
	}

	// 6. Mutating file content invalidates cache and rejects mounting.
	officeFixtureFile(t, filepath.Join(payload, "dependencies", "python", "python.exe"), []byte("changed"))
	if p, err := EnsureOfficeOverlay(o); p != "" || err == nil || !strings.Contains(err.Error(), "build receipt") {
		t.Fatalf("changed payload was not rejected: path=%q err=%v", p, err)
	}

	// 7. Rewriting office-payload.json to match tampered tree still fails against compiled trustedTree pin.
	stamp := filepath.Join(o.officeRuntimeDir, officeReceiptFile)
	var receipt officeReceipt
	if _, err := officeReadSmall(stamp, &receipt); err != nil {
		t.Fatal(err)
	}
	receipt.TreeSHA256, err = officeTreeSHA256(payload)
	if err != nil {
		t.Fatal(err)
	}
	rawReceipt, err := json.Marshal(receipt)
	if err != nil {
		t.Fatal(err)
	}
	officeFixtureFile(t, stamp, rawReceipt)
	if p, err := EnsureOfficeOverlay(o); p != "" || err == nil || !strings.Contains(err.Error(), "build receipt") {
		t.Fatalf("tampered payload + forged receipt was accepted: path=%q err=%v", p, err)
	}

	// 8. Preflight never creates dsh-runtimes.
	if _, err := os.Stat(filepath.Join(o.DshHome, "dsh-runtimes")); !os.IsNotExist(err) {
		t.Fatalf("data-only preflight created or changed dsh-runtimes: %v", err)
	}
}

func TestOfficeRuntimeAnchorInvalidationSync(t *testing.T) {
	cases := []struct {
		name      string
		withPnpm  bool
		mutate    func(t *testing.T, o PrepareOptions, payload string)
		wantInErr string
	}{
		{
			name: "runtime.json modified",
			mutate: func(t *testing.T, _ PrepareOptions, payload string) {
				officeFixtureFile(t, filepath.Join(payload, "runtime.json"), []byte(`{"platform":"win32","arch":"x64","tampered":true}`))
			},
			wantInErr: "build receipt",
		},
		{
			name: "office-payload.json modified",
			mutate: func(t *testing.T, o PrepareOptions, _ string) {
				officeFixtureFile(t, filepath.Join(o.officeRuntimeDir, officeReceiptFile), []byte(`{"schemaVersion":1,"platform":"win32","arch":"x64","treeSHA256":"`+strings.Repeat("a", 64)+`"}`))
			},
			wantInErr: "build receipt",
		},
		{
			name: "node.exe modified",
			mutate: func(t *testing.T, _ PrepareOptions, payload string) {
				officeFixtureFile(t, filepath.Join(payload, "dependencies", "node", "bin", "node.exe"), []byte("tampered-node"))
			},
			wantInErr: "build receipt",
		},
		{
			name: "python.exe modified",
			mutate: func(t *testing.T, _ PrepareOptions, payload string) {
				officeFixtureFile(t, filepath.Join(payload, "dependencies", "python", "python.exe"), []byte("tampered-python"))
			},
			wantInErr: "build receipt",
		},
		{
			name:     "declared pnpm.mjs modified",
			withPnpm: true,
			mutate: func(t *testing.T, _ PrepareOptions, payload string) {
				officeFixtureFile(t, filepath.Join(payload, "dependencies", "pnpm", "bin", "pnpm.mjs"), []byte("// tampered pnpm\n"))
			},
			wantInErr: "build receipt",
		},
		{
			name: "root file added",
			mutate: func(t *testing.T, _ PrepareOptions, payload string) {
				officeFixtureFile(t, filepath.Join(payload, "rogue-root.txt"), []byte("rogue"))
			},
			wantInErr: "build receipt",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			resetOfficeRuntimeTestCaches()
			t.Cleanup(resetOfficeRuntimeTestCaches)

			o, payload := buildSyntheticOfficePayloadCrossPlatform(t, t.TempDir())
			if tc.withPnpm {
				manifest := []byte(`{"platform":"win32","arch":"x64","desktopVersion":"1.2.3","payloadDigest":"` +
					strings.Repeat("1", 64) + `","python":"3.12.2","node":"24.10.0","pnpm":"10.12.1","pythonPackages":{"fixture":"1.0.0"}}`)
				officeFixtureFile(t, filepath.Join(payload, "runtime.json"), manifest)
				officeFixtureFile(t, filepath.Join(payload, "dependencies", "pnpm", "bin", "pnpm.mjs"), []byte("// inert pnpm\n"))
				pin, err := officeTreeSHA256(payload)
				if err != nil {
					t.Fatal(err)
				}
				manifestSum := sha256.Sum256(manifest)
				receiptBytes, err := json.Marshal(officeReceipt{
					SchemaVersion:         1,
					Platform:              "win32",
					Arch:                  "x64",
					TreeSHA256:            pin,
					RuntimeManifestSHA256: hex.EncodeToString(manifestSum[:]),
					KitVersion:            "0.2.3",
				})
				if err != nil {
					t.Fatal(err)
				}
				officeFixtureFile(t, filepath.Join(o.officeRuntimeDir, officeReceiptFile), receiptBytes)
				o.officeRuntimeDigest = pin
			}

			if p, err := EnsureOfficeOverlay(o); err != nil || p == "" {
				t.Fatalf("warm EnsureOfficeOverlay failed: path=%q err=%v", p, err)
			}
			// Mutate anchor while L1 + L2 are warm; must synchronously fail.
			tc.mutate(t, o, payload)
			if p, err := EnsureOfficeOverlay(o); p != "" || err == nil || !strings.Contains(err.Error(), tc.wantInErr) {
				t.Fatalf("expected synchronous rejection containing %q, got path=%q err=%v", tc.wantInErr, p, err)
			}
		})
	}
}

func TestOfficeRuntimeBackgroundAuditInvalidatesDeepDrift(t *testing.T) {
	resetOfficeRuntimeTestCaches()
	t.Cleanup(resetOfficeRuntimeTestCaches)

	userData := t.TempDir()
	o, payload := buildSyntheticOfficePayloadCrossPlatform(t, userData)

	var hashCalls atomic.Int32
	cb := func(string) { hashCalls.Add(1) }
	onOfficeTreeHashCall.Store(&cb)
	t.Cleanup(func() { onOfficeTreeHashCall.Store(nil) })

	// 1. Cold miss populates L1 + L2.
	if p, err := EnsureOfficeOverlay(o); err != nil || p == "" {
		t.Fatalf("cold EnsureOfficeOverlay failed: path=%q err=%v", p, err)
	}
	if got := hashCalls.Load(); got != 1 {
		t.Fatalf("cold hashCalls = %d, want 1", got)
	}

	// 2. Simulate fresh process and tamper with a deep subdirectory file.
	resetOfficeRuntimeTestCaches()
	deepFile := filepath.Join(payload, "dependencies", "python", "Lib", "site-packages", "test-order.txt")
	officeFixtureFile(t, deepFile, []byte("deep-tampered-bytes"))

	// L2 O(1) fast path returns immediately without synchronous full-tree hash.
	if p, err := EnsureOfficeOverlay(o); err != nil || p == "" {
		t.Fatalf("L2 fast-path EnsureOfficeOverlay failed: path=%q err=%v", p, err)
	}
	if got := hashCalls.Load(); got != 1 {
		t.Fatalf("L2 fast path unexpectedly ran full hash: hashCalls = %d, want 1", got)
	}

	// Wait for background full-tree audit to detect drift and clear L1 + L2.
	waitOfficeBackgroundAudits()

	// Next call must synchronously re-verify and reject the tampered payload.
	if p, err := EnsureOfficeOverlay(o); p != "" || err == nil || !strings.Contains(err.Error(), "build receipt") {
		t.Fatalf("expected post-audit rejection, got path=%q err=%v", p, err)
	}
	if got := hashCalls.Load(); got != 2 {
		t.Fatalf("post-audit call did not run full hash: hashCalls = %d, want 2", got)
	}

	// 3. Restore original content (new mtime), re-warm, then verify mtime-only deep drift also invalidates via background audit.
	officeFixtureFile(t, deepFile, []byte("fixture"))
	if p, err := EnsureOfficeOverlay(o); err != nil || p == "" {
		t.Fatalf("re-warm EnsureOfficeOverlay failed: path=%q err=%v", p, err)
	}
	if got := hashCalls.Load(); got != 3 {
		t.Fatalf("re-warm hashCalls = %d, want 3", got)
	}

	resetOfficeRuntimeTestCaches()
	future := time.Now().Add(2 * time.Minute)
	if err := os.Chtimes(deepFile, future, future); err != nil {
		t.Fatal(err)
	}
	if p, err := EnsureOfficeOverlay(o); err != nil || p == "" {
		t.Fatalf("L2 hit before mtime drift audit failed: path=%q err=%v", p, err)
	}
	waitOfficeBackgroundAudits()
	if p, err := EnsureOfficeOverlay(o); err != nil || p == "" {
		t.Fatalf("post-audit mtime re-hash failed: path=%q err=%v", p, err)
	}
	if got := hashCalls.Load(); got != 4 {
		t.Fatalf("expected post-audit re-hash after deep mtime drift: hashCalls = %d, want 4", got)
	}
}

func TestOfficeRuntimeLegacyV1DiskCacheRebuilds(t *testing.T) {
	resetOfficeRuntimeTestCaches()
	t.Cleanup(resetOfficeRuntimeTestCaches)

	userData := t.TempDir()
	o, payload := buildSyntheticOfficePayloadCrossPlatform(t, userData)

	var hashCalls atomic.Int32
	cb := func(string) { hashCalls.Add(1) }
	onOfficeTreeHashCall.Store(&cb)
	t.Cleanup(func() { onOfficeTreeHashCall.Store(nil) })

	// Write a legacy v1 cache file (missing schemaVersion and anchors).
	cacheFile := filepath.Join(userData, "cache", "office-runtime-tree-v1.json")
	legacyKey := officeTreeDiskKey(payload, o.officeRuntimeDigest)
	legacyPayload := map[string]map[string]any{
		legacyKey: {
			"trustedTree":    o.officeRuntimeDigest,
			"payloadPath":    filepath.Clean(payload),
			"receiptSHA256":  strings.Repeat("b", 64),
			"treeMetaDigest": strings.Repeat("c", 64),
			"entryCount":     7,
			"totalBytes":     1234,
		},
	}
	rawLegacy, err := json.Marshal(legacyPayload)
	if err != nil {
		t.Fatal(err)
	}
	officeFixtureFile(t, cacheFile, rawLegacy)

	// Legacy entry must be treated as miss and smoothly rebuilt to schema v2.
	if p, err := EnsureOfficeOverlay(o); err != nil || p == "" {
		t.Fatalf("EnsureOfficeOverlay with legacy v1 cache failed: path=%q err=%v", p, err)
	}
	if got := hashCalls.Load(); got != 1 {
		t.Fatalf("legacy v1 cache should miss and hash once: hashCalls = %d, want 1", got)
	}

	rebuiltRaw, err := os.ReadFile(cacheFile)
	if err != nil {
		t.Fatal(err)
	}
	var rebuilt map[string]persistedOfficeTreeEntry
	if err := json.Unmarshal(rebuiltRaw, &rebuilt); err != nil {
		t.Fatal(err)
	}
	entry, ok := rebuilt[legacyKey]
	if !ok || entry.SchemaVersion != officeTreeDiskCacheSchemaVersion || entry.Anchors.ReceiptSHA256 == "" {
		t.Fatalf("expected rebuilt v2 cache entry, got ok=%v entry=%+v", ok, entry)
	}

	// Next cold process should hit the rebuilt v2 disk cache with 0 full hashes.
	resetOfficeRuntimeTestCaches()
	if p, err := EnsureOfficeOverlay(o); err != nil || p == "" {
		t.Fatalf("rebuilt v2 L2 hit failed: path=%q err=%v", p, err)
	}
	if got := hashCalls.Load(); got != 1 {
		t.Fatalf("rebuilt v2 L2 hit triggered full hash: hashCalls = %d, want 1", got)
	}
}

func TestOfficeRuntimeStrictModeBypassesCache(t *testing.T) {
	resetOfficeRuntimeTestCaches()
	t.Cleanup(resetOfficeRuntimeTestCaches)

	o, _ := buildSyntheticOfficePayloadCrossPlatform(t, t.TempDir())

	var hashCalls atomic.Int32
	cb := func(string) { hashCalls.Add(1) }
	onOfficeTreeHashCall.Store(&cb)
	t.Cleanup(func() { onOfficeTreeHashCall.Store(nil) })

	if _, err := EnsureOfficeOverlay(o); err != nil {
		t.Fatal(err)
	}
	if hashCalls.Load() != 1 {
		t.Fatalf("initial hashCalls = %d, want 1", hashCalls.Load())
	}

	t.Setenv(envOfficeVerifyStrict, "1")
	if _, err := EnsureOfficeOverlay(o); err != nil {
		t.Fatal(err)
	}
	if _, err := EnsureOfficeOverlay(o); err != nil {
		t.Fatal(err)
	}
	if got := hashCalls.Load(); got != 3 {
		t.Fatalf("strict mode hashCalls = %d, want 3", got)
	}
}

func TestOfficeRuntimeDiskCacheRespectsUserDataIsolation(t *testing.T) {
	resetOfficeRuntimeTestCaches()
	t.Cleanup(resetOfficeRuntimeTestCaches)

	// Without WHALEISLE_USER_DATA in a test binary, disk cache must degrade to disabled.
	o, _ := buildSyntheticOfficePayloadCrossPlatform(t, "")
	if ud, cp := officeTreeDiskCacheFile(); ud != "" || cp != "" {
		t.Fatalf("expected disabled disk cache when WHALEISLE_USER_DATA is unset, got ud=%q cp=%q", ud, cp)
	}
	if _, err := EnsureOfficeOverlay(o); err != nil {
		t.Fatal(err)
	}

	// With WHALEISLE_USER_DATA pointing to a non-existent directory, preflight must not create it.
	missingUserData := filepath.Join(t.TempDir(), "not-created-yet")
	resetOfficeRuntimeTestCaches()
	o2, _ := buildSyntheticOfficePayloadCrossPlatform(t, missingUserData)
	if _, err := EnsureOfficeOverlay(o2); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(missingUserData); !os.IsNotExist(err) {
		t.Fatalf("preflight created non-existent UserDataDir %q: err=%v", missingUserData, err)
	}
}

func TestOfficeTreeSHA256Equivalence(t *testing.T) {
	root := t.TempDir()
	write := func(rel string, data []byte) {
		t.Helper()
		officeFixtureFile(t, filepath.Join(root, filepath.FromSlash(rel)), data)
	}
	write("empty.txt", nil)
	write("d-folder.txt", []byte("first"))
	write("d-folder/child.txt", []byte("second"))
	write("a-dir/sub/nested.txt", []byte("nested-data"))
	write("a-dir.txt", []byte("sibling-data"))
	write("upper/FileName.txt", []byte("case-check"))

	// Multi-chunk large file (> officeHashChunkSize = 512 KiB).
	large := make([]byte, 2*1024*1024+12345)
	for i := range large {
		large[i] = byte((i*31 + 17) & 0xff)
	}
	write("bin/large-payload.bin", large)

	// Several medium files around the small-file boundary.
	for i := range 20 {
		sz := (i + 1) * 8 * 1024
		buf := make([]byte, sz)
		for j := range buf {
			buf[j] = byte((i + j) & 0xff)
		}
		write(fmt.Sprintf("chunks/f-%02d.dat", i), buf)
	}

	got, err := officeTreeSHA256(root)
	if err != nil {
		t.Fatalf("officeTreeSHA256 failed: %v", err)
	}
	want, err := officeTreeSHA256SerialRef(root)
	if err != nil {
		t.Fatalf("officeTreeSHA256SerialRef failed: %v", err)
	}
	if got != want {
		t.Fatalf("concurrent officeTreeSHA256 = %s, want serial ref %s", got, want)
	}

	// Also cross-check against scripts/office-runtime-carrier.mjs when Node is available.
	if node, err := exec.LookPath("node"); err == nil {
		script, err := filepath.Abs(filepath.Join("..", "..", "scripts", "office-runtime-carrier.mjs"))
		if err != nil {
			t.Fatal(err)
		}
		js := fmt.Sprintf("import {officeTreeSHA256} from %q; console.log(officeTreeSHA256(%q));", "file://"+filepath.ToSlash(script), root)
		cmd := exec.Command(node, "--input-type=module", "-e", js)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("node officeTreeSHA256 failed: %v\n%s", err, out)
		}
		nodeSum := strings.TrimSpace(string(out))
		if got != nodeSum {
			t.Fatalf("officeTreeSHA256 = %s, want node carrier %s", got, nodeSum)
		}
	}
}

func TestOfficeRuntimeStartupTraceSpans(t *testing.T) {
	if os.Getenv("FAKE_OFFICE_TRACE_SUBPROC") == "1" {
		resetOfficeRuntimeTestCaches()
		userData := os.Getenv("FAKE_OFFICE_USER_DATA")
		o, _ := buildSyntheticOfficePayloadCrossPlatform(t, userData)
		// 1. miss
		if _, err := EnsureOfficeOverlay(o); err != nil {
			t.Fatalf("miss call failed: %v", err)
		}
		// 2. memory
		if _, err := EnsureOfficeOverlay(o); err != nil {
			t.Fatalf("memory call failed: %v", err)
		}
		// 3. disk
		resetOfficeRuntimeTestCaches()
		if _, err := EnsureOfficeOverlay(o); err != nil {
			t.Fatalf("disk call failed: %v", err)
		}
		waitOfficeBackgroundAudits()
		startuptrace.Finish("done")
		return
	}

	tracePath := filepath.Join(t.TempDir(), "office-trace.json")
	userData := t.TempDir()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(exe, "-test.run=^TestOfficeRuntimeStartupTraceSpans$")
	cmd.Env = append(os.Environ(),
		"FAKE_OFFICE_TRACE_SUBPROC=1",
		"FAKE_OFFICE_USER_DATA="+userData,
		startuptrace.EnvPath+"="+tracePath,
	)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("trace subprocess failed: %v\n%s", err, out)
	}

	raw, err := os.ReadFile(tracePath)
	if err != nil {
		t.Fatal(err)
	}
	var rep startuptrace.Report
	if err := json.Unmarshal(raw, &rep); err != nil {
		t.Fatal(err)
	}

	var officeDetails []string
	var statCount, hashCount, hostCount, anchorStatCount, bgAuditCount int
	for _, ev := range rep.Events {
		if ev.Kind != "span" {
			continue
		}
		switch ev.Stage {
		case "runtime.verify.office":
			officeDetails = append(officeDetails, ev.Detail)
		case "runtime.verify.office.tree_stat":
			statCount++
		case "runtime.verify.office.tree_hash":
			hashCount++
		case "runtime.verify.office.host":
			hostCount++
		case "runtime.verify.office.anchor_stat":
			anchorStatCount++
		case "runtime.verify.office.bg_audit":
			bgAuditCount++
		}
	}
	wantDetails := []string{"cache=miss", "cache=memory", "cache=disk"}
	if strings.Join(officeDetails, ",") != strings.Join(wantDetails, ",") {
		t.Fatalf("runtime.verify.office details = %v, want %v", officeDetails, wantDetails)
	}
	if statCount != 1 {
		t.Fatalf("runtime.verify.office.tree_stat count = %d, want 1 (only on miss)", statCount)
	}
	if hashCount != 1 {
		t.Fatalf("runtime.verify.office.tree_hash count = %d, want 1 (only on miss)", hashCount)
	}
	if hostCount != 2 {
		t.Fatalf("runtime.verify.office.host count = %d, want 2 (miss + disk hit)", hostCount)
	}
	if anchorStatCount != 3 {
		t.Fatalf("runtime.verify.office.anchor_stat count = %d, want 3 (miss + memory + disk)", anchorStatCount)
	}
	if bgAuditCount != 1 {
		t.Fatalf("runtime.verify.office.bg_audit count = %d, want 1 (on disk hit)", bgAuditCount)
	}
}

func TestOfficeRuntimeConcurrentSafety(t *testing.T) {
	resetOfficeRuntimeTestCaches()
	t.Cleanup(resetOfficeRuntimeTestCaches)

	o, _ := buildSyntheticOfficePayloadCrossPlatform(t, t.TempDir())
	var wg sync.WaitGroup
	errs := make(chan error, 8)
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 3 {
				if _, _, err := inspectOfficeRuntime(o); err != nil {
					errs <- err
					return
				}
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
}

func populateBenchOfficeTree(b *testing.B, root string, fileCount int, fileSize int) {
	b.Helper()
	payload := make([]byte, fileSize)
	for i := range payload {
		payload[i] = byte((i*13 + 7) & 0xff)
	}
	for i := range fileCount {
		sub := filepath.Join(root, "pkg", "d"+strconv.Itoa(i%100))
		if i < 100 {
			if err := os.MkdirAll(sub, 0o755); err != nil {
				b.Fatal(err)
			}
		}
		name := filepath.Join(sub, fmt.Sprintf("file-%05d.js", i))
		if err := os.WriteFile(name, payload, 0o644); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkOfficeTreeSHA256(b *testing.B) {
	for _, count := range []int{2000, 5000, 10000} {
		root := b.TempDir()
		populateBenchOfficeTree(b, root, count, 4096)

		b.Run(fmt.Sprintf("Files%d_Serial", count), func(b *testing.B) {
			b.ResetTimer()
			for range b.N {
				if _, err := officeTreeSHA256SerialRef(root); err != nil {
					b.Fatal(err)
				}
			}
		})
		b.Run(fmt.Sprintf("Files%d_Concurrent", count), func(b *testing.B) {
			b.ResetTimer()
			for range b.N {
				if _, err := officeTreeSHA256(root); err != nil {
					b.Fatal(err)
				}
			}
		})
	}

	b.Run("Large92MiB_Serial", func(b *testing.B) {
		root := b.TempDir()
		buf := make([]byte, 92*1024*1024)
		for i := 0; i < len(buf); i += 4096 {
			buf[i] = byte(i >> 12)
		}
		if err := os.WriteFile(filepath.Join(root, "node.exe"), buf, 0o644); err != nil {
			b.Fatal(err)
		}
		b.ResetTimer()
		for range b.N {
			if _, err := officeTreeSHA256SerialRef(root); err != nil {
				b.Fatal(err)
			}
		}
	})

	b.Run("Large92MiB_Concurrent", func(b *testing.B) {
		root := b.TempDir()
		buf := make([]byte, 92*1024*1024)
		for i := 0; i < len(buf); i += 4096 {
			buf[i] = byte(i >> 12)
		}
		if err := os.WriteFile(filepath.Join(root, "node.exe"), buf, 0o644); err != nil {
			b.Fatal(err)
		}
		b.ResetTimer()
		for range b.N {
			if _, err := officeTreeSHA256(root); err != nil {
				b.Fatal(err)
			}
		}
	})

	for _, count := range []int{5000, 10000, 20000} {
		b.Run(fmt.Sprintf("InspectOffice_%dFiles_L1MemoryHit", count), func(b *testing.B) {
			resetOfficeRuntimeTestCaches()
			b.Cleanup(resetOfficeRuntimeTestCaches)
			o, payload := buildSyntheticOfficePayloadCrossPlatform(b, b.TempDir())
			populateBenchOfficeTree(b, payload, count, 4096)
			pin, err := officeTreeSHA256(payload)
			if err != nil {
				b.Fatal(err)
			}
			stamp := filepath.Join(o.officeRuntimeDir, officeReceiptFile)
			var receipt officeReceipt
			if _, err := officeReadSmall(stamp, &receipt); err != nil {
				b.Fatal(err)
			}
			receipt.TreeSHA256 = pin
			raw, err := json.Marshal(receipt)
			if err != nil {
				b.Fatal(err)
			}
			if err := os.WriteFile(stamp, raw, 0o644); err != nil {
				b.Fatal(err)
			}
			o.officeRuntimeDigest = pin
			if _, _, err := inspectOfficeRuntime(o); err != nil {
				b.Fatal(err)
			}
			b.ResetTimer()
			for range b.N {
				if _, _, err := inspectOfficeRuntime(o); err != nil {
					b.Fatal(err)
				}
			}
		})

		b.Run(fmt.Sprintf("InspectOffice_%dFiles_L2DiskHit", count), func(b *testing.B) {
			resetOfficeRuntimeTestCaches()
			b.Cleanup(resetOfficeRuntimeTestCaches)
			o, payload := buildSyntheticOfficePayloadCrossPlatform(b, b.TempDir())
			populateBenchOfficeTree(b, payload, count, 4096)
			pin, err := officeTreeSHA256(payload)
			if err != nil {
				b.Fatal(err)
			}
			stamp := filepath.Join(o.officeRuntimeDir, officeReceiptFile)
			var receipt officeReceipt
			if _, err := officeReadSmall(stamp, &receipt); err != nil {
				b.Fatal(err)
			}
			receipt.TreeSHA256 = pin
			raw, err := json.Marshal(receipt)
			if err != nil {
				b.Fatal(err)
			}
			if err := os.WriteFile(stamp, raw, 0o644); err != nil {
				b.Fatal(err)
			}
			o.officeRuntimeDigest = pin
			if _, _, err := inspectOfficeRuntime(o); err != nil {
				b.Fatal(err)
			}
			b.ResetTimer()
			for range b.N {
				b.StopTimer()
				resetOfficeRuntimeTestCaches()
				b.StartTimer()
				if _, _, err := inspectOfficeRuntime(o); err != nil {
					b.Fatal(err)
				}
			}
		})
	}

	b.Run("InspectColdMiss_10000Files", func(b *testing.B) {
		resetOfficeRuntimeTestCaches()
		b.Cleanup(resetOfficeRuntimeTestCaches)
		userData := b.TempDir()
		o, payload := buildSyntheticOfficePayloadCrossPlatform(b, userData)
		populateBenchOfficeTree(b, payload, 10000, 4096)
		pin, err := officeTreeSHA256(payload)
		if err != nil {
			b.Fatal(err)
		}
		stamp := filepath.Join(o.officeRuntimeDir, officeReceiptFile)
		var receipt officeReceipt
		if _, err := officeReadSmall(stamp, &receipt); err != nil {
			b.Fatal(err)
		}
		receipt.TreeSHA256 = pin
		raw, err := json.Marshal(receipt)
		if err != nil {
			b.Fatal(err)
		}
		if err := os.WriteFile(stamp, raw, 0o644); err != nil {
			b.Fatal(err)
		}
		o.officeRuntimeDigest = pin
		cacheFile := filepath.Join(userData, "cache", "office-runtime-tree-v1.json")
		b.ResetTimer()
		for range b.N {
			b.StopTimer()
			resetOfficeRuntimeTestCaches()
			_ = os.Remove(cacheFile)
			b.StartTimer()
			if _, _, err := inspectOfficeRuntime(o); err != nil {
				b.Fatal(err)
			}
		}
	})
}
