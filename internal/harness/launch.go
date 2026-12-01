package harness

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"

	"whaleisle/internal/paths"
)

// npmPackage is the published dsh CLI (legacy npx fallback).
const npmPackage = "@deepseek-ai/dsh"

// portScanRange is how many ports after the configured one are tried.
const portScanRange = 50

// LaunchOptions select the dsh launcher and how it runs.
type LaunchOptions struct {
	// DshBin is a configured launcher: a bin.js run with Node, or an executable.
	// When set, it wins over the vendored harness (used by tests).
	DshBin string
	// NodeBin is a configured Node.js; empty finds one on PATH / Program Files.
	NodeBin string
	// Version is the npm version npx runs when no launcher is installed.
	Version string
	// Host and Port are where dsh web listens; Port is the first one tried.
	Host string
	Port int
	// ReservedPorts belong to companion services that may start later.
	// Nil preserves the ordinary first-free-port contract.
	ReservedPorts []int
	// Home is the DSH_HOME the desktop keeps apart from the CLI's ~/.dsh.
	Home string
	// HarnessRoot is the vendored deepseek-harness tree. Empty skips vendor
	// unless VendorDir is set and contains deepseek-harness.
	HarnessRoot string
	// VendorDir holds deepseek-harness and desktop plugins. Used with
	// Prepare; also locates HarnessRoot when HarnessRoot is empty.
	VendorDir string
	// PatchFiles are absolute paths passed as repeated --patch flags.
	PatchFiles []string
	// SkipUserPlugins starts dsh in plugin recovery mode.
	SkipUserPlugins bool
	// AllowNpx enables the legacy npx fallback when vendor/PATH fail.
	AllowNpx bool
	// ExtraEnv is appended to the child environment (install control URL/token, etc.).
	ExtraEnv []string
	// DesktopDefaults is set only by the managed desktop composition. Configured
	// external launchers keep their original environment contract.
	DesktopDefaults bool
	WhaleUIHost     string
}

// Plan is one resolved command line.
type Plan struct {
	Command string
	Args    []string
	Env     []string
	// Source names where the launcher came from, for the boot log.
	Source string
	Host   string
	Port   int
	// Kind is "source", "configured", "PATH", or "npx".
	Kind string

	prefixArgs  []string
	preloadRoot string
}

// lookPath is exec.LookPath, replaced in tests.
var lookPath = exec.LookPath

// Resolve chooses the launcher: configured DshBin, then vendored harness
// (node + bin.js), then dsh on PATH, then optionally npx.
func Resolve(o LaunchOptions, port int) (Plan, error) {
	return resolveWithRegistryReader(o, port, os.ReadFile)
}

func resolveWithRegistryReader(o LaunchOptions, port int, read sessionRuntimeRegistryReader) (Plan, error) {
	plan, _, err := resolveLaunchPlanWithOptions(o, port, read)
	return plan, err
}

func normalizeLaunchOptions(o LaunchOptions) (LaunchOptions, error) {
	// Paths were configured relative to the desktop's cwd. Resolve them before
	// the child switches to its workspace so that existing launchers, patches
	// and runtime data continue to refer to the same files.
	for _, path := range []*string{&o.DshBin, &o.NodeBin, &o.Home, &o.HarnessRoot, &o.VendorDir} {
		if *path != "" {
			absolute, err := filepath.Abs(*path)
			if err != nil {
				return LaunchOptions{}, fmt.Errorf("resolve launch path: %w", err)
			}
			*path = absolute
		}
	}
	o.PatchFiles = append([]string(nil), o.PatchFiles...)
	for i, path := range o.PatchFiles {
		if path != "" {
			absolute, err := filepath.Abs(path)
			if err != nil {
				return LaunchOptions{}, fmt.Errorf("resolve patch path: %w", err)
			}
			o.PatchFiles[i] = absolute
		}
	}
	return o, nil
}

func buildLaunchArgs(o LaunchOptions, port int, prefixArgs []string, preloadRoot string) []string {
	web := []string{"web"}
	if o.SkipUserPlugins {
		web = append(web, "--skip-user-plugins")
	}
	for _, p := range o.PatchFiles {
		if p != "" {
			web = append(web, "--patch", p)
		}
	}
	web = append(web, "--host", o.Host, "--port", strconv.Itoa(port), "--no-open")
	args := make([]string, 0, len(prefixArgs)+len(web)+2)
	if preloadRoot != "" {
		args = append(args, nativeTaskPreload(o, preloadRoot)...)
	}
	args = append(args, prefixArgs...)
	args = append(args, web...)
	return args
}

