package harness

import (
	"bytes"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"whaleisle/internal/startuprec"
	"whaleisle/internal/startuptrace"
)

// DesktopPlugin describes one vendor package mounted via junction + --patch.
type DesktopPlugin struct {
	// VendorName is the directory under runtime/vendor/.
	VendorName string
	// Package is the npm name written into the overlay insert.
	Package string
	// InsertID is the cordis insert id.
	InsertID string
	// OverlayFile is the filename under desktop-plugins/<OverlayDir>/.
	OverlayFile string
	// OverlayDir is the subdirectory under desktop-plugins/ (often VendorName).
	OverlayDir string
	// ModuleLink is the path under profile node_modules/ (may be scoped).
	ModuleLink string
	// Required fails Prepare when the vendor copy is missing.
	Required bool
	// GateEnv, when set, is the environment variable that must equal "1" for
	// the insert to be enabled: the row exists in every start, but the gate
	// decides whether the plugin mounts.
	GateEnv string
}

// PrepareOptions selects which optional desktop plugins to mount.
type PrepareOptions struct {
	DisabledPlugins []string
	// VendorDir defaults to paths resolved by the caller.
	VendorDir string
	// ProfileDir is dsh-home/profiles/web.
	ProfileDir string
	Dshbot     bool
	Whale      bool
	// NativeBots mounts the mygo-bots bridge overlay instead of the vendored
	// dshbot plugin; the caller clears Dshbot in that case, so the two never
	// coexist.
	NativeBots bool
	// Remote defaults to true when RemoteSet is false (Electron default ON).
	Remote    bool
	RemoteSet bool
	// SkipUserPlugins omits the session-search overlay (Electron skip starts).
	SkipUserPlugins bool
	// DshHome is used by the session-search overlay (session-query.sqlite).
	DshHome string
	// HarnessRoot locates the market fork package for a node_modules junction.
	HarnessRoot string
	// Private fixture seam; production derives the runtime beside the executable.
	officeRuntimeDir    string
	officeRuntimeDigest string
}

// builtinPlugins are always mounted when present (Electron always-on built-ins
// that ship in runtime/vendor). Separate desktop-owned overlays are handled in
// extraOverlays, including the verified independent Office carrier.
func builtinPlugins() []DesktopPlugin {
	return []DesktopPlugin{
		{
			VendorName:  "dsh-task-control",
			Package:     "dsh-task-control",
			InsertID:    "dsh-task-control",
			OverlayFile: "desktop-task-control.patch.yml",
			OverlayDir:  "dsh-task-control",
			ModuleLink:  "dsh-task-control",
			Required:    true,
		},
		{
			VendorName:  "dsh-platform-session",
			Package:     "dsh-platform-session",
			InsertID:    "dsh-platform-session",
			OverlayFile: "desktop-platform-session.patch.yml",
			OverlayDir:  "dsh-platform-session",
			ModuleLink:  "dsh-platform-session",
			Required:    true,
		},
		{
			VendorName:  "dsh-usage-panel",
			Package:     "dsh-usage-panel",
			InsertID:    "usage-stats",
			OverlayFile: "desktop-usage-panel.patch.yml",
			OverlayDir:  "dsh-usage-panel",
			ModuleLink:  "dsh-usage-panel",
			Required:    true,
		},
		{
			VendorName:  "dsh-im",
			Package:     "@xmanrui/dsh-im",
			InsertID:    "xmanrui-dsh-im",
			OverlayFile: "desktop-dsh-im.patch.yml",
			OverlayDir:  "dsh-im",
			ModuleLink:  filepath.Join("@xmanrui", "dsh-im"),
			Required:    true,
		},
		{
			// Gated on the same flag launch.go sets, like 本体's base-bundle row.
			// Newer runtimes (0.2.2-rc.5+) already declare `- id: dsh-deepseek-tools`
			// in packages/bundle/base/cordis.patch.yml; when present there, Prepare
			// still creates the profile node_modules junction so the base row
			// resolves, and omits the duplicate --patch overlay. Older runtimes
			// without that base row keep receiving the gated overlay. An absent
			// vendor copy leaves the gate inert instead of failing the start.
			VendorName:  "dsh-deepseek-tools",
			Package:     "dsh-deepseek-tools",
			InsertID:    "dsh-deepseek-tools",
			OverlayFile: "desktop-deepseek-tools.patch.yml",
			OverlayDir:  "dsh-deepseek-tools",
			ModuleLink:  "dsh-deepseek-tools",
			GateEnv:     "DSHD_DEEPSEEK_TOOLS_ENABLED",
		},
		{
			VendorName:  "dsh-engineering-policy",
			Package:     "dsh-engineering-policy",
			InsertID:    "dsh-engineering-policy",
			OverlayFile: "desktop-engineering-policy.patch.yml",
			OverlayDir:  "dsh-engineering-policy",
			ModuleLink:  "dsh-engineering-policy",
		},
	}
}

