package projectlegacy

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// MaterialFile is one memory/materials file of a legacy project. Content is
// loaded lazily by ReadMaterial; list-only operations never read bodies.
type MaterialFile struct {
	// Name is the file name relative to the project storage root
	// (notes.md, decisions.md, … or docs/<name>).
	Name  string `json:"name"`
	Path  string `json:"path"`
	Bytes int64  `json:"bytes"`
}

// memoryMaterialNames are the files the plugin treats as project memory
// (service.js:1422 store/write allowlist plus the append-only decision log).
var memoryMaterialNames = []string{"notes.md", "preferences.md", "charter.md", "research-hosts.txt", "decisions.md"}

// ListMaterials enumerates a project's storage root without following links:
// memory files at the root plus the docs/ deliverables tree one level deep.
// Missing directories are empty results, not errors — an archived project may
// have lost its materials independently of the catalog.
func ListMaterials(storageRoot string) []MaterialFile {
	var out []MaterialFile
	if storageRoot == "" {
		return out
	}
	add := func(path, name string) {
		info, err := os.Lstat(path)
		if err != nil || !info.Mode().IsRegular() {
			return
		}
		out = append(out, MaterialFile{Name: name, Path: path, Bytes: info.Size()})
	}
	for _, name := range memoryMaterialNames {
		add(filepath.Join(storageRoot, name), name)
	}
	docs := filepath.Join(storageRoot, "docs")
	entries, err := os.ReadDir(docs)
	if err == nil {
		names := []string{}
		byName := map[string]os.DirEntry{}
		for _, entry := range entries {
			names = append(names, entry.Name())
			byName[entry.Name()] = entry
		}
		sort.Strings(names)
		for _, name := range names {
			entry := byName[name]
			if entry.IsDir() {
				// Workstream deliverables directories: one level of files.
				sub, err := os.ReadDir(filepath.Join(docs, name))
				if err != nil {
					continue
				}
				for _, file := range sub {
					if file.IsDir() {
						continue
					}
					add(filepath.Join(docs, name, file.Name()), "docs/"+name+"/"+file.Name())
				}
				continue
			}
			add(filepath.Join(docs, name), "docs/"+name)
		}
	}
	return out
}

// MemoryMaterials returns the content of the memory-class files that exist,
// keyed by file name, in the fixed import order. Missing files are absent.
func MemoryMaterials(storageRoot string) map[string]string {
	out := map[string]string{}
	if storageRoot == "" {
		return out
	}
	for _, name := range memoryMaterialNames {
		raw, err := os.ReadFile(filepath.Join(storageRoot, name))
		if err != nil {
			continue
		}
		if text := strings.TrimSpace(string(raw)); text != "" {
			out[name] = text
		}
	}
	return out
}

// ReadMaterial reads one listed material file for the read-only preview. The
// path must be one ListMaterials returned: this guards against callers
// constructing paths outside the storage root.
func ReadMaterial(storageRoot, name string) (string, error) {
	clean := filepath.Clean(name)
	if strings.HasPrefix(clean, "..") || filepath.IsAbs(clean) {
		return "", errInvalidMaterialName
	}
	full := filepath.Join(storageRoot, clean)
	rootReal, err := filepath.EvalSymlinks(storageRoot)
	if err != nil {
		return "", err
	}
	fullReal, err := filepath.EvalSymlinks(full)
	if err != nil {
		return "", err
	}
	if fullReal != rootReal && !strings.HasPrefix(fullReal, rootReal+string(os.PathSeparator)) {
		return "", errInvalidMaterialName
	}
	raw, err := os.ReadFile(full)
	if err != nil {
		return "", err
	}
	return string(raw), nil
}

var errInvalidMaterialName = errorString("projectlegacy: invalid material name")

type errorString string

func (e errorString) Error() string { return string(e) }