func resolveLaunchPlanWithOptions(o LaunchOptions, port int, read sessionRuntimeRegistryReader) (Plan, LaunchOptions, error) {
	var err error
	o, err = normalizeLaunchOptions(o)
	if err != nil {
		return Plan{}, LaunchOptions{}, err
	}
	plan := Plan{Env: childEnv(o), Host: o.Host, Port: port}

	if o.DshBin != "" {
		if _, err := os.Stat(o.DshBin); err != nil {
			return Plan{}, LaunchOptions{}, fmt.Errorf("configured dshBin %s: %w", o.DshBin, err)
		}
		if isScript(o.DshBin) {
			var sourceRoot string
			// A configured path to the same source CLI must not bypass current-host
			// safety validation merely because it precedes vendor resolution.
			clean := filepath.Clean(o.DshBin)
			if strings.HasSuffix(strings.ToLower(clean), strings.ToLower(filepath.Join("apps", "cli", "lib", "bin.js"))) {
				root := filepath.Dir(filepath.Dir(filepath.Dir(filepath.Dir(clean))))
				sourceRoot = root
				if err := validateLaunchRuntime(root, read); err != nil {
					return Plan{}, LaunchOptions{}, err
				}
			}
			vendorHint := o.VendorDir
			if sourceRoot != "" {
				vendorHint = filepath.Dir(sourceRoot)
			}
			node, err := resolveNodeForVendor(o.NodeBin, vendorHint)
			if err != nil {
				return Plan{}, LaunchOptions{}, err
			}
			if sourceRoot != "" {
				if err := validateSessionRuntimeNode(vendorHint, node); err != nil {
					return Plan{}, LaunchOptions{}, err
				}
			}
			plan.Command = node
			plan.prefixArgs = []string{o.DshBin}
			plan.preloadRoot = sourceRoot
		} else {
			plan.Command = o.DshBin
		}
		plan.Args = buildLaunchArgs(o, port, plan.prefixArgs, plan.preloadRoot)
		plan.Source = "configured " + o.DshBin
		plan.Kind = "configured"
		return plan, o, nil
	}

	if root := resolveHarnessRoot(o); root != "" {
		if err := validateLaunchRuntime(root, read); err != nil {
			return Plan{}, LaunchOptions{}, err
		}
		binJS := filepath.Join(root, "apps", "cli", "lib", "bin.js")
		if _, err := os.Stat(binJS); err != nil {
			return Plan{}, LaunchOptions{}, fmt.Errorf("vendored harness missing bin.js at %s: %w", binJS, err)
		}
		webDist := filepath.Join(root, "apps", "web", "dist", "index.html")
		if _, err := os.Stat(webDist); err != nil {
			return Plan{}, LaunchOptions{}, fmt.Errorf("vendored harness not built (missing %s); run scripts/build-harness.ps1", webDist)
		}
		vendorDir := filepath.Dir(root)
		node, err := resolveNodeForVendor(o.NodeBin, vendorDir)
		if err != nil {
			return Plan{}, LaunchOptions{}, err
		}
		if err := validateSessionRuntimeNode(vendorDir, node); err != nil {
			return Plan{}, LaunchOptions{}, err
		}
		plan.Command = node
		plan.prefixArgs = []string{binJS}
		plan.preloadRoot = root
		plan.Args = buildLaunchArgs(o, port, plan.prefixArgs, plan.preloadRoot)
		plan.Source = "vendor " + binJS
		plan.Kind = "source"
		return plan, o, nil
	}

	if bin, err := lookPath("dsh"); err == nil {
		plan.Command = bin
		plan.Args = buildLaunchArgs(o, port, nil, "")
		plan.Source = "PATH " + bin
		plan.Kind = "PATH"
		return plan, o, nil
	}

	if !o.AllowNpx {
		return Plan{}, LaunchOptions{}, errors.New("vendored harness not found; set WHALEISLE_VENDOR or run scripts/build-harness.ps1")
	}

	node, err := resolveNode(o.NodeBin)
	if err != nil {
		return Plan{}, LaunchOptions{}, err
	}
	npx, err := resolveNpx(node)
	if err != nil {
		return Plan{}, LaunchOptions{}, err
	}
	version := o.Version
	if version == "" {
		version = "latest"
	}
	spec := npmPackage + "@" + version
	plan.Command = npx
	plan.prefixArgs = []string{"--yes", spec}
	plan.Args = buildLaunchArgs(o, port, plan.prefixArgs, "")
	plan.Source = "npx " + spec
	plan.Kind = "npx"
	return plan, o, nil
}

