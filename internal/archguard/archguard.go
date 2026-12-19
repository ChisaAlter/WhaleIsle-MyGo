// Package archguard enforces repository architectural boundaries, retired-package
// guards, install-identity alignment, upstream read-only protection, acceptance
// harness isolation tags, and repo-root cleanliness in code rather than prose.
package archguard

import (
	"bytes"
	"fmt"
	"go/ast"
	"go/build"
	"go/build/constraint"
	"go/parser"
	"go/scanner"
	"go/token"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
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
	"cmd/whaleisle/visual_reply_inline.go",
}

// ImportViolation records one disallowed cross-layer package import.
type ImportViolation struct {
	FromPkg string
	File    string
	ToPkg   string
	Reason  string
}

func (v ImportViolation) Key() string {
	return v.File + " -> " + v.ToPkg
}

func (v ImportViolation) String() string {
	return fmt.Sprintf("%s (%s) -> %s: %s", v.FromPkg, v.File, v.ToPkg, v.Reason)
}

func hasPrefixOrExact(imp, prefix string) bool {
	return imp == prefix || strings.HasPrefix(imp, prefix+"/")
}

// LayerImportReport categorizes cross-layer import findings across all
// top-level internal/* directories.
type LayerImportReport struct {
	Hard               []ImportViolation
	UIRatchet          []ImportViolation
	AppRatchet         []ImportViolation
	DesktopRatchet     []ImportViolation
	CoreDesktopRatchet []ImportViolation
	ManagedRatchet     []ImportViolation
}

type layerRole string

const (
	layerInfra   layerRole = "infra"
	layerDomain  layerRole = "domain"
	layerGuard   layerRole = "guard"
	layerDSH     layerRole = "dsh"
	layerState   layerRole = "state"
	layerStore   layerRole = "store"
	layerHarness layerRole = "harness"
	layerDesktop layerRole = "desktop"
	layerUI      layerRole = "ui"
	layerApp     layerRole = "app"
)

// internalLayerRegistry explicitly classifies every top-level directory under
// internal/. Any new internal/<dir> not registered here is rejected as a hard
// violation by CheckLayerImportsReport so packages can never fall into a blind
// spot.
var internalLayerRegistry = map[string]layerRole{
	// Infrastructure, config, and pure leaf domain helpers (0 upward edges).
	"accountcontact": layerInfra,
	"accountdetails": layerInfra,
	"config":         layerInfra,
	"hostprovenance": layerInfra,
	"markdownsyntax": layerInfra,
	"mathrender":     layerInfra,
	"paths":          layerInfra,
	"petcare":        layerInfra,
	"petgrowth":      layerInfra,
	"petlook":        layerInfra,
	"petwatch":       layerInfra,
	"processutil":    layerInfra,
	"product":        layerInfra,
	"recovery":       layerInfra,
	"rootio":         layerInfra,
	"shortcutprefs":  layerInfra,
	"shortcuts":      layerInfra,
	"startuprec":     layerInfra,
	"startupsuggest": layerInfra,
	"startuptrace":   layerInfra,
	"syslocale":      layerInfra,
	"workflowrun":    layerInfra,

	// Domain / flow packages with shrink-only ratcheted legacy cross-layer edges.
	"accountlogin":    layerDomain,
	"accountlogout":   layerDomain,
	"credentials":     layerDomain,
	"directorypicker": layerDomain,
	"errcopy":         layerDomain,
	"hoststate":       layerDomain,
	"installhealth":   layerDomain,
	"jobflow":         layerDomain,
	"openui":          layerDomain,
	"petdirect":       layerDomain,
	"pluginmanager":   layerDomain,
	"projectflow":     layerDomain,
	"renderpolicy":    layerDomain,

	// Architectural guards and test helpers.
	"archguard":  layerGuard,
	"cicoverage": layerGuard,
	"testwait":   layerGuard,
	"uipurity":   layerGuard,

	// Core architectural layers.
	"dsh":     layerDSH,
	"state":   layerState,
	"store":   layerStore,
	"harness": layerHarness,
	"desktop": layerDesktop,
	"ui":      layerUI,
	"app":     layerApp,
}

type layerPolicy struct {
	forbid  []string
	ratchet []string
}

func layerPolicies() map[layerRole]layerPolicy {
	const (
		modPrefix = "whaleisle/"
		mygoUIPkg = "github.com/egoist/mygo/ui"
	)
	return map[layerRole]layerPolicy{
		layerInfra: {
			forbid: []string{
				modPrefix + "internal/ui",
				modPrefix + "internal/desktop",
				modPrefix + "internal/app",
				modPrefix + "internal/store",
				modPrefix + "internal/harness",
				modPrefix + "internal/state",
				modPrefix + "cmd",
				mygoUIPkg,
			},
		},
		layerDomain: {
			forbid: []string{
				modPrefix + "internal/app",
				modPrefix + "cmd",
				mygoUIPkg,
			},
			ratchet: []string{
				modPrefix + "internal/ui",
				modPrefix + "internal/desktop",
				modPrefix + "internal/harness",
				modPrefix + "internal/store",
			},
		},
		layerGuard: {
			forbid: []string{
				modPrefix + "internal/ui",
				modPrefix + "internal/desktop",
				modPrefix + "internal/app",
				modPrefix + "internal/store",
				modPrefix + "internal/harness",
				modPrefix + "internal/state",
				modPrefix + "cmd",
				mygoUIPkg,
			},
		},
		layerDSH: {
			forbid: []string{
				modPrefix + "internal/ui",
				modPrefix + "internal/store",
				modPrefix + "internal/app",
				modPrefix + "internal/harness",
				modPrefix + "internal/desktop",
				modPrefix + "cmd",
				mygoUIPkg,
			},
		},
		layerApp: {
			forbid: []string{
				modPrefix + "cmd",
			},
			ratchet: []string{
				modPrefix + "internal/ui",
			},
		},
		layerStore: {
			forbid: []string{
				modPrefix + "internal/app",
				modPrefix + "cmd",
				modPrefix + "internal/ui",
			},
			ratchet: []string{
				modPrefix + "internal/desktop",
			},
		},
		layerUI: {
			forbid: []string{
				modPrefix + "internal/app",
				modPrefix + "cmd",
				modPrefix + "internal/desktop/pluginslots",
			},
			ratchet: []string{
				modPrefix + "internal/harness",
				modPrefix + "internal/desktop",
				modPrefix + "internal/credentials",
			},
		},
		layerDesktop: {
			forbid: []string{
				modPrefix + "internal/app",
				modPrefix + "cmd",
			},
			ratchet: []string{
				modPrefix + "internal/ui",
				mygoUIPkg,
			},
		},
		layerState: {
			forbid: []string{
				modPrefix + "internal/ui",
				modPrefix + "internal/app",
				modPrefix + "internal/store",
				modPrefix + "internal/harness",
				modPrefix + "cmd",
				mygoUIPkg,
			},
			ratchet: []string{
				modPrefix + "internal/desktop",
			},
		},
		layerHarness: {
			forbid: []string{
				modPrefix + "internal/ui",
				modPrefix + "internal/app",
				modPrefix + "internal/store",
				modPrefix + "cmd",
				mygoUIPkg,
			},
			ratchet: []string{
				modPrefix + "internal/desktop",
			},
		},
	}
}

// CheckLayerImports inspects production Go files under internal/* in repoRoot
// and returns hard violations (forbidden unconditionally, including any
// unregistered internal/* directory) plus the legacy UI, app, and desktop-UI
// ratchet slices. Callers that also validate the store/state/harness -> desktop
// and newly-managed package ratchets should use CheckLayerImportsReport.
func CheckLayerImports(repoRoot string) (hard []ImportViolation, uiRatchet []ImportViolation, appRatchet []ImportViolation, desktopRatchet []ImportViolation, err error) {
	rep, err := CheckLayerImportsReport(repoRoot)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	return rep.Hard, rep.UIRatchet, rep.AppRatchet, rep.DesktopRatchet, nil
}

// CheckLayerImportsReport inspects all top-level directories under internal/ in
// repoRoot against internalLayerRegistry. Any unregistered internal/<dir> is
// reported as a hard violation.
func CheckLayerImportsReport(repoRoot string) (LayerImportReport, error) {
	const modPrefix = "whaleisle/"
	var rep LayerImportReport

	internalRoot := filepath.Join(repoRoot, "internal")
	entries, readErr := os.ReadDir(internalRoot)
	if readErr != nil {
		if os.IsNotExist(readErr) {
			return rep, nil
		}
		return rep, readErr
	}

	var dirNames []string
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		name := e.Name()
		if name == "testdata" || strings.HasPrefix(name, ".") {
			continue
		}
		dirNames = append(dirNames, name)
	}
	sort.Strings(dirNames)

	policies := layerPolicies()
	fset := token.NewFileSet()

	for _, dirName := range dirNames {
		role, ok := internalLayerRegistry[dirName]
		if !ok {
			rep.Hard = append(rep.Hard, ImportViolation{
				FromPkg: modPrefix + "internal/" + dirName,
				File:    "internal/" + dirName,
				ToPkg:   "<unregistered-layer>",
				Reason:  fmt.Sprintf("internal/%s is not registered in internalLayerRegistry; classify it in internal/archguard/archguard.go", dirName),
			})
			continue
		}
		pol, ok := policies[role]
		if !ok {
			return rep, fmt.Errorf("missing layer policy for role %q (internal/%s)", role, dirName)
		}

		dirPath := filepath.Join(internalRoot, dirName)
		walkErr := filepath.WalkDir(dirPath, func(p string, d os.DirEntry, walkErr error) error {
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
				forbidden := false
				for _, forbid := range pol.forbid {
					if !hasPrefixOrExact(imp, forbid) {
						continue
					}
					if role == layerStore && imp == modPrefix+"internal/ui/i18n" {
						continue
					}
					forbidden = true
					rep.Hard = append(rep.Hard, ImportViolation{
						FromPkg: fromPkg,
						File:    relFile,
						ToPkg:   imp,
						Reason:  fmt.Sprintf("layer %s must not import %s", role, forbid),
					})
				}
				if forbidden {
					continue
				}
				for _, rat := range pol.ratchet {
					if !hasPrefixOrExact(imp, rat) {
						continue
					}
					if (role == layerApp || role == layerDesktop) && imp == modPrefix+"internal/ui/i18n" {
						continue
					}
					switch role {
					case layerApp:
						rep.AppRatchet = append(rep.AppRatchet, ImportViolation{
							FromPkg: fromPkg,
							File:    relFile,
							ToPkg:   imp,
							Reason:  "app layer must not grow non-i18n UI coupling; keep presentation types in internal/ui",
						})
					case layerDesktop:
						rep.DesktopRatchet = append(rep.DesktopRatchet, ImportViolation{
							FromPkg: fromPkg,
							File:    relFile,
							ToPkg:   imp,
							Reason:  "desktop layer must not grow UI or mygo/ui reverse coupling; keep views in internal/ui",
						})
					case layerUI:
						rep.UIRatchet = append(rep.UIRatchet, ImportViolation{
							FromPkg: fromPkg,
							File:    relFile,
							ToPkg:   imp,
							Reason:  "UI layer must not grow direct platform/harness coupling; move orchestration into internal/app",
						})
					case layerStore, layerState, layerHarness:
						rep.CoreDesktopRatchet = append(rep.CoreDesktopRatchet, ImportViolation{
							FromPkg: fromPkg,
							File:    relFile,
							ToPkg:   imp,
							Reason:  fmt.Sprintf("%s layer must not grow direct internal/desktop coupling; invert dependency via narrow interface", role),
						})
					case layerDomain:
						rep.ManagedRatchet = append(rep.ManagedRatchet, ImportViolation{
							FromPkg: fromPkg,
							File:    relFile,
							ToPkg:   imp,
							Reason:  fmt.Sprintf("domain package %s must not grow cross-layer coupling to %s", fromPkg, rat),
						})
					}
				}
			}
			return nil
		})
		if walkErr != nil {
			return rep, walkErr
		}
	}
	return rep, nil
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

type parsedProdFile struct {
	rel         string
	pkgDir      string
	rawSrc      string
	fset        *token.FileSet
	file        *ast.File
	buildExpr   constraint.Expr
	usesCgo     bool
	osAliases   map[string]bool
	joinAliases map[string]bool
}

func currentGoMinorVersion() int {
	v := runtime.Version()
	if !strings.HasPrefix(v, "go1.") {
		return 27
	}
	rest := strings.TrimPrefix(v, "go1.")
	end := 0
	for end < len(rest) && rest[end] >= '0' && rest[end] <= '9' {
		end++
	}
	if end == 0 {
		return 27
	}
	n, err := strconv.Atoi(rest[:end])
	if err != nil {
		return 27
	}
	return n
}

func evalGoReleaseTag(tag string, maxMinor int) (bool, bool) {
	if !strings.HasPrefix(tag, "go1.") {
		return false, false
	}
	suffix := strings.TrimPrefix(tag, "go1.")
	if len(suffix) == 0 || suffix[0] == '0' {
		return false, false
	}
	n, err := strconv.Atoi(suffix)
	if err != nil || n < 1 || strconv.Itoa(n) != suffix {
		return false, false
	}
	return n <= maxMinor, true
}

func defaultToolTagsForArch(arch string) []string {
	seen := map[string]bool{}
	var tags []string
	for _, tt := range build.Default.ToolTags {
		if strings.HasPrefix(tt, "amd64.v") || strings.HasPrefix(tt, "arm64.v") || strings.HasPrefix(tt, "386.") || strings.HasPrefix(tt, "ppc64.") || strings.HasPrefix(tt, "riscv64.") {
			continue
		}
		if !seen[tt] {
			seen[tt] = true
			tags = append(tags, tt)
		}
	}
	switch arch {
	case "amd64":
		if !seen["amd64.v1"] {
			tags = append(tags, "amd64.v1")
		}
	case "arm64":
		if !seen["arm64.v8.0"] {
			tags = append(tags, "arm64.v8.0")
		}
	}
	sort.Strings(tags)
	return tags
}

func parseGoFilenameOSArch(filename string) (fileOS, fileArch string) {
	base := filepath.Base(filename)
	base = strings.TrimSuffix(base, "_test.go")
	base = strings.TrimSuffix(base, ".go")
	parts := strings.Split(base, "_")
	if len(parts) >= 2 {
		last := parts[len(parts)-1]
		if knownGOOS[last] {
			fileOS = last
		} else if knownGOARCH[last] {
			fileArch = last
			if len(parts) >= 3 {
				prev := parts[len(parts)-2]
				if knownGOOS[prev] {
					fileOS = prev
				}
			}
		}
	}
	return fileOS, fileArch
}

func filenameMatchesTarget(fileOS, fileArch, targetOS, arch string) bool {
	if fileOS != "" && fileOS != targetOS {
		return false
	}
	if fileArch != "" && fileArch != arch {
		return false
	}
	return true
}

var knownGOOS = map[string]bool{
	"aix": true, "android": true, "darwin": true, "dragonfly": true,
	"freebsd": true, "illumos": true, "ios": true, "js": true,
	"linux": true, "netbsd": true, "openbsd": true, "plan9": true,
	"solaris": true, "wasip1": true, "windows": true,
}

var knownGOARCH = map[string]bool{
	"386": true, "amd64": true, "arm": true, "arm64": true,
	"loong64": true, "mips": true, "mips64": true, "mips64le": true,
	"mipsle": true, "ppc64": true, "ppc64le": true, "riscv64": true,
	"s390x": true, "wasm": true,
}

func parseGoHeaderBuildConstraint(src []byte) (constraint.Expr, bool, error) {
	fset := token.NewFileSet()
	file := fset.AddFile("", fset.Base(), len(src))
	var sc scanner.Scanner
	sc.Init(file, src, nil, scanner.ScanComments)

	type commentItem struct {
		text      string
		startLine int
		endLine   int
	}
	var comments []commentItem
	pkgLine := 0
	for {
		pos, tok, lit := sc.Scan()
		if tok == token.EOF {
			break
		}
		if tok == token.PACKAGE {
			pkgLine = file.Position(pos).Line
			break
		}
		if tok != token.COMMENT {
			continue
		}
		startLine := file.Position(pos).Line
		endLine := startLine + strings.Count(lit, "\n")
		comments = append(comments, commentItem{
			text:      lit,
			startLine: startLine,
			endLine:   endLine,
		})
	}

	var goBuildExpr constraint.Expr
	var hasGoBuild bool
	for _, c := range comments {
		if !constraint.IsGoBuild(c.text) {
			continue
		}
		if hasGoBuild {
			return nil, true, fmt.Errorf("multiple //go:build lines")
		}
		expr, err := constraint.Parse(c.text)
		if err != nil {
			return nil, true, err
		}
		goBuildExpr = expr
		hasGoBuild = true
	}
	if hasGoBuild {
		return goBuildExpr, true, nil
	}

	// No //go:build directive; honor Go's legacy // +build directives before a blank line preceding package.
	var plusExpr constraint.Expr
	var hasPlusBuild bool
	for _, c := range comments {
		if !constraint.IsPlusBuild(c.text) {
			continue
		}
		// // +build comments attached directly to the package line (no blank line) belong to doc comments, not build tags;
		// group-adjacent lines also check only the end of the contiguous comment group.
		groupEnd := c.endLine
		for _, nxt := range comments {
			if nxt.startLine > groupEnd && nxt.startLine <= groupEnd+1 && strings.HasPrefix(nxt.text, "//") {
				groupEnd = nxt.endLine
			}
		}
		if pkgLine > 0 && groupEnd >= pkgLine-1 {
			continue
		}
		expr, err := constraint.Parse(c.text)
		if err != nil {
			return nil, true, err
		}
		if plusExpr == nil {
			plusExpr = expr
		} else {
			plusExpr = &constraint.AndExpr{X: plusExpr, Y: expr}
		}
		hasPlusBuild = true
	}
	if hasPlusBuild {
		return plusExpr, true, nil
	}
	return nil, false, nil
}

func isStandardBuildTag(tag string) bool {
	if knownGOOS[tag] || knownGOARCH[tag] || tag == "unix" || tag == "gc" || tag == "cgo" || tag == "race" || tag == "msan" || tag == "asan" || tag == "ignore" {
		return true
	}
	if strings.HasPrefix(tag, "amd64.v") || strings.HasPrefix(tag, "arm64.v") || strings.HasPrefix(tag, "go1.") || strings.HasPrefix(tag, "goexperiment.") {
		return true
	}
	for _, tt := range build.Default.ToolTags {
		if tag == tt {
			return true
		}
	}
	return false
}

func collectCustomBuildTags(files []*parsedProdFile) []string {
	seen := map[string]bool{}
	var walkConstraint func(constraint.Expr)
	walkConstraint = func(expr constraint.Expr) {
		switch node := expr.(type) {
		case *constraint.AndExpr:
			walkConstraint(node.X)
			walkConstraint(node.Y)
		case *constraint.OrExpr:
			walkConstraint(node.X)
			walkConstraint(node.Y)
		case *constraint.NotExpr:
			walkConstraint(node.X)
		case *constraint.TagExpr:
			if !isStandardBuildTag(node.Tag) {
				seen[node.Tag] = true
			}
		}
	}
	for _, pf := range files {
		if pf.buildExpr != nil {
			walkConstraint(pf.buildExpr)
		}
	}
	out := make([]string, 0, len(seen))
	for tag := range seen {
		out = append(out, tag)
	}
	sort.Strings(out)
	return out
}

func collectFilePositiveCustomTags(expr constraint.Expr) map[string]bool {
	out := map[string]bool{}
	var walk func(e constraint.Expr, negated bool)
	walk = func(e constraint.Expr, negated bool) {
		if e == nil {
			return
		}
		switch node := e.(type) {
		case *constraint.AndExpr:
			walk(node.X, negated)
			walk(node.Y, negated)
		case *constraint.OrExpr:
			walk(node.X, negated)
			walk(node.Y, negated)
		case *constraint.NotExpr:
			walk(node.X, !negated)
		case *constraint.TagExpr:
			if !negated && !isStandardBuildTag(node.Tag) {
				out[node.Tag] = true
			}
		}
	}
	walk(expr, false)
	return out
}

func openFileFlagIsReadOnly(expr ast.Expr, osAliases map[string]bool) bool {
	for {
		paren, ok := expr.(*ast.ParenExpr)
		if !ok {
			break
		}
		expr = paren.X
	}
	switch node := expr.(type) {
	case *ast.BasicLit:
		return node.Kind == token.INT && node.Value == "0"
	case *ast.SelectorExpr:
		pkg, ok := node.X.(*ast.Ident)
		return ok && osAliases[pkg.Name] && node.Sel.Name == "O_RDONLY"
	}
	return false
}

var (
	psAssignRe        = regexp.MustCompile(`(?i)^\s*\$([A-Za-z_][A-Za-z0-9_]*)\s*(\+)?=`)
	psVarRefRe        = regexp.MustCompile(`\$([A-Za-z_][A-Za-z0-9_]*)`)
	nsiMacroRefRe     = regexp.MustCompile(`\$\{([A-Za-z_][A-Za-z0-9_]*)\}`)
	psWriteMethodHead = regexp.MustCompile(`(?i)\b(WriteAllText|WriteAllBytes)\s*\(`)
	jsAssignRe        = regexp.MustCompile(`^\s*(?:(?:const|let|var)\s+)?([A-Za-z_$][\w$]*)\s*(\+)?=\s*([\s\S]+?);?\s*$`)
	jsWriteCallHead   = regexp.MustCompile(`\b(rmSync|rm|unlinkSync|unlink|writeFileSync|writeFile|mkdirSync|mkdir|appendFileSync|appendFile|renameSync|rename|cpSync|cp|copyFileSync|copyFile|linkSync|symlinkSync|truncateSync|truncate|chmodSync|chmod|chownSync|chown|createWriteStream|openSync|open)\s*\(`)
	jsIdentRe         = regexp.MustCompile(`\b([A-Za-z_$][\w$]*)\b`)
	nsiStrCpyRe       = regexp.MustCompile(`(?i)^\s*(?:StrCpy\s+\$([A-Za-z_][A-Za-z0-9_]*)\s+(.+)|!define\s+([A-Za-z_][A-Za-z0-9_]*)\s+(.+))$`)
)

func extractBalancedParenContent(s string, openParenIdx int, escapeChar byte) string {
	if openParenIdx < 0 || openParenIdx >= len(s) || s[openParenIdx] != '(' {
		return ""
	}
	depth := 1
	quote := byte(0)
	for i := openParenIdx + 1; i < len(s); i++ {
		ch := s[i]
		if quote != 0 {
			if escapeChar != 0 && ch == escapeChar && quote != '\'' && i+1 < len(s) {
				i++
				continue
			}
			if escapeChar == '\\' && quote == '\'' && ch == '\\' && i+1 < len(s) {
				i++
				continue
			}
			if ch == quote {
				quote = 0
			}
			continue
		}
		switch ch {
		case '\'', '"', '`':
			quote = ch
		case '(':
			depth++
		case ')':
			depth--
			if depth == 0 {
				return s[openParenIdx+1 : i]
			}
		}
	}
	return s[openParenIdx+1:]
}

func splitPSShellArgs(line string) []string {
	var args []string
	var cur strings.Builder
	inSingle := false
	inDouble := false
	parenDepth := 0
	flush := func() {
		if cur.Len() > 0 {
			args = append(args, cur.String())
			cur.Reset()
		}
	}
	for i := 0; i < len(line); i++ {
		ch := line[i]
		if inSingle {
			cur.WriteByte(ch)
			if ch == '\'' {
				if i+1 < len(line) && line[i+1] == '\'' {
					i++
					cur.WriteByte(line[i])
					continue
				}
				inSingle = false
			}
			continue
		}
		if inDouble {
			cur.WriteByte(ch)
			if ch == '`' && i+1 < len(line) {
				i++
				cur.WriteByte(line[i])
				continue
			}
			if ch == '"' {
				if i+1 < len(line) && line[i+1] == '"' {
					i++
					cur.WriteByte(line[i])
					continue
				}
				inDouble = false
			}
			continue
		}
		if ch == '`' {
			j := i + 1
			for j < len(line) && (line[j] == ' ' || line[j] == '\t') {
				j++
			}
			if j < len(line) && (line[j] == '\r' || line[j] == '\n') {
				if line[j] == '\r' && j+1 < len(line) && line[j+1] == '\n' {
					j += 2
				} else {
					j++
				}
				flush()
				i = j - 1
				continue
			}
			if i+1 < len(line) {
				cur.WriteByte(ch)
				i++
				cur.WriteByte(line[i])
				continue
			}
		}
		switch ch {
		case '\'':
			inSingle = true
			cur.WriteByte(ch)
		case '"':
			inDouble = true
			cur.WriteByte(ch)
		case '(':
			parenDepth++
			cur.WriteByte(ch)
		case ')':
			if parenDepth > 0 {
				parenDepth--
			}
			cur.WriteByte(ch)
		case '#':
			if parenDepth == 0 {
				flush()
				return args
			}
			cur.WriteByte(ch)
		case ';':
			if parenDepth == 0 {
				flush()
				return args
			}
			cur.WriteByte(ch)
		case ' ', '\t', '\r', '\n':
			if parenDepth == 0 {
				flush()
			} else {
				cur.WriteByte(' ')
			}
		default:
			cur.WriteByte(ch)
		}
	}
	flush()
	return args
}

func stripPSSingleQuotedLiterals(expr string) string {
	var out strings.Builder
	out.Grow(len(expr))
	inSingle := false
	inDouble := false
	for i := 0; i < len(expr); i++ {
		ch := expr[i]
		if inSingle {
			if ch == '\'' {
				if i+1 < len(expr) && expr[i+1] == '\'' {
					i++
					continue
				}
				inSingle = false
				out.WriteByte(' ')
			}
			continue
		}
		if inDouble {
			if ch == '`' && i+1 < len(expr) {
				out.WriteByte(ch)
				out.WriteByte(expr[i+1])
				i++
				continue
			}
			if ch == '"' {
				if i+1 < len(expr) && expr[i+1] == '"' {
					out.WriteByte(ch)
					out.WriteByte(expr[i+1])
					i++
					continue
				}
				inDouble = false
			}
			out.WriteByte(ch)
			continue
		}
		if ch == '\'' {
			inSingle = true
			out.WriteByte(' ')
			continue
		}
		if ch == '"' {
			inDouble = true
		}
		out.WriteByte(ch)
	}
	return out.String()
}

func psExprTouchesUpstream(expr string, tainted map[string]bool) bool {
	if isUpstreamSnippet(expr) {
		return true
	}
	stripped := stripPSSingleQuotedLiterals(expr)
	for _, re := range []*regexp.Regexp{psVarRefRe, nsiMacroRefRe} {
		for _, m := range re.FindAllStringSubmatch(stripped, -1) {
			if tainted[strings.ToLower(m[1])] {
				return true
			}
		}
	}
	return false
}

func splitTopLevelCommas(s string) []string {
	var parts []string
	var cur strings.Builder
	quote := byte(0)
	depth := 0
	for i := 0; i < len(s); i++ {
		ch := s[i]
		if quote != 0 {
			cur.WriteByte(ch)
			if ch == '\\' && quote != '`' && i+1 < len(s) {
				i++
				cur.WriteByte(s[i])
				continue
			}
			if ch == quote {
				quote = 0
			}
			continue
		}
		switch ch {
		case '\'', '"', '`':
			quote = ch
			cur.WriteByte(ch)
		case '(', '[', '{':
			depth++
			cur.WriteByte(ch)
		case ')', ']', '}':
			if depth > 0 {
				depth--
			}
			cur.WriteByte(ch)
		case ',':
			if depth == 0 {
				parts = append(parts, strings.TrimSpace(cur.String()))
				cur.Reset()
			} else {
				cur.WriteByte(ch)
			}
		default:
			cur.WriteByte(ch)
		}
	}
	if strings.TrimSpace(cur.String()) != "" {
		parts = append(parts, strings.TrimSpace(cur.String()))
	}
	return parts
}

func stripJSStringLiterals(expr string) string {
	var out strings.Builder
	out.Grow(len(expr))
	inTemplate := false
	var tmplExprBraceDepth []int
	for i := 0; i < len(expr); i++ {
		ch := expr[i]
		if inTemplate {
			if ch == '\\' {
				if i+1 < len(expr) {
					i++
				}
				continue
			}
			if ch == '`' {
				inTemplate = false
				out.WriteByte(' ')
				continue
			}
			if ch == '$' && i+1 < len(expr) && expr[i+1] == '{' {
				i++
				inTemplate = false
				tmplExprBraceDepth = append(tmplExprBraceDepth, 0)
				out.WriteByte(' ')
				continue
			}
			continue
		}
		switch ch {
		case '\'', '"':
			quote := ch
			for i++; i < len(expr); i++ {
				c := expr[i]
				if c == '\\' {
					if i+1 < len(expr) {
						i++
					}
					continue
				}
				if c == quote {
					break
				}
			}
			out.WriteByte(' ')
		case '`':
			inTemplate = true
			out.WriteByte(' ')
		case '{':
			if len(tmplExprBraceDepth) > 0 {
				tmplExprBraceDepth[len(tmplExprBraceDepth)-1]++
			}
			out.WriteByte(ch)
		case '}':
			if len(tmplExprBraceDepth) > 0 {
				top := len(tmplExprBraceDepth) - 1
				if tmplExprBraceDepth[top] == 0 {
					tmplExprBraceDepth = tmplExprBraceDepth[:top]
					inTemplate = true
					out.WriteByte(' ')
					continue
				}
				tmplExprBraceDepth[top]--
			}
			out.WriteByte(ch)
		default:
			out.WriteByte(ch)
		}
	}
	return out.String()
}

func jsExprTouchesUpstream(expr string, tainted map[string]bool) bool {
	if isUpstreamSnippet(expr) {
		return true
	}
	for _, m := range jsIdentRe.FindAllStringSubmatch(stripJSStringLiterals(expr), -1) {
		if tainted[m[1]] {
			return true
		}
	}
	return false
}

