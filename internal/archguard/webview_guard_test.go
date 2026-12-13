package archguard

import (
	"flag"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

var updateWebViewAllowlist = flag.Bool("update-webview-allowlist", false, "rewrite testdata/webview_window_allowlist.txt and testdata/webview_secondary_entrypoints_allowlist.txt with current call sites")

func assertWebViewRatchetAllowlist(t *testing.T, sites []WebViewWindowSite, allowlistPath, header, label string) {
	t.Helper()

	gotKeys := make([]string, len(sites))
	byKey := map[string][]WebViewWindowSite{}
	for i, s := range sites {
		gotKeys[i] = s.Key()
		byKey[s.Key()] = append(byKey[s.Key()], s)
	}
	sort.Strings(gotKeys)

	if *updateWebViewAllowlist {
		if err := os.MkdirAll("testdata", 0o755); err != nil {
			t.Fatal(err)
		}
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
		t.Fatalf("unapproved %s site(s) detected (review and ratchet %s if explicitly approved):\n  %s", label, allowlistPath, strings.Join(added, "\n  "))
	}
	if len(removed) > 0 {
		t.Fatalf("%s allowlist shrank — lock the improvement with `go test ./internal/archguard -run TestWebView -update-webview-allowlist`:\n  %s", label, strings.Join(removed, "\n  "))
	}
}

func TestWebViewWindowAllowlist(t *testing.T) {
	sites, err := CheckWebViewWindowSites(repoRoot(t))
	if err != nil {
		t.Fatal(err)
	}
	header := "# Ratcheted allowlist of production mygo.NewWindow call sites configuring WindowOptions.URL, WindowOptions.Page, missing/nil Content, opaque WindowOptions, or indirect mygo.NewWindow references.\n" +
		"# Daily workbench paths must stay at 0 resident WebView2. Update only after explicit code review.\n"
	assertWebViewRatchetAllowlist(t, sites, filepath.Join("testdata", "webview_window_allowlist.txt"), header, "WebView2 window creation")
}

func TestWebViewSecondaryEntrypointsAllowlist(t *testing.T) {
	sites, err := CheckSecondaryWebViewEntrypoints(repoRoot(t))
	if err != nil {
		t.Fatal(err)
	}
	header := "# Ratcheted allowlist of production secondary WebView2 entrypoint call sites (desktopwebview.NewHost, desktopwebview.newHost bypasses, previewprocess.CaptureExperimental, previewprocess.OpenExperimental, previewprocess.StartInteractive, and previewprocess.OpenUIWorkbench.Open).\n" +
		"# Daily workbench paths must stay at 0 resident WebView2. Update only after explicit code review.\n"
	assertWebViewRatchetAllowlist(t, sites, filepath.Join("testdata", "webview_secondary_entrypoints_allowlist.txt"), header, "secondary WebView2 entrypoint")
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

func TestWebViewWindowSitesDetectsDirectAliasesHelpersAndOpaque(t *testing.T) {
	root := t.TempDir()
	files := map[string]string{
		"cmd/demo/native.go": `package main
import "github.com/egoist/mygo"
import "github.com/egoist/mygo/ui"

func nativeOptions() mygo.WindowOptions {
	return mygo.WindowOptions{Title: "Native", Width: 800, Height: 600, Content: ui.View(func(c *ui.Context) {})}
}

func baseOptionsWithoutContent() mygo.WindowOptions {
	return mygo.WindowOptions{Title: "Base", Width: 800, Height: 600}
}

func openNative() {
	_ = mygo.NewWindow(mygo.WindowOptions{Title: "Direct Native", Content: ui.View(func(c *ui.Context) {})})
	opts := nativeOptions()
	opts.Hidden = true
	_ = mygo.NewWindow(opts)
	local := mygo.WindowOptions{Title: "Local Native", Content: ui.View(func(c *ui.Context) {})}
	_ = mygo.NewWindow(local)
	base := baseOptionsWithoutContent()
	base.Content = ui.View(func(c *ui.Context) {})
	_ = mygo.NewWindow(base)
}
`,
		"cmd/demo/missing_content.go": `package main
import "github.com/egoist/mygo"

func openMissingContent() {
	_ = mygo.NewWindow(mygo.WindowOptions{Title: "Only Title"})
}

func openExplicitNilContent() {
	_ = mygo.NewWindow(mygo.WindowOptions{Title: "Nil", Content: nil})
}

func openTypedNilContent() {
	_ = mygo.NewWindow(mygo.WindowOptions{Title: "TypedNil", Content: mygo.View(nil)})
}
`,
		"cmd/demo/conditional_nil_content.go": `package main
import "github.com/egoist/mygo"
import "github.com/egoist/mygo/ui"

func openConditionalNilOverwrite(cond bool) {
	opts := mygo.WindowOptions{Title: "Native", Content: ui.View(func(c *ui.Context) {})}
	if cond {
		opts.Content = nil
	}
	_ = mygo.NewWindow(opts)
}

func openConditionalOnlyContent(cond bool) {
	opts := mygo.WindowOptions{Title: "MaybeNative"}
	if cond {
		opts.Content = ui.View(func(c *ui.Context) {})
	}
	_ = mygo.NewWindow(opts)
}
`,
		"cmd/demo/indirect_refs.go": `package main
import "github.com/egoist/mygo"

type windowOpener struct {
	open func(mygo.WindowOptions) *mygo.Window
}

func invokeOpener(fn func(mygo.WindowOptions) *mygo.Window) {
	_ = fn(mygo.WindowOptions{Title: "Sneaky"})
}

func passViaStructLiteral() {
	o := windowOpener{open: mygo.NewWindow}
	_ = o
}

func passViaStructFieldAssign() {
	var o windowOpener
	o.open = mygo.NewWindow
	_ = o
}

func passViaFuncParam() {
	invokeOpener(mygo.NewWindow)
}

func passAliasViaFuncParam() {
	fn := mygo.NewWindow
	invokeOpener(fn)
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
import "github.com/egoist/mygo/ui"

func openViaLocalMutation() {
	fn := mygo.NewWindow
	opts := mygo.WindowOptions{Title: "Mutated", Content: ui.View(func(c *ui.Context) {})}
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
		"cmd/demo/conditional_nil_content.go :: openConditionalNilOverwrite",
		"cmd/demo/conditional_nil_content.go :: openConditionalOnlyContent",
		"cmd/demo/direct_url.go :: openDirectURL",
		"cmd/demo/indirect_refs.go :: passViaStructLiteral",
		"cmd/demo/indirect_refs.go :: passViaStructFieldAssign",
		"cmd/demo/indirect_refs.go :: passViaFuncParam",
		"cmd/demo/indirect_refs.go :: passAliasViaFuncParam",
		"cmd/demo/missing_content.go :: openMissingContent",
		"cmd/demo/missing_content.go :: openExplicitNilContent",
		"cmd/demo/missing_content.go :: openTypedNilContent",
		"internal/desktop/sample/alias_windows.go :: openViaAlias",
		"internal/desktop/sample/local_mutation.go :: openViaLocalMutation",
		"internal/desktop/sample/opaque_wrapper.go :: openOpaque",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("CheckWebViewWindowSites mismatch:\ngot:\n  %s\nwant:\n  %s", strings.Join(got, "\n  "), strings.Join(want, "\n  "))
	}
}

func TestWebViewSecondaryEntrypointsDetection(t *testing.T) {
	root := t.TempDir()
	files := map[string]string{
		"cmd/demo/secondary.go": `package main
import (
	"context"
	desktopwebview "whaleisle/internal/desktop/webview"
	"whaleisle/internal/desktop/previewprocess"
)

type hostHolder struct {
	mk func(desktopwebview.HostOptions) (*desktopwebview.Host, error)
}

func openHostDirect() {
	_, _ = desktopwebview.NewHost(desktopwebview.HostOptions{})
}

func captureDirect(ctx context.Context) {
	_, _ = previewprocess.CaptureExperimental(ctx, previewprocess.Options{}, previewprocess.Document{})
}

func indirectHostRef() {
	h := hostHolder{mk: desktopwebview.NewHost}
	_ = h
}

func aliasCapture(ctx context.Context) {
	fn := previewprocess.CaptureExperimental
	_, _ = fn(ctx, previewprocess.Options{}, previewprocess.Document{})
}

func openExperimentalDirect(ctx context.Context) {
	_, _ = previewprocess.OpenExperimental(ctx, previewprocess.Options{}, previewprocess.Document{})
}

func openExperimentalAlias(ctx context.Context) {
	fn := previewprocess.OpenExperimental
	_, _ = fn(ctx, previewprocess.Options{}, previewprocess.Document{})
}

func startInteractiveDirect(ctx context.Context, cancel context.CancelFunc) {
	previewprocess.StartInteractive(ctx, cancel, previewprocess.InteractiveConfig{})
}

func startInteractiveAlias(ctx context.Context, cancel context.CancelFunc) {
	fn := previewprocess.StartInteractive
	fn(ctx, cancel, previewprocess.InteractiveConfig{})
}

func openWorkbenchDefault() {
	previewprocess.DefaultOpenUIWorkbench.Open(previewprocess.OpenUIWorkbenchRequest{})
}

func openWorkbenchMethodAlias() {
	fn := previewprocess.DefaultOpenUIWorkbench.Open
	fn(previewprocess.OpenUIWorkbenchRequest{})
}

func openWorkbenchReceiverAlias() {
	wb := &previewprocess.OpenUIWorkbench{}
	wb.Open(previewprocess.OpenUIWorkbenchRequest{})
}
`,
		"internal/desktop/webview/host.go": `package webview

type Host struct{}
type HostOptions struct{}

func NewHost(opts HostOptions) (*Host, error) {
	return newHost(opts, "")
}

func newHost(opts HostOptions, html string) (*Host, error) {
	return &Host{}, nil
}
`,
		"internal/desktop/webview/bypass.go": `package webview

func NewBypassHost(opts HostOptions) (*Host, error) {
	return newHost(opts, "<html/>")
}

func NewAliasBypassHost(opts HostOptions) (*Host, error) {
	mk := newHost
	return mk(opts, "<html/>")
}
`,
		"cmd/demo/unrelated.go": `package main
import "example.com/other"

func unrelatedNewHost() {
	_ = other.NewHost()
}
`,
		"cmd/demo/secondary_test.go": `package main
import desktopwebview "whaleisle/internal/desktop/webview"

func testOnly() {
	_, _ = desktopwebview.NewHost(desktopwebview.HostOptions{})
}
`,
	}
	writeTestFiles(t, root, files)

	sites, err := CheckSecondaryWebViewEntrypoints(root)
	if err != nil {
		t.Fatal(err)
	}
	got := make([]string, len(sites))
	for i, s := range sites {
		got[i] = s.Key()
	}
	want := []string{
		"cmd/demo/secondary.go :: openHostDirect",
		"cmd/demo/secondary.go :: captureDirect",
		"cmd/demo/secondary.go :: indirectHostRef",
		"cmd/demo/secondary.go :: aliasCapture",
		"cmd/demo/secondary.go :: openExperimentalDirect",
		"cmd/demo/secondary.go :: openExperimentalAlias",
		"cmd/demo/secondary.go :: startInteractiveDirect",
		"cmd/demo/secondary.go :: startInteractiveAlias",
		"cmd/demo/secondary.go :: openWorkbenchDefault",
		"cmd/demo/secondary.go :: openWorkbenchMethodAlias",
		"cmd/demo/secondary.go :: openWorkbenchReceiverAlias",
		"internal/desktop/webview/bypass.go :: NewBypassHost",
		"internal/desktop/webview/bypass.go :: NewAliasBypassHost",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("CheckSecondaryWebViewEntrypoints mismatch:\ngot:\n  %s\nwant:\n  %s", strings.Join(got, "\n  "), strings.Join(want, "\n  "))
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
