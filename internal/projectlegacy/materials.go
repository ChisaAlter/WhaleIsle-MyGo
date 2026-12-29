package projectlegacy

import (
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"whaleisle/internal/rootio"
)

// maxMaterialBytes caps single-file reads for legacy material preview and
// memory migration so oversized files cannot cause unbounded memory growth.
const maxMaterialBytes int64 = 1 << 20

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
	root, err := os.OpenRoot(storageRoot)
	if err != nil {
		return out
	}
	defer root.Close()

	add := func(dir *os.Root, leaf, relName, fullPath string) {
		if _, err := rootio.ValidateSingleName(leaf); err != nil {
			return
		}
		info, err := dir.Lstat(leaf)
		if err != nil || info.Mode()&(os.ModeSymlink|os.ModeIrregular) != 0 || !info.Mode().IsRegular() {
			return
		}
		out = append(out, MaterialFile{Name: relName, Path: fullPath, Bytes: info.Size()})
	}
	for _, name := range memoryMaterialNames {
		add(root, name, name, filepath.Join(storageRoot, name))
	}

	docsRoot, err := rootio.StepIntoVerifiedSubdir(root, "docs", false, 0)
	if err != nil {
		return out
	}
	defer docsRoot.Close()

	docsEntries, err := readVerifiedDirEntries(docsRoot)
	if err != nil {
		return out
	}
	docsPath := filepath.Join(storageRoot, "docs")
	for _, entry := range docsEntries {
		name := entry.Name()
		if entry.IsDir() {
			// Workstream deliverables directories: one level of files.
			listVerifiedSubdir(docsRoot, name, docsPath, add)
			continue
		}
		add(docsRoot, name, "docs/"+name, filepath.Join(docsPath, name))
	}
	return out
}

func listVerifiedSubdir(docsRoot *os.Root, dirName, docsPath string, add func(dir *os.Root, leaf, relName, fullPath string)) {
	subRoot, err := rootio.StepIntoVerifiedSubdir(docsRoot, dirName, false, 0)
	if err != nil {
		return
	}
	defer subRoot.Close()

	subEntries, err := readVerifiedDirEntries(subRoot)
	if err != nil {
		return
	}
	subPath := filepath.Join(docsPath, dirName)
	for _, file := range subEntries {
		if file.IsDir() {
			continue
		}
		add(subRoot, file.Name(), "docs/"+dirName+"/"+file.Name(), filepath.Join(subPath, file.Name()))
	}
}

func readVerifiedDirEntries(dir *os.Root) ([]os.DirEntry, error) {
	f, err := dir.Open(".")
	if err != nil {
		return nil, err
	}
	entries, readErr := f.ReadDir(-1)
	closeErr := f.Close()
	if readErr != nil {
		return nil, readErr
	}
	if closeErr != nil {
		return nil, closeErr
	}
	sort.Slice(entries, func(i, j int) bool {
		return entries[i].Name() < entries[j].Name()
	})
	return entries, nil
}

// MemoryMaterials returns the content of the memory-class files that exist,
// keyed by file name, in the fixed import order. Missing, non-regular,
// symlinked, or oversized files are skipped.
func MemoryMaterials(storageRoot string) map[string]string {
	out := map[string]string{}
	if storageRoot == "" {
		return out
	}
	root, err := os.OpenRoot(storageRoot)
	if err != nil {
		return out
	}
	defer root.Close()

	for _, name := range memoryMaterialNames {
		raw, err := readBoundedFromRoot(root, []string{name}, maxMaterialBytes)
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
// path must stay within the storage root without traversing symlinks, and the
// file size must not exceed maxMaterialBytes.
func ReadMaterial(storageRoot, name string) (string, error) {
	if storageRoot == "" {
		return "", errInvalidMaterialName
	}
	parts, err := splitMaterialRelPath(name)
	if err != nil {
		return "", err
	}
	root, err := os.OpenRoot(storageRoot)
	if err != nil {
		return "", err
	}
	defer root.Close()

	raw, err := readBoundedFromRoot(root, parts, maxMaterialBytes)
	if err != nil {
		return "", err
	}
	return string(raw), nil
}

func splitMaterialRelPath(name string) ([]string, error) {
	if name == "" || filepath.IsAbs(name) || filepath.VolumeName(name) != "" {
		return nil, errInvalidMaterialName
	}
	if strings.HasPrefix(name, "/") || strings.HasPrefix(name, "\\") {
		return nil, errInvalidMaterialName
	}
	normalized := strings.ReplaceAll(name, "\\", "/")
	parts := strings.Split(normalized, "/")
	if len(parts) == 0 {
		return nil, errInvalidMaterialName
	}
	for _, seg := range parts {
		if _, err := rootio.ValidateSingleName(seg); err != nil {
			return nil, errInvalidMaterialName
		}
	}
	return parts, nil
}

func readBoundedFromRoot(root *os.Root, parts []string, maxBytes int64) ([]byte, error) {
	if len(parts) == 0 {
		return nil, errInvalidMaterialName
	}
	cur := root
	owned := false
	defer func() {
		if owned && cur != nil {
			_ = cur.Close()
		}
	}()
	for _, seg := range parts[:len(parts)-1] {
		next, err := rootio.StepIntoVerifiedSubdir(cur, seg, false, 0)
		if owned {
			_ = cur.Close()
			cur = nil
			owned = false
		}
		if err != nil {
			return nil, err
		}
		cur = next
		owned = true
	}
	f, err := rootio.OpenVerifiedRegularLeaf(cur, parts[len(parts)-1], os.O_RDONLY, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	raw, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(raw)) > maxBytes {
		return nil, errMaterialTooLarge
	}
	return raw, nil
}

var (
	errInvalidMaterialName = errorString("projectlegacy: invalid material name")
	errMaterialTooLarge    = errorString("projectlegacy: material exceeds size limit")
)

type errorString string

func (e errorString) Error() string { return string(e) }
