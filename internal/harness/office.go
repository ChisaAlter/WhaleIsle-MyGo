package harness

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
)

const (
	officeOverlayFile = "desktop-office.patch.yml"
	officeOverlayDir  = "office"
	officeReceiptFile = "office-payload.json"
	officeHashDomain  = "whaleisle-office-payload-v1\x00"
	officeHostVersion = "0.2.2-rc.5"
)

// Set only by the release build from the independently approved carrier hash.
// A receipt placed beside a modified payload cannot replace the compiled pin.
var bundledOfficeTreeSHA256 string

var (
	officeHex     = regexp.MustCompile(`^[a-f0-9]{64}$`)
	officeVersion = regexp.MustCompile(`^\d+\.\d+\.\d+([+-][0-9A-Za-z.-]+)?$`)
)

type officeManifest struct {
	Platform       string            `json:"platform"`
	Arch           string            `json:"arch"`
	DesktopVersion string            `json:"desktopVersion"`
	PayloadDigest  string            `json:"payloadDigest"`
	Node           string            `json:"node"`
	Python         string            `json:"python"`
	Pnpm           string            `json:"pnpm"`
	PythonPackages map[string]string `json:"pythonPackages"`
	Components     json.RawMessage   `json:"components"` // prior incompatible manifests fail closed
}

type officeReceipt struct {
	SchemaVersion         int    `json:"schemaVersion"`
	Platform              string `json:"platform"`
	Arch                  string `json:"arch"`
	TreeSHA256            string `json:"treeSHA256"`
	RuntimeManifestSHA256 string `json:"runtimeManifestSHA256"`
	KitVersion            string `json:"kitVersion"`
}

func officeReadSmall(file string, dst any) ([]byte, error) {
	st, err := os.Lstat(file)
	if err != nil {
		return nil, err
	}
	if !st.Mode().IsRegular() || st.Size() < 1 || st.Size() > 1<<20 {
		return nil, errors.New("not a bounded regular metadata file")
	}
	data, err := os.ReadFile(file)
	if err == nil {
		err = json.Unmarshal(data, dst)
	}
	return data, err
}

func officePE64(file string) bool {
	st, err := os.Lstat(file)
	if err != nil || !st.Mode().IsRegular() {
		return false
	}
	program, err := os.Open(file)
	if err != nil {
		return false
	}
	defer program.Close()
	var header [64]byte
	if _, err := program.ReadAt(header[:], 0); err != nil || binary.LittleEndian.Uint16(header[:]) != 0x5a4d {
		return false
	}
	offset := int64(binary.LittleEndian.Uint32(header[60:]))
	if offset < 64 || offset+26 > min(st.Size(), 1<<20) {
		return false
	}
	_, err = program.ReadAt(header[:26], offset)
	return err == nil && binary.LittleEndian.Uint32(header[:]) == 0x4550 &&
		binary.LittleEndian.Uint16(header[4:]) == 0x8664 && binary.LittleEndian.Uint16(header[24:]) == 0x20b
}

func officeUnder(base, candidate string) (string, error) {
	resolved, err := filepath.EvalSymlinks(candidate)
	if err != nil {
		return "", err
	}
	rel, err := filepath.Rel(base, resolved)
	if err != nil || !filepath.IsLocal(rel) || rel == "." {
		return "", errors.New("Office Host dependency escapes the verified runtime")
	}
	return resolved, nil
}

