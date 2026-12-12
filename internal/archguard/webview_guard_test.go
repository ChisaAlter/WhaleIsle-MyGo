package archguard

import (
	"flag"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

var updateWebViewAllowlist = flag.Bool("update-webview-allowlist", false, "rewrite testdata/webview_window_allowlist.txt with current WebView2 window call sites")

func TestWebViewWindowAllowlist(t *testing.T) {
	sites, err := CheckWebViewWindowSites(repoRoot(t))
	if err != nil {
		t.Fatal(err)
	}

	gotKeys := make([]string, len(sites))
	byKey := map[string][]WebViewWindowSite{}
	for i, s := range sites {
		gotKeys[i] = s.Key()
		byKey[s.Key()] = append(byKey[s.Key()], s)
	}
	sort.Strings(gotKeys)

	allowlistPath := filepath.Join("testdata", "webview_window_allowlist.txt")
	if *updateWebViewAllowlist {
		if err := os.MkdirAll("testdata", 0o755); err != nil {
			t.Fatal(err)
		}
		header := "# Ratcheted allowlist of production mygo.NewWindow call sites configuring WindowOptions.URL, WindowOptions.Page, or opaque WindowOptions.\n" +
			"# Daily workbench paths must stay at 0 resident WebView2. Update only after explicit code review.\n"
		body := header + strings.Join(gotKeys, "\n") + "\n"
		if err := os.WriteFile(allowlistPath, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		t.Logf("updated %s with %d sites", allowlistPath, len(gotKeys))
		return
	}

	raw, err := os.ReadFile(allowlistPath)
	if err != nil {
		t.Fatalf("read %s: %v", allowlistPath, err)
	}
	wantCounts := map[string]int{}
	for _, line := range strings.Split(string(raw), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		wantCounts[line]++
	}

	gotCounts := map[string]int{}
	for _, k := range gotKeys {
		gotCounts[k]++
	}

	var added, removed []string
	for k, got := range gotCounts {
		if got > wantCounts[k] {
			for _, site := range byKey[k] {
				added = append(added, site.String())
			}
		}
	}
	for k, want := range wantCounts {
		if want > gotCounts[k] {
			removed = append(removed, k)
		}
	}
	sort.Strings(added)
	sort.Strings(removed)

	if len(added) > 0 {
		t.Fatalf("unapproved WebView2 window creation site(s) detected (review and ratchet %s if explicitly approved):\n  %s", allowlistPath, strings.Join(added, "\n  "))
	}
	if len(removed) > 0 {
		t.Fatalf("WebView2 window allowlist shrank — lock the improvement with `go test ./internal/archguard -run TestWebViewWindowAllowlist -update-webview-allowlist`:\n  %s", strings.Join(removed, "\n  "))
	}
}

func TestLayerImportsRatchetsPreviewProcessAndPet(t *testing.T) {
	root := t.TempDir()
	files := map[string]string{
		"internal/ui/sample/preview.go": `package sample
import _ "whaleisle/internal/desktop/previewprocess"
`,
		"internal/ui/sample/pet.go": `package sample
import _ "whaleisle/internal/desktop/pet"
`,
	}
	writeTestFiles(t, root, files)

	hard, ratchet, _, _, err := CheckLayerImports(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(hard) != 0 {
		t.Fatalf("unexpected hard violations: %v", hard)
	}
	got := map[string]bool{}
	for _, v := range ratchet {
		got[v.Key()] = true
	}
	for _, want := range []string{
		"internal/ui/sample/preview.go -> whaleisle/internal/desktop/previewprocess",
		"internal/ui/sample/pet.go -> whaleisle/internal/desktop/pet",
	} {
		if !got[want] {
			t.Errorf("missing expected UI ratchet edge %q; got %v", want, got)
		}
	}
}

func TestCheckWebViewWindowSitesDetectsDirectAliasesHelpersAndOpaque(t *testing.T) {
	root := t.TempDir()
	files := map[string]string{
		"cmd/demo/native.go": `package main
import "github.com/egoist/mygo"

func nativeOptions() mygo.WindowOptions {
	return mygo.WindowOptions{Title: "Native", Width: 800, Height: 600}
}

func openNative() {
	_ = mygo.NewWindow(mygo.WindowOptions{Title: "Direct Native", Content: nil})
	opts := nativeOptions()
	opts.Hidden = true
	_ = mygo.NewWindow(opts)
	local := mygo.WindowOptions{Title: "Local Native"}
	_ = mygo.NewWindow(local)
}
`,
		"cmd/demo/direct_url.go": `package main
import mg "github.com/egoist/mygo"

func openDirectURL() {
	_ = mg.NewWindow(mg.WindowOptions{Title: "Web", URL: "https://example.com"})
}
`,
		"internal/desktop/sample/alias_windows.go": `//go:build windows

package sample
import "github.com/egoist/mygo"

var openWin = mygo.NewWindow

func buildOpts() mygo.WindowOptions {
	return mygo.WindowOptions{
		Title: "Companion",
		URL:   "whale-pet://localhost/index.html",
		Page:  mygo.PageOptions{DevTools: mygo.DevToolsDisabled},
	}
}

func openViaAlias() {
	_ = openWin(buildOpts())
}
`,
		"internal/desktop/sample/local_mutation.go": `package sample
import "github.com/egoist/mygo"

func openViaLocalMutation() {
	fn := mygo.NewWindow
	opts := mygo.WindowOptions{Title: "Mutated"}
	opts.Page.DevTools = mygo.DevToolsDisabled
	_ = fn(opts)
}
`,
		"internal/desktop/sample/opaque_wrapper.go": `package sample
import "github.com/egoist/mygo"

func openOpaque(opts mygo.WindowOptions) *mygo.Window {
	return mygo.NewWindow(opts)
}
`,
		"internal/desktop/sample/ignored_test.go": `package sample
import "github.com/egoist/mygo"

func testHelper() {
	_ = mygo.NewWindow(mygo.WindowOptions{URL: "https://test.invalid"})
}
`,
	}
	writeTestFiles(t, root, files)

	sites, err := CheckWebViewWindowSites(root)
	if err != nil {
		t.Fatal(err)
	}

	got := make([]string, len(sites))
	for i, s := range sites {
		got[i] = s.Key()
	}
	want := []string{
		"cmd/demo/direct_url.go :: openDirectURL",
		"internal/desktop/sample/alias_windows.go :: openViaAlias",
		"internal/desktop/sample/local_mutation.go :: openViaLocalMutation",
		"internal/desktop/sample/opaque_wrapper.go :: openOpaque",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("CheckWebViewWindowSites mismatch:\ngot:\n  %s\nwant:\n  %s", strings.Join(got, "\n  "), strings.Join(want, "\n  "))
	}
}

func writeTestFiles(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for rel, content := range files {
		full := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}