// Only the generated desktop overlay on a known source CLI opts into this
// preload. Configured executable/PATH/npx launchers retain their contract.
func nativeTaskPreload(o LaunchOptions, root string) []string {
	if root == "" {
		return nil
	}
	for _, patch := range o.PatchFiles {
		if filepath.Base(patch) != "desktop-proactive.patch.yml" {
			continue
		}
		module := filepath.Join(filepath.Dir(patch), "proactive-provenance.mjs")
		if abs, err := filepath.Abs(module); err == nil {
			module = abs
		}
		if info, err := os.Stat(module); err == nil && info.Mode().IsRegular() {
			p := filepath.ToSlash(module)
			if !strings.HasPrefix(p, "/") {
				p = "/" + p
			}
			fileURL := (&url.URL{Scheme: "file", Path: p}).String()
			if o.DesktopDefaults && os.Getenv("WHALEISLE_FORCE_STARTUP_GC") == "1" {
				return []string{"--expose-gc", "--import", fileURL}
			}
			return []string{"--import", fileURL}
		}
	}
	return nil
}

func resolveHarnessRoot(o LaunchOptions) string {
	if o.HarnessRoot != "" {
		if selected := paths.SelectedHostRuntime(); selected != "" &&
			filepath.Clean(o.HarnessRoot) == filepath.Join(selected, "vendor", "deepseek-harness") {
			return o.HarnessRoot
		}
		if st, err := os.Stat(o.HarnessRoot); err == nil && st.IsDir() {
			return o.HarnessRoot
		}
		return ""
	}
	if o.VendorDir != "" {
		root := filepath.Join(o.VendorDir, "deepseek-harness")
		if st, err := os.Stat(root); err == nil && st.IsDir() {
			return root
		}
	}
	return ""
}

func isScript(path string) bool {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".js", ".mjs", ".cjs":
		return true
	}
	return false
}

func nodeExecutableName() string {
	if runtime.GOOS == "windows" {
		return "node.exe"
	}
	return "node"
}

func selectedHostNode(selected string) (string, error) {
	node := filepath.Join(selected, "node", nodeExecutableName())
	if st, err := os.Stat(node); err != nil || !st.Mode().IsRegular() {
		return "", fmt.Errorf("selected Host runtime is missing its bundled Node: %s", node)
	}
	return node, nil
}

func resolveNode(configured string) (string, error) {
	return resolveNodeForVendor(configured, "")
}

func resolveNodeForVendor(configured, vendorDir string) (string, error) {
	if configured != "" {
		if _, err := os.Stat(configured); err != nil {
			return "", fmt.Errorf("configured nodeBin %s: %w", configured, err)
		}
		if strings.Contains(strings.ToLower(configured), "electron") {
			return "", fmt.Errorf("configured nodeBin looks like Electron: %s", configured)
		}
		return configured, nil
	}
	if selected := paths.SelectedHostRuntime(); selected != "" {
		return selectedHostNode(selected)
	}
	name := nodeExecutableName()
	if nodeDir := strings.TrimSpace(os.Getenv(paths.EnvNodeDir)); nodeDir != "" {
		candidate := filepath.Join(nodeDir, name)
		st, err := os.Stat(candidate)
		if err != nil || !st.Mode().IsRegular() {
			return "", fmt.Errorf("%s node missing: %s", paths.EnvNodeDir, candidate)
		}
		if strings.Contains(strings.ToLower(candidate), "electron") {
			return "", fmt.Errorf("%s looks like Electron: %s", paths.EnvNodeDir, candidate)
		}
		return candidate, nil
	}
	if vendorDir != "" {
		sibling := filepath.Join(filepath.Dir(filepath.Clean(vendorDir)), "node", name)
		if st, err := os.Stat(sibling); err == nil && st.Mode().IsRegular() && !strings.Contains(strings.ToLower(sibling), "electron") {
			return sibling, nil
		}
	}
	// Packaged Host runs with its matching bundled Node before any unrelated
	// PATH installation. A fresh native runtime install must work without
	// changing the user's PATH or requiring a separate global Node install.
	bases := []string{}
	if exe, err := os.Executable(); err == nil {
		exeDir := filepath.Dir(exe)
		bases = append(bases, exeDir)
		if strings.EqualFold(filepath.Base(exeDir), "bin") {
			bases = append(bases, filepath.Dir(exeDir))
		}
	}
	if wd, err := os.Getwd(); err == nil {
		bases = append(bases, wd)
	}
	if strings.TrimSpace(os.Getenv(paths.EnvVendor)) == "" {
		for _, base := range bases {
			if dir := paths.BundledHostRuntimeDir(base); dir != "" {
				return filepath.Join(base, dir, "node", name), nil
			}
		}
	}
	for _, base := range bases {
		candidate := filepath.Join(base, "runtime", "node", name)
		if st, err := os.Stat(candidate); err == nil && st.Mode().IsRegular() {
			return candidate, nil
		}
	}
	if bin, err := lookPath("node"); err == nil {
		if !strings.Contains(strings.ToLower(bin), "electron") {
			return bin, nil
		}
	}
	if runtime.GOOS == "windows" {
		for _, dir := range []string{
			`C:\Program Files\nodejs`,
			`C:\Program Files (x86)\nodejs`,
		} {
			candidate := filepath.Join(dir, "node.exe")
			if _, err := os.Stat(candidate); err == nil {
				return candidate, nil
			}
		}
	}
	return "", errors.New("Node.js 22.19+ is required to run DeepSeek Harness; install it or set nodeBin")
}