// Office plugins come from the already verified rc.5 graph, not from the
// primary payload's path, a user profile, cwd, or Node search path.
func verifyOfficeHost(harnessRoot, wantKit string) (string, error) {
	if !filepath.IsAbs(harnessRoot) {
		return "", errors.New("absolute verified Host root required")
	}
	hr, err := filepath.EvalSymlinks(harnessRoot)
	if err != nil {
		return "", err
	}
	pkg := func(rel, name, version string) (string, error) {
		dir, err := officeUnder(hr, filepath.Join(hr, filepath.FromSlash(rel)))
		if err != nil {
			return "", err
		}
		var m struct{ Name, Version string }
		if _, err := officeReadSmall(filepath.Join(dir, "package.json"), &m); err != nil || m.Name != name || m.Version != version {
			return "", fmt.Errorf("Office Host package %s must match %s", name, version)
		}
		return dir, nil
	}
	for _, required := range []struct{ rel, name string }{
		{"packages/skill/tool-workspace-dependencies", "dsh-tool-workspace-dependencies"},
		{"packages/skill/skill-office", "dsh-skill-office"},
		{"packages/document/office-kit", "dsh-office-kit"},
	} {
		dir, err := pkg(required.rel, "@deepseek-ai/"+required.name, officeHostVersion)
		if err != nil {
			return "", err
		}
		js, err := os.Lstat(filepath.Join(dir, "lib", "index.js"))
		if err != nil || !js.Mode().IsRegular() || js.Size() < 1 {
			return "", fmt.Errorf("Office Host package is not built: %s", required.name)
		}
	}
	kit, err := pkg("packages/document/office-kit/node_modules/@deepseek-ai/libreoffice-kit", "@deepseek-ai/libreoffice-kit", wantKit)
	if err != nil {
		return "", err
	}
	engine, err := pkg(filepath.ToSlash(filepath.Join(mustRelative(hr, kit), "node_modules", "@deepseek-ai", "libreoffice-kit-win32-x64")),
		"@deepseek-ai/libreoffice-kit-win32-x64", wantKit)
	if err != nil {
		return "", errors.New("matching Windows x64 native LibreOffice Kit is required; WASM is not this carrier")
	}
	var pre struct {
		Status, Platform, Version string
		Engine                    struct{ Kind, Executable, ProgramDirectory string }
	}
	if _, err := officeReadSmall(filepath.Join(engine, "prebuilds.json"), &pre); err != nil ||
		pre.Status != "built" || pre.Platform != "win32-x64" || pre.Version != wantKit || pre.Engine.Kind != "native" ||
		!filepath.IsLocal(filepath.FromSlash(pre.Engine.Executable)) || !filepath.IsLocal(filepath.FromSlash(pre.Engine.ProgramDirectory)) {
		return "", errors.New("Office native engine metadata does not match the Kit")
	}
	exe, err := officeUnder(engine, filepath.Join(engine, filepath.FromSlash(pre.Engine.Executable)))
	if err != nil || !officePE64(exe) {
		return "", errors.New("Office native engine executable is not Windows x64")
	}
	program, err := officeUnder(engine, filepath.Join(engine, filepath.FromSlash(pre.Engine.ProgramDirectory)))
	if err != nil {
		return "", err
	}
	if st, err := os.Stat(program); err != nil || !st.IsDir() {
		return "", errors.New("Office native engine program directory is absent")
	}
	assets, err := officeUnder(hr, filepath.Join(hr, "packages", "skill", "skill-office", "assets"))
	if err != nil {
		return "", err
	}
	for _, skill := range []string{"office", "office-docx", "office-pptx", "office-xlsx"} {
		skillPath, err := officeUnder(assets, filepath.Join(assets, skill, "SKILL.md"))
		if err != nil {
			return "", fmt.Errorf("bundled Office skill is missing: %s", skill)
		}
		if st, err := os.Lstat(skillPath); err != nil || !st.Mode().IsRegular() || st.Size() < 1 {
			return "", fmt.Errorf("bundled Office skill is unavailable: %s", skill)
		}
	}
	return assets, nil
}

func mustRelative(base, name string) string {
	// name was returned by officeUnder(base, …).
	rel, _ := filepath.Rel(base, name)
	return rel
}