func resolveVendorACP(vendorDir string) (DesktopPlugin, bool) {
	if _, err := os.Stat(filepath.Join(vendorDir, "dsh-acp-agents", "package.json")); err == nil {
		return DesktopPlugin{VendorName: "dsh-acp-agents", Package: "dsh-acp-agents", InsertID: "dsh-acp-agents", ModuleLink: "dsh-acp-agents", OverlayDir: "dsh-acp", OverlayFile: "desktop-acp.patch.yml", Required: true}, true
	}
	if _, err := os.Stat(filepath.Join(vendorDir, "dsh-acp", "package.json")); err == nil {
		return DesktopPlugin{VendorName: "dsh-acp", Package: "dsh-acp-agents", InsertID: "dsh-acp-agents", ModuleLink: "dsh-acp-agents", OverlayDir: "dsh-acp", OverlayFile: "desktop-acp.patch.yml", Required: true}, true
	}
	return DesktopPlugin{}, false
}

func optionalPlugins(o PrepareOptions) []DesktopPlugin {
	remote := true
	if o.RemoteSet {
		remote = o.Remote
	}
	var out []DesktopPlugin
	if acp, ok := resolveVendorACP(o.VendorDir); ok {
		out = append(out, acp)
	}
	if o.Dshbot && !o.NativeBots {
		out = append(out, DesktopPlugin{
			VendorName:  "dshbot",
			Package:     "dshbot",
			InsertID:    "dsh-bot",
			OverlayFile: "desktop-dshbot.patch.yml",
			OverlayDir:  "dshbot",
			ModuleLink:  "dshbot",
			Required:    true,
		})
	}
	if o.Whale {
		out = append(out, DesktopPlugin{
			VendorName:  "dsh-whale",
			Package:     "dsh-whale",
			InsertID:    "dsh-whale",
			OverlayFile: "desktop-dsh-whale.patch.yml",
			OverlayDir:  "dsh-whale",
			ModuleLink:  "dsh-whale",
			Required:    true,
		})
	}
	if remote {
		out = append(out, DesktopPlugin{
			VendorName:  "dsh-remote",
			Package:     "dsh-remote",
			InsertID:    "dsh-remote",
			OverlayFile: "desktop-dsh-remote.patch.yml",
			OverlayDir:  "dsh-remote",
			ModuleLink:  "dsh-remote",
			Required:    true,
		})
	}
	return out
}

