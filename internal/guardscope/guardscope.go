// Package guardscope provides shared repository root discovery, production Go
// file collection, UI file discovery, fail-closed AST parsing, and import alias
// resolution for static guard packages.
//
// It depends solely on the Go standard library so any layer (including
// internal/ui/* and top-level guards) may import it without violating
// architectural boundaries.
package guardscope

import (
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

// MyGoUIImportPath is the canonical import path for the native MyGo UI layer.
const MyGoUIImportPath = "github.com/egoist/mygo/ui"

// standardSkipTopDirs are top-level repository directories never scanned by
// static Go guards.
var standardSkipTopDirs = map[string]bool{
	".git":         true,
	"third_party":  true,
	"node_modules": true,
	"tmp":          true,
	"reference":    true,
	"native":       true,
	"assets":       true,
	"resources":    true,
	"docs":         true,
}

// DefaultUIIncludePrefixes are repo-relative directory prefixes whose
// production Go files are always included in UI guard scans.
var DefaultUIIncludePrefixes = []string{
	"internal/ui/",
	"cmd/whaleisle/",
}

// File represents one discovered Go source file within a repository.
type File struct {
	Path string // filesystem path rooted at repoRoot
	Rel  string // repo-relative POSIX slash path (e.g. "internal/ui/chat/view.go")
}

// StandardSkipTopDirs returns a fresh copy of the standard ignored top-level
// directory set.
func StandardSkipTopDirs() map[string]bool {
	out := make(map[string]bool, len(standardSkipTopDirs))
	for k, v := range standardSkipTopDirs {
		out[k] = v
	}
	return out
}

// RepoRoot locates the repository root by walking upward from the current
// working directory until a directory containing go.mod is found.
func RepoRoot() (string, error) {
	wd, err := os.Getwd()
	if err != nil {
		return "", fmt.Errorf("getwd: %w", err)
	}
	return FindRepoRoot(wd)
}

// FindRepoRoot locates the nearest ancestor directory (starting at startDir)
// that contains a go.mod file.
func FindRepoRoot(startDir string) (string, error) {
	if strings.TrimSpace(startDir) == "" {
		return "", errors.New("start directory is empty")
	}
	dir, err := filepath.Abs(startDir)
	if err != nil {
		return "", fmt.Errorf("abs %s: %w", startDir, err)
	}
	for {
		info, statErr := os.Stat(filepath.Join(dir, "go.mod"))
		if statErr == nil && !info.IsDir() {
			return dir, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", fmt.Errorf("go.mod not found above %s", startDir)
		}
		dir = parent
	}
}

func normalizeSkipDirs(skipDirs map[string]string) map[string]bool {
	if len(skipDirs) == 0 {
		return nil
	}
	out := make(map[string]bool, len(skipDirs))
	for raw := range skipDirs {
		clean := strings.Trim(filepath.ToSlash(filepath.Clean(raw)), "/")
		if clean == "" || clean == "." {
			continue
		}
		out[clean] = true
	}
	return out
}

// CollectProdGoFiles walks repoRoot and returns all non-test .go files sorted
// by repo-relative POSIX path, skipping standard ignored top-level directories,
// any directory named "testdata", and any repo-relative directory present in
// skipDirs (whose values document the exemption reason).
func CollectProdGoFiles(repoRoot string, skipDirs map[string]string) ([]File, error) {
	skip := normalizeSkipDirs(skipDirs)
	var files []File
	err := filepath.WalkDir(repoRoot, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		rel, err := filepath.Rel(repoRoot, p)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if d.IsDir() {
			if rel == "." {
				return nil
			}
			if d.Name() == "testdata" || standardSkipTopDirs[rel] || skip[rel] {
				return filepath.SkipDir
			}
			return nil
		}
		name := d.Name()
		if !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			return nil
		}
		files = append(files, File{Path: p, Rel: rel})
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Slice(files, func(i, j int) bool { return files[i].Rel < files[j].Rel })
	return files, nil
}

// UIFileOptions configures UIFiles discovery.
type UIFileOptions struct {
	// UIImportPath is the UI package import path to match outside
	// IncludePrefixes. Defaults to MyGoUIImportPath when empty.
	UIImportPath string
	// IncludePrefixes lists repo-relative directory prefixes (trailing slash
	// optional) whose production Go files are always included regardless of
	// imports. When nil, defaults to DefaultUIIncludePrefixes.
	IncludePrefixes []string
	// SkipDirs maps repo-relative POSIX directory paths to human-readable
	// exemption reasons.
	SkipDirs map[string]string
}

func normalizePrefixes(prefixes []string) []string {
	if prefixes == nil {
		prefixes = DefaultUIIncludePrefixes
	}
	out := make([]string, 0, len(prefixes))
	for _, p := range prefixes {
		clean := strings.Trim(filepath.ToSlash(p), "/")
		if clean == "" || clean == "." {
			continue
		}
		out = append(out, clean+"/")
	}
	return out
}

// UIFiles discovers production Go files belonging to the UI guard boundary:
// all non-test .go files under opts.IncludePrefixes (defaulting to
// internal/ui/ and cmd/whaleisle/) plus any other non-test .go file in
// repoRoot that imports opts.UIImportPath (defaulting to MyGoUIImportPath).
//
// Files outside IncludePrefixes are checked using parser.ImportsOnly; any parse
// error fails immediately rather than silently skipping the file.
func UIFiles(repoRoot string, opts UIFileOptions) ([]File, error) {
	uiImport := opts.UIImportPath
	if uiImport == "" {
		uiImport = MyGoUIImportPath
	}
	prefixes := normalizePrefixes(opts.IncludePrefixes)
	candidates, err := CollectProdGoFiles(repoRoot, opts.SkipDirs)
	if err != nil {
		return nil, err
	}
	out := make([]File, 0, len(candidates))
	for _, c := range candidates {
		always := false
		for _, prefix := range prefixes {
			if strings.HasPrefix(c.Rel, prefix) {
				always = true
				break
			}
		}
		if always {
			out = append(out, c)
			continue
		}
		ok, err := FileImportsPackage(c.Path, uiImport)
		if err != nil {
			return nil, err
		}
		if ok {
			out = append(out, c)
		}
	}
	return out, nil
}

// RepoProdGoFiles discovers all production (non-test) Go files under cmd/ and
// internal/ within repoRoot, skipping standard ignored directories, testdata,
// and any repo-relative directory present in skipDirs (whose values document
// the exemption reason).
func RepoProdGoFiles(repoRoot string, skipDirs map[string]string) ([]File, error) {
	skip := normalizeSkipDirs(skipDirs)
	roots := []string{"cmd", "internal"}
	var files []File
	for _, top := range roots {
		if skip[top] {
			continue
		}
		rootDir := filepath.Join(repoRoot, top)
		info, err := os.Stat(rootDir)
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return nil, err
		}
		if !info.IsDir() {
			continue
		}
		err = filepath.WalkDir(rootDir, func(p string, d fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			rel, err := filepath.Rel(repoRoot, p)
			if err != nil {
				return err
			}
			rel = filepath.ToSlash(rel)
			if d.IsDir() {
				if d.Name() == "testdata" || standardSkipTopDirs[rel] || skip[rel] {
					return filepath.SkipDir
				}
				return nil
			}
			name := d.Name()
			if !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
				return nil
			}
			files = append(files, File{Path: p, Rel: rel})
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	sort.Slice(files, func(i, j int) bool { return files[i].Rel < files[j].Rel })
	return files, nil
}

// ParseFile parses a Go source file with parser.ParseFile and always returns a
// non-nil error if parsing fails.
func ParseFile(fset *token.FileSet, filePath string, src any, mode parser.Mode) (*ast.File, error) {
	if fset == nil {
		fset = token.NewFileSet()
	}
	f, err := parser.ParseFile(fset, filePath, src, mode)
	if err != nil {
		return nil, fmt.Errorf("parse %s: %w", filepath.ToSlash(filePath), err)
	}
	return f, nil
}

// ImportsPackage reports whether f contains an import spec for pkgPath.
func ImportsPackage(f *ast.File, pkgPath string) bool {
	if f == nil {
		return false
	}
	for _, spec := range f.Imports {
		p, err := strconv.Unquote(spec.Path.Value)
		if err == nil && p == pkgPath {
			return true
		}
	}
	return false
}

// FileImportsPackage parses only the import block of filePath and reports
// whether it imports pkgPath. Parse errors are returned immediately.
func FileImportsPackage(filePath, pkgPath string) (bool, error) {
	fset := token.NewFileSet()
	f, err := ParseFile(fset, filePath, nil, parser.ImportsOnly)
	if err != nil {
		return false, err
	}
	return ImportsPackage(f, pkgPath), nil
}

// ImportAliases describes the local names under which a package path is
// accessible inside a parsed Go file.
type ImportAliases struct {
	Names map[string]bool // default package name or explicit aliases
	Dot   bool            // true when imported with "."
}

// Empty reports whether the package is not referenced by any usable alias or
// dot import in the file.
func (a ImportAliases) Empty() bool {
	return len(a.Names) == 0 && !a.Dot
}

// MatchesIdent reports whether ident is a resolved local alias for the package.
func (a ImportAliases) MatchesIdent(ident string) bool {
	return a.Names[ident]
}

// ResolveImportAliases inspects f.Imports for pkgPath and resolves its usable
// local identifiers: default package name (path.Base(pkgPath)), explicit
// aliases, and dot imports ("."). Blank imports ("_") are ignored.
func ResolveImportAliases(f *ast.File, pkgPath string) ImportAliases {
	return ResolveImportAliasesWithDefault(f, pkgPath, path.Base(pkgPath))
}

// ResolveImportAliasesWithDefault behaves like ResolveImportAliases but uses
// defaultName when an import spec has no explicit local name.
func ResolveImportAliasesWithDefault(f *ast.File, pkgPath, defaultName string) ImportAliases {
	res := ImportAliases{Names: map[string]bool{}}
	if f == nil {
		return res
	}
	for _, spec := range f.Imports {
		p, err := strconv.Unquote(spec.Path.Value)
		if err != nil || p != pkgPath {
			continue
		}
		if spec.Name == nil {
			if defaultName != "" {
				res.Names[defaultName] = true
			}
			continue
		}
		switch spec.Name.Name {
		case "_":
			// Blank import cannot be referenced.
		case ".":
			res.Dot = true
		default:
			res.Names[spec.Name.Name] = true
		}
	}
	return res
}
