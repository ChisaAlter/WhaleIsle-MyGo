package pluginslots

import (
	"bytes"
	_ "embed"
	"fmt"
	"os"
	"path/filepath"
)

const PackageName = "whaleisle-desktop-plugin-views"

//go:embed client.js
var clientSource []byte

//go:embed keyboard.js
var keyboardSource []byte

//go:embed shortcut_import.js
var shortcutImportSource []byte

//go:embed document_viewer.js
var documentViewerSource []byte

var (
	packagedClientBytes = func() []byte {
		out := make([]byte, 0, len(keyboardSource)+len(shortcutImportSource)+len(documentViewerSource)+len(clientSource))
		out = append(out, keyboardSource...)
		out = append(out, shortcutImportSource...)
		out = append(out, documentViewerSource...)
		out = append(out, clientSource...)
		return out
	}()
	packagedFiles = []struct {
		name string
		data []byte
	}{
		{
			name: "package.json",
			data: []byte(`{"name":"whaleisle-desktop-plugin-views","version":"1.0.0","type":"module","main":"index.js","exports":{".":"./index.js","./client":"./client.js","./package.json":"./package.json"},"dsh":{"client":{"platform":"web","inject":["@deepseek-ai/dsh-client-shortcuts","@deepseek-ai/dsh-client-ui-layout","@deepseek-ai/dsh-client-ui-sidebar","@deepseek-ai/dsh-client-ui-settings-general","@deepseek-ai/dsh-client-ui-sidebar-documentpreview","@deepseek-ai/dsh-client-ui-workspace"],"external":["react"]}}}`),
		},
		{
			name: "index.js",
			data: []byte("export const name = 'whaleisle-desktop-plugin-views';\nexport function apply() {}\n"),
		},
		{
			name: "client.js",
			data: packagedClientBytes,
		},
		{
			name: "desktop-plugin-views.patch.yml",
			data: []byte("- insert:\n    - id: whaleisle-desktop-plugin-views\n      name: whaleisle-desktop-plugin-views\n"),
		},
	}
)

func packagedClientSource() []byte {
	return packagedClientBytes
}

// Prepare adds an application-owned client adapter; user/vendor files are untouched.
func Prepare(profile string) (string, error) {
	if profile == "" {
		return "", fmt.Errorf("plugin views: profile required")
	}
	dir := filepath.Join(profile, "node_modules", PackageName)
	patch := filepath.Join(dir, "desktop-plugin-views.patch.yml")
	dirReady := false
	for _, entry := range packagedFiles {
		target := filepath.Join(dir, entry.name)
		if existing, err := os.ReadFile(target); err == nil && bytes.Equal(existing, entry.data) {
			continue
		}
		if !dirReady {
			if err := os.MkdirAll(dir, 0o755); err != nil {
				return "", err
			}
			dirReady = true
		}
		if err := os.WriteFile(target, entry.data, 0o644); err != nil {
			return "", err
		}
	}
	return patch, nil
}