func lineNumbersTable(src string) []int {
	lines := make([]int, len(src)+1)
	ln := 1
	for i := 0; i < len(src); i++ {
		lines[i] = ln
		if src[i] == '\n' {
			ln++
		}
	}
	lines[len(src)] = ln
	return lines
}

func scanJSUpstreamWrites(rel, src string) []string {
	var hits []string
	tainted := map[string]bool{}
	lineOf := lineNumbersTable(src)
	masked := make([]byte, len(src))
	isComment := make([]bool, len(src))
	blankNonNL := func(idx int, cmt bool) {
		if src[idx] == '\n' {
			masked[idx] = '\n'
		} else {
			masked[idx] = ' '
		}
		isComment[idx] = cmt
	}

	inTemplate := false
	var tmplBraceDepth []int
	for i := 0; i < len(src); i++ {
		ch := src[i]
		if inTemplate {
			blankNonNL(i, false)
			if ch == '\\' && i+1 < len(src) {
				i++
				blankNonNL(i, false)
				continue
			}
			if ch == '`' {
				inTemplate = false
				continue
			}
			if ch == '$' && i+1 < len(src) && src[i+1] == '{' {
				i++
				blankNonNL(i, false)
				inTemplate = false
				tmplBraceDepth = append(tmplBraceDepth, 0)
			}
			continue
		}
		if ch == '/' && i+1 < len(src) && src[i+1] == '/' {
			for ; i < len(src) && src[i] != '\n'; i++ {
				blankNonNL(i, true)
			}
			if i < len(src) {
				blankNonNL(i, true)
			}
			continue
		}
		if ch == '/' && i+1 < len(src) && src[i+1] == '*' {
			blankNonNL(i, true)
			i++
			blankNonNL(i, true)
			for i++; i < len(src); i++ {
				blankNonNL(i, true)
				if src[i] == '*' && i+1 < len(src) && src[i+1] == '/' {
					i++
					blankNonNL(i, true)
					break
				}
			}
			continue
		}
		if ch == '\'' || ch == '"' {
			quote := ch
			blankNonNL(i, false)
			for i++; i < len(src); i++ {
				c := src[i]
				blankNonNL(i, false)
				if c == '\\' && i+1 < len(src) {
					i++
					blankNonNL(i, false)
					continue
				}
				if c == quote || c == '\n' {
					break
				}
			}
			continue
		}
		if ch == '`' {
			blankNonNL(i, false)
			inTemplate = true
			continue
		}
		if ch == '{' && len(tmplBraceDepth) > 0 {
			tmplBraceDepth[len(tmplBraceDepth)-1]++
		} else if ch == '}' && len(tmplBraceDepth) > 0 {
			top := len(tmplBraceDepth) - 1
			if tmplBraceDepth[top] == 0 {
				tmplBraceDepth = tmplBraceDepth[:top]
				blankNonNL(i, false)
				inTemplate = true
				continue
			}
			tmplBraceDepth[top]--
		}
		masked[i] = ch
	}

	// Check hardcoded local upstream paths line-by-line excluding comment-only bytes.
	lineStart := 0
	lineNum := 1
	for i := 0; i <= len(src); i++ {
		if i == len(src) || src[i] == '\n' {
			var sb strings.Builder
			for k := lineStart; k < i; k++ {
				if !isComment[k] {
					sb.WriteByte(src[k])
				}
			}
			codeLine := sb.String()
			trimmed := strings.TrimSpace(codeLine)
			if trimmed != "" && !strings.HasPrefix(trimmed, "throw ") && (strings.Contains(codeLine, `C:\AI\Deepseek-Harness-Desktop`) || strings.Contains(codeLine, `C:/AI/Deepseek-Harness-Desktop`)) {
				hits = append(hits, fmt.Sprintf("%s:%d hardcodes local upstream repo path", rel, lineNum))
			}
			lineStart = i + 1
			lineNum++
		}
	}

	noComment := make([]byte, len(src))
	for i := 0; i < len(src); i++ {
		if isComment[i] {
			noComment[i] = ' '
		} else {
			noComment[i] = src[i]
		}
	}
	noCommentStr := string(noComment)
	maskedStr := string(masked)
	var stmts []jsCodeSpan
	isExprOrPatternBrace := func(seg string) bool {
		seg = strings.TrimSpace(seg)
		if seg == "" {
			return false
		}
		if strings.HasSuffix(seg, "const") || strings.HasSuffix(seg, "let") || strings.HasSuffix(seg, "var") {
			toks := strings.Fields(seg)
			lastTok := toks[len(toks)-1]
			return lastTok == "const" || lastTok == "let" || lastTok == "var"
		}
		return strings.HasPrefix(seg, "import ") || seg == "import" || strings.HasPrefix(seg, "import\t") || strings.HasPrefix(seg, "import\n")
	}

	parenDepth, bracketDepth, exprBraceDepth, curBlockDepth := 0, 0, 0, 0
	stmtStart := 0
	for i := 0; i < len(masked); i++ {
		ch := masked[i]
		switch ch {
		case '(':
			parenDepth++
		case ')':
			if parenDepth > 0 {
				parenDepth--
			}
		case '[':
			bracketDepth++
		case ']':
			if bracketDepth > 0 {
				bracketDepth--
			}
		case '{':
			if parenDepth == 0 && bracketDepth == 0 {
				if exprBraceDepth > 0 || isExprOrPatternBrace(maskedStr[stmtStart:i]) {
					exprBraceDepth++
				} else {
					if strings.TrimSpace(maskedStr[stmtStart:i]) != "" {
						stmts = append(stmts, jsCodeSpan{start: stmtStart, end: i, blkDepth: curBlockDepth})
					}
					stmtStart = i + 1
					curBlockDepth++
				}
			}
		case '}':
			if parenDepth == 0 && bracketDepth == 0 {
				if exprBraceDepth > 0 {
					exprBraceDepth--
				} else {
					if strings.TrimSpace(maskedStr[stmtStart:i]) != "" {
						stmts = append(stmts, jsCodeSpan{start: stmtStart, end: i, blkDepth: curBlockDepth})
					}
					stmtStart = i + 1
					if curBlockDepth > 0 {
						curBlockDepth--
					}
				}
			}
		case ';':
			if parenDepth == 0 && bracketDepth == 0 && exprBraceDepth == 0 {
				if strings.TrimSpace(maskedStr[stmtStart:i]) != "" {
					stmts = append(stmts, jsCodeSpan{start: stmtStart, end: i, blkDepth: curBlockDepth})
				}
				stmtStart = i + 1
			}
		case '\n':
			if parenDepth == 0 && bracketDepth == 0 && exprBraceDepth == 0 {
				seg := strings.TrimSpace(maskedStr[stmtStart:i])
				if seg != "" {
					last := seg[len(seg)-1]
					prevContinues := last == '+' || last == '=' || last == ',' || last == '.' || last == '?' || last == ':' || last == '(' || last == '[' || strings.HasSuffix(seg, "&&") || strings.HasSuffix(seg, "||")
					nextNonWS := byte(0)
					for j := i + 1; j < len(masked); j++ {
						if masked[j] != ' ' && masked[j] != '\t' && masked[j] != '\r' && masked[j] != '\n' {
							nextNonWS = masked[j]
							break
						}
					}
					if !prevContinues && nextNonWS != '.' && nextNonWS != '(' && nextNonWS != '[' && nextNonWS != '?' {
						stmts = append(stmts, jsCodeSpan{start: stmtStart, end: i, blkDepth: curBlockDepth})
						stmtStart = i + 1
					}
				}
			}
		}
	}
	if strings.TrimSpace(maskedStr[stmtStart:]) != "" {
		stmts = append(stmts, jsCodeSpan{start: stmtStart, end: len(masked), blkDepth: curBlockDepth})
	}

	seenWriteHit := map[string]bool{}
	poisonedBindings, topConstSpans, safeImportSpans := collectPoisonedJSBindings(maskedStr, noCommentStr, stmts)
	fsBindings := newJSFSBindings()
	for idx, st := range stmts {
		if safeImportSpans[idx] {
			fsBindings.updateFromSafeImport(noCommentStr[st.start:st.end], poisonedBindings)
		}
	}
	inspectCallsInRange := func(lo, hi int) {
		for _, loc := range jsWriteCallHead.FindAllStringSubmatchIndex(maskedStr[lo:hi], -1) {
			op := maskedStr[lo+loc[2] : lo+loc[3]]
			openParen := lo + loc[1] - 1
			args := splitTopLevelCommas(extractBalancedParenContent(src, openParen, '\\'))
			if (op == "openSync" || op == "open") && jsOpenArgsAreReadOnly(op, args, fsBindings) {
				continue
			}
			var targets []string
			switch op {
			case "cpSync", "cp", "copyFileSync", "copyFile", "linkSync", "symlinkSync":
				if len(args) >= 2 {
					targets = []string{args[1]}
				}
			case "renameSync", "rename":
				for i := 0; i < len(args) && i < 2; i++ {
					targets = append(targets, args[i])
				}
			default:
				if len(args) >= 1 {
					targets = []string{args[0]}
				}
			}
			for _, tgt := range targets {
				if jsExprTouchesUpstream(tgt, tainted) {
					msg := fmt.Sprintf("%s:%d mixes upstream target with write operation %s", rel, lineOf[lo+loc[0]], op)
					if !seenWriteHit[msg] {
						seenWriteHit[msg] = true
						hits = append(hits, msg)
					}
					break
				}
			}
		}
	}

	assignRe := regexp.MustCompile(`^(?:\s*(?:export\s+)?(?:const|let|var)\s+|\s*)([A-Za-z_$][\w$]*)\s*(\+)?=`)
	for idx, st := range stmts {
		subMasked := maskedStr[st.start:st.end]
		subNoComment := noCommentStr[st.start:st.end]
		if topConstSpans[idx] {
			fsBindings.updateFromSafeTopConst(subNoComment, poisonedBindings)
		}
		if m := assignRe.FindStringSubmatchIndex(subMasked); m != nil {
			vName := subMasked[m[2]:m[3]]
			isAdd := m[4] >= 0
			eqEnd := st.start + m[1]
			nextCh := byte(0)
			if eqEnd < st.end {
				nextCh = src[eqEnd]
			}
			if nextCh != '=' && nextCh != '>' && !strings.HasPrefix(strings.TrimSpace(subMasked), "throw ") {
				rhsRaw := src[eqEnd:st.end]
				rhsTaint := jsExprTouchesUpstream(rhsRaw, tainted)
				if isAdd {
					tainted[vName] = tainted[vName] || rhsTaint
				} else if rhsTaint {
					tainted[vName] = true
				} else {
					delete(tainted, vName)
				}
			}
		}
		if !strings.HasPrefix(strings.TrimSpace(subMasked), "throw ") {
			inspectCallsInRange(st.start, st.end)
		}
	}
	return hits
}

func scanPSUpstreamWrites(rel, src string) []string {
	var hits []string
	tainted := map[string]bool{}
	lineOf := lineNumbersTable(src)
	masked := make([]byte, len(src))
	isComment := make([]bool, len(src))
	blankNonNL := func(idx int, cmt bool) {
		if src[idx] == '\n' {
			masked[idx] = '\n'
		} else {
			masked[idx] = ' '
		}
		isComment[idx] = cmt
	}

	lineAtStart := true
	for i := 0; i < len(src); i++ {
		ch := src[i]
		if ch == '<' && i+1 < len(src) && src[i+1] == '#' {
			blankNonNL(i, true)
			i++
			blankNonNL(i, true)
			for i++; i < len(src); i++ {
				blankNonNL(i, true)
				if src[i] == '#' && i+1 < len(src) && src[i+1] == '>' {
					i++
					blankNonNL(i, true)
					break
				}
			}
			lineAtStart = false
			continue
		}
		if ch == '#' {
			for ; i < len(src) && src[i] != '\n'; i++ {
				blankNonNL(i, true)
			}
			if i < len(src) {
				blankNonNL(i, true)
				lineAtStart = true
			}
			continue
		}
		if ch == '@' && i+1 < len(src) && (src[i+1] == '\'' || src[i+1] == '"') {
			q := src[i+1]
			blankNonNL(i, false)
			i++
			blankNonNL(i, false)
			for i++; i < len(src); i++ {
				blankNonNL(i, false)
				if src[i] == '\n' {
					if strings.HasPrefix(strings.TrimSpace(src[i+1:]), string([]byte{q, '@'})) {
						for i++; i < len(src) && src[i] != '\n'; i++ {
							blankNonNL(i, false)
						}
						if i < len(src) {
							blankNonNL(i, false)
						}
						lineAtStart = true
						break
					}
				}
			}
			continue
		}
		if ch == '\'' {
			blankNonNL(i, false)
			for i++; i < len(src); i++ {
				c := src[i]
				blankNonNL(i, false)
				if c == '\'' {
					if i+1 < len(src) && src[i+1] == '\'' {
						i++
						blankNonNL(i, false)
						continue
					}
					break
				}
			}
			lineAtStart = false
			continue
		}
		if ch == '"' {
			blankNonNL(i, false)
			for i++; i < len(src); i++ {
				c := src[i]
				blankNonNL(i, false)
				if c == '`' && i+1 < len(src) {
					i++
					blankNonNL(i, false)
					continue
				}
				if c == '"' {
					if i+1 < len(src) && src[i+1] == '"' {
						i++
						blankNonNL(i, false)
						continue
					}
					break
				}
			}
			lineAtStart = false
			continue
		}
		masked[i] = ch
		lineAtStart = ch == '\n'
	}
	_ = lineAtStart

	lineStart := 0
	lineNum := 1
	for i := 0; i <= len(src); i++ {
		if i == len(src) || src[i] == '\n' {
			var sb strings.Builder
			for k := lineStart; k < i; k++ {
				if !isComment[k] {
					sb.WriteByte(src[k])
				}
			}
			codeLine := sb.String()
			trimmed := strings.TrimSpace(codeLine)
			if trimmed != "" && !strings.HasPrefix(strings.ToLower(trimmed), "throw ") && (strings.Contains(codeLine, `C:\AI\Deepseek-Harness-Desktop`) || strings.Contains(codeLine, `C:/AI/Deepseek-Harness-Desktop`)) {
				hits = append(hits, fmt.Sprintf("%s:%d hardcodes local upstream repo path", rel, lineNum))
			}
			lineStart = i + 1
			lineNum++
		}
	}

	type span struct{ start, end int }
	var stmts []span
	parenDepth, braceDepth, bracketDepth := 0, 0, 0
	stmtStart := 0
	maskedStr := string(masked)
	for i := 0; i < len(masked); i++ {
		ch := masked[i]
		if ch == '`' {
			j := i + 1
			for j < len(masked) && (masked[j] == ' ' || masked[j] == '\t') {
				j++
			}
			if j < len(masked) && (masked[j] == '\r' || masked[j] == '\n') {
				if masked[j] == '\r' && j+1 < len(masked) && masked[j+1] == '\n' {
					i = j + 1
				} else {
					i = j
				}
				continue
			}
		}
		switch ch {
		case '(':
			parenDepth++
		case ')':
			if parenDepth > 0 {
				parenDepth--
			}
		case '{':
			braceDepth++
			if parenDepth == 0 && bracketDepth == 0 {
				if strings.TrimSpace(maskedStr[stmtStart:i]) != "" {
					stmts = append(stmts, span{stmtStart, i})
				}
				stmtStart = i + 1
			}
		case '}':
			if braceDepth > 0 {
				braceDepth--
			}
			if parenDepth == 0 && bracketDepth == 0 {
				if strings.TrimSpace(maskedStr[stmtStart:i]) != "" {
					stmts = append(stmts, span{stmtStart, i})
				}
				stmtStart = i + 1
			}
		case '[':
			bracketDepth++
		case ']':
			if bracketDepth > 0 {
				bracketDepth--
			}
		case ';', '\n':
			if parenDepth == 0 && bracketDepth == 0 {
				if strings.TrimSpace(maskedStr[stmtStart:i]) != "" {
					stmts = append(stmts, span{stmtStart, i})
				}
				stmtStart = i + 1
			}
		}
	}
	if strings.TrimSpace(maskedStr[stmtStart:]) != "" {
		stmts = append(stmts, span{stmtStart, len(masked)})
	}

	seenHit := map[string]bool{}
	for _, st := range stmts {
		subMasked := maskedStr[st.start:st.end]
		if strings.TrimSpace(subMasked) == "" || strings.HasPrefix(strings.ToLower(strings.TrimSpace(subMasked)), "throw ") {
			continue
		}
		rawStmt := src[st.start:st.end]
		rhsOffset := 0
		if m := psAssignRe.FindStringSubmatchIndex(subMasked); m != nil {
			vName := strings.ToLower(subMasked[m[2]:m[3]])
			isAdd := m[4] >= 0
			rhsOffset = m[1]
			rhs := ""
			if st.start+rhsOffset < st.end {
				rhs = src[st.start+rhsOffset : st.end]
			}
			rhsTaint := psExprTouchesUpstream(rhs, tainted)
			if isAdd {
				tainted[vName] = tainted[vName] || rhsTaint
			} else if rhsTaint {
				tainted[vName] = true
			} else {
				delete(tainted, vName)
			}
			rawStmt = rhs
			subMasked = maskedStr[st.start+rhsOffset : st.end]
		}
		for _, loc := range psWriteMethodHead.FindAllStringSubmatchIndex(subMasked, -1) {
			op := subMasked[loc[2]:loc[3]]
			args := splitTopLevelCommas(extractBalancedParenContent(src, st.start+rhsOffset+loc[1]-1, '`'))
			if len(args) >= 1 && psExprTouchesUpstream(args[0], tainted) {
				msg := fmt.Sprintf("%s:%d writes upstream path via %s", rel, lineOf[st.start+rhsOffset+loc[0]], op)
				if !seenHit[msg] {
					seenHit[msg] = true
					hits = append(hits, msg)
				}
			}
		}
		toks := splitPSShellArgs(strings.TrimSpace(rawStmt))
		if len(toks) == 0 {
			continue
		}
		cmd := strings.ToLower(toks[0])
		args := toks[1:]
		var targets []string
		switch cmd {
		case "remove-item", "clear-content", "new-item":
			targets = psTargetArgs(args, true)
		case "set-content", "out-file", "add-content":
			targets = psTargetArgs(args, false)
		case "copy-item", "robocopy":
			targets = psDestOnlyArgs(args)
		case "move-item":
			targets = append(psTargetArgs(args, false), psDestOnlyArgs(args)...)
		}
		for _, tgt := range targets {
			if psExprTouchesUpstream(tgt, tainted) {
				msg := fmt.Sprintf("%s:%d mixes upstream target with write operation %s", rel, lineOf[st.start+rhsOffset], toks[0])
				if !seenHit[msg] {
					seenHit[msg] = true
					hits = append(hits, msg)
				}
				break
			}
		}
	}
	return hits
}

func checkScriptUpstreamWrites(rel, ext, src string) []string {
	switch ext {
	case ".ps1":
		return scanPSUpstreamWrites(rel, src)
	case ".mjs", ".cjs", ".js":
		return scanJSUpstreamWrites(rel, src)
	}
	var hits []string
	tainted := map[string]bool{}
	for idx, rawLine := range strings.Split(src, "\n") {
		lineNo := idx + 1
		trimmed := strings.TrimSpace(rawLine)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") || strings.HasPrefix(trimmed, ";") || strings.HasPrefix(trimmed, "throw ") {
			continue
		}
		if strings.Contains(rawLine, `C:\AI\Deepseek-Harness-Desktop`) || strings.Contains(rawLine, `C:/AI/Deepseek-Harness-Desktop`) {
			hits = append(hits, fmt.Sprintf("%s:%d hardcodes local upstream repo path", rel, lineNo))
			continue
		}
		switch ext {
		case ".nsi", ".nsh":
			if m := nsiStrCpyRe.FindStringSubmatch(rawLine); m != nil {
				vName := m[1]
				rhs := m[2]
				if vName == "" {
					vName = m[3]
					rhs = m[4]
				}
				if psExprTouchesUpstream(rhs, tainted) {
					tainted[strings.ToLower(vName)] = true
				} else {
					delete(tainted, strings.ToLower(vName))
				}
			}
			low := strings.ToLower(trimmed)
			if strings.HasPrefix(low, "installdir ") || strings.HasPrefix(low, "delete ") || strings.HasPrefix(low, "rmdir ") || strings.HasPrefix(low, "copyfiles ") || strings.HasPrefix(low, "rename ") || strings.HasPrefix(low, "createdirectory ") || strings.HasPrefix(low, "setoutpath ") || strings.HasPrefix(low, "writeuninstaller ") || strings.HasPrefix(low, "fileopen ") {
				if psExprTouchesUpstream(trimmed, tainted) {
					op := strings.Fields(trimmed)[0]
					hits = append(hits, fmt.Sprintf("%s:%d mixes upstream target with write operation %s", rel, lineNo, op))
				}
			}
		case ".sh":
			if m := regexp.MustCompile(`^\s*([A-Za-z_][A-Za-z0-9_]*)=(.+)$`).FindStringSubmatch(rawLine); m != nil {
				vName := strings.ToLower(m[1])
				rhs := m[2]
				if psExprTouchesUpstream(rhs, tainted) || isUpstreamSnippet(rhs) {
					tainted[vName] = true
				} else {
					delete(tainted, vName)
				}
			}
			low := strings.ToLower(trimmed)
			if strings.HasPrefix(low, "rm ") || strings.HasPrefix(low, "mkdir ") || strings.HasPrefix(low, "mv ") || strings.HasPrefix(low, "cp ") {
				if psExprTouchesUpstream(trimmed, tainted) {
					op := strings.Fields(trimmed)[0]
					hits = append(hits, fmt.Sprintf("%s:%d mixes upstream target with write operation %s", rel, lineNo, op))
				}
			}
		}
	}
	return hits
}

func psTargetArgs(args []string, takeAllPositional bool) []string {
	var targets []string
	var pos []string
	for i := 0; i < len(args); i++ {
		tok := args[i]
		low := strings.ToLower(tok)
		if strings.HasPrefix(tok, "-") {
			if (low == "-path" || low == "-literalpath" || low == "-filepath") && i+1 < len(args) {
				targets = append(targets, args[i+1])
				i++
				continue
			}
			if (low == "-value" || low == "-encoding" || low == "-filter" || low == "-itemtype" || low == "-destination") && i+1 < len(args) {
				i++
				continue
			}
			continue
		}
		pos = append(pos, tok)
	}
	if takeAllPositional {
		targets = append(targets, pos...)
	} else if len(pos) > 0 {
		targets = append(targets, pos[0])
	}
	return targets
}

func psDestOnlyArgs(args []string) []string {
	var targets []string
	var pos []string
	hasExplicitSource := false
	for i := 0; i < len(args); i++ {
		tok := args[i]
		low := strings.ToLower(tok)
		if strings.HasPrefix(tok, "-") || strings.HasPrefix(tok, "/") {
			if (low == "-destination" || low == "-target") && i+1 < len(args) {
				targets = append(targets, args[i+1])
				i++
				continue
			}
			if (low == "-path" || low == "-literalpath") && i+1 < len(args) {
				hasExplicitSource = true
				i++
				continue
			}
			if (low == "-filter" || low == "-include" || low == "-exclude" || low == "/xf" || low == "/xd" || low == "/log" || low == "/lev" || low == "/r" || low == "/w") && i+1 < len(args) {
				i++
				continue
			}
			continue
		}
		pos = append(pos, tok)
	}
	if hasExplicitSource {
		if len(pos) >= 1 {
			targets = append(targets, pos[0])
		}
	} else if len(pos) >= 2 {
		targets = append(targets, pos[1])
	}
	return targets
}

type satResult int

const (
	satUnsatisfiable satResult = iota
	satSatisfiable
	satIndeterminate
)

func solveConstraintCoexistence(exprs []constraint.Expr, targetOS, arch string, cgo bool, maxGoMinor int) (map[string]bool, satResult) {
	const (
		triFalse   = -1
		triUnknown = 0
		triTrue    = 1
	)
	toolTags := map[string]bool{}
	for _, tt := range defaultToolTagsForArch(arch) {
		toolTags[tt] = true
	}
	evalStd := func(tag string) (bool, bool) {
		if tag == targetOS || tag == arch || tag == "gc" {
			return true, true
		}
		if tag == "unix" {
			return targetOS != "windows", true
		}
		if tag == "cgo" {
			return cgo, true
		}
		if toolTags[tag] {
			return true, true
		}
		if ok, isGo := evalGoReleaseTag(tag, maxGoMinor); isGo {
			return ok, true
		}
		if isStandardBuildTag(tag) {
			return false, true
		}
		return false, false
	}
	var evalTri func(e constraint.Expr, assigned map[string]bool) int
	evalTri = func(e constraint.Expr, assigned map[string]bool) int {
		if e == nil {
			return triTrue
		}
		switch node := e.(type) {
		case *constraint.TagExpr:
			if v, ok := evalStd(node.Tag); ok {
				if v {
					return triTrue
				}
				return triFalse
			}
			if v, ok := assigned[node.Tag]; ok {
				if v {
					return triTrue
				}
				return triFalse
			}
			return triUnknown
		case *constraint.NotExpr:
			return -evalTri(node.X, assigned)
		case *constraint.AndExpr:
			l := evalTri(node.X, assigned)
			if l == triFalse {
				return triFalse
			}
			r := evalTri(node.Y, assigned)
			if r == triFalse {
				return triFalse
			}
			if l == triTrue && r == triTrue {
				return triTrue
			}
			return triUnknown
		case *constraint.OrExpr:
			l := evalTri(node.X, assigned)
			if l == triTrue {
				return triTrue
			}
			r := evalTri(node.Y, assigned)
			if r == triTrue {
				return triTrue
			}
			if l == triFalse && r == triFalse {
				return triFalse
			}
			return triUnknown
		}
		return triUnknown
	}
	var nextTag func(e constraint.Expr, assigned map[string]bool) string
	nextTag = func(e constraint.Expr, assigned map[string]bool) string {
		if e == nil {
			return ""
		}
		switch node := e.(type) {
		case *constraint.TagExpr:
			if _, ok := evalStd(node.Tag); ok {
				return ""
			}
			if _, ok := assigned[node.Tag]; !ok {
				return node.Tag
			}
		case *constraint.NotExpr:
			return nextTag(node.X, assigned)
		case *constraint.AndExpr:
			if t := nextTag(node.X, assigned); t != "" {
				return t
			}
			return nextTag(node.Y, assigned)
		case *constraint.OrExpr:
			if t := nextTag(node.X, assigned); t != "" {
				return t
			}
			return nextTag(node.Y, assigned)
		}
		return ""
	}
	stepsLeft := 4096
	budgetExhausted := false
	var search func(assigned map[string]bool) (map[string]bool, bool)
	search = func(assigned map[string]bool) (map[string]bool, bool) {
		allTrue := true
		pickTag := ""
		for _, expr := range exprs {
			val := evalTri(expr, assigned)
			if val == triFalse {
				return nil, false
			}
			if val == triUnknown {
				allTrue = false
				if pickTag == "" {
					pickTag = nextTag(expr, assigned)
				}
			}
		}
		if allTrue {
			out := map[string]bool{}
			for k, v := range assigned {
				if v {
					out[k] = true
				}
			}
			return out, true
		}
		if pickTag == "" {
			return nil, false
		}
		if stepsLeft <= 0 {
			budgetExhausted = true
			return nil, false
		}
		stepsLeft--
		for _, choice := range []bool{true, false} {
			assigned[pickTag] = choice
			if w, ok := search(assigned); ok {
				return w, true
			}
		}
		delete(assigned, pickTag)
		return nil, false
	}
	if w, ok := search(map[string]bool{}); ok {
		return w, satSatisfiable
	}
	if budgetExhausted {
		return nil, satIndeterminate
	}
	return nil, satUnsatisfiable
}

func evalBuildTagForConfig(tag, targetOS, arch string, cgo bool, maxGoMinor int, customTags map[string]bool) bool {
	if tag == targetOS || tag == arch || tag == "gc" {
		return true
	}
	if tag == "unix" {
		return targetOS != "windows"
	}
	if tag == "cgo" {
		return cgo
	}
	for _, tt := range defaultToolTagsForArch(arch) {
		if tt == tag {
			return true
		}
	}
	if ok, isGo := evalGoReleaseTag(tag, maxGoMinor); isGo {
		return ok
	}
	return customTags[tag]
}

func fileMatchesBuildConfig(pf *parsedProdFile, targetOS, arch string, cgo bool, customTags map[string]bool, maxGoMinor int) bool {
	if pf.usesCgo && !cgo {
		return false
	}
	fileOS, fileArch := parseGoFilenameOSArch(pf.rel)
	if !filenameMatchesTarget(fileOS, fileArch, targetOS, arch) {
		return false
	}
	if pf.buildExpr == nil {
		return true
	}
	return pf.buildExpr.Eval(func(tag string) bool {
		return evalBuildTagForConfig(tag, targetOS, arch, cgo, maxGoMinor, customTags)
	})
}

