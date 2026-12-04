// Package archguard enforces repository architectural boundaries, retired-package
// guards, install-identity alignment, upstream read-only protection, acceptance
// harness isolation tags, and repo-root cleanliness in code rather than prose.
package archguard

import (
	"fmt"
	"go/ast"
	"go/build/constraint"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

// RetiredPaths lists removed legacy subsystems and paths that must never be
// re-introduced or imported by production Go code.
var RetiredPaths = []string{
	"internal/desktop/pluginui",
	"internal/pad",
	"internal/ui/pad",
	"internal/harness/warmup.go",
}

// ImportViolation records one disallowed cross-layer package import.
type ImportViolation struct {
	FromPkg string
	File    string
	ToPkg   string
	Reason  string
}

func (v ImportViolation) Key() string {
	return v.FromPkg + " -> " + v.ToPkg
}

func (v ImportViolation) String() string {
	return fmt.Sprintf("%s (%s) -> %s: %s", v.FromPkg, v.File, v.ToPkg, v.Reason)
}

func hasPrefixOrExact(imp, prefix string) bool {
	return imp == prefix || strings.HasPrefix(imp, prefix+"/")
}

// CheckLayerImports inspects production Go files under internal/{dsh,app,store,ui}
// in repoRoot and returns hard violations (forbidden unconditionally) plus
// ratcheted UI-to-platform imports (tracked in testdata/ui_import_baseline.txt).
func CheckLayerImports(repoRoot string) (hard []ImportViolation, uiRatchet []ImportViolation, err error) {
	const modPrefix = "whaleisle/"
	type layerCheck struct {
		dir     string
		layer   string
		forbid  []string
		ratchet []string
	}
	checks := []layerCheck{
		{
			dir:   filepath.Join(repoRoot, "internal", "dsh"),
			layer: "dsh",
			forbid: []string{
				modPrefix + "internal/ui",
				modPrefix + "internal/store",
				modPrefix + "internal/app",
				modPrefix + "internal/harness",
				modPrefix + "cmd",
			},
		},
		{
			dir:   filepath.Join(repoRoot, "internal", "app"),
			layer: "app",
			forbid: []string{
				modPrefix + "cmd",
			},
		},
		{
			dir:   filepath.Join(repoRoot, "internal", "store"),
			layer: "store",
			forbid: []string{
				modPrefix + "internal/app",
				modPrefix + "cmd",
				modPrefix + "internal/ui",
			},
		},
		{
			dir:   filepath.Join(repoRoot, "internal", "ui"),
			layer: "ui",
			forbid: []string{
				modPrefix + "internal/app",
				modPrefix + "cmd",
				modPrefix + "internal/desktop/pluginslots",
			},
			ratchet: []string{
				modPrefix + "internal/harness",
				modPrefix + "internal/desktop/webview",
				modPrefix + "internal/desktop/git",
				modPrefix + "internal/desktop/importer",
				modPrefix + "internal/credentials",
			},
		},
	}

	fset := token.NewFileSet()
	for _, lc := range checks {
		if _, statErr := os.Stat(lc.dir); os.IsNotExist(statErr) {
			continue
		}
		walkErr := filepath.WalkDir(lc.dir, func(p string, d os.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if d.IsDir() {
				if d.Name() == "testdata" {
					return filepath.SkipDir
				}
				return nil
			}
			name := d.Name()
			if !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
				return nil
			}
			f, parseErr := parser.ParseFile(fset, p, nil, parser.ImportsOnly)
			if parseErr != nil {
				return parseErr
			}
			relDir, relErr := filepath.Rel(repoRoot, filepath.Dir(p))
			if relErr != nil {
				return relErr
			}
			fromPkg := modPrefix + filepath.ToSlash(relDir)
			relFile, _ := filepath.Rel(repoRoot, p)
			relFile = filepath.ToSlash(relFile)

			for _, spec := range f.Imports {
				imp, unqErr := strconv.Unquote(spec.Path.Value)
				if unqErr != nil {
					continue
				}
				for _, forbid := range lc.forbid {
					if !hasPrefixOrExact(imp, forbid) {
						continue
					}
					if lc.layer == "store" && imp == modPrefix+"internal/ui/i18n" {
						continue
					}
					hard = append(hard, ImportViolation{
						FromPkg: fromPkg,
						File:    relFile,
						ToPkg:   imp,
						Reason:  fmt.Sprintf("layer %s must not import %s", lc.layer, forbid),
					})
				}
				for _, rat := range lc.ratchet {
					if hasPrefixOrExact(imp, rat) {
						uiRatchet = append(uiRatchet, ImportViolation{
							FromPkg: fromPkg,
							File:    relFile,
							ToPkg:   imp,
							Reason:  "UI layer must not grow direct platform/harness coupling; move orchestration into internal/app",
						})
					}
				}
			}
			return nil
		})
		if walkErr != nil {
			return nil, nil, walkErr
		}
	}
	return hard, uiRatchet, nil
}

