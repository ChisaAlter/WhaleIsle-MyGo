package harness

import (
	_ "embed"
	"encoding/json"
	"net/url"
	"path/filepath"
	"strings"
)

//go:embed captain-tools.mjs
var captainToolsModule string

// writeCaptainOverlay mounts the thin work-item bridge as a profile-local
// overlay plugin, mirroring writeProactiveOverlay. The module only registers
// agent-facing tools that forward to /desktop/captain; all rules live in Go.
func writeCaptainOverlay(o PrepareOptions) (string, error) {
	entry, err := writeRawOverlay(o.ProfileDir, "mygo-captain", "index.mjs", captainToolsModule)
	if err != nil {
		return "", err
	}
	manifest := `{"name":"mygo-captain-items","version":"1.0.0","type":"module","main":"index.mjs"}`
	if _, err := writeRawOverlay(o.ProfileDir, "mygo-captain", "package.json", manifest); err != nil {
		return "", err
	}
	entry, err = filepath.Abs(entry)
	if err != nil {
		return "", err
	}
	path := filepath.ToSlash(entry)
	if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	module, _ := json.Marshal((&url.URL{Scheme: "file", Path: path}).String())
	return writeRawOverlay(o.ProfileDir, "mygo-captain", "desktop-captain.patch.yml", "- insert:\n    - id: mygo-captain-items\n      name: "+string(module)+"\n")
}
