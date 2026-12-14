//go:build windows

package installctrl

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestListNodeModuleNames_windowsJunctions(t *testing.T) {
	profile := t.TempDir()
	nm := filepath.Join(profile, "node_modules")

	topStore := filepath.Join(nm, ".pnpm", "widget@1.0.0", "node_modules", "widget")
	scopedStore := filepath.Join(nm, ".pnpm", "@acme+scoped@1.0.0", "node_modules", "@acme", "scoped")
	danglingTarget := filepath.Join(t.TempDir(), "dangling-target")
	for _, dir := range []string{topStore, scopedStore, danglingTarget} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	if err := createWindowsJunction(filepath.Join(nm, "widget"), topStore); err != nil {
		t.Fatalf("createWindowsJunction top-level: %v", err)
	}
	if err := createWindowsJunction(filepath.Join(nm, "@acme", "scoped"), scopedStore); err != nil {
		t.Fatalf("createWindowsJunction scoped: %v", err)
	}
	if err := createWindowsJunction(filepath.Join(nm, "dangling-junction"), danglingTarget); err != nil {
		t.Fatalf("createWindowsJunction dangling: %v", err)
	}
	if err := os.RemoveAll(danglingTarget); err != nil {
		t.Fatal(err)
	}

	// Hidden directories and regular files must be skipped.
	if err := os.MkdirAll(filepath.Join(nm, ".bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(nm, ".modules.yaml"), []byte("hoistPattern: []\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(nm, "regular.txt"), []byte("ignored\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	got := ListNodeModuleNames(profile)
	slices.Sort(got)
	want := []string{"@acme/scoped", "widget"}
	if !slices.Equal(got, want) {
		t.Fatalf("ListNodeModuleNames() = %v, want %v", got, want)
	}
}

func TestPNPMInstall_windowsJunctionValidationAndRollback(t *testing.T) {
	t.Run("valid junction package succeeds", func(t *testing.T) {
		profile := t.TempDir()
		cfg := InstallConfig{
			ProfileDir:  profile,
			DshHome:     t.TempDir(),
			HarnessRoot: fakeHarnessRoot(t),
			NodeBin:     fakeNode(t),
			Runner: func(context.Context, string, string, ...string) (int, string, error) {
				storeDir := filepath.Join(profile, "node_modules", ".pnpm", "widget@1.0.0", "node_modules", "widget")
				if err := os.MkdirAll(storeDir, 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(storeDir, "package.json"), []byte(`{"name":"widget","version":"1.0.0","main":"index.js"}`), 0o644); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(storeDir, "index.js"), []byte("module.exports = {}\n"), 0o644); err != nil {
					t.Fatal(err)
				}
				if err := createWindowsJunction(filepath.Join(profile, "node_modules", "widget"), storeDir); err != nil {
					t.Fatal(err)
				}
				return 0, "added ok\n", nil
			},
		}
		res := PNPMInstall(cfg)("github:acme/widget", InstallOpts{})
		if !res.OK || res.RolledBack || res.Error != "" {
			t.Fatalf("result = %+v", res)
		}
	})

	t.Run("unloadable junction package rolls back", func(t *testing.T) {
		profile := t.TempDir()
		if err := os.WriteFile(filepath.Join(profile, "package.json"), []byte(`{"name":"web"}`), 0o644); err != nil {
			t.Fatal(err)
		}
		cfg := InstallConfig{
			ProfileDir:  profile,
			DshHome:     t.TempDir(),
			HarnessRoot: fakeHarnessRoot(t),
			NodeBin:     fakeNode(t),
			Runner: func(context.Context, string, string, ...string) (int, string, error) {
				storeDir := filepath.Join(profile, "node_modules", ".pnpm", "bad@1.0.0", "node_modules", "bad")
				if err := os.MkdirAll(storeDir, 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(storeDir, "package.json"), []byte(`{"name":"bad","version":"1.0.0"}`), 0o644); err != nil {
					t.Fatal(err)
				}
				if err := createWindowsJunction(filepath.Join(profile, "node_modules", "bad"), storeDir); err != nil {
					t.Fatal(err)
				}
				return 0, "", nil
			},
		}
		res := PNPMInstall(cfg)("github:acme/bad", InstallOpts{})
		if res.OK || !res.RolledBack || res.RollbackError != "" {
			t.Fatalf("result = %+v", res)
		}
		if !strings.Contains(res.Error, "不是可加载的 dsh 插件") {
			t.Fatalf("unexpected error = %q", res.Error)
		}
		if _, err := os.Lstat(filepath.Join(profile, "node_modules", "bad")); !os.IsNotExist(err) {
			t.Fatalf("bad junction should be rolled back: %v", err)
		}
	})
}
