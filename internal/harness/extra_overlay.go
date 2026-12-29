package harness

import (
	_ "embed"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"whaleisle/internal/desktop/pluginslots"
)

const (
	sessionSearchOverlayFile = "desktop-session-search.patch.yml"
	routeAOverlayFile        = "desktop-route-a.patch.yml"
	hostSafetyOverlayFile    = "desktop-host-safety.patch.yml"
)

func extraOverlays(o PrepareOptions) ([]string, error) {
	safetyPatch, err := writeHostSafetyOverlay(o)
	if err != nil {
		return nil, err
	}
	viewPatch, err := pluginslots.Prepare(o.ProfileDir)
	if err != nil {
		return nil, err
	}
	routeAPatch, err := writeRouteAHostOverlay(o)
	if err != nil {
		return nil, err
	}
	out := []string{safetyPatch, viewPatch, routeAPatch}
	skillPatch, err := writeSkillImportOverlay(o)
	if err != nil {
		return nil, err
	}
	if skillPatch != "" {
		out = append(out, skillPatch)
	}
	mcpPatch, err := writeMCPImportOverlay(o)
	if err != nil {
		return nil, err
	}
	if mcpPatch != "" {
		out = append(out, mcpPatch)
	}
	proactivePatch, err := writeProactiveOverlay(o)
	if err != nil {
		return nil, err
	}
	out = append(out, proactivePatch)
	captainPatch, err := writeCaptainOverlay(o)
	if err != nil {
		return nil, err
	}
	out = append(out, captainPatch)
	if o.NativeBots {
		botsPatch, err := writeMygoBotsOverlay(o)
		if err != nil {
			return nil, err
		}
		out = append(out, botsPatch)
	}
	if !o.SkipUserPlugins {
		p, err := writeSessionSearchOverlay(o)
		if err != nil {
			return nil, err
		}
		if p != "" {
			out = append(out, p)
		}
	}
	office, err := EnsureOfficeOverlay(o)
	if err != nil {
		return nil, err
	}
	if office != "" {
		out = append(out, office)
	}
	extra, err := writeEnvOverlay(o)
	if err != nil {
		return nil, err
	}
	out = append(out, extra...)
	return out, nil
}

// writeRouteAHostOverlay never disables a plugin the released package claims to
// support. A start that silently turns office-to-pdf or speech-to-text-sensevoice
// off because a loader is missing would ship a capability the package pays for
// and cannot run; the packaging step asserts both plugin/engine pairs instead.
func writeRouteAHostOverlay(o PrepareOptions) (string, error) {
	lines := []string{
		"# Desktop-managed Route A overlay passed via --patch.",
		"# Disables background @deepseek-ai/dsh-client-hmr 500ms disk polling while",
		"# retaining client module metadata for on-demand compat views.",
		"- id: client-hmr",
		"  disabled: true",
		"",
	}
	contents := strings.Join(lines, "\n")
	return writeRawOverlay(o.ProfileDir, "route-a", routeAOverlayFile, contents)
}

// writeHostSafetyOverlay mounts the filesystem observation policy the bundled
// composition disables. Upstream 0.2.2 disables it in its own base bundle, which
// leaves a write free to replace a file the session never read and an edit free
// to land on a file that changed since it was read; this row is MyGo's recorded
// deviation from the desktop composition.
func writeHostSafetyOverlay(o PrepareOptions) (string, error) {
	contents := strings.Join([]string{
		"# Desktop-managed overlay passed to every start via --patch.",
		"# Mounts @deepseek-ai/dsh-fs-observation-policy, which the bundled",
		"# composition disables: without it a write overwrites a file the session",
		"# never read and an edit lands on a file that changed since it was read.",
		"# Regenerated on every start; do not edit.",
		"- id: fs-observation-policy",
		"  disabled: false",
		"",
	}, "\n")
	return writeRawOverlay(o.ProfileDir, "host-safety", hostSafetyOverlayFile, contents)
}

// EnvExtraOverlay is a development/QA hook: it names a directory holding one
// complete client plugin package (package.json + index.js + client.js + a
// *.patch.yml insert). The package is linked into the profile's node_modules
// and its patch joins the launch overlays, so the Host loads a real
// third-party plugin through the ordinary loader.
const EnvExtraOverlay = "WHALEISLE_EXTRA_OVERLAY"

func writeEnvOverlay(o PrepareOptions) ([]string, error) {
	dir := strings.TrimSpace(os.Getenv(EnvExtraOverlay))
	if dir == "" {
		return nil, nil
	}
	info, err := os.Stat(dir)
	if err != nil || !info.IsDir() {
		return nil, fmt.Errorf("%s: %q is not a plugin directory", EnvExtraOverlay, dir)
	}
	link := filepath.Join(o.ProfileDir, "node_modules", filepath.Base(dir))
	if _, err := EnsureDirectoryLink(dir, link); err != nil {
		return nil, err
	}
	var patches []string
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	for _, entry := range entries {
		if !entry.IsDir() && strings.HasSuffix(entry.Name(), ".patch.yml") {
			patches = append(patches, filepath.Join(dir, entry.Name()))
		}
	}
	if len(patches) == 0 {
		return nil, fmt.Errorf("%s: %q has no *.patch.yml insert", EnvExtraOverlay, dir)
	}
	return patches, nil
}

func writeSessionSearchOverlay(o PrepareOptions) (string, error) {
	home := strings.TrimSpace(o.DshHome)
	if home == "" {
		return "", nil
	}
	index := filepath.Join(home, "session-query.sqlite")
	posix := filepath.ToSlash(index)
	contents := strings.Join([]string{
		"# Desktop-managed overlay passed to full starts via --patch.",
		"# Enables Web content search (session.search snippets). Skip starts do",
		"# not pass this file. Regenerated on every full start; do not edit.",
		"- id: session-query-sqlite",
		"  config:",
		"    path: " + quoteYAMLString(posix),
		"    openAt: first-search",
		"",
	}, "\n")
	return writeRawOverlay(o.ProfileDir, "session-search", sessionSearchOverlayFile, contents)
}

//go:embed native-http.mjs
var nativeHTTPModule string

func writeOwnerModule(profileDir, overlayDir, contents string) (string, error) {
	if _, err := writeRawOverlay(profileDir, overlayDir, "native-http.mjs", nativeHTTPModule); err != nil {
		return "", err
	}
	return writeRawOverlay(profileDir, overlayDir, "index.mjs", contents)
}

func writeRawOverlay(profileDir, overlayDir, filename, contents string) (string, error) {
	dir := filepath.Join(profileDir, "desktop-plugins", overlayDir)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	path := filepath.Join(dir, filename)
	if existing, err := os.ReadFile(path); err == nil && string(existing) == contents {
		return path, nil
	}
	if err := writeFileAtomic(path, []byte(contents), 0o644); err != nil {
		return "", err
	}
	return path, nil
}
