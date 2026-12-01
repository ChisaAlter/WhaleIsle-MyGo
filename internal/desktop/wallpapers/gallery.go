package wallpapers

import (
	"os"
	"path/filepath"
	"strings"
)

// ListFiles returns raster image paths directly under dirs (non-recursive).
// Missing or unreadable directories are skipped.
func ListFiles(dirs ...string) []string {
	var out []string
	seen := map[string]struct{}{}
	for _, dir := range dirs {
		dir = strings.TrimSpace(dir)
		if dir == "" {
			continue
		}
		ents, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, e := range ents {
			if e.IsDir() {
				continue
			}
			name := e.Name()
			ext := strings.ToLower(filepath.Ext(name))
			switch ext {
			case ".png", ".jpg", ".jpeg", ".webp", ".bmp", ".gif":
			default:
				continue
			}
			full := filepath.Join(dir, name)
			if _, ok := seen[full]; ok {
				continue
			}
			seen[full] = struct{}{}
			out = append(out, full)
		}
	}
	return out
}