// CheckRetiredImports scans production Go files under repoRoot for imports of
// retired packages or existence of retired paths on disk.
func CheckRetiredImports(repoRoot string) ([]string, error) {
	var hits []string
	for _, rel := range RetiredPaths {
		if _, err := os.Stat(filepath.Join(repoRoot, filepath.FromSlash(rel))); err == nil {
			hits = append(hits, "retired path exists: "+rel)
		}
	}

	retiredImports := []string{
		"whaleisle/internal/desktop/pluginui",
		"whaleisle/internal/pad",
		"whaleisle/internal/ui/pad",
	}
	fset := token.NewFileSet()
	err := walkProductionGoFiles(repoRoot, func(p, rel string) error {
		f, parseErr := parser.ParseFile(fset, p, nil, parser.ImportsOnly)
		if parseErr != nil {
			return parseErr
		}
		for _, spec := range f.Imports {
			imp, unqErr := strconv.Unquote(spec.Path.Value)
			if unqErr != nil {
				continue
			}
			for _, r := range retiredImports {
				if hasPrefixOrExact(imp, r) {
					hits = append(hits, rel+" imports retired package "+imp)
				}
			}
		}
		return nil
	})
	sort.Strings(hits)
	return hits, err
}

// CheckUpstreamReadOnly scans production Go files and build/packaging scripts
// to verify nothing writes, deletes, or installs into Deepseek-Harness-Desktop
// or reference/electron.
func CheckUpstreamReadOnly(repoRoot string) ([]string, error) {
	var hits []string
	writeSignals := []string{
		"os.WriteFile", "os.Create", "os.Mkdir", "os.Remove", "os.Rename",
		"WriteAllText", "WriteAllBytes", "Set-Content", "Out-File", "Add-Content",
		"Remove-Item", "Copy-Item", "New-Item", "Move-Item", "robocopy",
		"writeFile", "rmSync", "mkdirSync", "InstallDir",
	}

	checkLines := func(rel string, src string) {
		for idx, line := range strings.Split(src, "\n") {
			trimmed := strings.TrimSpace(line)
			if strings.HasPrefix(trimmed, "//") || strings.HasPrefix(trimmed, "#") || strings.HasPrefix(trimmed, ";") || strings.HasPrefix(trimmed, "throw ") {
				continue
			}
			if strings.Contains(line, `C:\AI\Deepseek-Harness-Desktop`) || strings.Contains(line, `C:/AI/Deepseek-Harness-Desktop`) {
				hits = append(hits, fmt.Sprintf("%s:%d hardcodes local upstream repo path", rel, idx+1))
				continue
			}
			touchesUpstream := strings.Contains(line, "Deepseek-Harness-Desktop") || strings.Contains(line, "reference/electron") || strings.Contains(line, `reference\electron`)
			if !touchesUpstream {
				continue
			}
			for _, sig := range writeSignals {
				if strings.Contains(line, sig) {
					hits = append(hits, fmt.Sprintf("%s:%d mixes upstream target with write operation %s", rel, idx+1, sig))
				}
			}
		}
	}

	if err := walkProductionGoFiles(repoRoot, func(p, rel string) error {
		if strings.HasPrefix(rel, "internal/archguard/") {
			return nil
		}
		raw, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		checkLines(rel, string(raw))
		fset := token.NewFileSet()
		f, parseErr := parser.ParseFile(fset, p, raw, 0)
		if parseErr != nil {
			return parseErr
		}
		ast.Inspect(f, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			callee := ""
			switch fn := call.Fun.(type) {
			case *ast.SelectorExpr:
				if pkg, ok := fn.X.(*ast.Ident); ok {
					callee = pkg.Name + "." + fn.Sel.Name
				}
			}
			switch callee {
			case "os.WriteFile", "os.Create", "os.Mkdir", "os.MkdirAll", "os.Remove", "os.RemoveAll", "os.Rename", "os.OpenFile":
			default:
				return true
			}
			for _, arg := range call.Args {
				var argTouchesUpstream bool
				ast.Inspect(arg, func(sub ast.Node) bool {
					lit, ok := sub.(*ast.BasicLit)
					if !ok || lit.Kind != token.STRING {
						return true
					}
					val, err := strconv.Unquote(lit.Value)
					if err != nil {
						return true
					}
					if strings.Contains(val, "Deepseek-Harness-Desktop") || strings.Contains(val, "reference/electron") || strings.Contains(val, `reference\electron`) {
						argTouchesUpstream = true
						return false
					}
					return true
				})
				if argTouchesUpstream {
					pos := fset.Position(call.Pos())
					hits = append(hits, fmt.Sprintf("%s:%d calls %s with upstream path", rel, pos.Line, callee))
				}
			}
			return true
		})
		return nil
	}); err != nil {
		return nil, err
	}

	scriptRoots := []string{"scripts", "tools"}
	for _, sub := range scriptRoots {
		dir := filepath.Join(repoRoot, sub)
		if _, err := os.Stat(dir); os.IsNotExist(err) {
			continue
		}
		err := filepath.WalkDir(dir, func(p string, d os.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if d.IsDir() {
				if d.Name() == "node_modules" || d.Name() == "testdata" {
					return filepath.SkipDir
				}
				return nil
			}
			ext := strings.ToLower(filepath.Ext(d.Name()))
			switch ext {
			case ".ps1", ".nsi", ".mjs", ".cjs", ".js":
			default:
				return nil
			}
			if strings.HasSuffix(d.Name(), ".test.mjs") || strings.HasSuffix(d.Name(), ".test.cjs") {
				return nil
			}
			raw, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			rel, _ := filepath.Rel(repoRoot, p)
			checkLines(filepath.ToSlash(rel), string(raw))
			return nil
		})
		if err != nil {
			return nil, err
		}
	}

	sort.Strings(hits)
	return hits, nil
}