// CheckUpstreamReadOnly scans production Go files and build/packaging scripts
// to verify nothing writes, deletes, or installs into Deepseek-Harness-Desktop
// or reference/electron.
func CheckUpstreamReadOnly(repoRoot string) ([]string, error) {
	var hits []string
	maxGoMinor := currentGoMinorVersion()

	checkGoLocalPath := func(rel string, src string) {
		for idx, line := range strings.Split(src, "\n") {
			trimmed := strings.TrimSpace(line)
			if strings.HasPrefix(trimmed, "//") || strings.HasPrefix(trimmed, "/*") || strings.HasPrefix(trimmed, "*") {
				continue
			}
			if strings.Contains(line, `C:\AI\Deepseek-Harness-Desktop`) || strings.Contains(line, `C:/AI/Deepseek-Harness-Desktop`) {
				hits = append(hits, fmt.Sprintf("%s:%d hardcodes local upstream repo path", rel, idx+1))
			}
		}
	}

	byPkg := map[string][]*parsedProdFile{}
	var pkgDirs []string

	if err := walkProductionGoFiles(repoRoot, func(p, rel string) error {
		if strings.HasPrefix(rel, "internal/archguard/") {
			return nil
		}
		raw, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		checkGoLocalPath(rel, string(raw))
		fset := token.NewFileSet()
		f, parseErr := parser.ParseFile(fset, p, raw, 0)
		if parseErr != nil {
			return parseErr
		}
		osAliases := map[string]bool{}
		joinAliases := map[string]bool{}
		usesCgo := false
		for _, imp := range f.Imports {
			pVal, err := strconv.Unquote(imp.Path.Value)
			if err != nil {
				continue
			}
			if pVal == "C" {
				usesCgo = true
				continue
			}
			local := filepath.Base(pVal)
			if imp.Name != nil && imp.Name.Name != "" {
				if imp.Name.Name == "." || imp.Name.Name == "_" {
					continue
				}
				local = imp.Name.Name
			}
			switch pVal {
			case "os":
				osAliases[local] = true
			case "path/filepath", "path":
				joinAliases[local] = true
			}
		}
		pkgDir := filepath.Dir(p)
		if _, exists := byPkg[pkgDir]; !exists {
			pkgDirs = append(pkgDirs, pkgDir)
		}
		rawSrc := string(raw)
		prodBuildExpr, _, _ := parseGoHeaderBuildConstraint(raw)
		byPkg[pkgDir] = append(byPkg[pkgDir], &parsedProdFile{
			rel:         rel,
			pkgDir:      pkgDir,
			rawSrc:      rawSrc,
			fset:        fset,
			file:        f,
			buildExpr:   prodBuildExpr,
			usesCgo:     usesCgo,
			osAliases:   osAliases,
			joinAliases: joinAliases,
		})
		return nil
	}); err != nil {
		return nil, err
	}
	sort.Strings(pkgDirs)
	targetOSes := []string{"windows", "linux", "darwin"}
	targetArches := []string{"amd64", "arm64"}
	cgoChoices := []bool{false, true}
	seenHits := map[string]bool{}
	inspectPkgSubset := func(subset []*parsedProdFile) {
		if len(subset) == 0 {
			return
		}
		var astFiles []*upstreamFileInput
		for _, pf := range subset {
			astFiles = append(astFiles, &upstreamFileInput{file: pf.file, joinAliases: pf.joinAliases})
		}
		identObj, state := analyzePkgStringBindings(astFiles)
		for _, pf := range subset {
			if len(pf.osAliases) == 0 {
				continue
			}
			ast.Inspect(pf.file, func(n ast.Node) bool {
				call, ok := n.(*ast.CallExpr)
				if !ok {
					return true
				}
				sel, ok := call.Fun.(*ast.SelectorExpr)
				if !ok {
					return true
				}
				pkgIdent, ok := sel.X.(*ast.Ident)
				if !ok || !pf.osAliases[pkgIdent.Name] {
					return true
				}
				var checkArgs []ast.Expr
				switch sel.Sel.Name {
				case "WriteFile", "Create", "CreateTemp", "Mkdir", "MkdirTemp", "MkdirAll", "Remove", "RemoveAll", "Truncate", "Chmod", "Chown", "Chtimes":
					if len(call.Args) >= 1 {
						checkArgs = call.Args[:1]
					}
				case "Rename":
					for i := 0; i < len(call.Args) && i < 2; i++ {
						checkArgs = append(checkArgs, call.Args[i])
					}
				case "Symlink", "Link":
					if len(call.Args) >= 2 {
						checkArgs = []ast.Expr{call.Args[1]}
					}
				case "OpenFile":
					if len(call.Args) >= 2 && openFileFlagIsReadOnly(call.Args[1], pf.osAliases) {
						return true
					}
					if len(call.Args) >= 1 {
						checkArgs = call.Args[:1]
					}
				default:
					return true
				}
				callee := pkgIdent.Name + "." + sel.Sel.Name
				for _, arg := range checkArgs {
					if exprTouchesUpstream(arg, identObj, state, pf.joinAliases) {
						pos := pf.fset.Position(call.Pos())
						msg := fmt.Sprintf("%s:%d calls %s with upstream path", pf.rel, pos.Line, callee)
						if !seenHits[msg] {
							seenHits[msg] = true
							hits = append(hits, msg)
						}
						break
					}
				}
				return true
			})
		}
	}
	for _, pkgDir := range pkgDirs {
		pkgRelRaw, _ := filepath.Rel(repoRoot, pkgDir)
		pkgRel := filepath.ToSlash(pkgRelRaw)
		files := byPkg[pkgDir]
		sort.Slice(files, func(i, j int) bool { return files[i].rel < files[j].rel })
		customTags := collectCustomBuildTags(files)
		var tagSets []map[string]bool
		if len(customTags) <= 8 {
			limit := 1 << len(customTags)
			for mask := 0; mask < limit; mask++ {
				set := map[string]bool{}
				for bit, tag := range customTags {
					if mask&(1<<bit) != 0 {
						set[tag] = true
					}
				}
				tagSets = append(tagSets, set)
			}
		} else {
			tagSets = append(tagSets, map[string]bool{})
			allSet := map[string]bool{}
			for _, tag := range customTags {
				allSet[tag] = true
				tagSets = append(tagSets, map[string]bool{tag: true})
			}
			tagSets = append(tagSets, allSet)
			var fileTagSets []map[string]bool
			for _, pf := range files {
				if pf.buildExpr != nil {
					if posSet := collectFilePositiveCustomTags(pf.buildExpr); len(posSet) > 0 {
						fileTagSets = append(fileTagSets, posSet)
						tagSets = append(tagSets, posSet)
					}
				}
			}
			for i := 0; i < len(fileTagSets); i++ {
				for j := i + 1; j < len(fileTagSets); j++ {
					merged := map[string]bool{}
					for k := range fileTagSets[i] {
						merged[k] = true
					}
					for k := range fileTagSets[j] {
						merged[k] = true
					}
					tagSets = append(tagSets, merged)
				}
			}
		}

		matchedAnyConfig := make([]bool, len(files))
		seenSubsets := map[string]bool{}
		runConfig := func(targetOS, arch string, cgo bool, customSet map[string]bool) {
			var subset []*parsedProdFile
			var keyParts []string
			for idx, pf := range files {
				if fileMatchesBuildConfig(pf, targetOS, arch, cgo, customSet, maxGoMinor) {
					matchedAnyConfig[idx] = true
					subset = append(subset, pf)
					keyParts = append(keyParts, strconv.Itoa(idx))
				}
			}
			if len(subset) == 0 {
				return
			}
			key := strings.Join(keyParts, ",")
			if seenSubsets[key] {
				return
			}
			seenSubsets[key] = true
			inspectPkgSubset(subset)
		}
		if len(customTags) <= 8 {
			for _, targetOS := range targetOSes {
				for _, arch := range targetArches {
					for _, cgo := range cgoChoices {
						for _, customSet := range tagSets {
							runConfig(targetOS, arch, cgo, customSet)
						}
					}
				}
			}
		} else {
			// Build package symbol definitions & references so SAT can solve 3+-file transitive chains.
			defFiles := map[string][]int{}
			fileRefs := make([]map[string]bool, len(files))
			for idx, pf := range files {
				refs := map[string]bool{}
				fileRefs[idx] = refs
				addDef := func(name string) {
					if name == "" || name == "_" {
						return
					}
					list := defFiles[name]
					if len(list) == 0 || list[len(list)-1] != idx {
						defFiles[name] = append(list, idx)
					}
				}
				for _, decl := range pf.file.Decls {
					switch d := decl.(type) {
					case *ast.GenDecl:
						for _, spec := range d.Specs {
							if vs, ok := spec.(*ast.ValueSpec); ok {
								for _, name := range vs.Names {
									addDef(name.Name)
								}
							}
						}
					case *ast.FuncDecl:
						if d.Recv == nil && d.Name != nil && d.Name.Name != "init" {
							addDef(d.Name.Name)
						}
					}
				}
				ast.Inspect(pf.file, func(n ast.Node) bool {
					switch node := n.(type) {
					case *ast.AssignStmt:
						for _, lhs := range node.Lhs {
							if id, ok := lhs.(*ast.Ident); ok {
								addDef(id.Name)
							}
						}
					case *ast.Ident:
						refs[node.Name] = true
					}
					return true
				})
			}

			for _, targetOS := range targetOSes {
				for _, arch := range targetArches {
					for _, cgo := range cgoChoices {
						for _, customSet := range tagSets {
							runConfig(targetOS, arch, cgo, customSet)
						}
						eligibleSet := map[int]bool{}
						var eligibleIdx []int
						for idx, pf := range files {
							if pf.usesCgo && !cgo {
								continue
							}
							fileOS, fileArch := parseGoFilenameOSArch(pf.rel)
							if filenameMatchesTarget(fileOS, fileArch, targetOS, arch) {
								eligibleSet[idx] = true
								eligibleIdx = append(eligibleIdx, idx)
							}
						}
						depsOfSubset := func(subset map[int]bool) []int {
							seenDep := map[int]bool{}
							var deps []int
							for idx := range subset {
								for refName := range fileRefs[idx] {
									for _, defIdx := range defFiles[refName] {
										if !subset[defIdx] && eligibleSet[defIdx] && !seenDep[defIdx] {
											seenDep[defIdx] = true
											deps = append(deps, defIdx)
										}
									}
								}
							}
							sort.Ints(deps)
							return deps
						}
						subsetKey := func(subset map[int]bool) string {
							var ids []int
							for idx := range subset {
								ids = append(ids, idx)
							}
							sort.Ints(ids)
							parts := make([]string, len(ids))
							for i, idx := range ids {
								parts[i] = strconv.Itoa(idx)
							}
							return strings.Join(parts, ",")
						}
						seenIndet := map[string]bool{}
						seenSubsetCap := map[int]bool{}
						solveAndRunSubset := func(subset map[int]bool) satResult {
							var exprs []constraint.Expr
							var pfs []*parsedProdFile
							var ids []int
							var subNames []string
							for idx := range subset {
								ids = append(ids, idx)
							}
							sort.Ints(ids)
							for _, idx := range ids {
								pfs = append(pfs, files[idx])
								subNames = append(subNames, files[idx].rel)
								if files[idx].buildExpr != nil {
									exprs = append(exprs, files[idx].buildExpr)
								}
							}
							witness, status := solveConstraintCoexistence(exprs, targetOS, arch, cgo, maxGoMinor)
							switch status {
							case satSatisfiable:
								runConfig(targetOS, arch, cgo, witness)
							case satIndeterminate:
								for _, idx := range ids {
									matchedAnyConfig[idx] = true
								}
								inspectPkgSubset(pfs)
								indetKey := subsetKey(subset)
								if !seenIndet[indetKey] {
									seenIndet[indetKey] = true
									msg := fmt.Sprintf("%s: build-constraint SAT solver exceeded budget for %v (fail closed)", pkgRel, subNames)
									if !seenHits[msg] {
										seenHits[msg] = true
										hits = append(hits, msg)
									}
								}
							}
							return status
						}
						for _, startIdx := range eligibleIdx {
							if len(files[startIdx].osAliases) == 0 && files[startIdx].buildExpr == nil {
								continue
							}
							visitedSubsets := map[string]bool{}
							explored := 0
							var grow func(cur map[int]bool)
							grow = func(cur map[int]bool) {
								key := subsetKey(cur)
								if visitedSubsets[key] {
									return
								}
								if explored >= 64 {
									if !seenSubsetCap[startIdx] {
										seenSubsetCap[startIdx] = true
										msg := fmt.Sprintf("%s: transitive build-subset search exceeded budget starting at %s (fail closed)", pkgRel, files[startIdx].rel)
										if !seenHits[msg] {
											seenHits[msg] = true
											hits = append(hits, msg)
										}
									}
									return
								}
								visitedSubsets[key] = true
								explored++
								if solveAndRunSubset(cur) == satUnsatisfiable {
									return
								}
								for _, dep := range depsOfSubset(cur) {
									cur[dep] = true
									grow(cur)
									delete(cur, dep)
								}
							}
							grow(map[int]bool{startIdx: true})
						}
					}
				}
			}
		}
		for idx, pf := range files {
			if !matchedAnyConfig[idx] {
				inspectPkgSubset([]*parsedProdFile{pf})
			}
		}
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
			case ".ps1", ".nsi", ".nsh", ".mjs", ".cjs", ".js", ".sh":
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
			hits = append(hits, checkScriptUpstreamWrites(filepath.ToSlash(rel), ext, string(raw))...)
			return nil
		})
		if err != nil {
			return nil, err
		}
	}

	sort.Strings(hits)
	return hits, nil
}

// CheckRepoAcceptanceHarnesses walks every Go package directory under cmd/ and
// tools/ in repoRoot and verifies every *_acceptance*_test.go file carries a
// dedicated opt-in //go:build tag and executable isolation guard. Entries in
// liveDesktopExemptions must be keyed by repository-relative slash paths
// (e.g. "cmd/whaleisle/application_commands_acceptance_windows_test.go").
func CheckRepoAcceptanceHarnesses(repoRoot string, liveDesktopExemptions map[string]string) ([]string, error) {
	var hits []string
	seen := map[string]bool{}
	for _, rootName := range []string{"cmd", "tools"} {
		baseDir := filepath.Join(repoRoot, rootName)
		if _, statErr := os.Stat(baseDir); os.IsNotExist(statErr) {
			continue
		}
		walkErr := filepath.WalkDir(baseDir, func(p string, d os.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if !d.IsDir() {
				return nil
			}
			switch d.Name() {
			case "testdata", "vendor", ".git", "node_modules":
				return filepath.SkipDir
			}
			relDir, relErr := filepath.Rel(repoRoot, p)
			if relErr != nil {
				return relErr
			}
			dirHits, err := checkAcceptanceHarnessDir(p, filepath.ToSlash(relDir), liveDesktopExemptions, seen)
			if err != nil {
				return err
			}
			hits = append(hits, dirHits...)
			return nil
		})
		if walkErr != nil {
			return nil, walkErr
		}
	}
	for key, reason := range liveDesktopExemptions {
		if strings.TrimSpace(reason) == "" || !seen[key] {
			hits = append(hits, "stale acceptance exemption: "+key)
		}
	}
	sort.Strings(hits)
	return hits, nil
}

// CheckAcceptanceHarnesses verifies every *_acceptance*_test.go file under
// cmdDir carries a dedicated opt-in //go:build tag (never satisfied by
// default Windows/Linux/macOS Go build profiles) and every non-exempt
// acceptance entrypoint passes an executable isolation guard before starting
// any Host or desktop App instance.
func CheckAcceptanceHarnesses(cmdDir string, liveDesktopExemptions map[string]string) ([]string, error) {
	seen := map[string]bool{}
	hits, err := checkAcceptanceHarnessDir(cmdDir, "", liveDesktopExemptions, seen)
	if err != nil {
		return nil, err
	}
	for name, reason := range liveDesktopExemptions {
		if strings.TrimSpace(reason) == "" || !seen[name] {
			hits = append(hits, "stale acceptance exemption: "+name)
		}
	}
	sort.Strings(hits)
	return hits, nil
}

