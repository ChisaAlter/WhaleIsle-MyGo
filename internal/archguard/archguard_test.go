package archguard

import (
	"encoding/json"
	"flag"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"whaleisle/internal/product"
)

var updateUIImports = flag.Bool("update-ui-imports", false, "rewrite testdata/ui_import_baseline.txt with current edges")

func repoRoot(t *testing.T) string {
	t.Helper()
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "go.mod")); err != nil {
		t.Fatalf("resolve repo root %s: %v", root, err)
	}
	return root
}

func TestRetiredPackagesNeverReturn(t *testing.T) {
	hits, err := CheckRetiredImports(repoRoot(t))
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) > 0 {
		t.Fatalf("retired subsystems must not return:\n  %s", strings.Join(hits, "\n  "))
	}
}

func TestLayerImportBoundaries(t *testing.T) {
	hard, uiRatchet, err := CheckLayerImports(repoRoot(t))
	if err != nil {
		t.Fatal(err)
	}
	if len(hard) > 0 {
		lines := make([]string, len(hard))
		for i, v := range hard {
			lines[i] = v.String()
		}
		t.Fatalf("forbidden cross-layer imports:\n  %s", strings.Join(lines, "\n  "))
	}

	edgeSet := map[string]bool{}
	for _, v := range uiRatchet {
		edgeSet[v.Key()] = true
	}
	edges := make([]string, 0, len(edgeSet))
	for k := range edgeSet {
		edges = append(edges, k)
	}
	sort.Strings(edges)

	baselinePath := filepath.Join("testdata", "ui_import_baseline.txt")
	if *updateUIImports {
		if err := os.MkdirAll("testdata", 0o755); err != nil {
			t.Fatal(err)
		}
		body := strings.Join(edges, "\n")
		if body != "" {
			body += "\n"
		}
		if err := os.WriteFile(baselinePath, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		t.Logf("updated %s with %d edges", baselinePath, len(edges))
		return
	}

	raw, err := os.ReadFile(baselinePath)
	if err != nil {
		t.Fatalf("read %s: %v", baselinePath, err)
	}
	baseSet := map[string]bool{}
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		line = strings.TrimSpace(line)
		if line != "" {
			baseSet[line] = true
		}
	}

	var grew, shrank []string
	for _, k := range edges {
		if !baseSet[k] {
			grew = append(grew, k)
		}
	}
	for k := range baseSet {
		if !edgeSet[k] {
			shrank = append(shrank, k)
		}
	}
	sort.Strings(shrank)
	if len(grew) > 0 {
		t.Fatalf("new UI-to-platform coupling added (orchestrate in internal/app instead):\n  %s", strings.Join(grew, "\n  "))
	}
	if len(shrank) > 0 {
		t.Fatalf("UI-to-platform coupling shrank — lock the improvement with `go test ./internal/archguard -run TestLayerImportBoundaries -update-ui-imports`:\n  %s", strings.Join(shrank, "\n  "))
	}
}

func TestInstallIdentityConsistency(t *testing.T) {
	root := repoRoot(t)
	if product.AppID != "ai.deepseek.harness.gui.mygo" {
		t.Fatalf("product.AppID = %q, want ai.deepseek.harness.gui.mygo", product.AppID)
	}
	if product.InstallDir == "Deepseek-Harness-Desktop" || product.InstallDir != "WhaleIsle-MyGo" {
		t.Fatalf("product.InstallDir = %q, must stay isolated from Electron", product.InstallDir)
	}

	var mygoManifest struct {
		Identifier string `json:"identifier"`
	}
	rawManifest, err := os.ReadFile(filepath.Join(root, "mygo.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(rawManifest, &mygoManifest); err != nil {
		t.Fatal(err)
	}
	if mygoManifest.Identifier != product.AppID {
		t.Fatalf("mygo.json identifier = %q, want %q", mygoManifest.Identifier, product.AppID)
	}

	checks := []struct {
		rel     string
		comment string
		want    string
	}{
		{"scripts/nsis/whaleisle.nsi", ";", `!define APP_ID "` + product.AppID + `"`},
		{"scripts/nsis/whaleisle.nsi", ";", `InstallDir "$LOCALAPPDATA\Programs\` + product.InstallDir + `"`},
		{"scripts/macos-native-artifacts.mjs", "//", `export const macOSBundleIdentifier = '` + product.AppID + `';`},
		{"internal/desktop/previewprocess/identity_darwin.go", "//", `hostReq := ` + "`" + `anchor apple generic and identifier "` + product.AppID + `"` + "`"},
	}
	for _, tc := range checks {
		data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(tc.rel)))
		if err != nil {
			t.Fatalf("read %s: %v", tc.rel, err)
		}
		found := false
		for _, line := range strings.Split(string(data), "\n") {
			trimmed := strings.TrimSpace(line)
			if trimmed == "" || strings.HasPrefix(trimmed, tc.comment) || strings.HasPrefix(trimmed, "#") {
				continue
			}
			if trimmed == tc.want {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("%s missing active declaration %q", tc.rel, tc.want)
		}
	}
}

func TestProtectedStructuralFilesExist(t *testing.T) {
	root := repoRoot(t)
	required := []string{
		"tmp/go.mod",
		"reference/go.mod",
		"third_party/mygo/cmd/mygo/testdata/dmg.DS_Store",
	}
	for _, rel := range required {
		if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(rel))); err != nil {
			t.Fatalf("protected structural file %s missing: %v", rel, err)
		}
	}
}

