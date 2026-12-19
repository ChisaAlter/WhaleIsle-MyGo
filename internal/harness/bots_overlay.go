package harness

import (
	_ "embed"
	"encoding/json"
	"net/url"
	"path/filepath"
	"strings"
)

//go:embed mygo-bots.mjs
var mygoBotsModule string

//go:embed mygo-bots-ask-participant.mjs
var mygoBotsAskParticipantPiece string

// writeMygoBotsOverlay mounts the thin native-bots bridge as a profile-local
// overlay plugin, mirroring writeCaptainOverlay. The module only registers
// prompt sections, the capability guard, model routing hooks and the memory
// tools that forward to /desktop/bots; all rules live in Go.
func writeMygoBotsOverlay(o PrepareOptions) (string, error) {
	entry, err := writeRawOverlay(o.ProfileDir, "mygo-bots", "index.mjs", mygoBotsModule)
	if err != nil {
		return "", err
	}
	// The room preset's restrict piece resolves as mygo-bots/ask-participant
	// through the overlay's own package exports.
	if _, err := writeRawOverlay(o.ProfileDir, "mygo-bots", "ask-participant.mjs", mygoBotsAskParticipantPiece); err != nil {
		return "", err
	}
	manifest := `{"name":"mygo-bots","version":"1.0.0","type":"module","main":"index.mjs","exports":{".":"./index.mjs","./ask-participant":"./ask-participant.mjs"}}`

	if _, err := writeRawOverlay(o.ProfileDir, "mygo-bots", "package.json", manifest); err != nil {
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
	return writeRawOverlay(o.ProfileDir, "mygo-bots", "desktop-bots.patch.yml", "- insert:\n    - id: mygo-bots\n      name: "+string(module)+"\n")
}
