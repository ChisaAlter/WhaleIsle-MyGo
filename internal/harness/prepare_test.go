package harness

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"whaleisle/internal/desktop/openui"
	"whaleisle/internal/paths"
)

func TestManagedWhaleUIValidatorEnvironment(t *testing.T) {
	home := t.TempDir()
	path, err := prepareWhaleUIHost(home)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(path)
	if err != nil || string(raw) != string(openui.WhaleHostValidator()) {
		t.Fatal("validator differs", err)
	}
	t.Setenv("DSHD_WHALE_UI_HOST", "foreign-validator")
	managed := strings.Join(childEnv(LaunchOptions{DesktopDefaults: true, WhaleUIHost: path}), "\n")
	for _, required := range []string{"DSHD_WHALE_UI_ENABLED=1", "DSHD_WHALE_UI_HOST=" + path} {
		if !strings.Contains(managed, required) {
			t.Fatal(required)
		}
	}
	if strings.Contains(managed, "=foreign") {
		t.Fatal("inherited desktop env overrode owned composition")
	}
	external := strings.Join(childEnv(LaunchOptions{}), "\n")
	if !strings.Contains(external, "DSHD_WHALE_UI_HOST=foreign-validator") {
		t.Fatal("changed configured launcher contract")
	}
}

func TestPlanStartSingleResolveAppliesPreparedOverlays(t *testing.T) {
	base := t.TempDir()
	t.Setenv(paths.EnvUserData, filepath.Join(base, "user-data"))
	vendor := filepath.Join(base, "vendor")
	root := filepath.Join(vendor, "deepseek-harness")
	writeSessionRuntimeRegistry(t, root, desktopSessionEventTypes)
	for _, rel := range []string{"apps/cli/lib/bin.js", "apps/web/dist/index.html"} {
		full := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte("// fixture"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"dsh-task-control", "dsh-platform-session", "dsh-usage-panel", "dsh-im"} {
		dir := filepath.Join(vendor, name)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "package.json"), []byte(`{"name":"`+name+`"}`), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	node := filepath.Join(base, "node", nodeExecutableName())
	if err := os.MkdirAll(filepath.Dir(node), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(node, []byte("node"), 0o755); err != nil {
		t.Fatal(err)
	}

	plan, err := PlanStart(LaunchOptions{Host: "127.0.0.1", VendorDir: vendor, HarnessRoot: root, NodeBin: node}, PrepareOptions{RemoteSet: true, Remote: false}, 3080)
	if err != nil {
		t.Fatal(err)
	}
	if plan.Command != node {
		t.Fatalf("Command = %q, want %q", plan.Command, node)
	}
	if !slices.Contains(plan.Args, "--import") {
		t.Fatalf("missing proactive preload --import in Args: %v", plan.Args)
	}
	joined := strings.Join(plan.PatchFiles, "\n")
	if !strings.Contains(joined, routeAOverlayFile) {
		t.Fatalf("missing route-a overlay in PlanStart PatchFiles: %v", plan.PatchFiles)
	}
	for _, p := range plan.PatchFiles {
		if !slices.Contains(plan.Args, p) {
			t.Fatalf("Plan.Args missing patch %s: %v", p, plan.Args)
		}
	}
	if !strings.Contains(strings.Join(plan.Env, "\n"), "DSHD_WHALE_UI_ENABLED=1") {
		t.Fatalf("missing DSHD_WHALE_UI_ENABLED in Env: %v", plan.Env)
	}
}

func TestResolveNodePrefersSiblingAndPairedRC4(t *testing.T) {
	base := t.TempDir()
	t.Chdir(base)
	t.Setenv(paths.EnvVendor, "")
	t.Setenv(paths.EnvNodeDir, "")

	rcNode := filepath.Join(base, "runtime", "node", nodeExecutableName())
	rc4Harness := filepath.Join(base, "runtime-rc4", "vendor", "deepseek-harness")
	rc4Node := filepath.Join(base, "runtime-rc4", "node", nodeExecutableName())
	for _, dir := range []string{filepath.Dir(rcNode), rc4Harness, filepath.Dir(rc4Node)} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(rcNode, []byte("rc2"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(rc4Node, []byte("rc4"), 0o755); err != nil {
		t.Fatal(err)
	}
	got, err := resolveNode("")
	if err != nil || got != rc4Node {
		t.Fatalf("resolveNode(\"\") = %q, %v; want %q", got, err, rc4Node)
	}
	// Sibling vendor lookup beats working-directory rc4 when VendorDir differs.
	gotSibling, err := resolveNodeForVendor("", filepath.Join(base, "runtime", "vendor"))
	if err != nil || gotSibling != rcNode {
		t.Fatalf("resolveNodeForVendor sibling = %q, %v; want %q", gotSibling, err, rcNode)
	}
}

func TestResolveNodePrefersPairedRuntime022OverRC4(t *testing.T) {
	base := t.TempDir()
	t.Chdir(base)
	t.Setenv(paths.EnvVendor, "")
	t.Setenv(paths.EnvNodeDir, "")

	rt022Harness := filepath.Join(base, "runtime-0.2.2-rc2", "vendor", "deepseek-harness")
	rt022Node := filepath.Join(base, "runtime-0.2.2-rc2", "node", nodeExecutableName())
	rc4Harness := filepath.Join(base, "runtime-rc4", "vendor", "deepseek-harness")
	rc4Node := filepath.Join(base, "runtime-rc4", "node", nodeExecutableName())
	for _, dir := range []string{rt022Harness, rc4Harness, filepath.Dir(rc4Node)} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(rc4Node, []byte("rc4"), 0o755); err != nil {
		t.Fatal(err)
	}
	// The newer pair wins only when its own Node is staged with it.
	if got, err := resolveNode(""); err != nil || got != rc4Node {
		t.Fatalf("resolveNode(\"\") = %q, %v; want %q", got, err, rc4Node)
	}
	if err := os.MkdirAll(filepath.Dir(rt022Node), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(rt022Node, []byte("022"), 0o755); err != nil {
		t.Fatal(err)
	}
	if got, err := resolveNode(""); err != nil || got != rt022Node {
		t.Fatalf("resolveNode(\"\") = %q, %v; want %q", got, err, rt022Node)
	}
}

// The DeepSeek application API rows are gated on this flag, so the desktop start
// must set it and must never inherit someone else's value.
func TestDesktopStartGatesDeepSeekApplicationTools(t *testing.T) {
	t.Setenv("DSHD_DEEPSEEK_TOOLS_ENABLED", "0")
	home := t.TempDir()
	validator, err := prepareWhaleUIHost(home)
	if err != nil {
		t.Fatal(err)
	}
	desktop := strings.Join(childEnv(LaunchOptions{DesktopDefaults: true, WhaleUIHost: validator}), "\n")
	if !strings.Contains(desktop, "DSHD_DEEPSEEK_TOOLS_ENABLED=1") {
		t.Fatalf("desktop start does not enable the DeepSeek tools gate: %s", desktop)
	}
	if strings.Count(desktop, "DSHD_DEEPSEEK_TOOLS_ENABLED=") != 1 {
		t.Fatalf("inherited gate survived the desktop start: %s", desktop)
	}
	if external := strings.Join(childEnv(LaunchOptions{Host: "127.0.0.1"}), "\n"); !strings.Contains(external, "DSHD_DEEPSEEK_TOOLS_ENABLED=0") {
		t.Fatal("a plain dsh start lost the caller's own gate value")
	}
}

func TestPlanStartRC5LayoutDedupsDeepSeekToolsAndMountsACPAgents(t *testing.T) {
	base := t.TempDir()
	userData := filepath.Join(base, "user-data")
	t.Setenv(paths.EnvUserData, userData)
	vendor := filepath.Join(base, "vendor")
	root := filepath.Join(vendor, "deepseek-harness")
	writeSessionRuntimeRegistry(t, root, desktopSessionEventTypes)
	for _, rel := range []string{"apps/cli/lib/bin.js", "apps/web/dist/index.html"} {
		full := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte("// fixture"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	basePatch := filepath.Join(root, "packages", "bundle", "base", "cordis.patch.yml")
	if err := os.MkdirAll(filepath.Dir(basePatch), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(basePatch, []byte(`- insert:
    - id: dsh-deepseek-tools
      name: dsh-deepseek-tools
      disabled: !!js "process.env.DSHD_DEEPSEEK_TOOLS_ENABLED !== '1'"
`), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"dsh-task-control", "dsh-platform-session", "dsh-usage-panel", "dsh-im", "dsh-deepseek-tools", "dsh-acp-agents"} {
		dir := filepath.Join(vendor, name)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "package.json"), []byte(`{"name":"`+name+`"}`), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, rel := range []string{"lib/index.js", "lib/presets.js", "lib/acp-driver.js", "lib/auth-manager.js"} {
		full := filepath.Join(vendor, "dsh-acp-agents", filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte("// acp"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	node := filepath.Join(base, "node", nodeExecutableName())
	if err := os.MkdirAll(filepath.Dir(node), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(node, []byte("node"), 0o755); err != nil {
		t.Fatal(err)
	}

	plan, err := PlanStart(LaunchOptions{Host: "127.0.0.1", VendorDir: vendor, HarnessRoot: root, NodeBin: node}, PrepareOptions{RemoteSet: true, Remote: false}, 3080)
	if err != nil {
		t.Fatal(err)
	}
	if !plan.ACPMounted {
		t.Fatalf("expected ACPMounted=true for vendor/dsh-acp-agents, patches=%v", plan.PatchFiles)
	}
	joined := strings.Join(plan.PatchFiles, "\n")
	if strings.Contains(joined, "desktop-deepseek-tools.patch.yml") {
		t.Fatalf("expected base-declared dsh-deepseek-tools overlay to be omitted: %v", plan.PatchFiles)
	}
	if !strings.Contains(joined, "desktop-acp.patch.yml") {
		t.Fatalf("expected desktop-acp.patch.yml in patches: %v", plan.PatchFiles)
	}
	profileLink := filepath.Join(paths.WebProfileDir(), "node_modules", "dsh-deepseek-tools", "package.json")
	if _, err := os.Stat(profileLink); err != nil {
		t.Fatalf("expected dsh-deepseek-tools junction in web profile: %v", err)
	}

	// If a future base bundle also declares dsh-acp-agents, ACPMounted must remain true without a duplicate overlay.
	if err := os.WriteFile(basePatch, []byte(`- insert:
    - id: dsh-deepseek-tools
      name: dsh-deepseek-tools
    - id: dsh-acp-agents
      name: dsh-acp-agents
`), 0o644); err != nil {
		t.Fatal(err)
	}
	plan2, err := PlanStart(LaunchOptions{Host: "127.0.0.1", VendorDir: vendor, HarnessRoot: root, NodeBin: node}, PrepareOptions{RemoteSet: true, Remote: false}, 3080)
	if err != nil {
		t.Fatal(err)
	}
	if !plan2.ACPMounted {
		t.Fatalf("expected ACPMounted=true when base bundle declares dsh-acp-agents")
	}
	if strings.Contains(strings.Join(plan2.PatchFiles, "\n"), "desktop-acp.patch.yml") {
		t.Fatalf("expected desktop-acp.patch.yml omitted when base declares dsh-acp-agents: %v", plan2.PatchFiles)
	}
}