func TestNoUpstreamRepoWritesInProductionCode(t *testing.T) {
	hits, err := CheckUpstreamReadOnly(repoRoot(t))
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) > 0 {
		t.Fatalf("upstream repo read-only boundary violated:\n  %s", strings.Join(hits, "\n  "))
	}
}

func TestAcceptanceHarnessesAreBuildTaggedAndIsolated(t *testing.T) {
	exemptions := map[string]string{
		"application_commands_acceptance_windows_test.go": "uses in-memory mainState, t.TempDir(), and ui.NewTester without launching a Host or live desktop",
	}
	hits, err := CheckAcceptanceHarnesses(filepath.Join(repoRoot(t), "cmd", "whaleisle"), exemptions)
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) > 0 {
		t.Fatalf("acceptance harness contract failed:\n  %s", strings.Join(hits, "\n  "))
	}
}

func TestNoStrayScriptsAtRepoRoot(t *testing.T) {
	hits, err := CheckStrayRootScripts(repoRoot(t))
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) > 0 {
		t.Fatalf("stray script(s) at repository root (move to scripts/ or a task temp dir outside the repo): %v", hits)
	}
}

func TestArchguardNegativesCatchViolations(t *testing.T) {
	t.Run("retired-import-and-dir", func(t *testing.T) {
		tmp := t.TempDir()
		if err := os.MkdirAll(filepath.Join(tmp, "internal", "pad"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Join(tmp, "cmd", "x"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(tmp, "cmd", "x", "x.go"), []byte("package x\nimport _ \"whaleisle/internal/desktop/pluginui\"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		hits, err := CheckRetiredImports(tmp)
		if err != nil {
			t.Fatal(err)
		}
		if len(hits) != 2 {
			t.Fatalf("got %v, want 2 retired-path hits", hits)
		}
	})

	t.Run("layer-boundary-and-ratchet", func(t *testing.T) {
		tmp := t.TempDir()
		mustWrite := func(rel, body string) {
			t.Helper()
			p := filepath.Join(tmp, filepath.FromSlash(rel))
			if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		mustWrite("internal/dsh/bad.go", "package dsh\nimport _ \"whaleisle/internal/ui/chat\"\n")
		mustWrite("internal/ui/sample/bad.go", "package sample\nimport _ \"whaleisle/internal/harness\"\n")
		hard, ratchet, err := CheckLayerImports(tmp)
		if err != nil {
			t.Fatal(err)
		}
		if len(hard) != 1 || len(ratchet) != 1 {
			t.Fatalf("got hard=%v ratchet=%v, want 1 and 1", hard, ratchet)
		}
	})

	t.Run("upstream-write-and-stray-script", func(t *testing.T) {
		tmp := t.TempDir()
		if err := os.MkdirAll(filepath.Join(tmp, "scripts"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(tmp, "scripts", "bad.ps1"), []byte("Copy-Item x 'reference/electron/foo'\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(tmp, "codemod.mjs"), []byte("console.log(1)\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		uHits, err := CheckUpstreamReadOnly(tmp)
		if err != nil {
			t.Fatal(err)
		}
		if len(uHits) != 1 {
			t.Fatalf("got %v, want 1 upstream write hit", uHits)
		}
		sHits, err := CheckStrayRootScripts(tmp)
		if err != nil {
			t.Fatal(err)
		}
		if len(sHits) != 1 || sHits[0] != "codemod.mjs" {
			t.Fatalf("got %v, want [codemod.mjs]", sHits)
		}
	})

	t.Run("untagged-or-unisolated-acceptance", func(t *testing.T) {
		tmp := t.TempDir()
		if err := os.WriteFile(filepath.Join(tmp, "foo_acceptance_windows_test.go"), []byte("package main\nfunc TestFoo(t *testing.T) {}\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(tmp, "bar_acceptance_windows_test.go"), []byte("//go:build windows\npackage main\nfunc TestBar(t *testing.T) {}\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(tmp, "baz_acceptance_windows_test.go"), []byte("//go:build windows && myacceptance\npackage main\n// isolated comment only\nfunc TestBaz(t *testing.T) {}\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		hits, err := CheckAcceptanceHarnesses(tmp, nil)
		if err != nil {
			t.Fatal(err)
		}
		if len(hits) != 5 {
			t.Fatalf("got %v, want 5 acceptance contract hits (missing tag, plain windows tag, missing isolation x3)", hits)
		}
	})
}
