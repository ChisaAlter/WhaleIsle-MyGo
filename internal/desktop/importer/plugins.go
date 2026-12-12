package importer

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"whaleisle/internal/harness/installctrl"
)

// PluginInstaller must use the confirmed destination and must not auto-approve builds.
type PluginInstaller func(context.Context, CatalogItem, string) PluginInstallResult

type PluginInstallResult struct {
	OK    bool
	Error string
	Log   string
}

type PluginResult struct {
	Name   string
	Status string
	Reason string
	Error  string
	Log    string
}

// PluginReinstallSpec matches Electron's GitHub and pinned registry channels.
// Empty means unsupported; never pass an arbitrary manifest string to the CLI.
func PluginReinstallSpec(name, spec string) string {
	value := strings.TrimSpace(spec)
	if installctrl.IsValidGithubSpec(value) {
		return value
	}
	candidate := name + "@" + value
	if installctrl.RegistryPluginName(candidate) != "" {
		return candidate
	}
	return ""
}

// PluginSkipReason classifies why a scanned plugin cannot be reinstalled
// automatically. PluginSkipNone is the zero value for reinstallable plugins;
// every other value is translated by the launcher into a localized sentence
// with recovery instructions instead of surfacing raw tokens to the UI.
type PluginSkipReason int

const (
	PluginSkipNone PluginSkipReason = iota
	PluginSkipTemplate
	PluginSkipDropped
	PluginSkipLocalSpec
	PluginSkipUnsupported
)

// String returns the internal token for logs and journals. UI code must
// translate the enum value rather than rendering this string.
func (r PluginSkipReason) String() string {
	switch r {
	case PluginSkipTemplate:
		return "template"
	case PluginSkipDropped:
		return "dropped"
	case PluginSkipLocalSpec:
		return "local-spec"
	case PluginSkipUnsupported:
		return "unsupported"
	default:
		return ""
	}
}

func pluginSkipReason(name, spec string) PluginSkipReason {
	switch name {
	case "@deepseek-ai/dsh-base", "@deepseek-ai/dsh-web-app":
		return PluginSkipTemplate
	case "@dsh-external/dsh-genui", "@huanlin/dsh-plugin-yet-another-subagent",
		"dshmarket", "@xmanrui/dsh-im", "dsh-im", "xmanrui-dsh-im",
		"dsh-usage-panel", "dshbot", "dsh-whale", "dsh-remote":
		return PluginSkipDropped
	}
	value := strings.ToLower(strings.TrimSpace(spec))
	for _, prefix := range []string{"file:", "link:", "workspace:"} {
		if strings.HasPrefix(value, prefix) {
			return PluginSkipLocalSpec
		}
	}
	if PluginReinstallSpec(name, spec) == "" {
		return PluginSkipUnsupported
	}
	return PluginSkipNone
}

func readPluginDependencies(home string) (map[string]json.RawMessage, error) {
	file := filepath.Join(home, "profiles", "web", "package.json")
	f, err := os.Open(file)
	if os.IsNotExist(err) {
		return map[string]json.RawMessage{}, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	const limit = 4 << 20
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return nil, err
	}
	if len(data) > limit {
		return nil, fmt.Errorf("plugin manifest exceeds size limit")
	}
	var manifest struct {
		Dependencies map[string]json.RawMessage `json:"dependencies"`
	}
	if err := json.Unmarshal(data, &manifest); err != nil {
		return nil, fmt.Errorf("invalid plugin manifest: %w", err)
	}
	return manifest.Dependencies, nil
}

func pluginInstalled(home, name string) (bool, error) {
	deps, err := readPluginDependencies(home)
	if err != nil {
		return false, err
	}
	if _, ok := deps[name]; ok {
		return true, nil
	}
	// The manifest key need not be a valid package name for a GitHub spec.
	// Do not construct a filesystem path from an unvalidated dependency key.
	if installctrl.RegistryPluginName(name+"@0.0.0") == "" {
		return false, nil
	}
	for _, root := range []string{filepath.Join(home, "profiles", "web", "node_modules"), filepath.Join(home, "plugins"), filepath.Join(home, "user-plugins")} {
		if entryExists(filepath.Join(root, filepath.FromSlash(name)), true) {
			return true, nil
		}
	}
	return false, nil
}

func scanPlugins(src, dst string) []CatalogItem {
	manifest := filepath.Join(src, "profiles", "web", "package.json")
	if !entryExists(manifest, false) {
		// Legacy directory-only plugins have no reproducible source spec.
		var out []CatalogItem
		for _, sub := range []string{"plugins", "user-plugins"} {
			dir := filepath.Join(src, sub)
			entries, err := os.ReadDir(dir)
			if err != nil {
				continue
			}
			for _, entry := range entries {
				if !isSafeDirEntry(entry) {
					continue
				}
				out = append(out, CatalogItem{
					ID: entry.Name(), Label: entry.Name(), Abs: filepath.Join(dir, entry.Name()),
					Conflict:         entryExists(filepath.Join(dst, sub, entry.Name()), true),
					Blocker:          BlockedRejected,
					PluginSkipReason: PluginSkipLocalSpec,
				})
			}
		}
		return out
	}
	deps, err := readPluginDependencies(src)
	if err != nil {
		return nil
	}
	names := make([]string, 0, len(deps))
	for name := range deps {
		names = append(names, name)
	}
	sort.Strings(names)
	var out []CatalogItem
	for _, name := range names {
		var spec string
		_ = json.Unmarshal(deps[name], &spec)
		spec = strings.TrimSpace(spec)
		reason := pluginSkipReason(name, spec)
		blocker := Supported
		if reason != PluginSkipNone {
			blocker = BlockedRejected
		}
		conflict, err := pluginInstalled(dst, name)
		// A broken destination manifest must never imply that overwrite is safe.
		if err != nil {
			conflict = true
		}
		out = append(out, CatalogItem{
			ID: name, Label: name, Spec: spec,
			PluginSkipReason: reason,
			Blocker:          blocker, Conflict: conflict,
		})
	}
	return out
}
