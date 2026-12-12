package harness

import (
	"encoding/binary"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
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
