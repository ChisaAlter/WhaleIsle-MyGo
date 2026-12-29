package harness

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPrepareWritesOverlaysAndJunctions(t *testing.T) {
	vendor := t.TempDir()
	profile := t.TempDir()
	for _, name := range []string{
		"dsh-task-control", "dsh-platform-session", "dsh-usage-panel", "dsh-im", "dsh-remote",
	} {
		dir := filepath.Join(vendor, name)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		pkg := name
		if name == "dsh-im" {
			pkg = "@xmanrui/dsh-im"
		}
		if err := os.WriteFile(filepath.Join(dir, "package.json"), []byte(`{"name":"`+pkg+`"}`), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	patches, err := Prepare(PrepareOptions{VendorDir: vendor, ProfileDir: profile, RemoteSet: true, Remote: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(patches) != 10 { // 4 builtin + remote + plugin views + route-a + proactive + captain + host-safety
		t.Fatalf("got %d patches, want 10: %v", len(patches), patches)
	}
	joined := strings.Join(patches, "\n")
	if strings.Contains(joined, "desktop-dsh-market.patch.yml") || strings.Contains(joined, "pluginui") {
		t.Fatalf("legacy pluginui/market overlay should be removed: %s", joined)
	}
	if !strings.Contains(joined, routeAOverlayFile) {
		t.Fatalf("missing route-a overlay: %s", joined)
	}
	for _, p := range patches {
		data, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		if strings.HasSuffix(p, routeAOverlayFile) {
			if !strings.Contains(string(data), "- id: client-hmr") || !strings.Contains(string(data), "disabled: true") {
				t.Fatalf("route-a overlay unexpected body: %s", data)
			}
			continue
		}
		if strings.HasSuffix(p, hostSafetyOverlayFile) {
			if !strings.Contains(string(data), "- id: fs-observation-policy") || !strings.Contains(string(data), "disabled: false") {
				t.Fatalf("host-safety overlay unexpected body: %s", data)
			}
			continue
		}
		if !strings.Contains(string(data), "- insert:") {
			t.Fatalf("overlay missing insert: %s", p)
		}
	}
	link := filepath.Join(profile, "node_modules", "dsh-task-control")
	if _, err := os.Stat(filepath.Join(link, "package.json")); err != nil {
		t.Fatalf("junction missing: %v", err)
	}
	scoped := filepath.Join(profile, "node_modules", "@xmanrui", "dsh-im", "package.json")
	if _, err := os.Stat(scoped); err != nil {
		t.Fatalf("scoped junction missing: %v", err)
	}
}

func TestPrepareOptionalPlugins(t *testing.T) {
	vendor := t.TempDir()
	profile := t.TempDir()
	for _, name := range []string{
		"dsh-task-control", "dsh-platform-session", "dsh-usage-panel", "dsh-im", "dshbot", "dsh-whale",
	} {
		dir := filepath.Join(vendor, name)
		_ = os.MkdirAll(dir, 0o755)
		_ = os.WriteFile(filepath.Join(dir, "package.json"), []byte(`{"name":"`+name+`"}`), 0o644)
	}
	patches, err := Prepare(PrepareOptions{
		VendorDir: vendor, ProfileDir: profile,
		Dshbot: true, Whale: true, RemoteSet: true, Remote: false,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(patches) != 11 { // 4 builtin + dshbot + whale + plugin views + route-a + proactive + captain + host-safety, no remote
		t.Fatalf("got %d patches, want 11", len(patches))
	}
	joined := strings.Join(patches, "\n")
	if !strings.Contains(joined, "desktop-dshbot.patch.yml") || !strings.Contains(joined, "desktop-dsh-whale.patch.yml") {
		t.Fatalf("missing optional overlays: %s", joined)
	}
	if !strings.Contains(joined, hostSafetyOverlayFile) {
		t.Fatalf("missing host-safety overlay: %s", joined)
	}
	if strings.Contains(joined, "desktop-dsh-remote.patch.yml") {
		t.Fatal("remote should be off")
	}
}

func TestOverlayYAMLQuotesScopedName(t *testing.T) {
	got := overlayYAML(DesktopPlugin{InsertID: "xmanrui-dsh-im", Package: "@xmanrui/dsh-im"})
	if !strings.Contains(got, `name: "@xmanrui/dsh-im"`) {
		t.Fatalf("got %q", got)
	}
	if strings.Contains(got, "disabled:") {
		t.Fatalf("an ungated plugin must not carry a gate: %q", got)
	}
	gated := overlayYAML(DesktopPlugin{InsertID: "dsh-deepseek-tools", Package: "dsh-deepseek-tools", GateEnv: "DSHD_DEEPSEEK_TOOLS_ENABLED"})
	if !strings.Contains(gated, `disabled: !!js "process.env.DSHD_DEEPSEEK_TOOLS_ENABLED !== '1'"`) {
		t.Fatalf("gate row = %q", gated)
	}
}

func TestPrepareACPRequiresCompleteT3Package(t *testing.T) {
	vendor, profile := t.TempDir(), t.TempDir()
	for _, name := range []string{"dsh-task-control", "dsh-platform-session", "dsh-usage-panel", "dsh-im", "dsh-acp"} {
		dir := filepath.Join(vendor, name)
		if err := os.MkdirAll(dir, 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "package.json"), []byte(`{"name":"`+name+`"}`), 0600); err != nil {
			t.Fatal(err)
		}
	}
	opts := PrepareOptions{VendorDir: vendor, ProfileDir: profile, RemoteSet: true}
	if _, err := Prepare(opts); err == nil {
		t.Fatal("accepted ACP without its T3 bundle")
	}
	for _, name := range []string{"lib/index.js", "lib/presets.js", "lib/t3-runtime.js", "lib/t3-session.js", "lib/t3-auth.js", "lib/mcp-server.js", "lib/vendor/t3.cjs", "lib/vendor/t3-mcp-bridge.cjs", "client/client.js"} {
		file := filepath.Join(vendor, "dsh-acp", name)
		if err := os.MkdirAll(filepath.Dir(file), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte("// owned fixture"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	patches, err := Prepare(opts)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.Join(patches, "\n"), "desktop-acp.patch.yml") {
		t.Fatal("ACP not mounted")
	}
	if _, err := os.Stat(filepath.Join(profile, "node_modules", "dsh-acp-agents", "lib", "vendor", "t3.cjs")); err != nil {
		t.Fatal(err)
	}
}

func TestPrepareAgentRuntimeWithWebBundleRows(t *testing.T) {
	vendor, profile := t.TempDir(), t.TempDir()
	write := func(name, content string) {
		file := filepath.Join(vendor, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(file), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"dsh-task-control", "dsh-platform-session", "dsh-usage-panel", "dsh-im", "dsh-acp", "dsh-engineering-policy"} {
		write(name+"/package.json", `{"name":"`+name+`"}`)
	}
	for _, file := range []string{"index.js", "presets.js", "agent-runtime.js", "acp-session.js", "acp-turn.js", "acp-session-handlers.js", "agent-auth.js", "llm-adapter.js", "mcp-server.js", "vendor/agent-runtime.cjs"} {
		write("dsh-acp/lib/"+file, "// fixture")
	}
	write("dsh-acp/client/client.js", "// fixture")
	write("deepseek-harness/packages/bundle/web-app/cordis.patch.yml", "- insert:\n    - id: dsh-engineering-policy\n    - id: workspace-dependencies\n    - id: skill-office\n")
	opts := PrepareOptions{VendorDir: vendor, ProfileDir: profile, RemoteSet: true}
	if _, err := Prepare(opts); err == nil || !strings.Contains(err.Error(), "mcp-bridge.cjs") {
		t.Fatalf("incomplete agent runtime: %v", err)
	}
	write("dsh-acp/lib/vendor/mcp-bridge.cjs", "// fixture")
	patches, err := Prepare(opts)
	if err != nil {
		t.Fatal(err)
	}
	body := strings.Join(patches, "\n")
	if !strings.Contains(body, "desktop-acp.patch.yml") || strings.Contains(body, "desktop-engineering-policy.patch.yml") {
		t.Fatalf("unexpected patches: %v", patches)
	}
	for _, name := range []string{"dsh-engineering-policy", "dsh-acp-agents"} {
		if _, err := os.Stat(filepath.Join(profile, "node_modules", name, "package.json")); err != nil {
			t.Fatal(err)
		}
	}
	for _, id := range []string{"workspace-dependencies", "skill-office"} {
		if !baseBundleDeclaredIDs(opts)[id] {
			t.Fatalf("Office overlay would duplicate %s", id)
		}
	}
}

// The DeepSeek application API row arrives through --patch, gated on the flag
// launch.go sets, and the profile junction resolves the package it names.
func TestPrepareMountsDeepSeekToolsBehindItsFlag(t *testing.T) {
	vendor, profile := t.TempDir(), t.TempDir()
	for _, name := range []string{"dsh-task-control", "dsh-platform-session", "dsh-usage-panel", "dsh-im", "dsh-deepseek-tools"} {
		dir := filepath.Join(vendor, name)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		pkg := name
		if name == "dsh-im" {
			pkg = "@xmanrui/dsh-im"
		}
		if err := os.WriteFile(filepath.Join(dir, "package.json"), []byte(`{"name":"`+pkg+`"}`), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	patches, err := Prepare(PrepareOptions{VendorDir: vendor, ProfileDir: profile, RemoteSet: true, Remote: false})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(profile, "node_modules", "dsh-deepseek-tools", "package.json")); err != nil {
		t.Fatalf("profile junction missing: %v", err)
	}
	row := filepath.Join(profile, "desktop-plugins", "dsh-deepseek-tools", "desktop-deepseek-tools.patch.yml")
	body, err := os.ReadFile(row)
	if err != nil {
		t.Fatalf("overlay row missing: %v", err)
	}
	if !strings.Contains(string(body), `name: "dsh-deepseek-tools"`) {
		t.Fatalf("row does not name the package it mounts: %s", body)
	}
	if !strings.Contains(string(body), `process.env.DSHD_DEEPSEEK_TOOLS_ENABLED !== '1'`) {
		t.Fatalf("row is not gated: %s", body)
	}
	found := false
	for _, patch := range patches {
		if patch == row {
			found = true
		}
	}
	if !found {
		t.Fatalf("gated row not among the launch patches: %v", patches)
	}
}

func TestPrepareSkipsDeepSeekToolsOverlayWhenBaseBundleDeclaresRow(t *testing.T) {
	vendor, profile := t.TempDir(), t.TempDir()
	for _, name := range []string{"dsh-task-control", "dsh-platform-session", "dsh-usage-panel", "dsh-im", "dsh-deepseek-tools"} {
		dir := filepath.Join(vendor, name)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		pkg := name
		if name == "dsh-im" {
			pkg = "@xmanrui/dsh-im"
		}
		if err := os.WriteFile(filepath.Join(dir, "package.json"), []byte(`{"name":"`+pkg+`"}`), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	basePatch := filepath.Join(vendor, "deepseek-harness", "packages", "bundle", "base", "cordis.patch.yml")
	if err := os.MkdirAll(filepath.Dir(basePatch), 0o755); err != nil {
		t.Fatal(err)
	}
	// Pre-populate a stale overlay file to verify Prepare cleans it up when base owns the row.
	staleRow := filepath.Join(profile, "desktop-plugins", "dsh-deepseek-tools", "desktop-deepseek-tools.patch.yml")
	if err := os.MkdirAll(filepath.Dir(staleRow), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(staleRow, []byte("stale"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(basePatch, []byte(`- insert:
    - id: dsh-deepseek-tools
      name: dsh-deepseek-tools
      disabled: !!js "process.env.DSHD_DEEPSEEK_TOOLS_ENABLED !== '1'"
`), 0o644); err != nil {
		t.Fatal(err)
	}

	patches, err := Prepare(PrepareOptions{VendorDir: vendor, ProfileDir: profile, RemoteSet: true, Remote: false})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(profile, "node_modules", "dsh-deepseek-tools", "package.json")); err != nil {
		t.Fatalf("profile junction must still exist for base bundle row: %v", err)
	}
	if strings.Contains(strings.Join(patches, "\n"), "desktop-deepseek-tools.patch.yml") {
		t.Fatalf("duplicate desktop-deepseek-tools overlay returned when base bundle declares row: %v", patches)
	}
	if _, err := os.Stat(staleRow); !os.IsNotExist(err) {
		t.Fatalf("expected stale overlay file to be removed, stat err=%v", err)
	}

	// Commented-out id in base/cordis.patch.yml must still generate the desktop overlay.
	if err := os.WriteFile(basePatch, []byte(`- insert:
    # - id: dsh-deepseek-tools
    - id: timer
      name: '@deepseek-ai/cordis-plugin-timer'
`), 0o644); err != nil {
		t.Fatal(err)
	}
	patches, err = Prepare(PrepareOptions{VendorDir: vendor, ProfileDir: profile, RemoteSet: true, Remote: false})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.Join(patches, "\n"), "desktop-deepseek-tools.patch.yml") {
		t.Fatalf("legacy/commented base bundle should still receive desktop-deepseek-tools overlay: %v", patches)
	}
}

func TestPrepareMountsFirstPartyACPAgentsAndPrefersOverLegacy(t *testing.T) {
	vendor, profile := t.TempDir(), t.TempDir()
	for _, name := range []string{"dsh-task-control", "dsh-platform-session", "dsh-usage-panel", "dsh-im", "dsh-acp-agents"} {
		dir := filepath.Join(vendor, name)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "package.json"), []byte(`{"name":"`+name+`"}`), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	opts := PrepareOptions{VendorDir: vendor, ProfileDir: profile, RemoteSet: true}
	if _, err := Prepare(opts); err == nil {
		t.Fatal("accepted incomplete first-party dsh-acp-agents package")
	}
	for _, name := range []string{"lib/index.js", "lib/presets.js", "lib/acp-driver.js", "lib/auth-manager.js"} {
		file := filepath.Join(vendor, "dsh-acp-agents", filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte("// first-party acp"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// Also stage a legacy vendor/dsh-acp directory alongside dsh-acp-agents;
	// Prepare must prefer dsh-acp-agents and emit only a single ACP overlay.
	legacyDir := filepath.Join(vendor, "dsh-acp")
	if err := os.MkdirAll(legacyDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(legacyDir, "package.json"), []byte(`{"name":"dsh-acp-agents"}`), 0o600); err != nil {
		t.Fatal(err)
	}

	patches, err := Prepare(opts)
	if err != nil {
		t.Fatal(err)
	}
	acpCount := 0
	for _, p := range patches {
		if filepath.Base(p) == "desktop-acp.patch.yml" {
			acpCount++
		}
	}
	if acpCount != 1 {
		t.Fatalf("got %d desktop-acp overlays, want 1: %v", acpCount, patches)
	}
	if _, err := os.Stat(filepath.Join(profile, "node_modules", "dsh-acp-agents", "lib", "acp-driver.js")); err != nil {
		t.Fatalf("junction did not point to first-party dsh-acp-agents: %v", err)
	}
}

func TestParseCordisInsertIDsIgnoresCommentsAndNestedIDs(t *testing.T) {
	yaml := `
# - id: commented-out
- insert:
    - id: plain-id # trailing comment
      name: plain
      config:
        nested:
          - id: nested-config-id
    - id: 'single-quoted'
      name: single
    - id: "double-quoted"
      name: double
- update:
    - id: updated-only
`
	ids := parseCordisInsertIDs(yaml)
	for _, want := range []string{"plain-id", "single-quoted", "double-quoted"} {
		if !ids[want] {
			t.Fatalf("expected %q in parsed ids: %+v", want, ids)
		}
	}
	for _, reject := range []string{"commented-out", "nested-config-id", "updated-only"} {
		if ids[reject] {
			t.Fatalf("unexpected %q in parsed ids: %+v", reject, ids)
		}
	}
}

func TestBaseBundleDeclaredIDsDetectsEqualLengthMtimeRewrite(t *testing.T) {
	harnessRoot := t.TempDir()
	baseDir := filepath.Join(harnessRoot, "packages", "bundle", "base")
	if err := os.MkdirAll(baseDir, 0o755); err != nil {
		t.Fatal(err)
	}
	patchPath := filepath.Join(baseDir, "cordis.patch.yml")
	orig := "- insert:\n    - id: dsh-acp-orig01\n"
	rewritten := "- insert:\n    - id: dsh-acp-agents\n"
	if len(orig) != len(rewritten) {
		t.Fatalf("lengths differ: %d vs %d", len(orig), len(rewritten))
	}
	if err := os.WriteFile(patchPath, []byte(orig), 0o600); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(patchPath)
	if err != nil {
		t.Fatal(err)
	}
	opts := PrepareOptions{HarnessRoot: harnessRoot}
	first := baseBundleDeclaredIDs(opts)
	if !first["dsh-acp-orig01"] || first["dsh-acp-agents"] {
		t.Fatalf("unexpected initial insert IDs: %+v", first)
	}
	if err := os.WriteFile(patchPath, []byte(rewritten), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(patchPath, info.ModTime(), info.ModTime()); err != nil {
		t.Fatal(err)
	}
	second := baseBundleDeclaredIDs(opts)
	if !second["dsh-acp-agents"] || second["dsh-acp-orig01"] {
		t.Fatalf("stale insert IDs returned after equal-length same-mtime rewrite: %+v", second)
	}
}
