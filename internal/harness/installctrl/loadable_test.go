package installctrl

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

func TestHasLoadableEntryAndIdentity(t *testing.T) {
	profile := t.TempDir()
	plantLoadablePackage(t, profile, "widget")
	if !HasLoadableEntry(profile, "widget") {
		t.Fatal("expected loadable")
	}
	if !HasInventoryIdentity(profile, "widget") {
		t.Fatal("expected identity")
	}
	if HasLoadableEntry(profile, "missing") {
		t.Fatal("missing should not be loadable")
	}
}

func TestResolveAddedPackageNames(t *testing.T) {
	before := []string{"a"}
	after := []string{"a", "widget"}
	names := ResolveAddedPackageNames("github:acme/widget", before, after)
	if len(names) != 1 || names[0] != "widget" {
		t.Fatalf("names = %v", names)
	}
}

func TestListNodeModuleNames_scoped(t *testing.T) {
	profile := t.TempDir()
	dir := filepath.Join(profile, "node_modules", "@acme", "pkg")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	names := ListNodeModuleNames(profile)
	if len(names) != 1 || names[0] != "@acme/pkg" {
		t.Fatalf("names = %v", names)
	}
}

func createPnpmPackageLink(t *testing.T, linkPath, targetDir string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(linkPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS == "windows" {
		if err := createWindowsJunction(linkPath, targetDir); err != nil {
			t.Fatalf("createWindowsJunction(%s -> %s): %v", linkPath, targetDir, err)
		}
		return
	}
	rel, err := filepath.Rel(filepath.Dir(linkPath), targetDir)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(rel, linkPath); err != nil {
		t.Fatalf("os.Symlink(%s -> %s): %v", linkPath, rel, err)
	}
}

func plantPnpmVirtualStorePackage(t *testing.T, profile, pkgName, pkgJSON string, withEntry bool) (linkPath, storeDir string) {
	t.Helper()
	storeKey := strings.ReplaceAll(pkgName, "/", "+") + "@1.0.0"
	storeDir = filepath.Join(profile, "node_modules", ".pnpm", storeKey, "node_modules", filepath.FromSlash(pkgName))
	if err := os.MkdirAll(storeDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if pkgJSON != "" {
		if err := os.WriteFile(filepath.Join(storeDir, "package.json"), []byte(pkgJSON), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if withEntry {
		if err := os.WriteFile(filepath.Join(storeDir, "index.js"), []byte("module.exports = {}\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	linkPath = filepath.Join(profile, "node_modules", filepath.FromSlash(pkgName))
	createPnpmPackageLink(t, linkPath, storeDir)
	return linkPath, storeDir
}

func TestListNodeModuleNames_pnpmVirtualStoreAndFilters(t *testing.T) {
	profile := t.TempDir()
	nm := filepath.Join(profile, "node_modules")

	// Regular package directory.
	plantLoadablePackage(t, profile, "plain-pkg")

	// pnpm virtual store top-level and scoped package links.
	plantPnpmVirtualStorePackage(t, profile, "widget", `{"name":"widget","version":"1.0.0","main":"index.js"}`, true)
	plantPnpmVirtualStorePackage(t, profile, "@acme/scoped-widget", `{"name":"@acme/scoped-widget","version":"1.0.0","main":"index.js"}`, true)

	// Hidden directories and files that must be ignored.
	for _, hiddenDir := range []string{".bin", ".pnpm-store", ".hidden"} {
		if err := os.MkdirAll(filepath.Join(nm, hiddenDir), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.MkdirAll(filepath.Join(nm, "@acme", ".hidden-scoped"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(nm, ".modules.yaml"), []byte("hoistPattern: []\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Regular files at top-level and under @scope must be ignored.
	regularFile := filepath.Join(nm, "README.md")
	if err := os.WriteFile(regularFile, []byte("not a package\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(nm, "@acme", "notes.txt"), []byte("not a package\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Dangling links at top-level and under @scope must be ignored.
	missingTarget := filepath.Join(t.TempDir(), "does-not-exist")
	if err := os.MkdirAll(missingTarget, 0o755); err != nil {
		t.Fatal(err)
	}
	createPnpmPackageLink(t, filepath.Join(nm, "dangling-pkg"), missingTarget)
	createPnpmPackageLink(t, filepath.Join(nm, "@acme", "dangling-scoped"), missingTarget)
	if err := os.RemoveAll(missingTarget); err != nil {
		t.Fatal(err)
	}

	// Symlink to a regular file must be ignored (skip creation only if Windows lacks symlink privilege).
	fileLink := filepath.Join(nm, "file-symlink")
	if err := os.Symlink(regularFile, fileLink); err != nil && runtime.GOOS != "windows" {
		t.Fatalf("os.Symlink file link: %v", err)
	}
	scopedFileLink := filepath.Join(nm, "@acme", "file-symlink")
	if err := os.Symlink(regularFile, scopedFileLink); err != nil && runtime.GOOS != "windows" {
		t.Fatalf("os.Symlink scoped file link: %v", err)
	}

	got := ListNodeModuleNames(profile)
	slices.Sort(got)
	want := []string{"@acme/scoped-widget", "plain-pkg", "widget"}
	if !slices.Equal(got, want) {
		t.Fatalf("ListNodeModuleNames() = %v, want %v", got, want)
	}
}