// CheckAcceptanceHarnesses verifies every *_acceptance*_test.go file under
// cmd/whaleisle carries a dedicated opt-in //go:build tag and every non-exempt
// live-desktop acceptance entry enforces WHALEISLE_ISOLATED / WHALEISLE_USER_DATA
// isolation in executable Go AST nodes rather than comments.
func CheckAcceptanceHarnesses(cmdDir string, liveDesktopExemptions map[string]string) ([]string, error) {
	entries, err := os.ReadDir(cmdDir)
	if err != nil {
		return nil, err
	}
	defaultWindowsTags := func(tag string) bool {
		return tag == "windows" || tag == "amd64" || tag == "gc"
	}
	var hits []string
	seen := map[string]bool{}
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, "_test.go") || !strings.Contains(name, "acceptance") {
			continue
		}
		seen[name] = true
		fullPath := filepath.Join(cmdDir, name)
		raw, err := os.ReadFile(fullPath)
		if err != nil {
			return nil, err
		}
		src := string(raw)
		var buildExpr constraint.Expr
		for _, line := range strings.Split(src, "\n") {
			trimmed := strings.TrimSpace(line)
			if strings.HasPrefix(trimmed, "//go:build ") {
				expr, parseErr := constraint.Parse(trimmed)
				if parseErr != nil {
					hits = append(hits, fmt.Sprintf("%s: invalid //go:build constraint: %v", name, parseErr))
					break
				}
				buildExpr = expr
				break
			}
		}
		if reason := liveDesktopExemptions[name]; reason != "" {
			if buildExpr == nil {
				hits = append(hits, name+": acceptance test missing //go:build tag (must declare platform constraint)")
			}
			continue
		}
		if buildExpr == nil || buildExpr.Eval(defaultWindowsTags) {
			hits = append(hits, name+": acceptance harness must require a dedicated opt-in //go:build tag (cannot run under plain windows unit tests)")
		}

		fset := token.NewFileSet()
		fileAST, parseErr := parser.ParseFile(fset, fullPath, raw, 0)
		if parseErr != nil {
			return nil, parseErr
		}
		hasTestEntry := false
		hasIsolation := false
		for _, decl := range fileAST.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Recv != nil {
				continue
			}
			if fn.Name.Name == "TestMain" || strings.HasPrefix(fn.Name.Name, "Test") {
				hasTestEntry = true
			}
		}
		if hasTestEntry {
			ast.Inspect(fileAST, func(n ast.Node) bool {
				switch node := n.(type) {
				case *ast.Ident:
					if node.Name == "isolatedDesktopRun" || node.Name == "isolatedDesktopHidden" {
						hasIsolation = true
						return false
					}
				case *ast.SelectorExpr:
					if pkg, ok := node.X.(*ast.Ident); ok && pkg.Name == "paths" && node.Sel.Name == "EnvUserData" {
						hasIsolation = true
						return false
					}
				case *ast.BasicLit:
					if node.Kind == token.STRING {
						if val, err := strconv.Unquote(node.Value); err == nil && (val == "WHALEISLE_ISOLATED" || val == "WHALEISLE_USER_DATA") {
							hasIsolation = true
							return false
						}
					}
				}
				return true
			})
			if !hasIsolation {
				hits = append(hits, name+": acceptance harness must enforce WHALEISLE_ISOLATED / WHALEISLE_USER_DATA isolation in code")
			}
		}
	}
	for name, reason := range liveDesktopExemptions {
		if strings.TrimSpace(reason) == "" || !seen[name] {
			hits = append(hits, "stale acceptance exemption: "+name)
		}
	}
	sort.Strings(hits)
	return hits, nil
}

