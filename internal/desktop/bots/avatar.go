package bots

import (
	"fmt"
	"strings"
	"unicode/utf8"
)

// Catalog avatar rules ported from vendor/dshbot/lib/avatar.js.

// BlobShapes is the frozen blob-shape vocabulary (avatar.js:6).
var BlobShapes = []string{
	"circle", "soft", "square", "pill", "triangle", "hex", "cloud", "drop",
}

// BlobColors is the frozen blob-color vocabulary (avatar.js:10).
var BlobColors = []string{
	"ink", "brown", "red", "orange", "yellow", "green", "teal", "blue", "purple", "pink", "grey",
}

// ImageAvatarMaxChars caps baked image dataUrls (avatar.js:26).
const ImageAvatarMaxChars = 120_000

// AvatarSeedHash mirrors avatarSeedHash (avatar.js:34): hash = hash*31 +
// codePoint, uint32 arithmetic, iterating unicode code points like JS
// for..of does.
func AvatarSeedHash(seed string) uint32 {
	var hash uint32
	for _, r := range seed {
		hash = hash*31 + uint32(r)
	}
	return hash
}

// DefaultBlobAvatar deterministically derives a blob avatar from a seed
// (avatar.js:48).
func DefaultBlobAvatar(seed string) Avatar {
	hash := AvatarSeedHash(seed)
	return Avatar{
		Kind:  "blob",
		Shape: BlobShapes[int(hash)%len(BlobShapes)],
		Color: BlobColors[int(hash/uint32(len(BlobShapes)))%len(BlobColors)],
	}
}

func validImageDataURL(url string) bool {
	lower := strings.ToLower(url)
	return strings.HasPrefix(lower, "data:image/jpeg;base64,") ||
		strings.HasPrefix(lower, "data:image/jpg;base64,") ||
		strings.HasPrefix(lower, "data:image/png;base64,")
}

// AssertImageAvatar validates a baked image record (avatar.js:62).
func AssertImageAvatar(dataURL, crop string) (Avatar, error) {
	url := strings.TrimSpace(dataURL)
	nextCrop := ""
	if crop == "square" || crop == "circle" {
		nextCrop = crop
	}
	if nextCrop == "" {
		return Avatar{}, fmt.Errorf("avatar crop must be circle or square")
	}
	if !validImageDataURL(url) {
		return Avatar{}, fmt.Errorf("avatar image must be a jpeg or png data URL")
	}
	if utf8.RuneCountInString(url) > ImageAvatarMaxChars {
		return Avatar{}, fmt.Errorf("avatar image is too large")
	}
	return Avatar{Kind: "image", DataURL: url, Crop: nextCrop}, nil
}

func containsString(list []string, v string) bool {
	for _, entry := range list {
		if entry == v {
			return true
		}
	}
	return false
}

// NormalizeAvatar validates or replaces an avatar record, falling back to the
// deterministic blob for anything invalid (avatar.js:86 normalizeAvatar).
// A nil/zero avatar yields the default blob for the seed.
func NormalizeAvatar(raw *Avatar, seed string) Avatar {
	if raw != nil && raw.Kind == "image" {
		if valid, err := AssertImageAvatar(raw.DataURL, raw.Crop); err == nil {
			return valid
		}
		return DefaultBlobAvatar(seed)
	}
	if raw != nil && raw.Kind == "blob" &&
		containsString(BlobShapes, raw.Shape) && containsString(BlobColors, raw.Color) {
		return Avatar{Kind: "blob", Shape: raw.Shape, Color: raw.Color}
	}
	return DefaultBlobAvatar(seed)
}
