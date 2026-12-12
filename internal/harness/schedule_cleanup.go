package harness

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
)

// VerifiedScheduleBulkCleanup recognizes the shipped 0.2.2-rc.5 schedule
// service and its Host registration. A version label alone does not establish
// that the selected runtime does one serialized deletion of ended rows.
func VerifiedScheduleBulkCleanup(source string) bool {
	bin, ok := strings.CutPrefix(source, "vendor ")
	if !ok || !filepath.IsAbs(bin) {
		return false
	}
	bin = filepath.Clean(bin)
	root := filepath.Dir(filepath.Dir(filepath.Dir(filepath.Dir(bin))))
	if bin != filepath.Join(root, "apps", "cli", "lib", "bin.js") {
		return false
	}
	lib := filepath.Join(root, "packages", "schedule", "schedule", "lib")
	for _, artifact := range []struct{ name, digest string }{
		{"index.js", "f06a57f6fd5d7b0d2666b4d1b1a27d96aa3035a66de40ad2fc9cef3eba580040"},
		{"typert.host.js", "2ae54ae911cf1e454873f15c95c7e4162f21588703acdc6c7275847e5667f831"},
	} {
		data, err := os.ReadFile(filepath.Join(lib, artifact.name))
		if err != nil {
			return false
		}
		digest := sha256.Sum256(data)
		if hex.EncodeToString(digest[:]) != artifact.digest {
			return false
		}
	}
	return true
}