func checkAcceptanceHarnessDir(cmdDir, relPrefix string, liveDesktopExemptions map[string]string, seen map[string]bool) ([]string, error) {
	entries, err := os.ReadDir(cmdDir)
	if err != nil {
		return nil, err
	}
	var hits []string
	maxGoMinor := currentGoMinorVersion()
	type accFileMeta struct {
		name            string
		pkgName         string
		fset            *token.FileSet
		astFile         *ast.File
		buildExpr       constraint.Expr
		hasBuild        bool
		usesCgo         bool
		isAcceptance    bool
		isExempt        bool
		raw             []byte
		testingAliases  map[string]bool
		osAliases       map[string]bool
		mygoAliases     map[string]bool
		pathsAliases    map[string]bool
		launcherAliases map[string]bool
	}
	type rawCohortFn struct {
		fn              *ast.FuncDecl
		file            string
		numResults      int
		isPkgInit       bool
		testingAliases  map[string]bool
		osAliases       map[string]bool
		mygoAliases     map[string]bool
		pathsAliases    map[string]bool
		launcherAliases map[string]bool
	}
	type fnInfo struct {
		file       string
		numResults int
		events     []accEvent
	}
	type cohort struct {
		files         []*accFileMeta
		pkgConstStrs  map[string]string
		rawFuncs      []rawCohortFn
		funcs         map[string]*fnInfo
		methodsByName map[string][]string
		pkgInits      []string
		testMains     []string
		tests         []string
	}

	var parsedFiles []*accFileMeta
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".go") {
			continue
		}
		displayName := name
		if relPrefix != "" {
			displayName = relPrefix + "/" + name
		}
		isAcceptance := strings.HasSuffix(name, "_test.go") && strings.Contains(name, "acceptance")
		if isAcceptance {
			seen[displayName] = true
		}
		fullPath := filepath.Join(cmdDir, name)
		raw, err := os.ReadFile(fullPath)
		if err != nil {
			return nil, err
		}
		buildExpr, hasBuild, parseErr := parseGoHeaderBuildConstraint(raw)
		if parseErr != nil {
			if isAcceptance {
				hits = append(hits, fmt.Sprintf("%s: invalid //go:build constraint: %v", displayName, parseErr))
			}
			buildExpr = nil
			hasBuild = false
		}
		isExempt := false
		if isAcceptance {
			if reason := liveDesktopExemptions[displayName]; reason != "" {
				if !hasBuild || buildExpr == nil {
					hits = append(hits, displayName+": acceptance test missing //go:build tag (must declare platform constraint)")
				}
				isExempt = true
			} else if !hasBuild || buildExpr == nil || satisfiesAnyDefaultBuildProfile(name, raw, maxGoMinor) {
				hits = append(hits, displayName+": acceptance harness must require a dedicated opt-in //go:build tag (cannot run under default Go build tags)")
			}
		}

		fset := token.NewFileSet()
		fileAST, parseErr := parser.ParseFile(fset, fullPath, raw, 0)
		if parseErr != nil {
			return nil, parseErr
		}
		pkgName := ""
		if fileAST.Name != nil {
			pkgName = fileAST.Name.Name
		}
		testingAliases := map[string]bool{}
		osAliases := map[string]bool{}
		mygoAliases := map[string]bool{}
		pathsAliases := map[string]bool{}
		launcherAliases := map[string]bool{}
		usesCgo := false
		for _, imp := range fileAST.Imports {
			pVal, uErr := strconv.Unquote(imp.Path.Value)
			if uErr != nil {
				continue
			}
			if pVal == "C" {
				usesCgo = true
				continue
			}
			local := filepath.Base(pVal)
			if imp.Name != nil && imp.Name.Name != "" {
				if imp.Name.Name == "." || imp.Name.Name == "_" {
					continue
				}
				local = imp.Name.Name
			}
			switch pVal {
			case "testing":
				testingAliases[local] = true
			case "os":
				osAliases[local] = true
			case "github.com/egoist/mygo":
				mygoAliases[local] = true
			case "whaleisle/internal/paths":
				pathsAliases[local] = true
			case "whaleisle/internal/app/launcher":
				launcherAliases[local] = true
			}
		}
		if len(testingAliases) == 0 {
			testingAliases["testing"] = true
		}
		if len(osAliases) == 0 {
			osAliases["os"] = true
		}
		if len(mygoAliases) == 0 {
			mygoAliases["mygo"] = true
		}
		if len(pathsAliases) == 0 {
			pathsAliases["paths"] = true
		}
		if len(launcherAliases) == 0 {
			launcherAliases["launcherctl"] = true
			launcherAliases["launcher"] = true
		}
		parsedFiles = append(parsedFiles, &accFileMeta{
			name:            displayName,
			pkgName:         pkgName,
			fset:            fset,
			astFile:         fileAST,
			buildExpr:       buildExpr,
			hasBuild:        hasBuild,
			usesCgo:         usesCgo,
			isAcceptance:    isAcceptance,
			isExempt:        isExempt,
			raw:             raw,
			testingAliases:  testingAliases,
			osAliases:       osAliases,
			mygoAliases:     mygoAliases,
			pathsAliases:    pathsAliases,
			launcherAliases: launcherAliases,
		})
	}
	sort.Slice(parsedFiles, func(i, j int) bool { return parsedFiles[i].name < parsedFiles[j].name })

	fileMatchesAccConfig := func(pf *accFileMeta, targetOS, arch string, cgo bool, customTags map[string]bool) bool {
		if pf.usesCgo && !cgo {
			return false
		}
		fileOS, fileArch := parseGoFilenameOSArch(pf.name)
		if !filenameMatchesTarget(fileOS, fileArch, targetOS, arch) {
			return false
		}
		if pf.buildExpr != nil {
			return pf.buildExpr.Eval(func(tag string) bool {
				return evalBuildTagForConfig(tag, targetOS, arch, cgo, maxGoMinor, customTags)
			})
		}
		return true
	}

	collectCohortFuncs := func(c *cohort, memberFiles []*accFileMeta) {
		initIdx := 0
		varIdx := 0
		for _, mf := range memberFiles {
			var varDecls []ast.Stmt
			for _, decl := range mf.astFile.Decls {
				switch d := decl.(type) {
				case *ast.GenDecl:
					if d.Tok == token.VAR {
						varDecls = append(varDecls, &ast.DeclStmt{Decl: d})
					}
				case *ast.FuncDecl:
					if d.Body == nil {
						continue
					}
					if d.Recv != nil {
						recvType := accRecvTypeName(d.Recv)
						if recvType == "" {
							recvType = "?"
						}
						methodKey := fmt.Sprintf("<method:%s.%s>", recvType, d.Name.Name)
						fnClone := *d
						fnClone.Name = ast.NewIdent(methodKey)
						numResults := accCountFuncResults(d.Type)
						c.rawFuncs = append(c.rawFuncs, rawCohortFn{
							fn:              &fnClone,
							file:            mf.name,
							numResults:      numResults,
							testingAliases:  mf.testingAliases,
							osAliases:       mf.osAliases,
							mygoAliases:     mf.mygoAliases,
							pathsAliases:    mf.pathsAliases,
							launcherAliases: mf.launcherAliases,
						})
						if c.methodsByName == nil {
							c.methodsByName = map[string][]string{}
						}
						c.methodsByName[d.Name.Name] = append(c.methodsByName[d.Name.Name], methodKey)
						continue
					}
					if d.Name.Name == "init" {
						initKey := fmt.Sprintf("<init:%s:%d>", mf.name, initIdx)
						initIdx++
						fnClone := *d
						fnClone.Name = ast.NewIdent(initKey)
						c.rawFuncs = append(c.rawFuncs, rawCohortFn{
							fn:              &fnClone,
							file:            mf.name,
							isPkgInit:       true,
							testingAliases:  mf.testingAliases,
							osAliases:       mf.osAliases,
							mygoAliases:     mf.mygoAliases,
							pathsAliases:    mf.pathsAliases,
							launcherAliases: mf.launcherAliases,
						})
						c.pkgInits = append(c.pkgInits, initKey)
						continue
					}
					numResults := accCountFuncResults(d.Type)
					c.rawFuncs = append(c.rawFuncs, rawCohortFn{
						fn:              d,
						file:            mf.name,
						numResults:      numResults,
						testingAliases:  mf.testingAliases,
						osAliases:       mf.osAliases,
						mygoAliases:     mf.mygoAliases,
						pathsAliases:    mf.pathsAliases,
						launcherAliases: mf.launcherAliases,
					})
					if d.Name.Name == "TestMain" {
						c.testMains = append(c.testMains, d.Name.Name)
					} else if mf.isAcceptance && !mf.isExempt && strings.HasPrefix(d.Name.Name, "Test") {
						c.tests = append(c.tests, d.Name.Name)
					}
				}
			}
			if len(varDecls) > 0 {
				varKey := fmt.Sprintf("<pkgvar:%s:%d>", mf.name, varIdx)
				varIdx++
				c.rawFuncs = append(c.rawFuncs, rawCohortFn{
					fn: &ast.FuncDecl{
						Name: ast.NewIdent(varKey),
						Type: &ast.FuncType{},
						Body: &ast.BlockStmt{List: varDecls},
					},
					file:            mf.name,
					isPkgInit:       true,
					testingAliases:  mf.testingAliases,
					osAliases:       mf.osAliases,
					mygoAliases:     mf.mygoAliases,
					pathsAliases:    mf.pathsAliases,
					launcherAliases: mf.launcherAliases,
				})
				c.pkgInits = append(c.pkgInits, varKey)
			}
		}
	}

	var cohorts []*cohort
	seenCohorts := map[string]bool{}
	targetOSes := []string{"windows", "linux", "darwin"}
	targetArches := []string{"amd64", "arm64"}
	cgoChoices := []bool{false, true}

	addCohortFromConfig := func(pkgName, targetOS, arch string, cgo bool, witness map[string]bool) {
		var memberFiles []*accFileMeta
		var names []string
		for _, other := range parsedFiles {
			if other.pkgName != pkgName {
				continue
			}
			if fileMatchesAccConfig(other, targetOS, arch, cgo, witness) {
				memberFiles = append(memberFiles, other)
				names = append(names, other.name)
			}
		}
		if len(memberFiles) == 0 {
			return
		}
		cohortKey := pkgName + ":" + strings.Join(names, ",")
		if seenCohorts[cohortKey] {
			return
		}
		seenCohorts[cohortKey] = true
		c := &cohort{
			files:        memberFiles,
			pkgConstStrs: map[string]string{},
			funcs:        map[string]*fnInfo{},
		}
		for changed := true; changed; {
			changed = false
			for _, mf := range memberFiles {
				for _, decl := range mf.astFile.Decls {
					gd, ok := decl.(*ast.GenDecl)
					if !ok || gd.Tok != token.CONST {
						continue
					}
					for _, spec := range gd.Specs {
						vs, ok := spec.(*ast.ValueSpec)
						if !ok {
							continue
						}
						for i, name := range vs.Names {
							if name.Name == "_" || i >= len(vs.Values) {
								continue
							}
							if val, ok := evalKnownConstStr(vs.Values[i], c.pkgConstStrs, mf.pathsAliases); ok {
								if prev, exists := c.pkgConstStrs[name.Name]; !exists || prev != val {
									c.pkgConstStrs[name.Name] = val
									changed = true
								}
							}
						}
					}
				}
			}
		}
		collectCohortFuncs(c, memberFiles)
		cohorts = append(cohorts, c)
	}

	helperCustomTagsByPkg := map[string][]string{}
	helperCustomSeen := map[string]map[string]bool{}
	var walkHelperTags func(pkgName string, expr constraint.Expr)
	walkHelperTags = func(pkgName string, expr constraint.Expr) {
		if expr == nil {
			return
		}
		switch node := expr.(type) {
		case *constraint.AndExpr:
			walkHelperTags(pkgName, node.X)
			walkHelperTags(pkgName, node.Y)
		case *constraint.OrExpr:
			walkHelperTags(pkgName, node.X)
			walkHelperTags(pkgName, node.Y)
		case *constraint.NotExpr:
			walkHelperTags(pkgName, node.X)
		case *constraint.TagExpr:
			if !isStandardBuildTag(node.Tag) {
				if helperCustomSeen[pkgName] == nil {
					helperCustomSeen[pkgName] = map[string]bool{}
				}
				helperCustomSeen[pkgName][node.Tag] = true
			}
		}
	}
	for _, pf := range parsedFiles {
		if !pf.isAcceptance && pf.buildExpr != nil {
			walkHelperTags(pf.pkgName, pf.buildExpr)
		}
	}
	for pkgName, set := range helperCustomSeen {
		tags := make([]string, 0, len(set))
		for tag := range set {
			tags = append(tags, tag)
		}
		sort.Strings(tags)
		helperCustomTagsByPkg[pkgName] = tags
	}

	for _, pfAcc := range parsedFiles {
		if !pfAcc.isAcceptance || pfAcc.isExempt {
			continue
		}
		fileOS, fileArch := parseGoFilenameOSArch(pfAcc.name)
		helperTags := helperCustomTagsByPkg[pfAcc.pkgName]
		if len(helperTags) > 6 {
			hits = append(hits, fmt.Sprintf("%s: too many helper custom build tags (%d) for exhaustive cohort analysis", pfAcc.name, len(helperTags)))
			continue
		}
		tagMasks := 1 << len(helperTags)
		addedAny := false
		hitSatBudget := false
		for _, targetOS := range targetOSes {
			for _, arch := range targetArches {
				for _, cgo := range cgoChoices {
					if pfAcc.usesCgo && !cgo {
						continue
					}
					if !filenameMatchesTarget(fileOS, fileArch, targetOS, arch) {
						continue
					}
					for mask := 0; mask < tagMasks; mask++ {
						var conjuncts []constraint.Expr
						if pfAcc.buildExpr != nil {
							conjuncts = append(conjuncts, pfAcc.buildExpr)
						}
						for bit, tag := range helperTags {
							if (mask & (1 << bit)) != 0 {
								conjuncts = append(conjuncts, &constraint.TagExpr{Tag: tag})
							} else {
								conjuncts = append(conjuncts, &constraint.NotExpr{X: &constraint.TagExpr{Tag: tag}})
							}
						}
						if len(conjuncts) == 0 {
							addCohortFromConfig(pfAcc.pkgName, targetOS, arch, cgo, map[string]bool{})
							addedAny = true
							continue
						}
						witness, status := solveConstraintCoexistence(conjuncts, targetOS, arch, cgo, maxGoMinor)
						switch status {
						case satSatisfiable:
							addCohortFromConfig(pfAcc.pkgName, targetOS, arch, cgo, witness)
							addedAny = true
						case satIndeterminate:
							hitSatBudget = true
						}
					}
				}
			}
		}
		if hitSatBudget {
			hits = append(hits, fmt.Sprintf("%s: acceptance build-constraint SAT solver exceeded budget", pfAcc.name))
		}
		if !addedAny {
			// Ensure an unsatisfiable acceptance file (e.g. windows && !unix without matching default configs) still gets isolated cohort analysis.
			c := &cohort{
				files:        []*accFileMeta{pfAcc},
				pkgConstStrs: map[string]string{},
				funcs:        map[string]*fnInfo{},
			}
			collectCohortFuncs(c, []*accFileMeta{pfAcc})
			cohorts = append(cohorts, c)
		}
	}
	for _, c := range cohorts {
		// Pre-scan intra-cohort calls so transitive unguarding helpers invalidate caller cached env/errors.
		mayUnguard := map[string]bool{}
		calleesOf := map[string][]string{}
		for _, rf := range c.rawFuncs {
			if accFuncDirectlyMutatesEnv(rf.fn, rf.testingAliases, rf.osAliases, rf.pathsAliases, c.pkgConstStrs) {
				mayUnguard[rf.fn.Name.Name] = true
			}
			ast.Inspect(rf.fn.Body, func(n ast.Node) bool {
				if call, ok := n.(*ast.CallExpr); ok {
					switch fun := call.Fun.(type) {
					case *ast.Ident:
						calleesOf[rf.fn.Name.Name] = append(calleesOf[rf.fn.Name.Name], fun.Name)
					case *ast.SelectorExpr:
						if id, ok := fun.X.(*ast.Ident); ok && (rf.testingAliases[id.Name] || rf.osAliases[id.Name] || rf.mygoAliases[id.Name] || rf.pathsAliases[id.Name] || rf.launcherAliases[id.Name] || id.Name == "harness") {
							return true
						}
						for _, mk := range c.methodsByName[fun.Sel.Name] {
							calleesOf[rf.fn.Name.Name] = append(calleesOf[rf.fn.Name.Name], mk)
						}
					}
				}
				return true
			})
		}
		for changed := true; changed; {
			changed = false
			for caller, list := range calleesOf {
				if mayUnguard[caller] {
					continue
				}
				for _, callee := range list {
					if mayUnguard[callee] {
						mayUnguard[caller] = true
						changed = true
						break
					}
				}
			}
		}
		for _, rf := range c.rawFuncs {
			c.funcs[rf.fn.Name.Name] = &fnInfo{
				file:       rf.file,
				numResults: rf.numResults,
				events:     analyzeAcceptanceFunc(rf.fn, rf.testingAliases, rf.osAliases, rf.mygoAliases, rf.pathsAliases, rf.launcherAliases, c.pkgConstStrs, mayUnguard, c.methodsByName),
			}
		}
	}

	const osSetenvSpecial = "<os.Setenv>"
	type accEvalResult struct {
		isoOut              accIsoBits
		anyBoth             bool
		startsHost          bool
		unguardedHost       bool
		alwaysEnds          bool
		abortsCaller        bool
		hardExits           bool
		mayUnwindGuarded    bool
		mayUnwindUnguarded  bool
		ranTests            bool
		numResults          int
		hasReturn           bool
		returnsBadBits      accIsoBits
		okReturnBadFlagMask uint64
		okReturnBadDataMask uint64
	}
	type deferEntry struct {
		events            []accEvent
		mutatedResultMask uint64
	}
	callerAllReturnIso := func(r accEvalResult) accIsoBits {
		if r.abortsCaller {
			return isoAllBits
		}
		if r.alwaysEnds {
			if !r.hasReturn {
				return isoNone
			}
			return isoAllBits &^ r.returnsBadBits
		}
		return r.isoOut &^ r.returnsBadBits
	}
	callerOkReturnIsoAt := func(r accEvalResult, slot int) accIsoBits {
		if r.abortsCaller {
			return isoAllBits
		}
		if slot < 0 || slot >= 64 || (r.numResults > 0 && slot >= r.numResults) {
			return isoNone
		}
		bit := uint64(1) << uint(slot)
		var out accIsoBits
		hasOk := !r.alwaysEnds || r.hasReturn
		if hasOk {
			if (r.okReturnBadFlagMask&bit) == 0 && (r.alwaysEnds || (r.isoOut&isoFlagBit) != 0) {
				out |= isoFlagBit
			}
			if (r.okReturnBadDataMask&bit) == 0 && (r.alwaysEnds || (r.isoOut&isoDataBit) != 0) {
				out |= isoDataBit
			}
		}
		return out
	}
	deferEstablishesIso := func(r accEvalResult) accIsoBits {
		if r.abortsCaller {
			return r.isoOut
		}
		if r.alwaysEnds {
			if !r.hasReturn {
				return isoNone
			}
			return isoAllBits &^ r.returnsBadBits
		}
		return r.isoOut &^ r.returnsBadBits
	}
	var evalFunc func(c *cohort, fnName string, isoIn accIsoBits, active map[string]bool) accEvalResult
	var evalEvents func(c *cohort, events []accEvent, isoIn accIsoBits, defers []deferEntry, active map[string]bool) (accEvalResult, []deferEntry)

	replayDefersLIFO := func(c *cohort, defers []deferEntry, isoIn accIsoBits, active map[string]bool) (isoOut accIsoBits, anyBoth, startsHost, unguardedHost, ranTests, hardExits bool, mutatedMask uint64) {
		isoOut = isoIn
		anyBoth = isoIn.both()
		for i := len(defers) - 1; i >= 0; i-- {
			mutatedMask |= defers[i].mutatedResultMask
			dRes, _ := evalEvents(c, defers[i].events, isoOut, nil, active)
			if dRes.anyBoth {
				anyBoth = true
			}
			if dRes.startsHost {
				startsHost = true
			}
			if dRes.unguardedHost {
				unguardedHost = true
			}
			if dRes.ranTests {
				ranTests = true
			}
			if dRes.hardExits {
				hardExits = true
				break
			}
			isoOut = deferEstablishesIso(dRes)
			if isoOut.both() {
				anyBoth = true
			}
		}
		return isoOut, anyBoth, startsHost, unguardedHost, ranTests, hardExits, mutatedMask
	}

	evalEvents = func(c *cohort, events []accEvent, isoIn accIsoBits, defersIn []deferEntry, active map[string]bool) (accEvalResult, []deferEntry) {
		iso := isoIn
		anyBoth := isoIn.both()
		startsHost := false
		unguardedHost := false
		mayUnwindGuarded := false
		mayUnwindUnguarded := false
		ranTests := false
		hasReturn := false
		var returnsBadBits accIsoBits
		var okReturnBadFlagMask uint64
		var okReturnBadDataMask uint64
		defers := append([]deferEntry(nil), defersIn...)
		mergeStats := func(anyIso, sHost, uHost, rTests bool) {
			if anyIso {
				anyBoth = true
			}
			if sHost {
				startsHost = true
			}
			if uHost {
				unguardedHost = true
			}
			if rTests {
				ranTests = true
			}
		}
		mergeChild := func(res accEvalResult, includeReturns bool) {
			mergeStats(res.anyBoth, res.startsHost, res.unguardedHost, res.ranTests)
			if includeReturns {
				if res.hasReturn {
					hasReturn = true
				}
				returnsBadBits |= res.returnsBadBits
				okReturnBadFlagMask |= res.okReturnBadFlagMask
				okReturnBadDataMask |= res.okReturnBadDataMask
				if res.mayUnwindGuarded {
					mayUnwindGuarded = true
				}
				if res.mayUnwindUnguarded {
					mayUnwindUnguarded = true
				}
			}
		}
		finishEnded := func(abortsCaller, hardExit bool) (accEvalResult, []deferEntry) {
			return accEvalResult{
				isoOut:              iso,
				anyBoth:             anyBoth,
				startsHost:          startsHost,
				unguardedHost:       unguardedHost,
				alwaysEnds:          true,
				abortsCaller:        abortsCaller,
				hardExits:           hardExit,
				mayUnwindGuarded:    mayUnwindGuarded,
				mayUnwindUnguarded:  mayUnwindUnguarded,
				ranTests:            ranTests,
				hasReturn:           hasReturn,
				returnsBadBits:      returnsBadBits,
				okReturnBadFlagMask: okReturnBadFlagMask,
				okReturnBadDataMask: okReturnBadDataMask,
			}, defers
		}
		for _, ev := range events {
			switch ev.kind {
			case accEventGuard:
				iso |= ev.bits
				if iso.both() {
					anyBoth = true
				}
			case accEventUnguard:
				bits := ev.bits
				if bits == isoNone {
					bits = isoAllBits
				}
				iso &^= bits
			case accEventHost:
				startsHost = true
				if !iso.both() {
					unguardedHost = true
				}
			case accEventPushDefer:
				if (len(ev.branches) > 0 && len(ev.branches[0]) > 0) || ev.mutatedResultMask != 0 {
					var evs []accEvent
					if len(ev.branches) > 0 {
						evs = ev.branches[0]
					}
					defers = append(defers, deferEntry{events: evs, mutatedResultMask: ev.mutatedResultMask})
				}
			case accEventReturn:
				dIso, dAny, dStarts, dUnguarded, dRan, dHardExit, dMutatedMask := replayDefersLIFO(c, defers, iso, active)
				mergeStats(dAny, dStarts, dUnguarded, dRan)
				iso = dIso
				if dHardExit {
					return finishEnded(true, true)
				}
				hasReturn = true
				missing := isoAllBits &^ iso
				returnsBadBits |= missing
				if missing != isoNone {
					effectiveErrMask := ev.errMask &^ dMutatedMask
					if (missing & isoFlagBit) != 0 {
						okReturnBadFlagMask |= ^effectiveErrMask
					}
					if (missing & isoDataBit) != 0 {
						okReturnBadDataMask |= ^effectiveErrMask
					}
				}
				return finishEnded(false, false)
			case accEventAbort:
				if ev.runsDefers {
					dIso, dAny, dStarts, dUnguarded, dRan, dHardExit, _ := replayDefersLIFO(c, defers, iso, active)
					mergeStats(dAny, dStarts, dUnguarded, dRan)
					iso = dIso
					if !dHardExit {
						if dIso.both() {
							mayUnwindGuarded = true
						} else {
							mayUnwindUnguarded = true
						}
					}
					return finishEnded(true, dHardExit)
				}
				return finishEnded(true, true)
			case accEventRunTests:
				ranTests = true
				for _, tn := range c.tests {
					mergeChild(evalFunc(c, tn, iso, active), false)
				}
			case accEventErrGuardAssert:
				if ev.name == osSetenvSpecial {
					if ev.slot == 0 {
						iso |= ev.bits
						if iso.both() {
							anyBoth = true
						}
					}
					continue
				}
				res := evalFunc(c, ev.name, iso, active)
				iso = callerOkReturnIsoAt(res, ev.slot)
				if iso.both() {
					anyBoth = true
				}
			case accEventClosureCall:
				if len(ev.branches) == 0 {
					continue
				}
				clRes, clRemDefers := evalEvents(c, ev.branches[0], iso, nil, active)
				if !clRes.alwaysEnds && len(clRemDefers) > 0 {
					dIso, dAny, dStarts, dUnguarded, dRan, dHardExit, _ := replayDefersLIFO(c, clRemDefers, clRes.isoOut, active)
					clRes.isoOut = dIso
					if dAny {
						clRes.anyBoth = true
					}
					if dStarts {
						clRes.startsHost = true
					}
					if dUnguarded {
						clRes.unguardedHost = true
					}
					if dRan {
						clRes.ranTests = true
					}
					if dHardExit {
						clRes.alwaysEnds = true
						clRes.abortsCaller = true
						clRes.hardExits = true
					}
				}
				mergeChild(clRes, false)
				var unwindIso *accIsoBits
				allCallerDefersHardExit := len(defers) > 0 && (clRes.mayUnwindUnguarded || clRes.mayUnwindGuarded)
				replayClosureUnwindAt := func(stateIn accIsoBits) accIsoBits {
					dIso, dAny, dStarts, dUnguarded, dRan, dHardExit, _ := replayDefersLIFO(c, defers, stateIn, active)
					mergeStats(dAny, dStarts, dUnguarded, dRan)
					if !dHardExit {
						allCallerDefersHardExit = false
						if dIso.both() {
							mayUnwindGuarded = true
						} else {
							mayUnwindUnguarded = true
						}
					}
					return dIso
				}
				if clRes.mayUnwindUnguarded {
					uIso := replayClosureUnwindAt(isoNone)
					unwindIso = &uIso
				}
				if clRes.mayUnwindGuarded {
					uIso := replayClosureUnwindAt(isoAllBits)
					if unwindIso != nil {
						both := *unwindIso & uIso
						unwindIso = &both
					} else {
						unwindIso = &uIso
					}
				}
				if clRes.abortsCaller {
					if clRes.hardExits {
						return finishEnded(true, true)
					}
					if unwindIso == nil {
						uIso := replayClosureUnwindAt(iso)
						unwindIso = &uIso
					}
					iso = *unwindIso
					return finishEnded(true, allCallerDefersHardExit)
				}
				iso = callerAllReturnIso(clRes)
				if iso.both() {
					anyBoth = true
				}
			case accEventCall:
				res := evalFunc(c, ev.name, iso, active)
				mergeChild(res, false)
				var unwindIso *accIsoBits
				allCallerDefersHardExit := len(defers) > 0 && (res.mayUnwindUnguarded || res.mayUnwindGuarded)
				replayUnwindAt := func(stateIn accIsoBits) accIsoBits {
					dIso, dAny, dStarts, dUnguarded, dRan, dHardExit, _ := replayDefersLIFO(c, defers, stateIn, active)
					mergeStats(dAny, dStarts, dUnguarded, dRan)
					if !dHardExit {
						allCallerDefersHardExit = false
						if dIso.both() {
							mayUnwindGuarded = true
						} else {
							mayUnwindUnguarded = true
						}
					}
					return dIso
				}
				if res.mayUnwindUnguarded {
					uIso := replayUnwindAt(isoNone)
					unwindIso = &uIso
				}
				if res.mayUnwindGuarded {
					uIso := replayUnwindAt(isoAllBits)
					if unwindIso != nil {
						both := *unwindIso & uIso
						unwindIso = &both
					} else {
						unwindIso = &uIso
					}
				}
				if res.abortsCaller {
					if res.hardExits {
						return finishEnded(true, true)
					}
					if unwindIso == nil {
						uIso := replayUnwindAt(iso)
						unwindIso = &uIso
					}
					iso = *unwindIso
					return finishEnded(true, allCallerDefersHardExit)
				}
				iso = callerAllReturnIso(res)
				if iso.both() {
					anyBoth = true
				}
			case accEventBranch:
				allEnd := len(ev.branches) > 0
				allAbortCaller := len(ev.branches) > 0
				allHardExits := len(ev.branches) > 0
				nonEndingIso := isoNone
				haveNonEnding := false
				baseDefers := len(defers)
				var branchAddedDefers []deferEntry
				for _, branch := range ev.branches {
					res, outDefers := evalEvents(c, branch, iso, defers, active)
					mergeChild(res, true)
					if !res.abortsCaller {
						allAbortCaller = false
					}
					if !res.hardExits {
						allHardExits = false
					}
					if !res.alwaysEnds {
						allEnd = false
						if !haveNonEnding {
							nonEndingIso = res.isoOut
							haveNonEnding = true
						} else {
							nonEndingIso &= res.isoOut
						}
						if len(outDefers) > baseDefers {
							branchAddedDefers = append(branchAddedDefers, outDefers[baseDefers:]...)
						}
					}
				}
				if allEnd {
					return finishEnded(allAbortCaller, allHardExits)
				}
				for _, d := range branchAddedDefers {
					var evs []accEvent
					if len(d.events) > 0 {
						evs = []accEvent{{kind: accEventBranch, branches: [][]accEvent{d.events, nil}}}
					}
					defers = append(defers, deferEntry{events: evs, mutatedResultMask: d.mutatedResultMask})
				}
				iso = nonEndingIso
			}
		}
		return accEvalResult{
			isoOut:              iso,
			anyBoth:             anyBoth,
			startsHost:          startsHost,
			unguardedHost:       unguardedHost,
			mayUnwindGuarded:    mayUnwindGuarded,
			mayUnwindUnguarded:  mayUnwindUnguarded,
			ranTests:            ranTests,
			hasReturn:           hasReturn,
			returnsBadBits:      returnsBadBits,
			okReturnBadFlagMask: okReturnBadFlagMask,
			okReturnBadDataMask: okReturnBadDataMask,
		}, defers
	}

	evalFunc = func(c *cohort, fnName string, isoIn accIsoBits, active map[string]bool) accEvalResult {
		info := c.funcs[fnName]
		if info == nil || active[fnName] {
			return accEvalResult{isoOut: isoIn, anyBoth: isoIn.both()}
		}
		active[fnName] = true
		defer delete(active, fnName)
		res, remDefers := evalEvents(c, info.events, isoIn, nil, active)
		res.numResults = info.numResults
		if !res.alwaysEnds && len(remDefers) > 0 {
			dIso, dAny, dStarts, dUnguarded, dRan, _, _ := replayDefersLIFO(c, remDefers, res.isoOut, active)
			res.isoOut = dIso
			if dAny || dIso.both() {
				res.anyBoth = true
			}
			if dStarts {
				res.startsHost = true
			}
			if dUnguarded {
				res.unguardedHost = true
			}
			if dRan {
				res.ranTests = true
			}
		}
		return res
	}

	seenAccHits := map[string]bool{}
	addAccHit := func(msg string) {
		if !seenAccHits[msg] {
			seenAccHits[msg] = true
			hits = append(hits, msg)
		}
	}
	for _, h := range hits {
		seenAccHits[h] = true
	}
	for _, c := range cohorts {
		for _, initFn := range c.pkgInits {
			res := evalFunc(c, initFn, isoNone, map[string]bool{})
			if res.unguardedHost {
				addAccHit(fmt.Sprintf("%s (package init): starts Host/App without executable WHALEISLE_ISOLATED / WHALEISLE_USER_DATA isolation", c.funcs[initFn].file))
			}
		}
		if len(c.testMains) > 0 {
			tmRanTests := false
			for _, tm := range c.testMains {
				res := evalFunc(c, tm, isoNone, map[string]bool{})
				if res.ranTests {
					tmRanTests = true
				}
				if !res.anyBoth || res.unguardedHost {
					addAccHit(c.funcs[tm].file + ": TestMain does not enforce executable WHALEISLE_ISOLATED / WHALEISLE_USER_DATA isolation before startup")
				}
			}
			if !tmRanTests {
				for _, tn := range c.tests {
					res := evalFunc(c, tn, isoNone, map[string]bool{})
					if res.startsHost && (!res.isoOut.both() || res.unguardedHost) {
						addAccHit(fmt.Sprintf("%s (%s): starts Host/App without executable isolation guard", c.funcs[tn].file, tn))
					}
				}
			}
			continue
		}
		for _, tn := range c.tests {
			res := evalFunc(c, tn, isoNone, map[string]bool{})
			if !res.isoOut.both() || res.unguardedHost {
				addAccHit(fmt.Sprintf("%s (%s): acceptance test must enforce executable WHALEISLE_ISOLATED / WHALEISLE_USER_DATA isolation before startup", c.funcs[tn].file, tn))
			}
		}
	}
	sort.Strings(hits)
	return hits, nil
}

func satisfiesAnyDefaultBuildProfile(filename string, src []byte, maxGoMinor int) bool {
	base := filepath.Base(filename)
	releaseTags := make([]string, 0, maxGoMinor)
	for m := 1; m <= maxGoMinor; m++ {
		releaseTags = append(releaseTags, "go1."+strconv.Itoa(m))
	}
	oses := []string{"windows", "linux", "darwin"}
	arches := []string{"amd64", "arm64"}
	for _, osName := range oses {
		for _, archName := range arches {
			toolTags := defaultToolTagsForArch(archName)
			for _, cgo := range []bool{false, true} {
				ctxt := build.Context{
					GOOS:        osName,
					GOARCH:      archName,
					Compiler:    "gc",
					CgoEnabled:  cgo,
					ReleaseTags: releaseTags,
					ToolTags:    toolTags,
					OpenFile: func(string) (io.ReadCloser, error) {
						return io.NopCloser(bytes.NewReader(src)), nil
					},
				}
				matched, err := ctxt.MatchFile(".", base)
				if err == nil && matched {
					return true
				}
			}
		}
	}
	return false
}

type accIsoBits uint8

const (
	isoNone    accIsoBits = 0
	isoFlagBit accIsoBits = 1 << 0
	isoDataBit accIsoBits = 1 << 1
	isoAllBits accIsoBits = isoFlagBit | isoDataBit
)

func (b accIsoBits) both() bool {
	return b&isoAllBits == isoAllBits
}

func isoBitForEnvKey(key string) accIsoBits {
	switch key {
	case "WHALEISLE_ISOLATED":
		return isoFlagBit
	case "WHALEISLE_USER_DATA":
		return isoDataBit
	default:
		return isoAllBits
	}
}

type accEventKind int

const (
	accEventGuard accEventKind = iota
	accEventUnguard
	accEventHost
	accEventCall
	accEventClosureCall
	accEventErrGuardAssert
	accEventBranch
	accEventPushDefer
	accEventReturn
	accEventAbort
	accEventRunTests
)

type accEvent struct {
	kind              accEventKind
	name              string
	slot              int
	bits              accIsoBits
	branches          [][]accEvent
	errMask           uint64
	mutatedResultMask uint64
	runsDefers        bool
}

type errBinding struct {
	fn              string
	slot            int
	bits            accIsoBits
	validatedAbsVar string
	setenvEnvVar    string
}

type accBindings struct {
	envVars          map[string]string
	constStrVars     map[string]string
	pkgConsts        map[string]string
	pathsAliases     map[string]bool
	nonNilErrs       map[string]bool
	absPaths         map[string]bool
	errSource        map[string]errBinding
	testingMVars     map[string]bool
	varTypes         map[string]string
	closureEvents    map[string][]accEvent
	escapedCallbacks [][]accEvent
}

func newAccBindings() *accBindings {
	return &accBindings{
		envVars:       map[string]string{},
		constStrVars:  map[string]string{},
		pkgConsts:     map[string]string{},
		pathsAliases:  map[string]bool{},
		nonNilErrs:    map[string]bool{},
		absPaths:      map[string]bool{},
		errSource:     map[string]errBinding{},
		testingMVars:  map[string]bool{},
		varTypes:      map[string]string{},
		closureEvents: map[string][]accEvent{},
	}
}

func (b *accBindings) clone() *accBindings {
	out := newAccBindings()
	for k, v := range b.envVars {
		out.envVars[k] = v
	}
	for k, v := range b.constStrVars {
		out.constStrVars[k] = v
	}
	out.pkgConsts = b.pkgConsts
	out.pathsAliases = b.pathsAliases
	for k, v := range b.nonNilErrs {
		out.nonNilErrs[k] = v
	}
	for k, v := range b.absPaths {
		out.absPaths[k] = v
	}
	for k, v := range b.errSource {
		out.errSource[k] = v
	}
	for k, v := range b.testingMVars {
		out.testingMVars[k] = v
	}
	for k, v := range b.varTypes {
		out.varTypes[k] = v
	}
	for k, v := range b.closureEvents {
		out.closureEvents[k] = append([]accEvent(nil), v...)
	}
	out.escapedCallbacks = append([][]accEvent(nil), b.escapedCallbacks...)
	return out
}

func (b *accBindings) invalidateVarInErrSources(varName string) {
	if b == nil || varName == "" {
		return
	}
	for k, eb := range b.errSource {
		changed := false
		if eb.validatedAbsVar == varName {
			eb.validatedAbsVar = ""
			changed = true
		}
		if eb.setenvEnvVar == varName {
			eb.setenvEnvVar = ""
			changed = true
		}
		if changed {
			b.errSource[k] = eb
		}
	}
}

func (b *accBindings) invalidateIsolationFacts(key string, clearErrSources bool) {
	if b == nil {
		return
	}
	if key == "" {
		b.envVars = map[string]string{}
	} else {
		for varName, mappedKey := range b.envVars {
			if mappedKey == key {
				delete(b.envVars, varName)
			}
		}
	}
	if clearErrSources {
		b.errSource = map[string]errBinding{}
	} else if key == "" || key == "WHALEISLE_USER_DATA" {
		for k, eb := range b.errSource {
			if eb.setenvEnvVar != "" {
				eb.setenvEnvVar = ""
				b.errSource[k] = eb
			}
		}
	}
}

func intersectAccBindings(branches []*accBindings) *accBindings {
	if len(branches) == 0 {
		return newAccBindings()
	}
	out := branches[0].clone()
	seenCB := len(out.escapedCallbacks)
	for _, other := range branches[1:] {
		for k, v := range out.envVars {
			if other.envVars[k] != v {
				delete(out.envVars, k)
			}
		}
		for k, v := range out.constStrVars {
			if ov, ok := other.constStrVars[k]; !ok || ov != v {
				delete(out.constStrVars, k)
			}
		}
		for k := range out.nonNilErrs {
			if !other.nonNilErrs[k] {
				delete(out.nonNilErrs, k)
			}
		}
		for k := range out.absPaths {
			if !other.absPaths[k] {
				delete(out.absPaths, k)
			}
		}
		for k, v := range out.errSource {
			if other.errSource[k] != v {
				delete(out.errSource, k)
			}
		}
		for k, v := range other.testingMVars {
			if v {
				out.testingMVars[k] = true
			}
		}
		for k, v := range out.varTypes {
			if other.varTypes[k] != v {
				delete(out.varTypes, k)
			}
		}
		for k := range out.closureEvents {
			if _, ok := other.closureEvents[k]; !ok {
				delete(out.closureEvents, k)
			}
		}
		if len(other.escapedCallbacks) > seenCB {
			out.escapedCallbacks = append(out.escapedCallbacks, other.escapedCallbacks[seenCB:]...)
			seenCB = len(other.escapedCallbacks)
		}
	}
	return out
}

func (b *accBindings) forClosure() *accBindings {
	out := newAccBindings()
	out.pkgConsts = b.pkgConsts
	out.pathsAliases = b.pathsAliases
	for k, v := range b.pkgConsts {
		out.constStrVars[k] = v
	}
	for k, v := range b.testingMVars {
		out.testingMVars[k] = v
	}
	for k, v := range b.absPaths {
		out.absPaths[k] = v
	}
	for k, v := range b.varTypes {
		out.varTypes[k] = v
	}
	return out
}

func restoreShadowedBindings(dst, snapshot *accBindings, shadowed map[string]bool) {
	if len(shadowed) == 0 {
		return
	}
	for name := range shadowed {
		if v, ok := snapshot.envVars[name]; ok {
			dst.envVars[name] = v
		} else {
			delete(dst.envVars, name)
		}
		if v, ok := snapshot.constStrVars[name]; ok {
			dst.constStrVars[name] = v
		} else {
			delete(dst.constStrVars, name)
		}
		if snapshot.nonNilErrs[name] {
			dst.nonNilErrs[name] = true
		} else {
			delete(dst.nonNilErrs, name)
		}
		if snapshot.absPaths[name] {
			dst.absPaths[name] = true
		} else {
			delete(dst.absPaths, name)
		}
		if v, ok := snapshot.errSource[name]; ok {
			dst.errSource[name] = v
		} else {
			delete(dst.errSource, name)
		}
		if snapshot.testingMVars[name] {
			dst.testingMVars[name] = true
		} else {
			delete(dst.testingMVars, name)
		}
		if v, ok := snapshot.varTypes[name]; ok {
			dst.varTypes[name] = v
		} else {
			delete(dst.varTypes, name)
		}
		if v, ok := snapshot.closureEvents[name]; ok {
			dst.closureEvents[name] = append([]accEvent(nil), v...)
		} else {
			delete(dst.closureEvents, name)
		}
	}
}

func deferMutatedResultMask(ds *ast.DeferStmt, namedResultSlots map[string]int) uint64 {
	if ds == nil || len(namedResultSlots) == 0 {
		return 0
	}
	var mask uint64
	markSlot := func(name string) {
		if slot, ok := namedResultSlots[name]; ok && slot >= 0 && slot < 64 {
			mask |= uint64(1) << uint(slot)
		}
	}
	scanAddrOf := func(expr ast.Expr, shadowed map[string]bool) {
		if expr == nil {
			return
		}
		ast.Inspect(expr, func(n ast.Node) bool {
			if _, ok := n.(*ast.FuncLit); ok {
				return false
			}
			if unary, ok := n.(*ast.UnaryExpr); ok && unary.Op == token.AND {
				if id, ok := unary.X.(*ast.Ident); ok && !shadowed[id.Name] {
					markSlot(id.Name)
				}
			}
			return true
		})
	}
	for _, arg := range ds.Call.Args {
		scanAddrOf(arg, map[string]bool{})
	}
	fnLit, ok := ds.Call.Fun.(*ast.FuncLit)
	if !ok || fnLit.Body == nil {
		return mask
	}
	var walkBody func(stmts []ast.Stmt, shadowed map[string]bool)
	cloneShadowed := func(in map[string]bool) map[string]bool {
		out := make(map[string]bool, len(in))
		for k, v := range in {
			if v {
				out[k] = true
			}
		}
		return out
	}
	walkBody = func(stmts []ast.Stmt, outerShadowed map[string]bool) {
		sh := cloneShadowed(outerShadowed)
		for _, s := range stmts {
			switch st := s.(type) {
			case *ast.BlockStmt:
				walkBody(st.List, sh)
			case *ast.LabeledStmt:
				walkBody([]ast.Stmt{st.Stmt}, sh)
			case *ast.DeclStmt:
				if gd, ok := st.Decl.(*ast.GenDecl); ok {
					for _, spec := range gd.Specs {
						if vs, ok := spec.(*ast.ValueSpec); ok {
							for _, val := range vs.Values {
								scanAddrOf(val, sh)
							}
							for _, name := range vs.Names {
								if name.Name != "_" {
									sh[name.Name] = true
								}
							}
						}
					}
				}
			case *ast.AssignStmt:
				for _, rhs := range st.Rhs {
					scanAddrOf(rhs, sh)
				}
				if st.Tok == token.DEFINE {
					for _, lhs := range st.Lhs {
						if id, ok := lhs.(*ast.Ident); ok && id.Name != "_" {
							if sh[id.Name] && !outerShadowed[id.Name] {
								markSlot(id.Name)
							} else {
								sh[id.Name] = true
							}
						}
					}
				} else {
					for _, lhs := range st.Lhs {
						if id, ok := lhs.(*ast.Ident); ok && id.Name != "_" && !sh[id.Name] {
							markSlot(id.Name)
						} else if expr, ok := lhs.(ast.Expr); ok {
							scanAddrOf(expr, sh)
						}
					}
				}
			case *ast.IfStmt:
				ifSh := cloneShadowed(sh)
				if st.Init != nil {
					walkBody([]ast.Stmt{st.Init}, ifSh)
				}
				scanAddrOf(st.Cond, ifSh)
				if st.Body != nil {
					walkBody(st.Body.List, ifSh)
				}
				if st.Else != nil {
					walkBody([]ast.Stmt{st.Else}, ifSh)
				}
			case *ast.ForStmt:
				forSh := cloneShadowed(sh)
				if st.Init != nil {
					walkBody([]ast.Stmt{st.Init}, forSh)
				}
				scanAddrOf(st.Cond, forSh)
				if st.Post != nil {
					walkBody([]ast.Stmt{st.Post}, forSh)
				}
				if st.Body != nil {
					walkBody(st.Body.List, forSh)
				}
			case *ast.RangeStmt:
				rngSh := cloneShadowed(sh)
				scanAddrOf(st.X, rngSh)
				if st.Tok == token.DEFINE {
					if id, ok := st.Key.(*ast.Ident); ok && id.Name != "_" {
						rngSh[id.Name] = true
					}
					if id, ok := st.Value.(*ast.Ident); ok && id.Name != "_" {
						rngSh[id.Name] = true
					}
				}
				if st.Body != nil {
					walkBody(st.Body.List, rngSh)
				}
			case *ast.SwitchStmt:
				swSh := cloneShadowed(sh)
				if st.Init != nil {
					walkBody([]ast.Stmt{st.Init}, swSh)
				}
				scanAddrOf(st.Tag, swSh)
				if st.Body != nil {
					for _, c := range st.Body.List {
						if cc, ok := c.(*ast.CaseClause); ok {
							walkBody(cc.Body, swSh)
						}
					}
				}
			case *ast.ExprStmt:
				scanAddrOf(st.X, sh)
			case *ast.ReturnStmt:
				for _, r := range st.Results {
					scanAddrOf(r, sh)
				}
			}
		}
	}
	walkBody(fnLit.Body.List, map[string]bool{})
	return mask
}