// Prepare mounts desktop plugins into the web profile: junctions under
// node_modules and --patch overlay YAML files. Returns absolute overlay
// paths in Electron push order (built-ins, then optionals).
func Prepare(o PrepareOptions) ([]string, error) {
	if o.VendorDir == "" || o.ProfileDir == "" {
		return nil, fmt.Errorf("harness: VendorDir and ProfileDir are required")
	}
	endDisabled := startuptrace.Begin("profile.disabled_plugins")
	err := (startuprec.OfflinePlugins{ProfileDir: o.ProfileDir}).ApplyDisabled(o.DisabledPlugins)
	endDisabled()
	if err != nil {
		return nil, fmt.Errorf("disabled plugins: %w", err)
	}
	plugins := append(builtinPlugins(), optionalPlugins(o)...)
	// Every junction is created before any overlay is written: both loops keep
	// Electron push order, and the split makes profile staging measurable.
	endLinks := startuptrace.Begin("profile.links")
	if err := os.MkdirAll(filepath.Join(o.ProfileDir, "node_modules"), 0o755); err != nil {
		endLinks()
		return nil, err
	}
	errs := make([]error, len(plugins))
	var wg sync.WaitGroup
	for i, plugin := range plugins {
		wg.Add(1)
		go func(idx int, p DesktopPlugin) {
			defer wg.Done()
			source := filepath.Join(o.VendorDir, p.VendorName)
			if p.ModuleLink == "dsh-acp-agents" {
				if err := validateVendorACP(source); err != nil {
					errs[idx] = err
					return
				}
			}
			if _, err := os.Stat(filepath.Join(source, "package.json")); err != nil {
				if p.Required {
					errs[idx] = fmt.Errorf("desktop plugin %s: missing package.json under %s", p.VendorName, source)
				}
				return
			}
			link := filepath.Join(o.ProfileDir, "node_modules", p.ModuleLink)
			if _, err := EnsureDirectoryLink(source, link); err != nil {
				errs[idx] = fmt.Errorf("junction %s: %w", p.VendorName, err)
			}
		}(i, plugin)
	}
	wg.Wait()
	endLinks()
	for _, err := range errs {
		if err != nil {
			return nil, err
		}
	}
	endOverlays := startuptrace.Begin("profile.overlays")
	defer endOverlays()
	baseIDs := baseBundleDeclaredIDs(o)
	var patches []string
	for _, p := range plugins {
		source := filepath.Join(o.VendorDir, p.VendorName)
		if _, err := os.Stat(filepath.Join(source, "package.json")); err != nil {
			continue
		}
		if baseIDs[p.InsertID] {
			_ = os.Remove(filepath.Join(o.ProfileDir, "desktop-plugins", p.OverlayDir, p.OverlayFile))
			continue
		}
		var overlayPath string
		var err error
		if p.VendorName == "dshbot" {
			overlayPath, err = writeDshbotRoomOverlay(o, p)
		} else {
			overlayPath, err = writeInsertOverlay(o.ProfileDir, p)
		}
		if err != nil {
			return nil, err
		}
		patches = append(patches, overlayPath)
	}
	extra, err := extraOverlays(o)
	if err != nil {
		return nil, err
	}
	return append(patches, extra...), nil
}

func validateVendorACP(source string) error {
	required := []string{"lib/index.js", "lib/presets.js"}
	if _, err := os.Stat(filepath.Join(source, "lib", "acp-session.js")); err == nil {
		required = append(required, "lib/agent-runtime.js", "lib/acp-session.js", "lib/acp-turn.js", "lib/acp-session-handlers.js",
			"lib/agent-auth.js", "lib/llm-adapter.js", "lib/mcp-server.js", "lib/vendor/agent-runtime.cjs", "lib/vendor/mcp-bridge.cjs", "client/client.js")
	} else if !os.IsNotExist(err) {
		return fmt.Errorf("inspect ACP runtime: %w", err)
	} else if filepath.Base(source) == "dsh-acp-agents" {
		required = append(required, "lib/acp-driver.js", "lib/auth-manager.js")
	} else {
		required = append(required, "lib/t3-runtime.js", "lib/t3-session.js", "lib/t3-auth.js", "lib/mcp-server.js", "lib/vendor/t3.cjs", "lib/vendor/t3-mcp-bridge.cjs")
	}
	for _, name := range required {
		info, err := os.Stat(filepath.Join(source, filepath.FromSlash(name)))
		if err != nil {
			return fmt.Errorf("incomplete ACP runtime: %s: %w", name, err)
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("incomplete ACP runtime: %s is not a regular file", name)
		}
	}
	return nil
}

func writeInsertOverlay(profileDir string, p DesktopPlugin) (string, error) {
	dir := filepath.Join(profileDir, "desktop-plugins", p.OverlayDir)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	path := filepath.Join(dir, p.OverlayFile)
	contents := overlayYAML(p)
	if existing, err := os.ReadFile(path); err == nil && string(existing) == contents {
		return path, nil
	}
	if err := writeFileAtomic(path, []byte(contents), 0o644); err != nil {
		return "", err
	}
	return path, nil
}

func writeFileAtomic(path string, data []byte, perm os.FileMode) error {
	f, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".tmp-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmp)
		}
	}()
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Chmod(perm); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		return err
	}
	cleanup = false
	return nil
}

func overlayYAML(p DesktopPlugin) string {
	var b strings.Builder
	b.WriteString("# Desktop-managed overlay passed to EVERY start via --patch.\n")
	b.WriteString("# Regenerated on every start; do not edit.\n")
	b.WriteString("- insert:\n")
	b.WriteString("    - id: ")
	b.WriteString(p.InsertID)
	b.WriteByte('\n')
	b.WriteString("      name: ")
	b.WriteString(quoteYAMLString(p.Package))
	b.WriteByte('\n')
	if p.GateEnv != "" {
		// The row exists in every start; this expression decides whether the
		// plugin mounts, so a plain `dsh web` start never loads it.
		b.WriteString("      disabled: !!js \"process.env.")
		b.WriteString(p.GateEnv)
		b.WriteString(" !== '1'\"\n")
	}
	b.WriteByte('\n')
	return b.String()
}