// CheckStrayRootScripts returns script filenames placed directly in repoRoot.
func CheckStrayRootScripts(repoRoot string) ([]string, error) {
	entries, err := os.ReadDir(repoRoot)
	if err != nil {
		return nil, err
	}
	var hits []string
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		ext := strings.ToLower(filepath.Ext(e.Name()))
		switch ext {
		case ".mjs", ".cjs", ".js", ".py", ".ps1", ".sh", ".bat", ".cmd":
			hits = append(hits, e.Name())
		}
	}
	sort.Strings(hits)
	return hits, nil
}

func walkProductionGoFiles(repoRoot string, fn func(absPath, relSlash string) error) error {
	skipDirs := map[string]bool{
		".git": true, ".toolchain": true, "third_party": true, "tmp": true,
		"node_modules": true, "dist": true, "runtime": true, "reference": true,
		"testdata": true,
	}
	return filepath.WalkDir(repoRoot, func(p string, d os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			if p != repoRoot && (skipDirs[d.Name()] || strings.HasPrefix(d.Name(), ".")) {
				return filepath.SkipDir
			}
			return nil
		}
		name := d.Name()
		if !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			return nil
		}
		rel, err := filepath.Rel(repoRoot, p)
		if err != nil {
			return err
		}
		return fn(p, filepath.ToSlash(rel))
	})
}