func isTestingVarType(expr ast.Expr, testingAliases map[string]bool) bool {
	if star, ok := expr.(*ast.StarExpr); ok {
		if sel, ok := star.X.(*ast.SelectorExpr); ok {
			if pkg, ok := sel.X.(*ast.Ident); ok {
				return testingAliases[pkg.Name] && (sel.Sel.Name == "T" || sel.Sel.Name == "B" || sel.Sel.Name == "F")
			}
		}
	}
	if sel, ok := expr.(*ast.SelectorExpr); ok {
		if pkg, ok := sel.X.(*ast.Ident); ok {
			return testingAliases[pkg.Name] && sel.Sel.Name == "TB"
		}
	}
	return false
}

func isTestingMType(expr ast.Expr, testingAliases map[string]bool) bool {
	star, ok := expr.(*ast.StarExpr)
	if !ok {
		return false
	}
	sel, ok := star.X.(*ast.SelectorExpr)
	if !ok {
		return false
	}
	pkg, ok := sel.X.(*ast.Ident)
	return ok && testingAliases[pkg.Name] && sel.Sel.Name == "M"
}

func extractErrNilCheckVar(cond ast.Expr) (string, bool) {
	for {
		paren, ok := cond.(*ast.ParenExpr)
		if !ok {
			break
		}
		cond = paren.X
	}
	bin, ok := cond.(*ast.BinaryExpr)
	if !ok || bin.Op != token.NEQ {
		return "", false
	}
	l, lOK := bin.X.(*ast.Ident)
	r, rOK := bin.Y.(*ast.Ident)
	if !lOK || !rOK {
		return "", false
	}
	if r.Name == "nil" && l.Name != "nil" {
		return l.Name, true
	}
	if l.Name == "nil" && r.Name != "nil" {
		return r.Name, true
	}
	return "", false
}

func exprIsNonNilError(expr ast.Expr, nonNilErrs map[string]bool) bool {
	switch node := expr.(type) {
	case *ast.CallExpr:
		if fn, ok := node.Fun.(*ast.SelectorExpr); ok {
			if pkg, ok := fn.X.(*ast.Ident); ok {
				if (pkg.Name == "errors" && fn.Sel.Name == "New") || (pkg.Name == "fmt" && fn.Sel.Name == "Errorf") {
					return true
				}
				if pkg.Name == "errors" && fn.Sel.Name == "Join" {
					for _, arg := range node.Args {
						if exprIsNonNilError(arg, nonNilErrs) {
							return true
						}
					}
				}
			}
		}
	case *ast.Ident:
		return nonNilErrs != nil && nonNilErrs[node.Name]
	}
	return false
}

func stmtExitsWithoutDefers(s ast.Stmt) bool {
	call, ok := s.(*ast.ExprStmt)
	if !ok {
		return false
	}
	ce, ok := call.X.(*ast.CallExpr)
	if !ok {
		return false
	}
	sel, ok := ce.Fun.(*ast.SelectorExpr)
	return ok && sel.Sel.Name == "Exit"
}

func stmtReturnErrMask(s ast.Stmt, nonNilErrs map[string]bool) uint64 {
	if s == nil {
		return 0
	}
	switch stmt := s.(type) {
	case *ast.ReturnStmt:
		return returnStmtErrMask(stmt, nonNilErrs)
	case *ast.LabeledStmt:
		return stmtReturnErrMask(stmt.Stmt, nonNilErrs)
	case *ast.BlockStmt:
		for _, sub := range stmt.List {
			if m := stmtReturnErrMask(sub, nonNilErrs); m != 0 {
				return m
			}
			if stmtAlwaysAborts(sub) {
				return 0
			}
		}
		return 0
	case *ast.IfStmt:
		if isConstBoolIdent(stmt.Cond, "true") {
			return stmtReturnErrMask(stmt.Body, nonNilErrs)
		}
		if isConstBoolIdent(stmt.Cond, "false") {
			if stmt.Else == nil {
				return 0
			}
			return stmtReturnErrMask(stmt.Else, nonNilErrs)
		}
		if stmt.Else == nil {
			return 0
		}
		return stmtReturnErrMask(stmt.Body, nonNilErrs) & stmtReturnErrMask(stmt.Else, nonNilErrs)
	}
	return 0
}

func returnStmtErrMask(s ast.Stmt, nonNilErrs map[string]bool) uint64 {
	ret, ok := s.(*ast.ReturnStmt)
	if !ok {
		return 0
	}
	var mask uint64
	for i, res := range ret.Results {
		if i >= 64 {
			break
		}
		if exprIsNonNilError(res, nonNilErrs) {
			mask |= uint64(1) << uint(i)
		}
	}
	return mask
}

func stmtOrExprReturnErrMask(s ast.Stmt, nonNilErrs map[string]bool) uint64 {
	if _, ok := s.(*ast.ReturnStmt); ok {
		return returnStmtErrMask(s, nonNilErrs)
	}
	return stmtReturnErrMask(s, nonNilErrs)
}

func accFuncDirectlyMutatesEnv(fn *ast.FuncDecl, testingAliases, osAliases, pathsAliases map[string]bool, pkgConstStrs map[string]string) bool {
	if fn == nil || fn.Body == nil {
		return false
	}
	localConsts := make(map[string]string, len(pkgConstStrs))
	for k, v := range pkgConstStrs {
		localConsts[k] = v
	}
	ast.Inspect(fn.Body, func(n ast.Node) bool {
		if gd, ok := n.(*ast.GenDecl); ok && gd.Tok == token.CONST {
			for _, spec := range gd.Specs {
				if vs, ok := spec.(*ast.ValueSpec); ok {
					for i, name := range vs.Names {
						if name.Name != "_" && i < len(vs.Values) {
							if val, ok := evalKnownConstStr(vs.Values[i], localConsts, pathsAliases); ok {
								localConsts[name.Name] = val
							}
						}
					}
				}
			}
		}
		return true
	})
	mutates := false
	ast.Inspect(fn.Body, func(n ast.Node) bool {
		if mutates {
			return false
		}
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		sel, ok := call.Fun.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		pkg, ok := sel.X.(*ast.Ident)
		if !ok {
			return true
		}
		switch sel.Sel.Name {
		case "Unsetenv", "Setenv":
			if len(call.Args) >= 1 && isolationEnvKeyName(call.Args[0], localConsts, pathsAliases) != "" && (osAliases[pkg.Name] || testingAliases[pkg.Name] || sel.Sel.Name == "Unsetenv") {
				mutates = true
				return false
			}
		case "Clearenv":
			if osAliases[pkg.Name] {
				mutates = true
				return false
			}
		}
		return true
	})
	return mutates
}

func accEventsContainKind(events []accEvent, want accEventKind) bool {
	for _, ev := range events {
		if ev.kind == want {
			return true
		}
		for _, br := range ev.branches {
			if accEventsContainKind(br, want) {
				return true
			}
		}
	}
	return false
}

func unwrapParenFuncLit(e ast.Expr) (*ast.FuncLit, bool) {
	for e != nil {
		p, ok := e.(*ast.ParenExpr)
		if !ok {
			break
		}
		e = p.X
	}
	fl, ok := e.(*ast.FuncLit)
	return fl, ok
}

func accCountFuncResults(ft *ast.FuncType) int {
	if ft == nil || ft.Results == nil {
		return 0
	}
	n := 0
	for _, field := range ft.Results.List {
		if len(field.Names) == 0 {
			n++
		} else {
			n += len(field.Names)
		}
	}
	return n
}

func accExprTypeName(e ast.Expr) string {
	for e != nil {
		switch node := e.(type) {
		case *ast.ParenExpr:
			e = node.X
		case *ast.StarExpr:
			e = node.X
		default:
			if id, ok := e.(*ast.Ident); ok && id.Name != "_" {
				switch id.Name {
				case "error", "string", "bool", "int", "int64", "uint64", "any", "byte", "rune", "float64":
					return ""
				}
				return id.Name
			}
			return ""
		}
	}
	return ""
}

func accRecvTypeName(recv *ast.FieldList) string {
	if recv == nil || len(recv.List) == 0 {
		return ""
	}
	return accExprTypeName(recv.List[0].Type)
}

func accExprInferLocalVarType(e ast.Expr, b *accBindings) string {
	for e != nil {
		switch node := e.(type) {
		case *ast.ParenExpr:
			e = node.X
		case *ast.UnaryExpr:
			if node.Op == token.AND || node.Op == token.MUL {
				e = node.X
				continue
			}
			return ""
		case *ast.CompositeLit:
			return accExprTypeName(node.Type)
		case *ast.Ident:
			if b != nil {
				return b.varTypes[node.Name]
			}
			return ""
		case *ast.CallExpr:
			if id, ok := node.Fun.(*ast.Ident); ok && id.Name == "new" && len(node.Args) == 1 {
				return accExprTypeName(node.Args[0])
			}
			return ""
		default:
			return ""
		}
	}
	return ""
}

var (
	jsReadOnlyIdentChainRe = regexp.MustCompile(`^[A-Za-z_$][A-Za-z0-9_$]*(?:\.[A-Za-z_$][A-Za-z0-9_$]*)*$`)
	jsReadOnlyFlagNames    = map[string]bool{
		"O_RDONLY":    true,
		"O_NOFOLLOW":  true,
		"O_NONBLOCK":  true,
		"O_DIRECTORY": true,
		"O_SYNC":      true,
		"O_DSYNC":     true,
		"O_NOCTTY":    true,
	}
	jsImportFromRe    = regexp.MustCompile(`^(?s)(?:export\s+)?import\s+(.+?)\s+from\s+(?:'([^']+)'|"([^"]+)")\s*$`)
	jsDeclPrefixRe    = regexp.MustCompile(`^(?:export\s+)?const\s+(.+)$`)
	jsDestructDeclRe  = regexp.MustCompile(`^\{([^}]*)\}\s*=\s*(.+)$`)
	jsAssignDeclRe    = regexp.MustCompile(`^([A-Za-z_$][\w$]*)\s*=(.*)$`)
	jsRequireCallRe   = regexp.MustCompile(`^require\(\s*(?:'([^']+)'|"([^"]+)")\s*\)(?:\s*\.\s*([A-Za-z_$][\w$]*))?$`)
	jsForHeadRe       = regexp.MustCompile(`\bfor\s*(?:await\s*)?\(`)
	jsCatchHeadRe     = regexp.MustCompile(`\bcatch\s*\(`)
	jsFuncHeadRe      = regexp.MustCompile(`\bfunction\b(?:\s*\*|\s+[A-Za-z_$][\w$]*)?\s*\(`)
	jsFuncDeclNameRe  = regexp.MustCompile(`\bfunction\s*\*?\s*([A-Za-z_$][\w$]*)\s*\(`)
	jsClassDeclNameRe = regexp.MustCompile(`\bclass\s+([A-Za-z_$][\w$]*)\b`)
	jsDeclKeywordRe   = regexp.MustCompile(`\b(?:const|let|var)\b`)
	jsIncDecPreRe     = regexp.MustCompile(`(?:\+\+|--)\s*([A-Za-z_$][\w$]*)`)
	jsIncDecPostRe    = regexp.MustCompile(`([A-Za-z_$][\w$]*)\s*(?:\+\+|--)`)
	jsIdentTokenRe    = regexp.MustCompile(`[A-Za-z_$][\w$]*`)
)

type jsCodeSpan struct {
	start, end int
	blkDepth   int
}

func isJSIdentByte(ch byte) bool {
	return (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') || (ch >= '0' && ch <= '9') || ch == '_' || ch == '$'
}

var jsNonBindingKeywords = map[string]bool{
	"if": true, "for": true, "while": true, "switch": true, "with": true, "catch": true,
	"function": true, "return": true, "throw": true, "typeof": true, "void": true,
	"delete": true, "await": true, "else": true, "do": true, "try": true,
	"import": true, "export": true, "new": true, "yield": true, "case": true,
	"default": true, "in": true, "of": true, "instanceof": true, "extends": true,
	"class": true, "const": true, "let": true, "var": true, "as": true, "from": true,
	"async": true, "static": true, "true": true, "false": true, "null": true, "undefined": true,
}

var jsControlKeywords = map[string]bool{
	"if": true, "for": true, "while": true, "switch": true, "with": true, "catch": true,
	"function": true, "return": true, "throw": true, "typeof": true, "void": true,
	"delete": true, "await": true, "else": true, "do": true, "try": true,
	"import": true, "export": true, "new": true, "yield": true, "case": true,
	"default": true, "in": true, "of": true, "instanceof": true, "extends": true, "class": true,
}

func splitTopLevelJSChunkSpans(s string) [][2]int {
	var out [][2]int
	quote := byte(0)
	depth := 0
	start := 0
	for i := 0; i < len(s); i++ {
		ch := s[i]
		if quote != 0 {
			if ch == '\\' && quote != '`' && i+1 < len(s) {
				i++
				continue
			}
			if ch == quote {
				quote = 0
			}
			continue
		}
		switch ch {
		case '\'', '"', '`':
			quote = ch
		case '(', '[', '{':
			depth++
		case ')', ']', '}':
			if depth > 0 {
				depth--
			}
		case ',':
			if depth == 0 {
				out = append(out, [2]int{start, i})
				start = i + 1
			}
		}
	}
	out = append(out, [2]int{start, len(s)})
	return out
}

func topLevelJSEqIndex(s string) int {
	quote := byte(0)
	depth := 0
	for i := 0; i < len(s); i++ {
		ch := s[i]
		if quote != 0 {
			if ch == '\\' && quote != '`' && i+1 < len(s) {
				i++
				continue
			}
			if ch == quote {
				quote = 0
			}
			continue
		}
		switch ch {
		case '\'', '"', '`':
			quote = ch
		case '(', '[', '{':
			depth++
		case ')', ']', '}':
			if depth > 0 {
				depth--
			}
		case '=':
			if depth != 0 {
				continue
			}
			if i > 0 && (s[i-1] == '=' || s[i-1] == '!' || s[i-1] == '<' || s[i-1] == '>' || s[i-1] == '+' || s[i-1] == '-' || s[i-1] == '*' || s[i-1] == '/' || s[i-1] == '%' || s[i-1] == '&' || s[i-1] == '|' || s[i-1] == '^' || s[i-1] == '?') {
				continue
			}
			if i+1 < len(s) && (s[i+1] == '=' || s[i+1] == '>') {
				continue
			}
			return i
		}
	}
	return -1
}

func topLevelJSColonIndex(s string) int {
	depth := 0
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '(', '[', '{':
			depth++
		case ')', ']', '}':
			if depth > 0 {
				depth--
			}
		case ':':
			if depth == 0 {
				return i
			}
		}
	}
	return -1
}

func findBalancedDelimClose(s string, openIdx int, openCh, closeCh byte) int {
	if openIdx < 0 || openIdx >= len(s) || s[openIdx] != openCh {
		return -1
	}
	depth := 0
	for i := openIdx; i < len(s); i++ {
		switch s[i] {
		case openCh:
			depth++
		case closeCh:
			depth--
			if depth == 0 {
				return i
			}
		}
	}
	return -1
}

func findBalancedDelimOpenBackward(s string, closeIdx int, openCh, closeCh byte) int {
	if closeIdx < 0 || closeIdx >= len(s) || s[closeIdx] != closeCh {
		return -1
	}
	depth := 0
	for i := closeIdx; i >= 0; i-- {
		switch s[i] {
		case closeCh:
			depth++
		case openCh:
			depth--
			if depth == 0 {
				return i
			}
		}
	}
	return -1
}

func collectJSBoundIdents(pat string, counts map[string]int) {
	if eq := topLevelJSEqIndex(pat); eq >= 0 {
		pat = pat[:eq]
	}
	pat = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(pat), "..."))
	if pat == "" {
		return
	}
	if pat[0] == '{' && findBalancedDelimClose(pat, 0, '{', '}') == len(pat)-1 {
		inner := pat[1 : len(pat)-1]
		for _, sp := range splitTopLevelJSChunkSpans(inner) {
			item := strings.TrimSpace(inner[sp[0]:sp[1]])
			if eq := topLevelJSEqIndex(item); eq >= 0 {
				item = strings.TrimSpace(item[:eq])
			}
			if item == "" {
				continue
			}
			if col := topLevelJSColonIndex(item); col >= 0 {
				collectJSBoundIdents(item[col+1:], counts)
			} else {
				collectJSBoundIdents(item, counts)
			}
		}
		return
	}
	if pat[0] == '[' && findBalancedDelimClose(pat, 0, '[', ']') == len(pat)-1 {
		inner := pat[1 : len(pat)-1]
		for _, sp := range splitTopLevelJSChunkSpans(inner) {
			collectJSBoundIdents(inner[sp[0]:sp[1]], counts)
		}
		return
	}
	for _, tok := range jsIdentTokenRe.FindAllString(pat, -1) {
		if !jsNonBindingKeywords[tok] {
			counts[tok]++
		}
	}
}

func findJSDeclStmtEnd(masked string, declStart int) int {
	depth := 0
	lastNonWS := byte(0)
	for i := declStart; i < len(masked); i++ {
		ch := masked[i]
		switch ch {
		case '(', '[', '{':
			depth++
			lastNonWS = ch
		case ')', ']', '}':
			if ch == '}' && depth == 0 {
				return i
			}
			if depth > 0 {
				depth--
			}
			lastNonWS = ch
		case ';':
			if depth == 0 {
				return i
			}
		case '\n':
			if depth == 0 && lastNonWS != 0 && lastNonWS != '=' && lastNonWS != ',' && lastNonWS != '(' && lastNonWS != '[' && lastNonWS != '{' && lastNonWS != '+' && lastNonWS != '.' {
				return i
			}
		default:
			if depth == 0 && (ch == 'i' || ch == 'o') && (i == declStart || !isJSIdentByte(masked[i-1])) {
				if strings.HasPrefix(masked[i:], "in") && (i+2 == len(masked) || !isJSIdentByte(masked[i+2])) {
					return i
				}
				if strings.HasPrefix(masked[i:], "of") && (i+2 == len(masked) || !isJSIdentByte(masked[i+2])) {
					return i
				}
			}
			if ch != ' ' && ch != '\t' && ch != '\r' {
				lastNonWS = ch
			}
		}
	}
	return len(masked)
}

func collectPoisonedJSBindings(maskedStr, noCommentStr string, stmts []jsCodeSpan) (poisoned map[string]bool, topConstSpans map[int]bool, safeImportSpans map[int]bool) {
	poisoned = map[string]bool{}
	topConstSpans = map[int]bool{}
	safeImportSpans = map[int]bool{}
	topDeclCount := map[string]int{}
	safeTopConstKeywords := map[int]bool{}
	safeConstAssignEqOffsets := map[int]bool{}

	poisonPat := func(p string) {
		tmp := map[string]int{}
		collectJSBoundIdents(p, tmp)
		for k := range tmp {
			poisoned[k] = true
		}
	}
	poisonParamList := func(raw string) {
		for _, sp := range splitTopLevelJSChunkSpans(raw) {
			poisonPat(raw[sp[0]:sp[1]])
		}
	}

	// Pass 1a: collect clean top-level (blkDepth == 0) import and const statements.
	for idx, st := range stmts {
		if st.blkDepth != 0 {
			continue
		}
		p := st.start
		for p < st.end && (maskedStr[p] == ' ' || maskedStr[p] == '\t' || maskedStr[p] == '\r' || maskedStr[p] == '\n') {
			p++
		}
		if p >= st.end {
			continue
		}
		if strings.HasPrefix(maskedStr[p:st.end], "export") && p+6 < st.end && !isJSIdentByte(maskedStr[p+6]) {
			p += 6
			for p < st.end && (maskedStr[p] == ' ' || maskedStr[p] == '\t' || maskedStr[p] == '\r' || maskedStr[p] == '\n') {
				p++
			}
		}
		switch {
		case strings.HasPrefix(maskedStr[p:st.end], "import") && p+6 < st.end && (maskedStr[p+6] == ' ' || maskedStr[p+6] == '\t' || maskedStr[p+6] == '\n' || maskedStr[p+6] == '\r' || maskedStr[p+6] == '{' || maskedStr[p+6] == '*'):
			safeImportSpans[idx] = true
			rawStmt := strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(noCommentStr[st.start:st.end]), ";"))
			if m := jsImportFromRe.FindStringSubmatch(rawStmt); m != nil {
				clause := strings.TrimSpace(m[1])
				if lb := strings.IndexByte(clause, '{'); lb >= 0 {
					if rb := strings.LastIndexByte(clause, '}'); rb > lb {
						for _, item := range splitTopLevelCommas(clause[lb+1 : rb]) {
							parts := strings.Fields(strings.TrimSpace(item))
							if len(parts) == 0 {
								continue
							}
							local := parts[0]
							if len(parts) == 3 && parts[1] == "as" {
								local = parts[2]
							}
							topDeclCount[local]++
						}
						clause = strings.TrimSpace(clause[:lb] + clause[rb+1:])
					}
				}
				for _, rawPart := range splitTopLevelCommas(clause) {
					part := strings.TrimSpace(rawPart)
					if part == "" {
						continue
					}
					if strings.HasPrefix(part, "*") {
						fields := strings.Fields(part)
						if len(fields) == 3 && fields[0] == "*" && fields[1] == "as" {
							topDeclCount[fields[2]]++
						}
						continue
					}
					topDeclCount[part]++
				}
			}
		case strings.HasPrefix(maskedStr[p:st.end], "const") && p+5 < st.end && (maskedStr[p+5] == ' ' || maskedStr[p+5] == '\t' || maskedStr[p+5] == '\n' || maskedStr[p+5] == '\r' || maskedStr[p+5] == '{' || maskedStr[p+5] == '['):
			safeTopConstKeywords[p] = true
			topConstSpans[idx] = true
			declBase := p + 5
			for _, sp := range splitTopLevelJSChunkSpans(maskedStr[declBase:st.end]) {
				chunk := maskedStr[declBase+sp[0] : declBase+sp[1]]
				if eqRel := topLevelJSEqIndex(chunk); eqRel >= 0 {
					safeConstAssignEqOffsets[declBase+sp[0]+eqRel] = true
					collectJSBoundIdents(chunk[:eqRel], topDeclCount)
				} else {
					collectJSBoundIdents(chunk, topDeclCount)
				}
			}
		}
	}

	// Pass 1b: poison any let/var, block/nested const, for/catch/fn/arrow/method params, ++/--, and reassignments.
	for _, loc := range jsDeclKeywordRe.FindAllStringIndex(maskedStr, -1) {
		kwOff, kwEnd := loc[0], loc[1]
		if kwOff > 0 && maskedStr[kwOff-1] == '.' {
			continue
		}
		if maskedStr[kwOff:kwEnd] == "const" && safeTopConstKeywords[kwOff] {
			continue
		}
		declEnd := findJSDeclStmtEnd(maskedStr, kwEnd)
		for _, sp := range splitTopLevelJSChunkSpans(maskedStr[kwEnd:declEnd]) {
			poisonPat(maskedStr[kwEnd+sp[0] : kwEnd+sp[1]])
		}
	}
	for _, loc := range jsForHeadRe.FindAllStringIndex(maskedStr, -1) {
		closeIdx := findBalancedDelimClose(maskedStr, loc[1]-1, '(', ')')
		if closeIdx < 0 {
			continue
		}
		head := maskedStr[loc[1]:closeIdx]
		if semis := strings.IndexByte(head, ';'); semis >= 0 {
			poisonParamList(head[:semis])
		} else {
			// for..in / for..of
			inOfIdx := -1
			depth := 0
			for i := 0; i < len(head); i++ {
				switch head[i] {
				case '(', '[', '{':
					depth++
				case ')', ']', '}':
					if depth > 0 {
						depth--
					}
				default:
					if depth == 0 && (i == 0 || !isJSIdentByte(head[i-1])) {
						if (strings.HasPrefix(head[i:], "in") && (i+2 == len(head) || !isJSIdentByte(head[i+2]))) ||
							(strings.HasPrefix(head[i:], "of") && (i+2 == len(head) || !isJSIdentByte(head[i+2]))) {
							inOfIdx = i
						}
					}
				}
				if inOfIdx >= 0 {
					break
				}
			}
			if inOfIdx >= 0 {
				poisonPat(head[:inOfIdx])
			} else {
				poisonPat(head)
			}
		}
	}
	for _, loc := range jsCatchHeadRe.FindAllStringIndex(maskedStr, -1) {
		closeIdx := findBalancedDelimClose(maskedStr, loc[1]-1, '(', ')')
		if closeIdx >= 0 {
			poisonPat(maskedStr[loc[1]:closeIdx])
		}
	}
	for _, loc := range jsFuncHeadRe.FindAllStringIndex(maskedStr, -1) {
		closeIdx := findBalancedDelimClose(maskedStr, loc[1]-1, '(', ')')
		if closeIdx >= 0 {
			poisonParamList(maskedStr[loc[1]:closeIdx])
		}
	}
	for _, m := range jsFuncDeclNameRe.FindAllStringSubmatchIndex(maskedStr, -1) {
		pre := m[0] - 1
		for pre >= 0 && (maskedStr[pre] == ' ' || maskedStr[pre] == '\t' || maskedStr[pre] == '\r' || maskedStr[pre] == '\n') {
			pre--
		}
		if pre < 0 || maskedStr[pre] != '.' {
			poisoned[maskedStr[m[2]:m[3]]] = true
		}
	}
	for _, m := range jsClassDeclNameRe.FindAllStringSubmatchIndex(maskedStr, -1) {
		pre := m[0] - 1
		for pre >= 0 && (maskedStr[pre] == ' ' || maskedStr[pre] == '\t' || maskedStr[pre] == '\r' || maskedStr[pre] == '\n') {
			pre--
		}
		if pre < 0 || maskedStr[pre] != '.' {
			poisoned[maskedStr[m[2]:m[3]]] = true
		}
	}
	// Arrows: "(...) =>" and "x =>".
	for i := 0; i+1 < len(maskedStr); i++ {
		if maskedStr[i] != '=' || maskedStr[i+1] != '>' {
			continue
		}
		j := i - 1
		for j >= 0 && (maskedStr[j] == ' ' || maskedStr[j] == '\t' || maskedStr[j] == '\r' || maskedStr[j] == '\n') {
			j--
		}
		if j < 0 {
			continue
		}
		if maskedStr[j] == ')' {
			if openIdx := findBalancedDelimOpenBackward(maskedStr, j, '(', ')'); openIdx >= 0 {
				poisonParamList(maskedStr[openIdx+1 : j])
			}
		} else if isJSIdentByte(maskedStr[j]) {
			start := j
			for start > 0 && isJSIdentByte(maskedStr[start-1]) {
				start--
			}
			ident := maskedStr[start : j+1]
			if jsIdentTokenRe.FindString(ident) == ident && !jsNonBindingKeywords[ident] {
				poisoned[ident] = true
			}
		}
	}
	// Object/class method parameters: "name(params) {" and computed "[sym](params) {".
	for i := 0; i < len(maskedStr); i++ {
		if maskedStr[i] != '(' {
			continue
		}
		j := i - 1
		for j >= 0 && (maskedStr[j] == ' ' || maskedStr[j] == '\t' || maskedStr[j] == '\r' || maskedStr[j] == '\n') {
			j--
		}
		if j < 0 {
			continue
		}
		if maskedStr[j] != ']' {
			if !isJSIdentByte(maskedStr[j]) {
				continue
			}
			start := j
			for start > 0 && isJSIdentByte(maskedStr[start-1]) {
				start--
			}
			ident := maskedStr[start : j+1]
			if jsIdentTokenRe.FindString(ident) != ident || jsControlKeywords[ident] {
				continue
			}
			beforeIdent := start - 1
			for beforeIdent >= 0 && (maskedStr[beforeIdent] == ' ' || maskedStr[beforeIdent] == '\t' || maskedStr[beforeIdent] == '\r' || maskedStr[beforeIdent] == '\n') {
				beforeIdent--
			}
			if beforeIdent >= 0 && maskedStr[beforeIdent] == '.' {
				continue
			}
		}
		closeIdx := findBalancedDelimClose(maskedStr, i, '(', ')')
		if closeIdx < 0 {
			continue
		}
		k := closeIdx + 1
		for k < len(maskedStr) && (maskedStr[k] == ' ' || maskedStr[k] == '\t' || maskedStr[k] == '\r' || maskedStr[k] == '\n') {
			k++
		}
		if k < len(maskedStr) && maskedStr[k] == '{' {
			poisonParamList(maskedStr[i+1 : closeIdx])
		}
	}
	for _, m := range jsIncDecPreRe.FindAllStringSubmatchIndex(maskedStr, -1) {
		k := m[2] - 1
		for k >= 0 && (maskedStr[k] == ' ' || maskedStr[k] == '\t') {
			k--
		}
		if k < 0 || maskedStr[k] != '.' {
			poisoned[maskedStr[m[2]:m[3]]] = true
		}
	}
	for _, m := range jsIncDecPostRe.FindAllStringSubmatchIndex(maskedStr, -1) {
		k := m[2] - 1
		for k >= 0 && (maskedStr[k] == ' ' || maskedStr[k] == '\t') {
			k--
		}
		if k < 0 || maskedStr[k] != '.' {
			poisoned[maskedStr[m[2]:m[3]]] = true
		}
	}
	// Any non-excluded assignment LHS in maskedStr.
	for i := 0; i < len(maskedStr); i++ {
		if maskedStr[i] != '=' || safeConstAssignEqOffsets[i] {
			continue
		}
		if i+1 < len(maskedStr) && (maskedStr[i+1] == '=' || maskedStr[i+1] == '>') {
			continue
		}
		if i > 0 && (maskedStr[i-1] == '=' || maskedStr[i-1] == '!' || maskedStr[i-1] == '<' || maskedStr[i-1] == '>') {
			continue
		}
		j := i - 1
		// Strip optional compound assignment operators: **, <<, >>, >>>, &&, ||, ??, +,-,*,/,%,&,|,^
		if j >= 0 {
			switch maskedStr[j] {
			case '+', '-', '/', '%', '^':
				j--
			case '*':
				if j > 0 && maskedStr[j-1] == '*' {
					j -= 2
				} else {
					j--
				}
			case '&', '|', '?':
				if j > 0 && maskedStr[j-1] == maskedStr[j] {
					j -= 2
				} else if maskedStr[j] != '?' {
					j--
				}
			case '>':
				if j >= 2 && maskedStr[j-1] == '>' && maskedStr[j-2] == '>' {
					j -= 3
				} else if j >= 1 && maskedStr[j-1] == '>' {
					j -= 2
				}
			case '<':
				if j >= 1 && maskedStr[j-1] == '<' {
					j -= 2
				}
			}
		}
		for j >= 0 && (maskedStr[j] == ' ' || maskedStr[j] == '\t' || maskedStr[j] == '\r' || maskedStr[j] == '\n') {
			j--
		}
		if j < 0 {
			continue
		}
		switch maskedStr[j] {
		case '}':
			if openIdx := findBalancedDelimOpenBackward(maskedStr, j, '{', '}'); openIdx >= 0 {
				poisonPat(maskedStr[openIdx : j+1])
			}
		case ']':
			if openIdx := findBalancedDelimOpenBackward(maskedStr, j, '[', ']'); openIdx >= 0 {
				poisonPat(maskedStr[openIdx : j+1])
			}
		default:
			if !isJSIdentByte(maskedStr[j]) {
				continue
			}
			// Trace dotted member chain or plain variable assignment.
			var parts []string
			cur := j
			for {
				endTok := cur + 1
				startTok := cur
				for startTok > 0 && isJSIdentByte(maskedStr[startTok-1]) {
					startTok--
				}
				tok := maskedStr[startTok:endTok]
				if jsIdentTokenRe.FindString(tok) != tok {
					break
				}
				parts = append(parts, tok)
				pre := startTok - 1
				for pre >= 0 && (maskedStr[pre] == ' ' || maskedStr[pre] == '\t' || maskedStr[pre] == '\r' || maskedStr[pre] == '\n') {
					pre--
				}
				if pre < 0 || maskedStr[pre] != '.' {
					break
				}
				cur = pre - 1
				for cur >= 0 && (maskedStr[cur] == ' ' || maskedStr[cur] == '\t' || maskedStr[cur] == '\r' || maskedStr[cur] == '\n') {
					cur--
				}
				if cur < 0 || !isJSIdentByte(maskedStr[cur]) {
					parts = append(parts, "")
					break
				}
			}
			if len(parts) == 1 {
				if !jsNonBindingKeywords[parts[0]] {
					poisoned[parts[0]] = true
				}
			} else if len(parts) >= 2 && parts[len(parts)-1] != "" {
				root := parts[len(parts)-1]
				leaf := parts[0]
				if leaf == "constants" || leaf == "openSync" || leaf == "open" || leaf == "promises" || jsReadOnlyFlagNames[leaf] || (len(parts) == 3 && parts[1] == "constants") {
					poisoned[root] = true
				}
			}
		}
	}

	// Pass 1c: multiple top-level declarations for the same binding invalidate static resolution;
	// shadowing global require() via any top-level declaration also disables static require() resolution.
	if topDeclCount["require"] > 0 {
		poisoned["require"] = true
	}
	for name, cnt := range topDeclCount {
		if cnt > 1 {
			poisoned[name] = true
		}
	}
	return poisoned, topConstSpans, safeImportSpans
}

