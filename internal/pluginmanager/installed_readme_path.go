package pluginmanager

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

func openReadmeProfile(profile string) (*os.Root, error) {
	volume := readmeLocalVolume(profile)
	if volume == "" {
		return nil, fs.ErrInvalid
	}
	drive, err := os.OpenRoot(volume)
	if err != nil {
		return nil, err
	}
	defer drive.Close()
	rel, err := filepath.Rel(volume, profile)
	if err != nil {
		return nil, err
	}
	return openReadmePlainRoot(drive, rel)
}

// Check each component before opening it. A mapped share or a profile
// junction is not accepted as the local root. Reuse os.Root at each step
// so ordinary path resolution never climbs out of the bound directory.
func openReadmePlainRoot(base *os.Root, relative string) (*os.Root, error) {
	if !filepath.IsLocal(relative) {
		return nil, fs.ErrInvalid
	}
	cur, err := base.OpenRoot(".")
	if err != nil {
		return nil, err
	}
	if clean := filepath.Clean(relative); clean != "." {
		for _, part := range strings.Split(filepath.ToSlash(clean), "/") {
			st, err := cur.Lstat(part)
			if err != nil || !isReadmePlainDirectory(st) {
				cur.Close()
				return nil, fs.ErrInvalid
			}
			next, err := cur.OpenRoot(part)
			cur.Close()
			if err != nil {
				return nil, err
			}
			check, err := next.Stat(".")
			if err != nil || !os.SameFile(st, check) {
				next.Close()
				return nil, fs.ErrInvalid
			}
			cur = next
		}
	}
	return cur, nil
}

func openReadmePackage(modules *os.Root, modulesPath, name string) (*os.Root, error) {
	packagePath := filepath.FromSlash(name)
	parent, leaf := filepath.Dir(packagePath), filepath.Base(packagePath)
	dir, err := openReadmePlainRoot(modules, parent)
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	info, err := dir.Lstat(leaf)
	if err != nil {
		return nil, err
	}
	if isReadmePlainDirectory(info) {
		return openReadmePlainRoot(dir, leaf)
	}
	// pnpm uses links for profile installs. Read only the link metadata and
	// permit its conventional, entirely local store path for the same name.
	// No other symlink, external workspace link or share is opened.
	link, err := dir.Readlink(leaf)
	if err != nil {
		return nil, fs.ErrInvalid
	}
	if !filepath.IsAbs(link) {
		if filepath.VolumeName(link) != "" {
			return nil, fs.ErrInvalid
		}
		link = filepath.Join(modulesPath, parent, link)
	}
	rel, err := filepath.Rel(modulesPath, link)
	if err != nil || !filepath.IsLocal(rel) {
		return nil, fs.ErrInvalid
	}
	pieces := strings.SplitN(filepath.ToSlash(rel), "/", 4)
	if len(pieces) != 4 || pieces[0] != ".pnpm" || pieces[1] == "" || pieces[2] != "node_modules" || pieces[3] != name {
		return nil, fs.ErrInvalid
	}
	return openReadmePlainRoot(modules, rel)
}