func resolveNpx(node string) (string, error) {
	dir := filepath.Dir(node)
	names := []string{"npx"}
	if runtime.GOOS == "windows" {
		names = []string{"npx.cmd", "npx.exe"}
	}
	for _, name := range names {
		candidate := filepath.Join(dir, name)
		if _, err := os.Stat(candidate); err == nil {
			return candidate, nil
		}
	}
	for _, name := range names {
		if bin, err := lookPath(name); err == nil {
			return bin, nil
		}
	}
	return "", fmt.Errorf("npx was not found next to %s; install dsh with `npm i -g %s` or set dshBin", node, npmPackage)
}

// childEnv is the parent environment with DSH_HOME / DSH_HARNESS_ROOT set
// and Electron's node switch removed.
func childEnv(o LaunchOptions) []string {
	env := make([]string, 0, len(os.Environ())+5)
	hasCompileCache := false
	for _, kv := range os.Environ() {
		key, _, _ := strings.Cut(kv, "=")
		if o.DesktopDefaults && (strings.EqualFold(key, "DSHD_WHALE_UI_ENABLED") || strings.EqualFold(key, "DSHD_WHALE_UI_HOST") ||
			strings.EqualFold(key, "DSHD_DEEPSEEK_TOOLS_ENABLED")) {
			continue
		}
		switch strings.ToUpper(key) {
		case "DSH_HOME", "DSH_HARNESS_ROOT", "ELECTRON_RUN_AS_NODE", "ELECTRON_NO_ASAR",
			"DSH_DESKTOP_INSTALL_URL", "DSH_DESKTOP_INSTALL_TOKEN",
			"DSHD_TASK_CONTROL_TOKEN", "DSHD_PLATFORM_TOKEN", "DSHD_DSHBOT_ENABLED", "DSHD_SCHEDULE_ENABLED":
			continue
		case "NODE_COMPILE_CACHE":
			hasCompileCache = true
		}
		env = append(env, kv)
	}
	for _, kv := range o.ExtraEnv {
		key, _, _ := strings.Cut(kv, "=")
		if strings.EqualFold(key, "NODE_COMPILE_CACHE") {
			hasCompileCache = true
			break
		}
	}
	if o.Home != "" {
		env = append(env, "DSH_HOME="+o.Home)
		if !hasCompileCache {
			env = append(env, "NODE_COMPILE_CACHE="+filepath.Join(o.Home, "node-compile-cache"))
		}
	}
	if root := resolveHarnessRoot(o); root != "" {
		env = append(env, "DSH_HARNESS_ROOT="+root)
	}
	env = append(env, "npm_config_yes=true", "npm_config_update_notifier=false")
	if o.DesktopDefaults && o.WhaleUIHost != "" {
		// The DeepSeek application API rows sit in the Host composition behind
		// this gate; a bare `dsh web` start leaves them unmounted.
		env = append(env, "DSHD_WHALE_UI_ENABLED=1", "DSHD_WHALE_UI_HOST="+o.WhaleUIHost, "DSHD_DEEPSEEK_TOOLS_ENABLED=1")
	}
	env = append(env, o.ExtraEnv...)
	return env
}

// FreePort returns the first port from start on host that accepts a listener.
func FreePort(host string, start int) (int, error) {
	return freePort(host, start, nil)
}

func freePort(host string, start int, reserved []int) (int, error) {
	for port := start; port < start+portScanRange && port <= 65535; port++ {
		if slices.Contains(reserved, port) {
			continue
		}
		l, err := net.Listen("tcp", net.JoinHostPort(host, strconv.Itoa(port)))
		if err == nil {
			l.Close()
			return port, nil
		}
	}
	return 0, fmt.Errorf("no free port in %d-%d on %s", start, start+portScanRange-1, host)
}

// readyLine matches the line dsh web prints once it serves.
var readyLine = regexp.MustCompile(`dsh web:\s*(https?://\S+)`)

// ParseReady returns the URL in a `dsh web: <url>` line.
func ParseReady(line string) (string, bool) {
	m := readyLine.FindStringSubmatch(line)
	if m == nil {
		return "", false
	}
	return m[1], true
}