type jsFSBindings struct {
	fsAliases    map[string]bool
	constAliases map[string]bool
	flagConsts   map[string]string
}

func newJSFSBindings() jsFSBindings {
	return jsFSBindings{
		fsAliases:    map[string]bool{},
		constAliases: map[string]bool{},
		flagConsts:   map[string]string{},
	}
}

func (b *jsFSBindings) invalidate(name string) {
	delete(b.fsAliases, name)
	delete(b.constAliases, name)
	delete(b.flagConsts, name)
}

func isTrustedNodeFSModule(mod string) bool {
	return mod == "fs" || mod == "node:fs"
}

func parseJSDestructuredEntries(inner string) [][2]string {
	var out [][2]string
	for _, raw := range splitTopLevelCommas(inner) {
		part := strings.TrimSpace(raw)
		part = strings.TrimPrefix(part, "...")
		if eq := strings.IndexByte(part, '='); eq >= 0 {
			part = strings.TrimSpace(part[:eq])
		}
		if part == "" {
			continue
		}
		orig := part
		local := part
		if colon := strings.IndexByte(part, ':'); colon >= 0 {
			orig = strings.TrimSpace(part[:colon])
			local = strings.TrimSpace(part[colon+1:])
		}
		if jsReadOnlyIdentChainRe.MatchString(local) && !strings.Contains(local, ".") {
			out = append(out, [2]string{orig, local})
		}
	}
	return out
}

func (b *jsFSBindings) applySingleBinding(lhs, rhs string, poisoned map[string]bool) {
	b.invalidate(lhs)
	if poisoned[lhs] {
		return
	}
	rhs = strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(rhs), ";"))
	if rhs == "" {
		return
	}
	if m := jsRequireCallRe.FindStringSubmatch(rhs); m != nil {
		if poisoned["require"] {
			return
		}
		mod := m[1]
		if mod == "" {
			mod = m[2]
		}
		if isTrustedNodeFSModule(mod) {
			switch m[3] {
			case "":
				b.fsAliases[lhs] = true
			case "constants":
				b.constAliases[lhs] = true
			}
		}
		return
	}
	// Strip whitespace around dots (e.g., "fs . constants . O_RDONLY").
	parts := strings.Split(rhs, ".")
	for i := range parts {
		parts[i] = strings.TrimSpace(parts[i])
		if parts[i] == "" || !jsIdentTokenRe.MatchString(parts[i]) || jsIdentTokenRe.FindString(parts[i]) != parts[i] {
			return
		}
	}
	if poisoned[parts[0]] {
		return
	}
	switch len(parts) {
	case 1:
		switch {
		case b.fsAliases[parts[0]]:
			b.fsAliases[lhs] = true
		case b.constAliases[parts[0]]:
			b.constAliases[lhs] = true
		default:
			if flag, ok := b.flagConsts[parts[0]]; ok {
				b.flagConsts[lhs] = flag
			}
		}
	case 2:
		switch {
		case b.fsAliases[parts[0]] && parts[1] == "constants":
			b.constAliases[lhs] = true
		case b.constAliases[parts[0]] && jsReadOnlyFlagNames[parts[1]]:
			b.flagConsts[lhs] = parts[1]
		}
	case 3:
		if b.fsAliases[parts[0]] && parts[1] == "constants" && jsReadOnlyFlagNames[parts[2]] {
			b.flagConsts[lhs] = parts[2]
		}
	}
}

func (b *jsFSBindings) applyDestructuredBinding(inner, rhsRaw string, poisoned map[string]bool) {
	entries := parseJSDestructuredEntries(inner)
	for _, entry := range entries {
		b.invalidate(entry[1])
	}
	rhs := strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(rhsRaw), ";"))
	if rhs == "" {
		return
	}
	if m := jsRequireCallRe.FindStringSubmatch(rhs); m != nil {
		if poisoned["require"] {
			return
		}
		mod := m[1]
		if mod == "" {
			mod = m[2]
		}
		if !isTrustedNodeFSModule(mod) {
			return
		}
		switch m[3] {
		case "":
			for _, entry := range entries {
				if entry[0] == "constants" && !poisoned[entry[1]] {
					b.constAliases[entry[1]] = true
				}
			}
		case "constants":
			for _, entry := range entries {
				if jsReadOnlyFlagNames[entry[0]] && !poisoned[entry[1]] {
					b.flagConsts[entry[1]] = entry[0]
				}
			}
		}
		return
	}
	parts := strings.Split(rhs, ".")
	for i := range parts {
		parts[i] = strings.TrimSpace(parts[i])
		if parts[i] == "" || jsIdentTokenRe.FindString(parts[i]) != parts[i] {
			return
		}
	}
	if poisoned[parts[0]] {
		return
	}
	var isConstantsObj bool
	switch len(parts) {
	case 1:
		if b.fsAliases[parts[0]] {
			for _, entry := range entries {
				if entry[0] == "constants" && !poisoned[entry[1]] {
					b.constAliases[entry[1]] = true
				}
			}
			return
		}
		isConstantsObj = b.constAliases[parts[0]]
	case 2:
		isConstantsObj = b.fsAliases[parts[0]] && parts[1] == "constants"
	}
	if isConstantsObj {
		for _, entry := range entries {
			if jsReadOnlyFlagNames[entry[0]] && !poisoned[entry[1]] {
				b.flagConsts[entry[1]] = entry[0]
			}
		}
	}
}

func (b *jsFSBindings) updateFromSafeImport(rawStmt string, poisoned map[string]bool) {
	stmt := strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(rawStmt), ";"))
	if stmt == "" {
		return
	}
	m := jsImportFromRe.FindStringSubmatch(stmt)
	if m == nil {
		return
	}
	mod := m[2]
	if mod == "" {
		mod = m[3]
	}
	clause := strings.TrimSpace(m[1])
	trusted := isTrustedNodeFSModule(mod)
	if lb := strings.IndexByte(clause, '{'); lb >= 0 {
		if rb := strings.LastIndexByte(clause, '}'); rb > lb {
			named := clause[lb+1 : rb]
			for _, item := range splitTopLevelCommas(named) {
				parts := strings.Fields(strings.TrimSpace(item))
				if len(parts) == 0 {
					continue
				}
				orig := parts[0]
				local := orig
				if len(parts) == 3 && parts[1] == "as" {
					local = parts[2]
				}
				b.invalidate(local)
				if trusted && orig == "constants" && !poisoned[local] {
					b.constAliases[local] = true
				}
			}
			clause = strings.TrimSpace(clause[:lb] + clause[rb+1:])
		}
	}
	for _, rawPart := range splitTopLevelCommas(clause) {
		part := strings.TrimSpace(rawPart)
		if part == "" {
			continue
		}
		if strings.HasPrefix(part, "*") {
			fields := strings.Fields(part)
			if len(fields) == 3 && fields[0] == "*" && fields[1] == "as" {
				b.invalidate(fields[2])
				if trusted && !poisoned[fields[2]] {
					b.fsAliases[fields[2]] = true
				}
			}
			continue
		}
		b.invalidate(part)
		if trusted && !poisoned[part] {
			b.fsAliases[part] = true
		}
	}
}

func (b *jsFSBindings) updateFromSafeTopConst(rawStmt string, poisoned map[string]bool) {
	stmt := strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(rawStmt), ";"))
	if stmt == "" {
		return
	}
	m := jsDeclPrefixRe.FindStringSubmatch(stmt)
	if m == nil {
		return
	}
	for _, decl := range splitTopLevelCommas(strings.TrimSpace(m[1])) {
		d := strings.TrimSpace(decl)
		if dm := jsDestructDeclRe.FindStringSubmatch(d); dm != nil {
			b.applyDestructuredBinding(dm[1], dm[2], poisoned)
		} else if sm := jsAssignDeclRe.FindStringSubmatch(d); sm != nil {
			if !strings.HasPrefix(sm[2], "=") && !strings.HasPrefix(sm[2], ">") {
				b.applySingleBinding(sm[1], sm[2], poisoned)
			}
		} else if jsIdentTokenRe.FindString(d) == d {
			b.invalidate(d)
		}
	}
}

func stripBalancedOuterParens(s string) string {
	s = strings.TrimSpace(s)
	for len(s) >= 2 && s[0] == '(' && s[len(s)-1] == ')' {
		depth := 0
		wrapped := true
		for i := 0; i < len(s); i++ {
			switch s[i] {
			case '(':
				depth++
			case ')':
				depth--
				if depth == 0 && i < len(s)-1 {
					wrapped = false
				}
			}
			if !wrapped || depth < 0 {
				break
			}
		}
		if !wrapped || depth != 0 {
			break
		}
		s = strings.TrimSpace(s[1 : len(s)-1])
	}
	return s
}

func jsOpenArgsAreReadOnly(op string, args []string, bindings jsFSBindings) bool {
	if len(args) <= 1 {
		return true
	}
	arg1 := strings.TrimSpace(args[1])
	if op == "open" && len(args) == 2 && (strings.Contains(arg1, "=>") || strings.HasPrefix(arg1, "function")) {
		return true
	}
	expr := stripBalancedOuterParens(arg1)
	if expr == "" {
		return false
	}
	if len(expr) >= 2 {
		q := expr[0]
		if (q == '\'' || q == '"' || q == '`') && expr[len(expr)-1] == q {
			inner := expr[1 : len(expr)-1]
			if q == '`' && strings.Contains(inner, "${") {
				return false
			}
			return inner == "r" || inner == "rs" || inner == "sr"
		}
	}
	if expr == "0" {
		return true
	}
	if strings.Contains(expr, "||") {
		return false
	}
	terms := strings.Split(expr, "|")
	hasRDONLY := false
	for _, rawTerm := range terms {
		term := stripBalancedOuterParens(rawTerm)
		if !jsReadOnlyIdentChainRe.MatchString(term) {
			return false
		}
		segs := strings.Split(term, ".")
		var resolvedFlag string
		switch len(segs) {
		case 1:
			flag, ok := bindings.flagConsts[segs[0]]
			if !ok || !jsReadOnlyFlagNames[flag] {
				return false
			}
			resolvedFlag = flag
		case 2:
			if !bindings.constAliases[segs[0]] || !jsReadOnlyFlagNames[segs[1]] {
				return false
			}
			resolvedFlag = segs[1]
		case 3:
			if !bindings.fsAliases[segs[0]] || segs[1] != "constants" || !jsReadOnlyFlagNames[segs[2]] {
				return false
			}
			resolvedFlag = segs[2]
		default:
			return false
		}
		if resolvedFlag == "O_RDONLY" {
			hasRDONLY = true
		}
	}
	return hasRDONLY
}