func quoteYAMLString(s string) string {
	// Mirror Electron's JSON.stringify for the name field.
	escaped := strings.ReplaceAll(s, `\`, `\\`)
	escaped = strings.ReplaceAll(escaped, `"`, `\"`)
	return `"` + escaped + `"`
}

type cordisInsertIDsCacheEntry struct {
	size        int64
	modTimeNano int64
	raw         []byte
	ids         map[string]bool
}

var cordisInsertIDsCache struct {
	mu      sync.Mutex
	entries map[string]cordisInsertIDsCacheEntry
}

func baseBundleDeclaredIDs(o PrepareOptions) map[string]bool {
	harnessRoot := o.HarnessRoot
	if harnessRoot == "" && o.VendorDir != "" {
		harnessRoot = filepath.Join(o.VendorDir, "deepseek-harness")
	}
	if harnessRoot == "" {
		return nil
	}
	ids := make(map[string]bool)
	for _, bundle := range []string{"base", "web-app"} {
		maps.Copy(ids, bundleInsertIDs(filepath.Join(harnessRoot, "packages", "bundle", bundle, "cordis.patch.yml")))
	}
	return ids
}

func bundleInsertIDs(patchPath string) map[string]bool {
	info, err := os.Stat(patchPath)
	if err != nil {
		return nil
	}
	size, modTimeNano := info.Size(), info.ModTime().UnixNano()
	data, err := os.ReadFile(patchPath)
	if err != nil {
		return nil
	}
	cordisInsertIDsCache.mu.Lock()
	if cached, ok := cordisInsertIDsCache.entries[patchPath]; ok && cached.size == size && cached.modTimeNano == modTimeNano && bytes.Equal(data, cached.raw) {
		cordisInsertIDsCache.mu.Unlock()
		return cached.ids
	}
	cordisInsertIDsCache.mu.Unlock()

	ids := parseCordisInsertIDs(string(data))
	if afterInfo, statErr := os.Stat(patchPath); statErr == nil && afterInfo.Size() == size && afterInfo.ModTime().UnixNano() == modTimeNano {
		cordisInsertIDsCache.mu.Lock()
		if cordisInsertIDsCache.entries == nil {
			cordisInsertIDsCache.entries = make(map[string]cordisInsertIDsCacheEntry, 2)
		}
		cordisInsertIDsCache.entries[patchPath] = cordisInsertIDsCacheEntry{
			size:        size,
			modTimeNano: modTimeNano,
			raw:         data,
			ids:         ids,
		}
		cordisInsertIDsCache.mu.Unlock()
	}
	return ids
}

func parseCordisInsertIDs(content string) map[string]bool {
	ids := map[string]bool{}
	inInsert := false
	itemIndent := -1
	for _, rawLine := range strings.Split(content, "\n") {
		cleaned := strings.TrimRight(rawLine, "\r")
		trimmed := strings.TrimSpace(cleaned)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		indent := 0
		for indent < len(cleaned) && cleaned[indent] == ' ' {
			indent++
		}
		if indent == 0 && !strings.HasPrefix(cleaned, "\t") && strings.HasPrefix(cleaned, "-") {
			rest := strings.TrimSpace(strings.TrimPrefix(cleaned, "-"))
			inInsert = strings.HasPrefix(rest, "insert:")
			itemIndent = -1
			continue
		}
		if !inInsert {
			continue
		}
		if strings.HasPrefix(trimmed, "-") && itemIndent < 0 {
			itemIndent = indent
		}
		if indent != itemIndent {
			continue
		}
		rest, ok := strings.CutPrefix(trimmed, "- id:")
		if !ok {
			continue
		}
		rest = strings.TrimSpace(rest)
		if rest == "" {
			continue
		}
		var val string
		switch rest[0] {
		case '\'', '"':
			q := rest[0]
			if end := strings.IndexByte(rest[1:], q); end >= 0 {
				val = rest[1 : 1+end]
			}
		default:
			if idx := strings.IndexByte(rest, '#'); idx >= 0 {
				rest = strings.TrimSpace(rest[:idx])
			}
			val = rest
		}
		if val != "" {
			ids[val] = true
		}
	}
	return ids
}
