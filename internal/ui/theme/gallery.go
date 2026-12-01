package theme

import (
	"path/filepath"
	"strings"

	"whaleisle/internal/desktop/wallpapers"
)

// WallpaperGalleryDirs returns candidate directories that may hold wallpapers
// (user data wallpapers/, optional resources/wallpapers next to the exe).
func WallpaperGalleryDirs(userData, exeDir string) []string {
	var dirs []string
	if userData = strings.TrimSpace(userData); userData != "" {
		dirs = append(dirs, filepath.Join(userData, "wallpapers"))
	}
	if exeDir = strings.TrimSpace(exeDir); exeDir != "" {
		dirs = append(dirs, filepath.Join(exeDir, "resources", "wallpapers"))
		dirs = append(dirs, filepath.Join(exeDir, "wallpapers"))
	}
	return dirs
}

// ListWallpapers returns image paths under dirs (non-recursive, common raster
// extensions). Missing directories are skipped.
func ListWallpapers(dirs ...string) []string {
	return wallpapers.ListFiles(dirs...)
}