// The same UTF-8 order and domain-separated file stream are used by the
// candidate/installed preflight. The Host manifest's payloadDigest alone can
// describe build inputs rather than the actual unpacked bytes.
func officeTreeSHA256(source string) (string, error) {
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
		if strings.ContainsAny(name, ":\\\x00\r\n") || seen[lower] || len(seen) >= 150_000 ||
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

func inspectOfficeRuntime(o PrepareOptions) (source, assets string, err error) {
	if value, explicit := os.LookupEnv("DSH_PRIMARY_RUNTIME"); explicit {
		if strings.TrimSpace(value) == "" {
			return "", "", nil
		}
		return "", "", errors.New("Office runtime: arbitrary DSH_PRIMARY_RUNTIME paths are disabled; stage a verified Windows carrier, or set it empty to turn Office off")
	}
	if runtime.GOOS != "windows" || runtime.GOARCH != "amd64" {
		return "", "", nil
	}
	parent := o.officeRuntimeDir
	if parent == "" {
		exe, err := os.Executable()
		if err != nil {
			return "", "", fmt.Errorf("Office runtime installation path: %w", err)
		}
		parent = filepath.Join(filepath.Dir(exe), "runtime")
	}
	trustedTree := bundledOfficeTreeSHA256
	if o.officeRuntimeDir != "" {
		trustedTree = o.officeRuntimeDigest // private, inert-fixture seam
	}
	payload := filepath.Join(parent, "primary-runtime")
	receiptPath := filepath.Join(parent, officeReceiptFile)
	_, receiptErr := os.Lstat(receiptPath)
	_, payloadErr := os.Lstat(payload)
	if trustedTree == "" && errors.Is(receiptErr, fs.ErrNotExist) && errors.Is(payloadErr, fs.ErrNotExist) {
		return "", "", nil // This package did not opt into the independent carrier.
	}
	if !officeHex.MatchString(trustedTree) || receiptErr != nil || payloadErr != nil {
		return "", "", errors.New("Office runtime: missing carrier or independently embedded trust digest; use a verified Windows x64 package")
	}
	// A detached cwd, WHALEISLE_VENDOR override or unrelated dev tree cannot
	// pair its components with this installed carrier.
	expectedVendor, vendorErr := os.Stat(filepath.Join(parent, "vendor"))
	usedVendor, usedErr := os.Stat(o.VendorDir)
	expectedHost, hostErr := os.Stat(filepath.Join(parent, "vendor", "deepseek-harness"))
	usedHost, usedHostErr := os.Stat(o.HarnessRoot)
	if vendorErr != nil || usedErr != nil || !os.SameFile(expectedVendor, usedVendor) ||
		hostErr != nil || usedHostErr != nil || !os.SameFile(expectedHost, usedHost) {
		return "", "", errors.New("Office runtime: carrier must pair with the verified Host in the same installation")
	}
	var receipt officeReceipt
	if _, err := officeReadSmall(receiptPath, &receipt); err != nil || receipt.SchemaVersion != 1 || receipt.Platform != "win32" ||
		receipt.Arch != "x64" || receipt.TreeSHA256 != trustedTree || !officeHex.MatchString(receipt.RuntimeManifestSHA256) ||
		!officeVersion.MatchString(receipt.KitVersion) {
		return "", "", errors.New("Office runtime: unverified or unsupported build receipt; use a verified Windows x64 package")
	}
	actual, err := officeTreeSHA256(payload)
	if err != nil || actual != receipt.TreeSHA256 {
		return "", "", errors.New("Office runtime: payload differs from the verified build receipt; use the exact candidate package")
	}
	var manifest officeManifest
	data, err := officeReadSmall(filepath.Join(payload, "runtime.json"), &manifest)
	sum := sha256.Sum256(data)
	if err != nil || hex.EncodeToString(sum[:]) != receipt.RuntimeManifestSHA256 || manifest.Platform != "win32" ||
		manifest.Arch != "x64" || !officeVersion.MatchString(manifest.DesktopVersion) || !officeVersion.MatchString(manifest.Node) ||
		!officeVersion.MatchString(manifest.Python) || !officeHex.MatchString(manifest.PayloadDigest) || len(manifest.PythonPackages) == 0 || len(manifest.Components) != 0 {
		return "", "", errors.New("Office runtime: unsupported or mismatched primary-runtime manifest")
	}
	if !officePE64(filepath.Join(payload, "dependencies", "node", "bin", "node.exe")) ||
		!officePE64(filepath.Join(payload, "dependencies", "python", "python.exe")) {
		return "", "", errors.New("Office runtime: bundled Node and Python must both be Windows x64")
	}
	for _, dir := range []string{"dependencies/node/node_modules", "dependencies/python/Lib/site-packages"} {
		if st, err := os.Lstat(filepath.Join(payload, filepath.FromSlash(dir))); err != nil || !st.IsDir() || st.Mode()&os.ModeSymlink != 0 {
			return "", "", errors.New("Office runtime: required bundled library directory is absent")
		}
	}
	if manifest.Pnpm != "" {
		if st, err := os.Lstat(filepath.Join(payload, "dependencies", "pnpm", "bin", "pnpm.mjs")); err != nil ||
			!st.Mode().IsRegular() || st.Size() == 0 || !officeVersion.MatchString(manifest.Pnpm) {
			return "", "", errors.New("Office runtime: missing declared pnpm")
		}
	}
	assets, err = verifyOfficeHost(o.HarnessRoot, receipt.KitVersion)
	if err != nil {
		return "", "", fmt.Errorf("Office runtime: %w", err)
	}
	return payload, assets, nil
}

// EnsureOfficeOverlay is called on ordinary and safe-recovery starts. A failed
// candidate is never mounted. No interpreter, document, or macro is started by
// this preflight; the known Host's provider retains its own install transaction.
func EnsureOfficeOverlay(o PrepareOptions) (string, error) {
	if o.ProfileDir == "" {
		return "", nil
	}
	overlayPath := filepath.Join(o.ProfileDir, "desktop-plugins", officeOverlayDir, officeOverlayFile)
	source, assets, err := inspectOfficeRuntime(o)
	if err != nil {
		return "", err
	}
	if source == "" {
		if err := os.Remove(overlayPath); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return "", fmt.Errorf("Office runtime: clear only the generated overlay: %w", err)
		}
		return "", nil
	}
	dshHome := o.DshHome
	if dshHome == "" {
		dshHome = filepath.Dir(filepath.Dir(o.ProfileDir))
	}
	root := filepath.Join(dshHome, "dsh-runtimes", "dsh-primary-runtime")
	if !filepath.IsAbs(root) {
		return "", errors.New("Office runtime: absolute owned runtime directory required")
	}
	rows := []struct {
		id, pkg string
		config  []string
	}{
		{"workspace-dependencies", "dsh-tool-workspace-dependencies", []string{
			"source: " + quoteYAMLString(filepath.ToSlash(source)), "root: " + quoteYAMLString(filepath.ToSlash(root)),
		}},
		{"skill-office", "dsh-skill-office", []string{
			"assetRoot: " + quoteYAMLString(filepath.ToSlash(assets)), "pythonEnvironment: workspace-dependencies",
		}},
	}
	ids := baseBundleDeclaredIDs(o)
	var content bytes.Buffer
	content.WriteString("# Desktop-managed verified Office carrier, also used for safe recovery.\n")
	for _, row := range rows {
		indent := "  "
		if ids[row.id] {
			fmt.Fprintf(&content, "- id: %s\n", row.id)
		} else {
			fmt.Fprintf(&content, "- insert:\n    - id: %s\n", row.id)
			indent = "      "
		}
		fmt.Fprintf(&content, "%sname: \"@deepseek-ai/%s\"\n%sdisabled: false\n%sconfig:\n", indent, row.pkg, indent, indent)
		for _, value := range row.config {
			fmt.Fprintln(&content, indent+"  "+value)
		}
	}
	return writeRawOverlay(o.ProfileDir, officeOverlayDir, officeOverlayFile, content.String())
}