func analyzeAcceptanceFunc(fn *ast.FuncDecl, testingAliases, osAliases, mygoAliases, pathsAliases, launcherAliases map[string]bool, pkgConstStrs map[string]string, mayUnguard map[string]bool, methodsByName map[string][]string) []accEvent {
	if fn == nil || fn.Body == nil {
		return nil
	}
	b := newAccBindings()
	b.pkgConsts = pkgConstStrs
	b.pathsAliases = pathsAliases
	for k, v := range pkgConstStrs {
		b.constStrVars[k] = v
	}
	testingTVars := map[string]bool{}
	namedResultSlots := map[string]int{}
	if fn.Recv != nil {
		if recvTN := accRecvTypeName(fn.Recv); recvTN != "" {
			for _, field := range fn.Recv.List {
				for _, name := range field.Names {
					if name.Name != "_" {
						b.varTypes[name.Name] = recvTN
					}
				}
			}
		}
	}
	if fn.Type != nil && fn.Type.Params != nil {
		for _, field := range fn.Type.Params.List {
			isM := isTestingMType(field.Type, testingAliases)
			isT := isTestingVarType(field.Type, testingAliases)
			paramType := accExprTypeName(field.Type)
			for _, name := range field.Names {
				if name.Name == "_" {
					continue
				}
				if isM {
					b.testingMVars[name.Name] = true
				}
				if isT {
					testingTVars[name.Name] = true
				}
				if !isM && !isT && paramType != "" {
					b.varTypes[name.Name] = paramType
				}
			}
		}
	}
	if fn.Type != nil && fn.Type.Results != nil {
		slotIdx := 0
		for _, field := range fn.Type.Results.List {
			if len(field.Names) == 0 {
				slotIdx++
				continue
			}
			for _, name := range field.Names {
				if name.Name != "_" && slotIdx < 64 {
					namedResultSlots[name.Name] = slotIdx
				}
				slotIdx++
			}
		}
	}
	if fn.Name.Name == "TestMain" && len(b.testingMVars) == 0 && fn.Type != nil && fn.Type.Params != nil && len(fn.Type.Params.List) > 0 && len(fn.Type.Params.List[0].Names) > 0 {
		b.testingMVars[fn.Type.Params.List[0].Names[0].Name] = true
	}
	if strings.HasPrefix(fn.Name.Name, "Test") && len(testingTVars) == 0 && fn.Type != nil && fn.Type.Params != nil && len(fn.Type.Params.List) > 0 && len(fn.Type.Params.List[0].Names) > 0 {
		testingTVars[fn.Type.Params.List[0].Names[0].Name] = true
	}

	const osSetenvSpecial = "<os.Setenv>"

	replayEscapedCallbacks := func(bind *accBindings, out *[]accEvent) {
		for _, cb := range bind.escapedCallbacks {
			if accEventsContainKind(cb, accEventHost) {
				*out = append(*out, accEvent{
					kind:     accEventBranch,
					branches: [][]accEvent{{accEvent{kind: accEventClosureCall, branches: [][]accEvent{cb}}}, nil},
				})
			}
		}
	}

	resolveCohortMethods := func(recv ast.Expr, selName string, bind *accBindings) []string {
		candidates := methodsByName[selName]
		if len(candidates) == 0 {
			return nil
		}
		if id, ok := recv.(*ast.Ident); ok {
			if testingTVars[id.Name] || bind.testingMVars[id.Name] || osAliases[id.Name] || mygoAliases[id.Name] || pathsAliases[id.Name] || launcherAliases[id.Name] || id.Name == "harness" || id.Name == "filepath" || id.Name == "errors" || id.Name == "strings" {
				return nil
			}
		}
		if recvTN := accExprInferLocalVarType(recv, bind); recvTN != "" {
			want := fmt.Sprintf("<method:%s.%s>", recvTN, selName)
			for _, mk := range candidates {
				if mk == want {
					return []string{mk}
				}
			}
		}
		return candidates
	}

	emitCallEffect := func(call *ast.CallExpr, bind *accBindings, out *[]accEvent) {
		switch callee := call.Fun.(type) {
		case *ast.Ident:
			if ev, isClosure := bind.closureEvents[callee.Name]; isClosure {
				*out = append(*out, accEvent{kind: accEventClosureCall, branches: [][]accEvent{ev}})
				if accEventsContainKind(ev, accEventUnguard) {
					bind.invalidateIsolationFacts("", true)
					replayEscapedCallbacks(bind, out)
				}
				return
			}
			*out = append(*out, accEvent{kind: accEventCall, name: callee.Name})
			if mayUnguard[callee.Name] {
				bind.invalidateIsolationFacts("", true)
				replayEscapedCallbacks(bind, out)
			}
		case *ast.SelectorExpr:
			handledPkgSelector := false
			if pkg, ok := callee.X.(*ast.Ident); ok {
				switch callee.Sel.Name {
				case "Setenv":
					if (testingTVars[pkg.Name] || osAliases[pkg.Name]) && len(call.Args) >= 1 {
						handledPkgSelector = true
						if key := isolationEnvKeyName(call.Args[0], bind.constStrVars, pathsAliases); key != "" {
							if bits, okSet := callSetsIsolationEnv(call.Args, bind, testingTVars, osAliases); okSet {
								bind.invalidateIsolationFacts(key, false)
								if testingTVars[pkg.Name] {
									if key == "WHALEISLE_USER_DATA" && len(call.Args) >= 2 {
										if valID, okVal := call.Args[1].(*ast.Ident); okVal && valID.Name != "_" {
											bind.envVars[valID.Name] = "WHALEISLE_USER_DATA"
										}
									}
									*out = append(*out, accEvent{kind: accEventGuard, bits: bits})
								}
							} else {
								bind.invalidateIsolationFacts(key, true)
								*out = append(*out, accEvent{kind: accEventUnguard, bits: isoBitForEnvKey(key)})
								replayEscapedCallbacks(bind, out)
							}
						}
					}
				case "Unsetenv":
					if osAliases[pkg.Name] && len(call.Args) >= 1 {
						handledPkgSelector = true
						if key := isolationEnvKeyName(call.Args[0], bind.constStrVars, pathsAliases); key != "" {
							bind.invalidateIsolationFacts(key, true)
							*out = append(*out, accEvent{kind: accEventUnguard, bits: isoBitForEnvKey(key)})
							replayEscapedCallbacks(bind, out)
						}
					}
				case "Clearenv":
					if osAliases[pkg.Name] {
						handledPkgSelector = true
						bind.invalidateIsolationFacts("", true)
						*out = append(*out, accEvent{kind: accEventUnguard, bits: isoAllBits})
						replayEscapedCallbacks(bind, out)
					}
				}
				if bind.testingMVars[pkg.Name] && callee.Sel.Name == "Run" {
					handledPkgSelector = true
					*out = append(*out, accEvent{kind: accEventRunTests})
				}
				if (pkg.Name == "harness" && callee.Sel.Name == "New") || (mygoAliases[pkg.Name] && callee.Sel.Name == "NewApp") {
					handledPkgSelector = true
					*out = append(*out, accEvent{kind: accEventHost})
				}
			} else if innerSel, ok := callee.X.(*ast.SelectorExpr); ok && callee.Sel.Name == "Run" && innerSel.Sel.Name == "App" {
				if pkg, ok := innerSel.X.(*ast.Ident); ok && mygoAliases[pkg.Name] {
					handledPkgSelector = true
					*out = append(*out, accEvent{kind: accEventHost})
				}
			}
			if !handledPkgSelector {
				if candKeys := resolveCohortMethods(callee.X, callee.Sel.Name, bind); len(candKeys) > 0 {
					if len(candKeys) == 1 {
						*out = append(*out, accEvent{kind: accEventCall, name: candKeys[0]})
					} else {
						branches := make([][]accEvent, len(candKeys))
						for i, mk := range candKeys {
							branches[i] = []accEvent{{kind: accEventCall, name: mk}}
						}
						*out = append(*out, accEvent{kind: accEventBranch, branches: branches})
					}
					anyUnguards := false
					for _, mk := range candKeys {
						if mayUnguard[mk] {
							anyUnguards = true
							break
						}
					}
					if anyUnguards {
						bind.invalidateIsolationFacts("", true)
						replayEscapedCallbacks(bind, out)
					}
				}
			}
		}
	}

	var walkStmts func(stmts []ast.Stmt, bind *accBindings) ([]accEvent, *accBindings, bool)
	walkBlockScoped := func(stmts []ast.Stmt, outer *accBindings) ([]accEvent, *accBindings, bool) {
		ev, outB, ab := walkStmts(stmts, outer.clone())
		if ab {
			return ev, outer, true
		}
		localDeclared := map[string]bool{}
		for _, s := range stmts {
			if ls, ok := s.(*ast.LabeledStmt); ok {
				s = ls.Stmt
			}
			switch st := s.(type) {
			case *ast.DeclStmt:
				if gd, ok := st.Decl.(*ast.GenDecl); ok {
					for _, spec := range gd.Specs {
						if vs, ok := spec.(*ast.ValueSpec); ok {
							for _, name := range vs.Names {
								if name.Name != "_" {
									localDeclared[name.Name] = true
								}
							}
						}
					}
				}
			case *ast.AssignStmt:
				if st.Tok == token.DEFINE {
					for _, lhs := range st.Lhs {
						if id, ok := lhs.(*ast.Ident); ok && id.Name != "_" {
							localDeclared[id.Name] = true
						}
					}
				}
			}
		}
		restoreShadowedBindings(outB, outer, localDeclared)
		return ev, outB, false
	}

	scanExpr := func(expr ast.Expr, bind *accBindings, out *[]accEvent) {
		if expr == nil {
			return
		}
		var visit func(ast.Expr)
		visit = func(e ast.Expr) {
			if e == nil {
				return
			}
			switch node := e.(type) {
			case *ast.FuncLit:
				bodyEv, _, _ := walkBlockScoped(node.Body.List, bind.forClosure())
				if accEventsContainKind(bodyEv, accEventHost) {
					bind.escapedCallbacks = append(bind.escapedCallbacks, bodyEv)
				}
				*out = append(*out, accEvent{
					kind:     accEventBranch,
					branches: [][]accEvent{{accEvent{kind: accEventClosureCall, branches: [][]accEvent{bodyEv}}}, nil},
				})
				return
			case *ast.BinaryExpr:
				if node.Op == token.LAND || node.Op == token.LOR {
					visit(node.X)
					saved := *out
					*out = nil
					visit(node.Y)
					rhsEv := *out
					*out = saved
					if len(rhsEv) > 0 {
						*out = append(*out, accEvent{kind: accEventBranch, branches: [][]accEvent{rhsEv, nil}})
					}
					return
				}
				visit(node.X)
				visit(node.Y)
				return
			case *ast.CallExpr:
				if fnLit, isLit := unwrapParenFuncLit(node.Fun); isLit {
					for _, arg := range node.Args {
						visit(arg)
					}
					bodyEv, _, _ := walkBlockScoped(fnLit.Body.List, bind.forClosure())
					*out = append(*out, accEvent{kind: accEventClosureCall, branches: [][]accEvent{bodyEv}})
					return
				}
				visit(node.Fun)
				for _, arg := range node.Args {
					visit(arg)
				}
				emitCallEffect(node, bind, out)
				return
			}
			ast.Inspect(e, func(n ast.Node) bool {
				if n == e {
					return true
				}
				if sub, ok := n.(ast.Expr); ok {
					switch sub.(type) {
					case *ast.FuncLit, *ast.CallExpr, *ast.BinaryExpr:
						visit(sub)
						return false
					}
				}
				return true
			})
		}
		visit(expr)
	}

	scanCalleeSync := func(fun ast.Expr, bind *accBindings, out *[]accEvent) {
		switch fnExpr := fun.(type) {
		case *ast.FuncLit, *ast.Ident:
			return
		case *ast.SelectorExpr:
			scanExpr(fnExpr.X, bind, out)
		default:
			scanExpr(fun, bind, out)
		}
	}

	recordBindings := func(tok token.Token, lhs, rhs []ast.Expr, bind *accBindings) {
		if tok == token.ADD_ASSIGN {
			if len(lhs) == 1 && len(rhs) == 1 {
				if id, ok := lhs[0].(*ast.Ident); ok && id.Name != "_" {
					delete(bind.testingMVars, id.Name)
					delete(bind.errSource, id.Name)
					delete(bind.nonNilErrs, id.Name)
					delete(bind.envVars, id.Name)
					bind.invalidateVarInErrSources(id.Name)
					cur, okCur := bind.constStrVars[id.Name]
					add, okAdd := evalKnownConstStr(rhs[0], bind.constStrVars, pathsAliases)
					if okCur && okAdd {
						bind.constStrVars[id.Name] = cur + add
					} else {
						delete(bind.constStrVars, id.Name)
					}
				}
			}
			return
		}
		rhsIsM := make([]bool, len(lhs))
		rhsErrSrc := make([]errBinding, len(lhs))
		rhsIsNonNil := make([]bool, len(lhs))
		rhsEnvKey := make([]string, len(lhs))
		rhsStr := make([]string, len(lhs))
		rhsHasStr := make([]bool, len(lhs))
		rhsNonBlank := make([]bool, len(lhs))
		rhsVarType := make([]string, len(lhs))
		rhsClosure := make([][]accEvent, len(lhs))
		rhsHasClosure := make([]bool, len(lhs))
		callErrBinding := func(call *ast.CallExpr, slot int) errBinding {
			switch fnExpr := call.Fun.(type) {
			case *ast.Ident:
				return errBinding{fn: fnExpr.Name, slot: slot}
			case *ast.SelectorExpr:
				if pkg, ok := fnExpr.X.(*ast.Ident); ok {
					if osAliases[pkg.Name] && fnExpr.Sel.Name == "Setenv" && slot == 0 {
						if bits, okSet := callSetsIsolationEnv(call.Args, bind, testingTVars, osAliases); okSet {
							eb := errBinding{fn: osSetenvSpecial, slot: 0, bits: bits}
							if len(call.Args) >= 2 && isolationEnvKeyName(call.Args[0], bind.constStrVars, pathsAliases) == "WHALEISLE_USER_DATA" {
								if valID, okVal := call.Args[1].(*ast.Ident); okVal && valID.Name != "_" {
									eb.setenvEnvVar = valID.Name
								}
							}
							return eb
						}
					}
					if launcherAliases[pkg.Name] && fnExpr.Sel.Name == "ValidateIsolatedUserDataDir" && slot == 1 && len(call.Args) >= 1 {
						bits := isoNone
						if isolationEnvCallKey(call.Args[0], bind.constStrVars, pathsAliases) == "WHALEISLE_USER_DATA" ||
							exprEnvVarKey(call.Args[0], bind) == "WHALEISLE_USER_DATA" {
							bits = isoDataBit
						}
						return errBinding{fn: osSetenvSpecial, slot: 0, bits: bits}
					}
				}
				if candKeys := resolveCohortMethods(fnExpr.X, fnExpr.Sel.Name, bind); len(candKeys) == 1 {
					return errBinding{fn: candKeys[0], slot: slot}
				}
			}
			return errBinding{}
		}
		if len(lhs) == len(rhs) {
			for i := range lhs {
				if tn := accExprInferLocalVarType(rhs[i], bind); tn != "" {
					rhsVarType[i] = tn
				}
				if fl, ok := unwrapParenFuncLit(rhs[i]); ok {
					clEv, _, _ := walkBlockScoped(fl.Body.List, bind.forClosure())
					rhsClosure[i] = clEv
					rhsHasClosure[i] = true
				}
				if id, ok := rhs[i].(*ast.Ident); ok {
					if bind.testingMVars[id.Name] {
						rhsIsM[i] = true
					}
					if ek := bind.envVars[id.Name]; ek != "" {
						rhsEnvKey[i] = ek
					}
					if ev, hasCl := bind.closureEvents[id.Name]; hasCl {
						rhsClosure[i] = append([]accEvent(nil), ev...)
						rhsHasClosure[i] = true
					}
				}
				if call, ok := rhs[i].(*ast.CallExpr); ok {
					rhsErrSrc[i] = callErrBinding(call, 0)
				}
				if exprIsNonNilError(rhs[i], bind.nonNilErrs) {
					rhsIsNonNil[i] = true
				}
				if ek := isolationEnvCallKey(rhs[i], bind.constStrVars, pathsAliases); ek != "" {
					rhsEnvKey[i] = ek
				}
				if val, ok := evalKnownConstStr(rhs[i], bind.constStrVars, pathsAliases); ok {
					rhsStr[i] = val
					rhsHasStr[i] = true
				}
				if exprIsProvenAbsIsolatedPath(rhs[i], bind, testingTVars, osAliases) {
					rhsNonBlank[i] = true
				}
			}
		} else if len(rhs) == 1 && len(lhs) > 1 {
			if call, ok := rhs[0].(*ast.CallExpr); ok {
				for i := range lhs {
					rhsErrSrc[i] = callErrBinding(call, i)
				}
				if len(lhs) >= 2 && rhsErrSrc[1].fn == osSetenvSpecial && rhsErrSrc[1].slot == 0 {
					if fnSel, ok := call.Fun.(*ast.SelectorExpr); ok {
						if pkg, ok := fnSel.X.(*ast.Ident); ok && launcherAliases[pkg.Name] && fnSel.Sel.Name == "ValidateIsolatedUserDataDir" {
							if id0, ok := lhs[0].(*ast.Ident); ok && id0.Name != "_" {
								rhsErrSrc[1].validatedAbsVar = id0.Name
							}
						}
					}
				}
				if sel, ok := call.Fun.(*ast.SelectorExpr); ok {
					if pkg, ok := sel.X.(*ast.Ident); ok && osAliases[pkg.Name] && sel.Sel.Name == "MkdirTemp" {
						rhsNonBlank[0] = true
					}
				}
			}
		}
		for _, l := range lhs {
			id, ok := l.(*ast.Ident)
			if !ok || id.Name == "_" {
				continue
			}
			delete(bind.testingMVars, id.Name)
			delete(bind.errSource, id.Name)
			delete(bind.nonNilErrs, id.Name)
			delete(bind.envVars, id.Name)
			delete(bind.constStrVars, id.Name)
			delete(bind.absPaths, id.Name)
			delete(bind.varTypes, id.Name)
			delete(bind.closureEvents, id.Name)
			bind.invalidateVarInErrSources(id.Name)
		}
		for i, l := range lhs {
			id, ok := l.(*ast.Ident)
			if !ok || id.Name == "_" {
				continue
			}
			if rhsIsM[i] {
				bind.testingMVars[id.Name] = true
			}
			if rhsErrSrc[i].fn != "" {
				bind.errSource[id.Name] = rhsErrSrc[i]
			}
			if rhsIsNonNil[i] {
				bind.nonNilErrs[id.Name] = true
			}
			if rhsEnvKey[i] != "" {
				bind.envVars[id.Name] = rhsEnvKey[i]
			}
			if rhsHasStr[i] {
				bind.constStrVars[id.Name] = rhsStr[i]
			}
			if rhsNonBlank[i] {
				bind.absPaths[id.Name] = true
			}
			if rhsVarType[i] != "" {
				bind.varTypes[id.Name] = rhsVarType[i]
			}
			if rhsHasClosure[i] {
				bind.closureEvents[id.Name] = rhsClosure[i]
			}
		}
	}

	walkStmtOrBlock := func(s ast.Stmt, bind *accBindings) ([]accEvent, *accBindings, bool) {
		switch node := s.(type) {
		case *ast.BlockStmt:
			return walkBlockScoped(node.List, bind)
		case *ast.IfStmt:
			return walkStmts([]ast.Stmt{node}, bind.clone())
		}
		return nil, bind.clone(), false
	}

	walkStmts = func(stmts []ast.Stmt, bind *accBindings) ([]accEvent, *accBindings, bool) {
		var out []accEvent
		cur := bind.clone()
		for _, s := range stmts {
			aborts := false
			switch stmt := s.(type) {
			case *ast.LabeledStmt:
				subEv, subB, subAb := walkStmts([]ast.Stmt{stmt.Stmt}, cur)
				out = append(out, subEv...)
				cur = subB
				if subAb {
					return out, cur, true
				}
				continue
			case *ast.DeclStmt:
				if gd, ok := stmt.Decl.(*ast.GenDecl); ok {
					for _, spec := range gd.Specs {
						vs, ok := spec.(*ast.ValueSpec)
						if !ok {
							continue
						}
						for i, val := range vs.Values {
							if _, isLit := unwrapParenFuncLit(val); isLit && (len(vs.Names) == len(vs.Values) && i < len(vs.Names)) {
								continue
							}
							scanExpr(val, cur, &out)
						}
						lhs := make([]ast.Expr, len(vs.Names))
						for i, name := range vs.Names {
							lhs[i] = name
						}
						recordBindings(token.DEFINE, lhs, vs.Values, cur)
						if vs.Type != nil {
							if tn := accExprTypeName(vs.Type); tn != "" {
								for _, name := range vs.Names {
									if name.Name != "_" {
										cur.varTypes[name.Name] = tn
									}
								}
							}
						}
					}
				}
			case *ast.AssignStmt:
				for i, rhs := range stmt.Rhs {
					if _, isLit := unwrapParenFuncLit(rhs); isLit && len(stmt.Lhs) == len(stmt.Rhs) && i < len(stmt.Lhs) {
						continue
					}
					scanExpr(rhs, cur, &out)
				}
				recordBindings(stmt.Tok, stmt.Lhs, stmt.Rhs, cur)
			case *ast.ExprStmt:
				scanExpr(stmt.X, cur, &out)
			case *ast.DeferStmt:
				scanCalleeSync(stmt.Call.Fun, cur, &out)
				for _, arg := range stmt.Call.Args {
					scanExpr(arg, cur, &out)
				}
				var delayed []accEvent
				if fnLit, ok := stmt.Call.Fun.(*ast.FuncLit); ok {
					inner, _, _ := walkBlockScoped(fnLit.Body.List, cur.forClosure())
					if len(inner) > 0 {
						delayed = []accEvent{{kind: accEventClosureCall, branches: [][]accEvent{inner}}}
					}
				} else {
					emitCallEffect(stmt.Call, cur, &delayed)
				}
				mutMask := deferMutatedResultMask(stmt, namedResultSlots)
				if len(delayed) > 0 || mutMask != 0 {
					out = append(out, accEvent{kind: accEventPushDefer, branches: [][]accEvent{delayed}, mutatedResultMask: mutMask})
				}
			case *ast.GoStmt:
				scanCalleeSync(stmt.Call.Fun, cur, &out)
				for _, arg := range stmt.Call.Args {
					scanExpr(arg, cur, &out)
				}
				var spawned []accEvent
				if fnLit, ok := stmt.Call.Fun.(*ast.FuncLit); ok {
					inner, _, _ := walkBlockScoped(fnLit.Body.List, cur.forClosure())
					if len(inner) > 0 {
						spawned = []accEvent{{kind: accEventClosureCall, branches: [][]accEvent{inner}}}
					}
				} else {
					emitCallEffect(stmt.Call, cur, &spawned)
				}
				if len(spawned) > 0 {
					out = append(out, accEvent{kind: accEventBranch, branches: [][]accEvent{spawned, nil}})
				}
			case *ast.ReturnStmt:
				for _, res := range stmt.Results {
					scanExpr(res, cur, &out)
				}
			case *ast.SendStmt:
				scanExpr(stmt.Chan, cur, &out)
				scanExpr(stmt.Value, cur, &out)
			case *ast.IncDecStmt:
				scanExpr(stmt.X, cur, &out)
			case *ast.BlockStmt:
				subEv, subB, subAb := walkBlockScoped(stmt.List, cur)
				out = append(out, subEv...)
				if subAb {
					return out, cur, true
				}
				cur = subB
				continue
			case *ast.IfStmt:
				ifB := cur.clone()
				initDefined := map[string]bool{}
				if stmt.Init != nil {
					if asg, ok := stmt.Init.(*ast.AssignStmt); ok && asg.Tok == token.DEFINE {
						for _, lhs := range asg.Lhs {
							if id, ok := lhs.(*ast.Ident); ok && id.Name != "_" {
								initDefined[id.Name] = true
							}
						}
					}
					initEv, nextIfB, initAb := walkStmts([]ast.Stmt{stmt.Init}, ifB)
					out = append(out, initEv...)
					ifB = nextIfB
					if initAb {
						return out, cur, true
					}
				}
				if isConstBoolIdent(stmt.Cond, "false") {
					if stmt.Else != nil {
						elseEv, elseB, elseAb := walkStmtOrBlock(stmt.Else, ifB)
						out = append(out, elseEv...)
						if elseAb {
							return out, cur, true
						}
						cur = elseB
					}
					restoreShadowedBindings(cur, bind, initDefined)
					continue
				}
				if isConstBoolIdent(stmt.Cond, "true") {
					thenEv, thenB, thenAb := walkBlockScoped(stmt.Body.List, ifB)
					out = append(out, thenEv...)
					if thenAb {
						return out, cur, true
					}
					cur = thenB
					restoreShadowedBindings(cur, bind, initDefined)
					continue
				}
				errVar, isErrCheck := extractErrNilCheckVar(stmt.Cond)
				var helperBind errBinding
				if isErrCheck {
					helperBind = ifB.errSource[errVar]
					delete(ifB.errSource, errVar)
				}
				scanExpr(stmt.Cond, ifB, &out)
				if abortBits := condAbortProvesIsolation(stmt.Cond, ifB); abortBits != isoNone && bodyAbortsExecution(stmt.Body) {
					thenEv, _, _ := walkBlockScoped(stmt.Body.List, ifB)
					collectAbsPathConditionVars(stmt.Cond, false, ifB.absPaths)
					if stmt.Else != nil {
						elseEv, elseB, elseAb := walkStmtOrBlock(stmt.Else, ifB)
						elseBranch := append([]accEvent{{kind: accEventGuard, bits: abortBits}}, elseEv...)
						out = append(out, accEvent{kind: accEventBranch, branches: [][]accEvent{thenEv, elseBranch}})
						if elseAb {
							return out, cur, true
						}
						cur = elseB
					} else {
						out = append(out, accEvent{kind: accEventBranch, branches: [][]accEvent{thenEv, {{kind: accEventGuard, bits: abortBits}}}})
						cur = ifB
					}
					restoreShadowedBindings(cur, bind, initDefined)
					continue
				}
				thenIn := ifB.clone()
				if isErrCheck {
					thenIn.nonNilErrs[errVar] = true
				}
				collectAbsPathConditionVars(stmt.Cond, true, thenIn.absPaths)
				thenEv, thenB, thenAb := walkBlockScoped(stmt.Body.List, thenIn)
				if posBits := condPositiveProvesIsolation(stmt.Cond, ifB); posBits != isoNone {
					thenEv = append([]accEvent{{kind: accEventGuard, bits: posBits}}, thenEv...)
				}
				elseEv := ([]accEvent)(nil)
				elseB := ifB.clone()
				collectAbsPathConditionVars(stmt.Cond, false, elseB.absPaths)
				errGuardHold := isErrCheck && helperBind.fn != "" && bodyAbortsExecution(stmt.Body)
				if errGuardHold {
					if helperBind.validatedAbsVar != "" {
						elseB.absPaths[helperBind.validatedAbsVar] = true
					}
					if helperBind.setenvEnvVar != "" {
						elseB.envVars[helperBind.setenvEnvVar] = "WHALEISLE_USER_DATA"
					}
				}
				elseAb := false
				if stmt.Else != nil {
					elseEv, elseB, elseAb = walkStmtOrBlock(stmt.Else, elseB)
				}
				if errGuardHold && (helperBind.bits != isoNone || helperBind.fn != osSetenvSpecial) {
					elseEv = append([]accEvent{{kind: accEventErrGuardAssert, name: helperBind.fn, slot: helperBind.slot, bits: helperBind.bits}}, elseEv...)
				}
				out = append(out, accEvent{kind: accEventBranch, branches: [][]accEvent{thenEv, elseEv}})
				switch {
				case thenAb && elseAb:
					return out, cur, true
				case thenAb && !elseAb:
					cur = elseB
				case !thenAb && elseAb:
					cur = thenB
				default:
					cur = intersectAccBindings([]*accBindings{thenB, elseB})
				}
				restoreShadowedBindings(cur, bind, initDefined)
				continue
			case *ast.ForStmt:
				forB := cur.clone()
				initDefined := map[string]bool{}
				if stmt.Init != nil {
					if asg, ok := stmt.Init.(*ast.AssignStmt); ok && asg.Tok == token.DEFINE {
						for _, lhs := range asg.Lhs {
							if id, ok := lhs.(*ast.Ident); ok && id.Name != "_" {
								initDefined[id.Name] = true
							}
						}
					}
					initEv, nextForB, initAb := walkStmts([]ast.Stmt{stmt.Init}, forB)
					out = append(out, initEv...)
					forB = nextForB
					if initAb {
						return out, cur, true
					}
				}
				scanExpr(stmt.Cond, forB, &out)
				if stmt.Body != nil || stmt.Post != nil {
					var iterEv []accEvent
					iterB := forB.clone()
					if stmt.Body != nil {
						bodyEv, nextIterB, _ := walkBlockScoped(stmt.Body.List, iterB)
						iterEv = append(iterEv, bodyEv...)
						iterB = nextIterB
					}
					if stmt.Post != nil {
						postEv, nextIterB, _ := walkStmts([]ast.Stmt{stmt.Post}, iterB)
						iterEv = append(iterEv, postEv...)
						iterB = nextIterB
					}
					out = append(out, accEvent{kind: accEventBranch, branches: [][]accEvent{iterEv, nil}})
					cur = intersectAccBindings([]*accBindings{cur, iterB})
					restoreShadowedBindings(cur, bind, initDefined)
				}
			case *ast.RangeStmt:
				scanExpr(stmt.X, cur, &out)
				if stmt.Body != nil {
					rngB := cur.clone()
					rngDefined := map[string]bool{}
					for _, rangeLHS := range []ast.Expr{stmt.Key, stmt.Value} {
						if id, ok := rangeLHS.(*ast.Ident); ok && id.Name != "_" {
							if stmt.Tok == token.DEFINE {
								rngDefined[id.Name] = true
							}
							rngB.invalidateVarInErrSources(id.Name)
							delete(rngB.absPaths, id.Name)
							delete(rngB.envVars, id.Name)
							delete(rngB.errSource, id.Name)
							delete(rngB.nonNilErrs, id.Name)
						}
					}
					bodyEv, bodyB, _ := walkBlockScoped(stmt.Body.List, rngB)
					restoreShadowedBindings(bodyB, rngB, rngDefined)
					out = append(out, accEvent{kind: accEventBranch, branches: [][]accEvent{bodyEv, nil}})
					cur = intersectAccBindings([]*accBindings{cur, bodyB})
				}
			case *ast.SwitchStmt:
				swB := cur.clone()
				initDefined := map[string]bool{}
				if stmt.Init != nil {
					if asg, ok := stmt.Init.(*ast.AssignStmt); ok && asg.Tok == token.DEFINE {
						for _, lhs := range asg.Lhs {
							if id, ok := lhs.(*ast.Ident); ok && id.Name != "_" {
								initDefined[id.Name] = true
							}
						}
					}
					initEv, nextSwB, initAb := walkStmts([]ast.Stmt{stmt.Init}, swB)
					out = append(out, initEv...)
					swB = nextSwB
					if initAb {
						return out, cur, true
					}
				}
				scanExpr(stmt.Tag, swB, &out)
				if stmt.Body != nil {
					var branches [][]accEvent
					var surviving []*accBindings
					hasDefault := false
					allAbort := len(stmt.Body.List) > 0
					for _, clauseStmt := range stmt.Body.List {
						if cc, ok := clauseStmt.(*ast.CaseClause); ok {
							if len(cc.List) == 0 {
								hasDefault = true
							}
							cEv, cB, cAb := walkBlockScoped(cc.Body, swB)
							branches = append(branches, cEv)
							if !cAb {
								allAbort = false
								surviving = append(surviving, cB)
							}
						}
					}
					if !hasDefault {
						branches = append(branches, nil)
						allAbort = false
						surviving = append(surviving, swB.clone())
					}
					out = append(out, accEvent{kind: accEventBranch, branches: branches})
					if allAbort {
						return out, cur, true
					}
					if len(surviving) > 0 {
						cur = intersectAccBindings(surviving)
					}
				}
				restoreShadowedBindings(cur, bind, initDefined)
				continue
			case *ast.TypeSwitchStmt:
				swB := cur.clone()
				initDefined := map[string]bool{}
				if stmt.Init != nil {
					if asg, ok := stmt.Init.(*ast.AssignStmt); ok && asg.Tok == token.DEFINE {
						for _, lhs := range asg.Lhs {
							if id, ok := lhs.(*ast.Ident); ok && id.Name != "_" {
								initDefined[id.Name] = true
							}
						}
					}
					initEv, nextSwB, initAb := walkStmts([]ast.Stmt{stmt.Init}, swB)
					out = append(out, initEv...)
					swB = nextSwB
					if initAb {
						return out, cur, true
					}
				}
				if asg, ok := stmt.Assign.(*ast.AssignStmt); ok && asg.Tok == token.DEFINE {
					for _, lhs := range asg.Lhs {
						if id, ok := lhs.(*ast.Ident); ok && id.Name != "_" {
							initDefined[id.Name] = true
						}
					}
				}
				assignEv, nextSwB, _ := walkStmts([]ast.Stmt{stmt.Assign}, swB)
				out = append(out, assignEv...)
				swB = nextSwB
				if stmt.Body != nil {
					var branches [][]accEvent
					var surviving []*accBindings
					hasDefault := false
					allAbort := len(stmt.Body.List) > 0
					for _, clauseStmt := range stmt.Body.List {
						if cc, ok := clauseStmt.(*ast.CaseClause); ok {
							if len(cc.List) == 0 {
								hasDefault = true
							}
							cEv, cB, cAb := walkBlockScoped(cc.Body, swB)
							branches = append(branches, cEv)
							if !cAb {
								allAbort = false
								surviving = append(surviving, cB)
							}
						}
					}
					if !hasDefault {
						branches = append(branches, nil)
						allAbort = false
						surviving = append(surviving, swB.clone())
					}
					out = append(out, accEvent{kind: accEventBranch, branches: branches})
					if allAbort {
						return out, cur, true
					}
					if len(surviving) > 0 {
						cur = intersectAccBindings(surviving)
					}
				}
				restoreShadowedBindings(cur, bind, initDefined)
				continue
			case *ast.SelectStmt:
				if stmt.Body != nil {
					var branches [][]accEvent
					var surviving []*accBindings
					allAbort := len(stmt.Body.List) > 0
					for _, clauseStmt := range stmt.Body.List {
						if cc, ok := clauseStmt.(*ast.CommClause); ok {
							var evs []accEvent
							cB := cur.clone()
							commDefined := map[string]bool{}
							var commAb, bodyAb bool
							if cc.Comm != nil {
								if asg, ok := cc.Comm.(*ast.AssignStmt); ok && asg.Tok == token.DEFINE {
									for _, lhs := range asg.Lhs {
										if id, ok := lhs.(*ast.Ident); ok && id.Name != "_" {
											commDefined[id.Name] = true
										}
									}
								}
								var cEv []accEvent
								cEv, cB, commAb = walkStmts([]ast.Stmt{cc.Comm}, cB)
								evs = append(evs, cEv...)
							}
							var bEv []accEvent
							bEv, cB, bodyAb = walkBlockScoped(cc.Body, cB)
							evs = append(evs, bEv...)
							branches = append(branches, evs)
							if !commAb && !bodyAb {
								restoreShadowedBindings(cB, cur, commDefined)
								allAbort = false
								surviving = append(surviving, cB)
							}
						}
					}
					out = append(out, accEvent{kind: accEventBranch, branches: branches})
					if allAbort {
						return out, cur, true
					}
					if len(surviving) > 0 {
						cur = intersectAccBindings(surviving)
					}
				}
				continue
			}
			if aborts {
				out = append(out, accEvent{kind: accEventAbort, runsDefers: !stmtExitsWithoutDefers(s)})
				return out, cur, true
			}
			switch stmtAbortKind(s) {
			case abortCaller:
				out = append(out, accEvent{kind: accEventAbort, runsDefers: !stmtExitsWithoutDefers(s)})
				return out, cur, true
			case abortReturn:
				out = append(out, accEvent{kind: accEventReturn, errMask: stmtOrExprReturnErrMask(s, cur.nonNilErrs)})
				return out, cur, true
			}
		}
		return out, cur, false
	}
	res, _, _ := walkStmts(fn.Body.List, b)
	return res
}

func isolationEnvCallKey(expr ast.Expr, constStrVars map[string]string, pathsAliases map[string]bool) string {
	for {
		p, ok := expr.(*ast.ParenExpr)
		if !ok {
			break
		}
		expr = p.X
	}
	call, ok := expr.(*ast.CallExpr)
	if !ok || len(call.Args) != 1 {
		return ""
	}
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok {
		return ""
	}
	if pkg, ok := sel.X.(*ast.Ident); ok && pkg.Name == "strings" && sel.Sel.Name == "TrimSpace" {
		if inner := isolationEnvCallKey(call.Args[0], constStrVars, pathsAliases); inner == "WHALEISLE_USER_DATA" {
			return inner
		}
		return ""
	}
	if sel.Sel.Name != "Getenv" {
		return ""
	}
	return isolationEnvKeyName(call.Args[0], constStrVars, pathsAliases)
}

func evalKnownConstStr(expr ast.Expr, constStrVars map[string]string, pathsAliases map[string]bool) (string, bool) {
	switch node := expr.(type) {
	case *ast.BasicLit:
		if node.Kind == token.STRING {
			val, err := strconv.Unquote(node.Value)
			return val, err == nil
		}
	case *ast.ParenExpr:
		return evalKnownConstStr(node.X, constStrVars, pathsAliases)
	case *ast.SelectorExpr:
		if pkg, ok := node.X.(*ast.Ident); ok && pathsAliases != nil && pathsAliases[pkg.Name] && node.Sel.Name == "EnvUserData" {
			return "WHALEISLE_USER_DATA", true
		}
	case *ast.Ident:
		if constStrVars != nil {
			val, ok := constStrVars[node.Name]
			return val, ok
		}
	case *ast.BinaryExpr:
		if node.Op == token.ADD {
			l, okL := evalKnownConstStr(node.X, constStrVars, pathsAliases)
			r, okR := evalKnownConstStr(node.Y, constStrVars, pathsAliases)
			if okL && okR {
				return l + r, true
			}
		}
	}
	return "", false
}

func isPortableAbsPath(p string) bool {
	if filepath.IsAbs(p) || strings.HasPrefix(p, "/") {
		return true
	}
	if len(p) >= 3 && ((p[0] >= 'A' && p[0] <= 'Z') || (p[0] >= 'a' && p[0] <= 'z')) && p[1] == ':' && (p[2] == '\\' || p[2] == '/') {
		return true
	}
	return false
}

func exprIsProvenAbsIsolatedPath(expr ast.Expr, b *accBindings, testingTVars, osAliases map[string]bool) bool {
	var constVars map[string]string
	var pathsAliases map[string]bool
	if b != nil {
		constVars = b.constStrVars
		pathsAliases = b.pathsAliases
	}
	if val, ok := evalKnownConstStr(expr, constVars, pathsAliases); ok {
		return isPortableAbsPath(strings.TrimSpace(val))
	}
	switch node := expr.(type) {
	case *ast.ParenExpr:
		return exprIsProvenAbsIsolatedPath(node.X, b, testingTVars, osAliases)
	case *ast.Ident:
		return b != nil && b.absPaths[node.Name]
	case *ast.BinaryExpr:
		if node.Op == token.ADD {
			return exprIsProvenAbsIsolatedPath(node.X, b, testingTVars, osAliases)
		}
	case *ast.CallExpr:
		if sel, ok := node.Fun.(*ast.SelectorExpr); ok {
			if pkg, ok := sel.X.(*ast.Ident); ok {
				if testingTVars != nil && testingTVars[pkg.Name] && sel.Sel.Name == "TempDir" {
					return true
				}
				if osAliases != nil && osAliases[pkg.Name] && sel.Sel.Name == "MkdirTemp" {
					return true
				}
				if pkg.Name == "filepath" || pkg.Name == "path" {
					switch sel.Sel.Name {
					case "Join":
						return len(node.Args) > 0 && exprIsProvenAbsIsolatedPath(node.Args[0], b, testingTVars, osAliases)
					case "Dir", "Clean":
						if len(node.Args) == 1 && exprIsProvenAbsIsolatedPath(node.Args[0], b, testingTVars, osAliases) {
							return true
						}
					}
				}
			}
		}
	}
	return false
}

func collectAbsPathConditionVars(cond ast.Expr, wantTrue bool, out map[string]bool) {
	for cond != nil {
		p, ok := cond.(*ast.ParenExpr)
		if !ok {
			break
		}
		cond = p.X
	}
	if cond == nil {
		return
	}
	switch node := cond.(type) {
	case *ast.UnaryExpr:
		if node.Op == token.NOT {
			collectAbsPathConditionVars(node.X, !wantTrue, out)
		}
	case *ast.BinaryExpr:
		if (wantTrue && node.Op == token.LAND) || (!wantTrue && node.Op == token.LOR) {
			collectAbsPathConditionVars(node.X, wantTrue, out)
			collectAbsPathConditionVars(node.Y, wantTrue, out)
			return
		}
	case *ast.CallExpr:
		if wantTrue && len(node.Args) == 1 {
			if sel, ok := node.Fun.(*ast.SelectorExpr); ok {
				if pkg, ok := sel.X.(*ast.Ident); ok && pkg.Name == "filepath" && sel.Sel.Name == "IsAbs" {
					if id, ok := node.Args[0].(*ast.Ident); ok && id.Name != "_" {
						out[id.Name] = true
					}
				}
			}
		}
	}
}

func callSetsIsolationEnv(args []ast.Expr, b *accBindings, testingTVars, osAliases map[string]bool) (accIsoBits, bool) {
	if len(args) != 2 {
		return isoNone, false
	}
	var constVars map[string]string
	var pathsAliases map[string]bool
	if b != nil {
		constVars = b.constStrVars
		pathsAliases = b.pathsAliases
	}
	key := isolationEnvKeyName(args[0], constVars, pathsAliases)
	if key == "" {
		return isoNone, false
	}
	if key == "WHALEISLE_ISOLATED" {
		val, ok := evalKnownConstStr(args[1], constVars, pathsAliases)
		if ok && val == "1" {
			return isoFlagBit, true
		}
		return isoNone, false
	}
	if exprIsProvenAbsIsolatedPath(args[1], b, testingTVars, osAliases) {
		return isoDataBit, true
	}
	return isoNone, false
}

func isolationEnvKeyName(arg ast.Expr, constStrVars map[string]string, pathsAliases map[string]bool) string {
	for arg != nil {
		p, ok := arg.(*ast.ParenExpr)
		if !ok {
			break
		}
		arg = p.X
	}
	if sel, ok := arg.(*ast.SelectorExpr); ok {
		if pkg, ok := sel.X.(*ast.Ident); ok && (pkg.Name == "paths" || (pathsAliases != nil && pathsAliases[pkg.Name])) && sel.Sel.Name == "EnvUserData" {
			return "WHALEISLE_USER_DATA"
		}
		return ""
	}
	if val, ok := evalKnownConstStr(arg, constStrVars, pathsAliases); ok && (val == "WHALEISLE_ISOLATED" || val == "WHALEISLE_USER_DATA") {
		return val
	}
	return ""
}

func exprEnvVarKey(expr ast.Expr, b *accBindings) string {
	for {
		p, ok := expr.(*ast.ParenExpr)
		if !ok {
			break
		}
		expr = p.X
	}
	var constVars map[string]string
	var pathsAliases map[string]bool
	if b != nil {
		constVars = b.constStrVars
		pathsAliases = b.pathsAliases
	}
	if key := isolationEnvCallKey(expr, constVars, pathsAliases); key != "" {
		return key
	}
	if call, ok := expr.(*ast.CallExpr); ok && len(call.Args) == 1 {
		if sel, ok := call.Fun.(*ast.SelectorExpr); ok {
			if pkg, ok := sel.X.(*ast.Ident); ok && pkg.Name == "strings" && sel.Sel.Name == "TrimSpace" {
				if inner := exprEnvVarKey(call.Args[0], b); inner == "WHALEISLE_USER_DATA" {
					return inner
				}
				return ""
			}
		}
	}
	if id, ok := expr.(*ast.Ident); ok && b != nil {
		return b.envVars[id.Name]
	}
	return ""
}

