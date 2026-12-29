package harness

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
)

// VerifiedScheduleBulkCleanup recognizes the shipped schedule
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
	var pair [2]string
	for i, name := range []string{"index.js", "typert.host.js"} {
		data, err := os.ReadFile(filepath.Join(lib, name))
		if err != nil {
			return false
		}
		digest := sha256.Sum256(data)
		pair[i] = hex.EncodeToString(digest[:])
	}
	return verifiedSchedulePair(pair)
}

func verifiedSchedulePair(pair [2]string) bool {
	switch pair {
	case [2]string{"f06a57f6fd5d7b0d2666b4d1b1a27d96aa3035a66de40ad2fc9cef3eba580040", "2ae54ae911cf1e454873f15c95c7e4162f21588703acdc6c7275847e5667f831"},
		[2]string{"4b0dd6d5374c536f6c4a8914835dc26c3fa42add8a62a2deea01fcf9b8e32435", "6ad9f89cbb74b45739766cb69212f3cc8470a6057db726d41ff70bd70254cce0"}:
		return true
	}
	return false
}
