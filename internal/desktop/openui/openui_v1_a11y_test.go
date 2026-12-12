package openui

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"strings"
	"testing"
)

func TestOpenUIV1EmbeddedAssetsAndAccessibilityContracts(t *testing.T) {
	provBytes, err := os.ReadFile("viewer/provenance.json")
	if err != nil {
		t.Fatalf("read viewer/provenance.json: %v", err)
	}
	var prov struct {
		Runtime                     string `json:"runtime"`
		OriginalApplicationIncluded bool   `json:"originalApplicationIncluded"`
		Assets                      []struct {
			Name   string `json:"name"`
			Bytes  int    `json:"bytes"`
			SHA256 string `json:"sha256"`
		} `json:"assets"`
	}
	if err := json.Unmarshal(provBytes, &prov); err != nil {
		t.Fatalf("unmarshal provenance.json: %v", err)
	}
	if prov.Runtime != "whaleisle-independent-col-v1" || prov.OriginalApplicationIncluded {
		t.Fatalf("unexpected provenance identity: runtime=%q originalIncluded=%v", prov.Runtime, prov.OriginalApplicationIncluded)
	}

	viewerBytes, err := os.ReadFile("viewer/viewer.html")
	if err != nil {
		t.Fatalf("read viewer/viewer.html: %v", err)
	}
	sum := sha256.Sum256(viewerBytes)
	gotDigest := hex.EncodeToString(sum[:])

	var foundViewer bool
	for _, asset := range prov.Assets {
		if asset.Name == "viewer.html" {
			foundViewer = true
			if asset.Bytes != len(viewerBytes) || asset.SHA256 != gotDigest {
				t.Fatalf("viewer.html provenance mismatch: got bytes=%d sha=%s, want bytes=%d sha=%s", len(viewerBytes), gotDigest, asset.Bytes, asset.SHA256)
			}
		}
	}
	if !foundViewer {
		t.Fatal("viewer/provenance.json missing viewer.html entry")
	}

	html := string(viewerBytes)
	for _, required := range []string{
		"--oui-focus-ring:",
		"--oui-focus-halo:",
		":focus-visible",
		".oui-map-viewport",
		".oui-carousel-track",
		"oui-pressable-stack",
		".oui-pressable-backdrop",
		"oui-popover-trigger",
		"oui-popover-trigger-host",
		"Scrollable items",
	} {
		if !strings.Contains(html, required) {
			t.Errorf("embedded viewer/viewer.html missing expected accessibility marker %q", required)
		}
	}
}