func condAbortProvesIsolation(cond ast.Expr, b *accBindings) accIsoBits {
	for {
		p, ok := cond.(*ast.ParenExpr)
		if !ok {
			break
		}
		cond = p.X
	}
	var constVars map[string]string
	var pathsAliases map[string]bool
	if b != nil {
		constVars = b.constStrVars
		pathsAliases = b.pathsAliases
	}
	switch node := cond.(type) {
	case *ast.UnaryExpr:
		if node.Op == token.NOT {
			return condPositiveProvesIsolation(node.X, b)
		}
	case *ast.BinaryExpr:
		switch node.Op {
		case token.LOR:
			return condAbortProvesIsolation(node.X, b) | condAbortProvesIsolation(node.Y, b)
		case token.LAND:
			return condAbortProvesIsolation(node.X, b) & condAbortProvesIsolation(node.Y, b)
		case token.NEQ:
			if exprEnvVarKey(node.X, b) == "WHALEISLE_ISOLATED" {
				v, ok := evalKnownConstStr(node.Y, constVars, pathsAliases)
				if ok && v == "1" {
					return isoFlagBit
				}
			}
			if exprEnvVarKey(node.Y, b) == "WHALEISLE_ISOLATED" {
				v, ok := evalKnownConstStr(node.X, constVars, pathsAliases)
				if ok && v == "1" {
					return isoFlagBit
				}
			}
		}
	}
	return isoNone
}

func condPositiveProvesIsolation(cond ast.Expr, b *accBindings) accIsoBits {
	for {
		p, ok := cond.(*ast.ParenExpr)
		if !ok {
			break
		}
		cond = p.X
	}
	var constVars map[string]string
	var pathsAliases map[string]bool
	if b != nil {
		constVars = b.constStrVars
		pathsAliases = b.pathsAliases
	}
	switch node := cond.(type) {
	case *ast.UnaryExpr:
		if node.Op == token.NOT {
			return condAbortProvesIsolation(node.X, b)
		}
	case *ast.CallExpr:
		if id, ok := node.Fun.(*ast.Ident); ok && (id.Name == "isolatedDesktopRun" || id.Name == "isolatedDesktopHidden") {
			return isoFlagBit
		}
		if sel, ok := node.Fun.(*ast.SelectorExpr); ok {
			if pkg, ok := sel.X.(*ast.Ident); ok && pkg.Name == "filepath" && sel.Sel.Name == "IsAbs" && len(node.Args) == 1 {
				if exprEnvVarKey(node.Args[0], b) == "WHALEISLE_USER_DATA" {
					return isoDataBit
				}
			}
		}
	case *ast.BinaryExpr:
		switch node.Op {
		case token.LAND:
			return condPositiveProvesIsolation(node.X, b) | condPositiveProvesIsolation(node.Y, b)
		case token.LOR:
			return condPositiveProvesIsolation(node.X, b) & condPositiveProvesIsolation(node.Y, b)
		case token.EQL:
			if exprEnvVarKey(node.X, b) == "WHALEISLE_ISOLATED" {
				v, ok := evalKnownConstStr(node.Y, constVars, pathsAliases)
				if ok && v == "1" {
					return isoFlagBit
				}
			}
			if exprEnvVarKey(node.Y, b) == "WHALEISLE_ISOLATED" {
				v, ok := evalKnownConstStr(node.X, constVars, pathsAliases)
				if ok && v == "1" {
					return isoFlagBit
				}
			}
		}
	}
	return isoNone
}

func isConstBoolIdent(expr ast.Expr, want string) bool {
	for {
		paren, ok := expr.(*ast.ParenExpr)
		if !ok {
			break
		}
		expr = paren.X
	}
	id, ok := expr.(*ast.Ident)
	return ok && id.Name == want
}

type abortKind int

const (
	abortNone abortKind = iota
	abortReturn
	abortCaller
)

func combineAbortKinds(kinds []abortKind) abortKind {
	if len(kinds) == 0 {
		return abortNone
	}
	out := abortCaller
	for _, k := range kinds {
		if k == abortNone {
			return abortNone
		}
		if k == abortReturn {
			out = abortReturn
		}
	}
	return out
}

func stmtsAbortKind(stmts []ast.Stmt) abortKind {
	for _, s := range stmts {
		if k := stmtAbortKind(s); k != abortNone {
			return k
		}
	}
	return abortNone
}

func stmtAbortKind(s ast.Stmt) abortKind {
	if s == nil {
		return abortNone
	}
	switch stmt := s.(type) {
	case *ast.ReturnStmt:
		return abortReturn
	case *ast.LabeledStmt:
		return stmtAbortKind(stmt.Stmt)
	case *ast.BlockStmt:
		return stmtsAbortKind(stmt.List)
	case *ast.ExprStmt:
		call, ok := stmt.X.(*ast.CallExpr)
		if !ok {
			return abortNone
		}
		switch fn := call.Fun.(type) {
		case *ast.Ident:
			if fn.Name == "panic" {
				return abortCaller
			}
		case *ast.SelectorExpr:
			switch fn.Sel.Name {
			case "Fatal", "Fatalf", "FailNow", "Skip", "Skipf", "SkipNow", "Exit":
				return abortCaller
			}
		}
	case *ast.IfStmt:
		if isConstBoolIdent(stmt.Cond, "true") {
			return stmtsAbortKind(stmt.Body.List)
		}
		if isConstBoolIdent(stmt.Cond, "false") {
			return stmtAbortKind(stmt.Else)
		}
		if stmt.Else == nil {
			return abortNone
		}
		return combineAbortKinds([]abortKind{stmtsAbortKind(stmt.Body.List), stmtAbortKind(stmt.Else)})
	case *ast.SwitchStmt:
		return switchClausesAbortKind(stmt.Body)
	case *ast.TypeSwitchStmt:
		return switchClausesAbortKind(stmt.Body)
	}
	return abortNone
}

func switchClausesAbortKind(body *ast.BlockStmt) abortKind {
	if body == nil {
		return abortNone
	}
	hasDefault := false
	var kinds []abortKind
	for _, clauseStmt := range body.List {
		cc, ok := clauseStmt.(*ast.CaseClause)
		if !ok {
			continue
		}
		if len(cc.List) == 0 {
			hasDefault = true
		}
		kinds = append(kinds, stmtsAbortKind(cc.Body))
	}
	if !hasDefault {
		return abortNone
	}
	return combineAbortKinds(kinds)
}

func stmtAlwaysAborts(s ast.Stmt) bool {
	return stmtAbortKind(s) != abortNone
}

func bodyAbortsExecution(body *ast.BlockStmt) bool {
	return body != nil && stmtsAbortKind(body.List) != abortNone
}

func isUpstreamSnippet(s string) bool {
	return strings.Contains(s, "Deepseek-Harness-Desktop") || strings.Contains(s, "reference/electron") || strings.Contains(s, `reference\electron`)
}

const maxStringValuesPerVar = 32

type varObj struct {
	id int
}

type lexEnv struct {
	parent *lexEnv
	decls  map[string]*varObj
}

func newLexEnv(parent *lexEnv) *lexEnv {
	return &lexEnv{parent: parent, decls: map[string]*varObj{}}
}

func (e *lexEnv) lookup(name string) *varObj {
	for cur := e; cur != nil; cur = cur.parent {
		if obj, ok := cur.decls[name]; ok {
			return obj
		}
	}
	return nil
}

func (e *lexEnv) declare(name string, nextID *int) *varObj {
	if name == "" || name == "_" {
		return nil
	}
	if existing, ok := e.decls[name]; ok {
		return existing
	}
	*nextID++
	obj := &varObj{id: *nextID}
	e.decls[name] = obj
	return obj
}

type upstreamFileInput struct {
	file        *ast.File
	joinAliases map[string]bool
}

type bindingEdge struct {
	target      *varObj
	expr        ast.Expr
	addAssign   bool
	joinAliases map[string]bool
}

type objState struct {
	values    map[*varObj]map[string]bool
	fragments map[*varObj]map[string]bool
	tainted   map[*varObj]bool
}

func newObjState() *objState {
	return &objState{
		values:    map[*varObj]map[string]bool{},
		fragments: map[*varObj]map[string]bool{},
		tainted:   map[*varObj]bool{},
	}
}

func isUpstreamFragment(s string) bool {
	low := strings.ToLower(strings.TrimSpace(s))
	if len(low) < 2 {
		return false
	}
	return strings.Contains("deepseek-harness-desktop", low) ||
		strings.Contains("reference/electron", low) ||
		strings.Contains(`reference\electron`, low) ||
		strings.Contains(low, "reference") ||
		strings.Contains(low, "electron") ||
		strings.Contains(low, "deepseek") ||
		strings.Contains(low, "harness")
}

func evalStringExprs(expr ast.Expr, identObj map[*ast.Ident]*varObj, state *objState, joinAliases map[string]bool) []string {
	var out []string
	seen := map[string]bool{}
	normalCount := 0
	fragCount := 0
	add := func(s string) {
		if seen[s] {
			return
		}
		if isUpstreamSnippet(s) || isUpstreamFragment(s) {
			if fragCount < 64 {
				seen[s] = true
				out = append(out, s)
				fragCount++
			}
			return
		}
		if normalCount < maxStringValuesPerVar {
			seen[s] = true
			out = append(out, s)
			normalCount++
		}
	}
	switch node := expr.(type) {
	case *ast.BasicLit:
		if node.Kind == token.STRING {
			if val, err := strconv.Unquote(node.Value); err == nil {
				add(val)
			}
		}
	case *ast.ParenExpr:
		return evalStringExprs(node.X, identObj, state, joinAliases)
	case *ast.Ident:
		if obj := identObj[node]; obj != nil {
			for s := range state.fragments[obj] {
				add(s)
			}
			for s := range state.values[obj] {
				add(s)
			}
		}
	case *ast.BinaryExpr:
		if node.Op == token.ADD {
			ls := evalStringExprs(node.X, identObj, state, joinAliases)
			rs := evalStringExprs(node.Y, identObj, state, joinAliases)
			for _, l := range ls {
				for _, r := range rs {
					add(l + r)
				}
				if isUpstreamSnippet(l) {
					add(l)
				}
			}
			for _, r := range rs {
				if isUpstreamSnippet(r) {
					add(r)
				}
			}
		}
	case *ast.CallExpr:
		if sel, ok := node.Fun.(*ast.SelectorExpr); ok {
			if pkg, ok := sel.X.(*ast.Ident); ok && joinAliases[pkg.Name] && sel.Sel.Name == "Join" {
				combos := []string{""}
				for _, a := range node.Args {
					parts := evalStringExprs(a, identObj, state, joinAliases)
					if len(parts) == 0 {
						parts = []string{""}
					}
					next := make([]string, 0, len(combos)*len(parts))
					for _, prefix := range combos {
						for _, part := range parts {
							if part == "" && prefix == "" {
								continue
							}
							joined := part
							if prefix != "" && part != "" {
								joined = prefix + "/" + part
							} else if prefix != "" {
								joined = prefix
							}
							next = append(next, joined)
							if len(next) >= maxStringValuesPerVar {
								break
							}
						}
						if len(next) >= maxStringValuesPerVar {
							break
						}
					}
					if len(next) > 0 {
						combos = next
					}
				}
				for _, c := range combos {
					if c != "" {
						add(c)
					}
				}
			}
		}
	}
	return out
}

func exprTouchesUpstream(expr ast.Expr, identObj map[*ast.Ident]*varObj, state *objState, joinAliases map[string]bool) bool {
	for _, s := range evalStringExprs(expr, identObj, state, joinAliases) {
		if isUpstreamSnippet(s) {
			return true
		}
	}
	var hit bool
	ast.Inspect(expr, func(n ast.Node) bool {
		if hit {
			return false
		}
		switch sub := n.(type) {
		case *ast.Ident:
			if obj := identObj[sub]; obj != nil && state.tainted[obj] {
				hit = true
				return false
			}
		case ast.Expr:
			for _, s := range evalStringExprs(sub, identObj, state, joinAliases) {
				if isUpstreamSnippet(s) {
					hit = true
					return false
				}
			}
		}
		return true
	})
	return hit
}

func recordObjBinding(state *objState, edge bindingEdge, identObj map[*ast.Ident]*varObj) bool {
	changed := false
	if !state.tainted[edge.target] && exprTouchesUpstream(edge.expr, identObj, state, edge.joinAliases) {
		state.tainted[edge.target] = true
		changed = true
	}
	rhsVals := evalStringExprs(edge.expr, identObj, state, edge.joinAliases)
	allVals := append([]string(nil), rhsVals...)
	if edge.addAssign {
		for cur := range state.values[edge.target] {
			for _, rhs := range rhsVals {
				allVals = append(allVals, cur+rhs)
			}
		}
		for cur := range state.fragments[edge.target] {
			for _, rhs := range rhsVals {
				allVals = append(allVals, cur+rhs)
			}
		}
	}
	for _, val := range allVals {
		if isUpstreamSnippet(val) && !state.tainted[edge.target] {
			state.tainted[edge.target] = true
			changed = true
			break
		}
	}
	fragSet := state.fragments[edge.target]
	for _, val := range allVals {
		if isUpstreamFragment(val) {
			if fragSet == nil {
				fragSet = map[string]bool{}
				state.fragments[edge.target] = fragSet
			}
			if len(fragSet) < 64 && !fragSet[val] {
				fragSet[val] = true
				changed = true
			}
		}
	}
	set := state.values[edge.target]
	if set == nil {
		set = map[string]bool{}
		state.values[edge.target] = set
	}
	if len(set) < maxStringValuesPerVar {
		for _, val := range allVals {
			if !set[val] {
				set[val] = true
				changed = true
				if len(set) >= maxStringValuesPerVar {
					break
				}
			}
		}
	}
	return changed
}

func analyzePkgStringBindings(files []*upstreamFileInput) (map[*ast.Ident]*varObj, *objState) {
	identObj := map[*ast.Ident]*varObj{}
	pkgEnv := newLexEnv(nil)
	nextID := 0

	// Pass 1: declare all package-level consts/vars across every file in the package.
	for _, pf := range files {
		for _, decl := range pf.file.Decls {
			gd, ok := decl.(*ast.GenDecl)
			if !ok {
				continue
			}
			for _, spec := range gd.Specs {
				vs, ok := spec.(*ast.ValueSpec)
				if !ok {
					continue
				}
				for _, name := range vs.Names {
					if obj := pkgEnv.declare(name.Name, &nextID); obj != nil {
						identObj[name] = obj
					}
				}
			}
		}
	}

	var edges []bindingEdge
	var resolveExpr func(expr ast.Expr, env *lexEnv, joinAliases map[string]bool)
	var resolveStmt func(s ast.Stmt, env *lexEnv, joinAliases map[string]bool)

	resolveFieldList := func(fl *ast.FieldList, env *lexEnv) {
		if fl == nil {
			return
		}
		for _, field := range fl.List {
			for _, name := range field.Names {
				if obj := env.declare(name.Name, &nextID); obj != nil {
					identObj[name] = obj
				}
			}
		}
	}

	resolveExpr = func(expr ast.Expr, env *lexEnv, joinAliases map[string]bool) {
		if expr == nil {
			return
		}
		switch node := expr.(type) {
		case *ast.Ident:
			if obj := env.lookup(node.Name); obj != nil {
				identObj[node] = obj
			}
		case *ast.SelectorExpr:
			resolveExpr(node.X, env, joinAliases)
		case *ast.FuncLit:
			fnEnv := newLexEnv(env)
			if node.Type != nil {
				resolveFieldList(node.Type.Params, fnEnv)
				resolveFieldList(node.Type.Results, fnEnv)
			}
			if node.Body != nil {
				for _, s := range node.Body.List {
					resolveStmt(s, fnEnv, joinAliases)
				}
			}
		default:
			ast.Inspect(expr, func(n ast.Node) bool {
				if n == expr {
					return true
				}
				switch sub := n.(type) {
				case *ast.Ident:
					if obj := env.lookup(sub.Name); obj != nil {
						identObj[sub] = obj
					}
					return false
				case *ast.SelectorExpr:
					resolveExpr(sub.X, env, joinAliases)
					return false
				case *ast.FuncLit:
					resolveExpr(sub, env, joinAliases)
					return false
				}
				return true
			})
		}
	}

	resolveStmts := func(stmts []ast.Stmt, env *lexEnv, joinAliases map[string]bool) {
		for _, s := range stmts {
			resolveStmt(s, env, joinAliases)
		}
	}

	resolveStmt = func(s ast.Stmt, env *lexEnv, joinAliases map[string]bool) {
		if s == nil {
			return
		}
		switch stmt := s.(type) {
		case *ast.LabeledStmt:
			resolveStmt(stmt.Stmt, env, joinAliases)
		case *ast.BlockStmt:
			resolveStmts(stmt.List, newLexEnv(env), joinAliases)
		case *ast.DeclStmt:
			if gd, ok := stmt.Decl.(*ast.GenDecl); ok {
				for _, spec := range gd.Specs {
					vs, ok := spec.(*ast.ValueSpec)
					if !ok {
						continue
					}
					for _, val := range vs.Values {
						resolveExpr(val, env, joinAliases)
					}
					for i, name := range vs.Names {
						if obj := env.declare(name.Name, &nextID); obj != nil {
							identObj[name] = obj
							if i < len(vs.Values) {
								edges = append(edges, bindingEdge{target: obj, expr: vs.Values[i], joinAliases: joinAliases})
							}
						}
					}
				}
			}
		case *ast.AssignStmt:
			for _, rhs := range stmt.Rhs {
				resolveExpr(rhs, env, joinAliases)
			}
			if stmt.Tok == token.DEFINE {
				for i, lhs := range stmt.Lhs {
					if id, ok := lhs.(*ast.Ident); ok && id.Name != "_" {
						obj := env.declare(id.Name, &nextID)
						identObj[id] = obj
						if obj != nil && i < len(stmt.Rhs) {
							edges = append(edges, bindingEdge{target: obj, expr: stmt.Rhs[i], joinAliases: joinAliases})
						}
					} else if expr, ok := lhs.(ast.Expr); ok {
						resolveExpr(expr, env, joinAliases)
					}
				}
				return
			}
			for i, lhs := range stmt.Lhs {
				if id, ok := lhs.(*ast.Ident); ok {
					if obj := env.lookup(id.Name); obj != nil {
						identObj[id] = obj
						if i < len(stmt.Rhs) {
							edges = append(edges, bindingEdge{
								target:      obj,
								expr:        stmt.Rhs[i],
								addAssign:   stmt.Tok == token.ADD_ASSIGN,
								joinAliases: joinAliases,
							})
						}
					}
				} else if expr, ok := lhs.(ast.Expr); ok {
					resolveExpr(expr, env, joinAliases)
				}
			}
		case *ast.ExprStmt:
			resolveExpr(stmt.X, env, joinAliases)
		case *ast.DeferStmt:
			resolveExpr(stmt.Call, env, joinAliases)
		case *ast.GoStmt:
			resolveExpr(stmt.Call, env, joinAliases)
		case *ast.ReturnStmt:
			for _, res := range stmt.Results {
				resolveExpr(res, env, joinAliases)
			}
		case *ast.SendStmt:
			resolveExpr(stmt.Chan, env, joinAliases)
			resolveExpr(stmt.Value, env, joinAliases)
		case *ast.IncDecStmt:
			resolveExpr(stmt.X, env, joinAliases)
		case *ast.IfStmt:
			ifEnv := newLexEnv(env)
			resolveStmt(stmt.Init, ifEnv, joinAliases)
			resolveExpr(stmt.Cond, ifEnv, joinAliases)
			resolveStmts(stmt.Body.List, newLexEnv(ifEnv), joinAliases)
			if stmt.Else != nil {
				resolveStmt(stmt.Else, ifEnv, joinAliases)
			}
		case *ast.ForStmt:
			forEnv := newLexEnv(env)
			resolveStmt(stmt.Init, forEnv, joinAliases)
			resolveExpr(stmt.Cond, forEnv, joinAliases)
			resolveStmt(stmt.Post, forEnv, joinAliases)
			if stmt.Body != nil {
				resolveStmts(stmt.Body.List, newLexEnv(forEnv), joinAliases)
			}
		case *ast.RangeStmt:
			resolveExpr(stmt.X, env, joinAliases)
			rEnv := newLexEnv(env)
			if stmt.Tok == token.DEFINE {
				if id, ok := stmt.Key.(*ast.Ident); ok && id.Name != "_" {
					identObj[id] = rEnv.declare(id.Name, &nextID)
				}
				if id, ok := stmt.Value.(*ast.Ident); ok && id.Name != "_" {
					identObj[id] = rEnv.declare(id.Name, &nextID)
				}
			} else {
				resolveExpr(stmt.Key, rEnv, joinAliases)
				resolveExpr(stmt.Value, rEnv, joinAliases)
			}
			if stmt.Body != nil {
				resolveStmts(stmt.Body.List, newLexEnv(rEnv), joinAliases)
			}
		case *ast.SwitchStmt:
			swEnv := newLexEnv(env)
			resolveStmt(stmt.Init, swEnv, joinAliases)
			resolveExpr(stmt.Tag, swEnv, joinAliases)
			if stmt.Body != nil {
				for _, clauseStmt := range stmt.Body.List {
					if cc, ok := clauseStmt.(*ast.CaseClause); ok {
						for _, item := range cc.List {
							resolveExpr(item, swEnv, joinAliases)
						}
						resolveStmts(cc.Body, newLexEnv(swEnv), joinAliases)
					}
				}
			}
		case *ast.TypeSwitchStmt:
			tsEnv := newLexEnv(env)
			resolveStmt(stmt.Init, tsEnv, joinAliases)
			if asg, ok := stmt.Assign.(*ast.AssignStmt); ok {
				for _, rhs := range asg.Rhs {
					resolveExpr(rhs, tsEnv, joinAliases)
				}
				if stmt.Body != nil {
					for _, clauseStmt := range stmt.Body.List {
						if cc, ok := clauseStmt.(*ast.CaseClause); ok {
							cEnv := newLexEnv(tsEnv)
							if asg.Tok == token.DEFINE {
								for _, lhs := range asg.Lhs {
									if id, ok := lhs.(*ast.Ident); ok && id.Name != "_" {
										identObj[id] = cEnv.declare(id.Name, &nextID)
									}
								}
							}
							resolveStmts(cc.Body, cEnv, joinAliases)
						}
					}
				}
			} else {
				resolveStmt(stmt.Assign, tsEnv, joinAliases)
				if stmt.Body != nil {
					for _, clauseStmt := range stmt.Body.List {
						if cc, ok := clauseStmt.(*ast.CaseClause); ok {
							resolveStmts(cc.Body, newLexEnv(tsEnv), joinAliases)
						}
					}
				}
			}
		case *ast.SelectStmt:
			if stmt.Body != nil {
				for _, clauseStmt := range stmt.Body.List {
					if cc, ok := clauseStmt.(*ast.CommClause); ok {
						cEnv := newLexEnv(env)
						resolveStmt(cc.Comm, cEnv, joinAliases)
						resolveStmts(cc.Body, cEnv, joinAliases)
					}
				}
			}
		}
	}

	// Pass 2: resolve package initializers and function bodies in exact Go lexical scope.
	for _, pf := range files {
		for _, decl := range pf.file.Decls {
			switch node := decl.(type) {
			case *ast.GenDecl:
				for _, spec := range node.Specs {
					vs, ok := spec.(*ast.ValueSpec)
					if !ok {
						continue
					}
					for i, val := range vs.Values {
						resolveExpr(val, pkgEnv, pf.joinAliases)
						if i < len(vs.Names) {
							if obj := identObj[vs.Names[i]]; obj != nil {
								edges = append(edges, bindingEdge{target: obj, expr: val, joinAliases: pf.joinAliases})
							}
						}
					}
				}
			case *ast.FuncDecl:
				if node.Body == nil {
					continue
				}
				fnEnv := newLexEnv(pkgEnv)
				resolveFieldList(node.Recv, fnEnv)
				if node.Type != nil {
					resolveFieldList(node.Type.Params, fnEnv)
					resolveFieldList(node.Type.Results, fnEnv)
				}
				resolveStmts(node.Body.List, fnEnv, pf.joinAliases)
			}
		}
	}

	// Pass 3: unified monotonic fixpoint over package and local bindings.
	state := newObjState()
	for changed := true; changed; {
		changed = false
		for _, edge := range edges {
			if edge.target == nil {
				continue
			}
			if recordObjBinding(state, edge, identObj) {
				changed = true
			}
		}
	}
	return identObj, state
}

// CheckChatVisualReplyNoAutoSpawn enforces AGENTS.md rule 3 on daily chat and
// main conversation wiring: published HTML must never auto-spawn WebView2
// preview helpers during render without an explicit click callback.
func CheckChatVisualReplyNoAutoSpawn(repoRoot string) ([]string, error) {
	retiredIdents := map[string]bool{
		"OnInlineVisualReply":          true,
		"inlineVisualReplyView":        true,
		"inlinePublishedHTMLHandler":   true,
		"loadInlinePublishedHTML":      true,
		"retireStaleInlineVisualPages": true,
	}
	targetDirs := []string{
		"internal/ui/chat",
		"internal/ui/frame",
		"cmd/whaleisle",
	}

	var hits []string
	fset := token.NewFileSet()
	for _, relDir := range targetDirs {
		absDir := filepath.Join(repoRoot, filepath.FromSlash(relDir))
		if _, err := os.Stat(absDir); os.IsNotExist(err) {
			continue
		}
		walkErr := filepath.WalkDir(absDir, func(p string, d os.DirEntry, err error) error {
			if err != nil {
				return err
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
			f, parseErr := parser.ParseFile(fset, p, nil, 0)
			if parseErr != nil {
				return parseErr
			}
			relFile, _ := filepath.Rel(repoRoot, p)
			relFile = filepath.ToSlash(relFile)

			previewAliases := map[string]bool{}
			for _, spec := range f.Imports {
				imp, unqErr := strconv.Unquote(spec.Path.Value)
				if unqErr != nil || imp != "whaleisle/internal/desktop/previewprocess" {
					continue
				}
				alias := "previewprocess"
				if spec.Name != nil {
					alias = spec.Name.Name
				}
				previewAliases[alias] = true
			}

			var stack []ast.Node
			ast.Inspect(f, func(n ast.Node) bool {
				if n == nil {
					if len(stack) > 0 {
						stack = stack[:len(stack)-1]
					}
					return false
				}
				stack = append(stack, n)

				switch node := n.(type) {
				case *ast.Ident:
					if retiredIdents[node.Name] {
						pos := fset.Position(node.Pos())
						hits = append(hits, fmt.Sprintf("%s:%d: retired auto-inline visual reply symbol %q must not return", relFile, pos.Line, node.Name))
					}
				case *ast.CallExpr:
					sel, ok := node.Fun.(*ast.SelectorExpr)
					if !ok {
						return true
					}
					// Check 1: previewprocess.OpenExperimental calls.
					if pkg, ok := sel.X.(*ast.Ident); ok && previewAliases[pkg.Name] && sel.Sel.Name == "OpenExperimental" {
						pos := fset.Position(node.Pos())
						if relDir == "internal/ui/chat" || relDir == "internal/ui/frame" {
							hits = append(hits, fmt.Sprintf("%s:%d: daily chat/frame UI must not call previewprocess.OpenExperimental directly", relFile, pos.Line))
						} else if !insideExplicitPreviewOpener(stack) {
							hits = append(hits, fmt.Sprintf("%s:%d: previewprocess.OpenExperimental must only run inside an explicit click-triggered single-session opener", relFile, pos.Line))
						}
					}
					// Check 2: OnInteractVisualReply invocations in chat UI must be guarded by .Clicked().
					if relDir == "internal/ui/chat" && sel.Sel.Name == "OnInteractVisualReply" {
						if !insideClickedIfBranch(stack) {
							pos := fset.Position(node.Pos())
							hits = append(hits, fmt.Sprintf("%s:%d: OnInteractVisualReply must only be invoked inside an explicit .Clicked() guard", relFile, pos.Line))
						}
					}
				}
				return true
			})
			return nil
		})
		if walkErr != nil {
			return nil, walkErr
		}
	}
	sort.Strings(hits)
	return hits, nil
}

func insideClickedIfBranch(stack []ast.Node) bool {
	for i := len(stack) - 2; i >= 0; i-- {
		ifStmt, ok := stack[i].(*ast.IfStmt)
		if !ok {
			continue
		}
		// Ensure the call is in the IfStmt body (not Else or Cond).
		inBody := false
		for j := i + 1; j < len(stack); j++ {
			if stack[j] == ifStmt.Body {
				inBody = true
				break
			}
		}
		if !inBody {
			continue
		}
		if exprContainsClickedCall(ifStmt.Cond) {
			return true
		}
	}
	return false
}

func exprContainsClickedCall(expr ast.Expr) bool {
	found := false
	ast.Inspect(expr, func(n ast.Node) bool {
		if found || n == nil {
			return false
		}
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		if sel, ok := call.Fun.(*ast.SelectorExpr); ok && sel.Sel.Name == "Clicked" {
			found = true
			return false
		}
		return true
	})
	return found
}

func insideExplicitPreviewOpener(stack []ast.Node) bool {
	// Accept previewprocess.OpenExperimental inside a FuncLit passed to
	// OpenInteractiveVisualReply (daily chat explicit click handler) or assigned
	// to NewVisualSurface (explicit project visual surface factory).
	for i := len(stack) - 2; i >= 0; i-- {
		switch parent := stack[i].(type) {
		case *ast.CallExpr:
			if sel, ok := parent.Fun.(*ast.SelectorExpr); ok && sel.Sel.Name == "OpenInteractiveVisualReply" {
				return true
			}
		case *ast.KeyValueExpr:
			if key, ok := parent.Key.(*ast.Ident); ok && key.Name == "NewVisualSurface" {
				return true
			}
		}
	}
	return false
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
