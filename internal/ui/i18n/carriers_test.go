package i18n

import (
	"bytes"
	"fmt"
	"go/ast"
	"go/build"
	"go/build/constraint"
	"go/parser"
	"go/token"
	"go/types"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// carrierScan names a package and the fields, labels and text calls this shell
// paints. A line that matches both a carrier and a raw failure source shows a
// person the transport's own words, which is what internal/errcopy exists to
// prevent.
//
// The 5b surfaces are small and varied: several of them have no shared carrier
// to hang a local guard on, and ten copies of the same walk would be ten places
// to forget. One scan over all of them is the cheaper promise, and it fails for
// any of them that regrows a raw writer.
var carrierScan = []struct {
	dir     string
	carrier *regexp.Regexp
}{
	{"../remote", regexp.MustCompile(`\.Error = |ForwardError|CopyError|CreateError`)},
	{"../terminal", regexp.MustCompile(`renderError|selectionNotice|\.notice = |message = |ui\.Text\(c, shell\.`)},
	{"../diffsurface", regexp.MustCompile(`\.Status|ScanError|CompareError|GenerationError|RepositoryStatusError|errMsg|BranchStatus|SetDetails`)},
	{"../theme", regexp.MustCompile(`\.Status = `)},
	{"../frame", regexp.MustCompile(`NavigationError|closeError|JSONError|\.message = |fail\(`)},
	{"../projects", regexp.MustCompile(`NavigationError|Description:|Error:|Notice:|\.Error\s*=|\.Notice\s*=|MaterialBodies`)},
	{"../im", regexp.MustCompile(`copyError|\.err = `)},
	{"../schedule", regexp.MustCompile(`\.status = `)},
	{"../assistant", regexp.MustCompile(`return err\.Error|ReviewText`)},
	{"../widgets/markdown", regexp.MustCompile(`label = `)},
	// The import wizard paints a session row's reason itself, so the launcher
	// owes every row a sentence rather than a string from below.
	{"../launcher", regexp.MustCompile(`label|releaseText`)},
	// The importer is the row's model: it classifies a session it cannot copy
	// and hands over a category. Text put on an item here has no reader but
	// the screen, so it must not come from a failure.
	{"../../desktop/importer", regexp.MustCompile(`Label:|Group:|Reason:|Detail:|Message:`)},
	// boot holds the startup status line and failure pane from a failed start;
	// keep watching it here alongside the ./internal/ui/boot tests run in
	// main-quality.yml so a second raw-error classifier cannot creep back in.
	{"../boot", regexp.MustCompile(`StatusText = |Label\(`)},
	// The chat speaks a turn's failure and the sidebar speaks a Session's title,
	// and both take strings the Host wrote: the same walk keeps a new surface
	// from painting the transport's own text.
	{"../chat", regexp.MustCompile(`ui\.Span\{Text:|Label\(`)},
	{"../sidebar", regexp.MustCompile(`Label\(|Description\(`)},
	// The native Whale UI renderer paints program text and action failures:
	// failures go through errcopy (Alert, FieldError), never their own words.
	{"../openui", regexp.MustCompile(`paragraph\(|text\(|Label\(`)},
	// hoststate is the copy every surface reads while the local service is not
	// ready: the sentence itself is the product, so nothing below it may leak a
	// failure's own words into it.
	{"../../hoststate", regexp.MustCompile(`Line:|Note:|Placeholder:|Action:`)},
	// Audited UI packages whose painted status, alerts and labels must route
	// failures through internal/errcopy instead of painting raw error strings.
	{"../agents", regexp.MustCompile(`Label\(|Description\(`)},
	{"../captain", regexp.MustCompile(`WriteError|LoadError`)},
	{"../webview", regexp.MustCompile(`Label\(`)},
	{"../browserpreview", regexp.MustCompile(`ActionMessage\s*=|\.Error\s*=|Label\(`)},
	{"../market", regexp.MustCompile(`Label\(`)},
	{"../pluginmanager", regexp.MustCompile(`Label\(`)},
	{"../interaction", regexp.MustCompile(`Label\(`)},
	{"../custompanel", regexp.MustCompile(`Label\(`)},
	{"../settings", regexp.MustCompile(`kText\(c, |kHint\(c, |kBody\(c, |kError\(c, |settingsNotice\(|settingsAuthoredFailure\(`)},
	{"../chrome", regexp.MustCompile(`Label\(|Description\(|GenerateError|StatusText`)},
	{"../coss", regexp.MustCompile(`Label\(|Description\(|Error:`)},
	{"../dirpick", regexp.MustCompile(`Label\(|CreateError|Message:`)},
	{"../filelink", regexp.MustCompile(`Label\(`)},
	{"../pagekit", regexp.MustCompile(`Label\(`)},
	{"../planpreview", regexp.MustCompile(`Label\(|StatusMessage\(`)},
	{"../sessioncost", regexp.MustCompile(`Label\(|costText\(`)},
	{"../usage", regexp.MustCompile(`Label\(|usageText\(`)},
	{"../welcome", regexp.MustCompile(`Label\(|Hint|Note:|\.Note\b|welcomeNoticeCopy\(`)},
	{"../widgets", regexp.MustCompile(`Label\(|AckLive\(|StatusLine\(`)},
	{"../widgets/ansi", regexp.MustCompile(`Label\(`)},
	{"../widgets/diff", regexp.MustCompile(`Label\(`)},
	{"../workspacepicker", regexp.MustCompile(`Label\(|registrationFailureText|managementFailureText`)},
}

// localCarrierGuardFiles lists UI packages that enforce raw-error prohibition
// in their own dedicated test files rather than carrierScan.
var localCarrierGuardFiles = map[string]string{
	"../chat":     "copy_test.go",
	"../composer": "copy_test.go",
	"../files":    "carrier_guard_test.go",
}

// carrierScanExemptions lists non-painting packages under internal/ui that
// intentionally do not carry painted user error copy.
var carrierScanExemptions = map[string]string{
	"../design":                 "design tokens only; renders no UI",
	"../design/gen":             "CLI code generator for design tokens",
	"../designguard":            "design literal AST guard package",
	"../i18n":                   "translation catalog and carrier guard package itself",
	"../settings/failurepolicy": "AST guard helper for settings failures",
	"../toastpolicy":            "AST guard helper prohibiting floating toasts",
}

// rawFailure is every field or call that carries a failure's own words. A
// painted line may match it only when the words never reach the screen: .Error()
// is the transport's, and the two import-catalog fields are the shape this scan
// was added for, where a scanner's message became a checkbox's second half.
var rawFailure = regexp.MustCompile(`\.Error\(\)|UnsupportedReason|UnsupportedDetail|\bllm-[a-z0-9._-]+\s*:`)
var rawLLMDiagnostic = regexp.MustCompile(`\bllm-[a-z0-9._-]+\s*:`)

// verbatimDiagnostics marks the one carrier whose job is to show the failure
// word for word: the progress panel that offers "copy full error". A person
// asking for the log text gets the log text there, and nowhere else.
const verbatimDiagnostics = "verbatim-diagnostics"

func scanRawCarrierViolations(dir, file string, source []byte, carrier *regexp.Regexp) []string {
	var hits []string
	for index, line := range strings.Split(string(source), "\n") {
		if !rawFailure.MatchString(line) || !carrier.MatchString(line) {
			continue
		}
		if strings.Contains(line, verbatimDiagnostics) {
			continue
		}
		hits = append(hits, file+":"+strconvLine(index+1)+" paints a raw error: "+strings.TrimSpace(line))
	}
	return hits
}

var (
	paintedUIFuncs      = map[string][]int{"Text": {1}}
	paintedPagekitFuncs = map[string][]int{
		"Title": {1}, "SectionTitle": {1}, "Strong": {1}, "Body": {1},
		"Muted": {1}, "Caption": {1}, "Code": {1}, "Danger": {1},
		"Note": {2, 3}, "FaultSentence": {1, 2, 3},
	}
	paintedCossFuncs = map[string][]int{"Alert": {1, 2}, "FieldError": {1}}
)

func exprHasRawError(expr ast.Expr) bool {
	bad := false
	ast.Inspect(expr, func(sub ast.Node) bool {
		if bad {
			return false
		}
		switch node := sub.(type) {
		case *ast.FuncLit:
			return false
		case *ast.CallExpr:
			if len(node.Args) == 0 {
				if innerSel, ok := node.Fun.(*ast.SelectorExpr); ok && innerSel.Sel.Name == "Error" {
					bad = true
					return false
				}
			}
		case *ast.Ident:
			if node.Name == "UnsupportedReason" || node.Name == "UnsupportedDetail" {
				bad = true
				return false
			}
		case *ast.SelectorExpr:
			if node.Sel.Name == "UnsupportedReason" || node.Sel.Name == "UnsupportedDetail" {
				bad = true
				return false
			}
		case *ast.BasicLit:
			if node.Kind == token.STRING {
				if val, err := strconv.Unquote(node.Value); err == nil && rawLLMDiagnostic.MatchString(val) {
					bad = true
					return false
				}
			}
		}
		return true
	})
	return bad
}

func scanASTPaintedCarriers(file string, source []byte) ([]string, error) {
	return scanPackageASTPaintedCarriers(map[string][]byte{file: source})
}

const welcomePkgImportPath = "whaleisle/internal/ui/welcome"

type carrierTypeImporter struct {
	pkgs       map[string]*types.Package
	welcomePkg *types.Package
}

func newCarrierTypeImporter() *carrierTypeImporter {
	welcomePkg := types.NewPackage(welcomePkgImportPath, "welcome")
	noteField := types.NewField(token.NoPos, welcomePkg, "Note", types.Typ[types.String], false)
	noteErrField := types.NewField(token.NoPos, welcomePkg, "NoteError", types.Typ[types.Bool], false)
	modelStruct := types.NewStruct([]*types.Var{noteField, noteErrField}, nil)
	modelObj := types.NewTypeName(token.NoPos, welcomePkg, "Model", nil)
	_ = types.NewNamed(modelObj, modelStruct, nil)
	welcomePkg.Scope().Insert(modelObj)
	welcomePkg.MarkComplete()
	return &carrierTypeImporter{
		pkgs:       map[string]*types.Package{welcomePkgImportPath: welcomePkg},
		welcomePkg: welcomePkg,
	}
}

func (imp *carrierTypeImporter) Import(path string) (*types.Package, error) {
	if pkg, ok := imp.pkgs[path]; ok {
		return pkg, nil
	}
	name := filepath.Base(path)
	if name == "" || name == "." || name == "/" {
		name = "pkg"
	}
	pkg := types.NewPackage(path, name)
	registerPainted := func(specs map[string][]int) {
		anySlice := types.NewSlice(types.Universe.Lookup("any").Type())
		param := types.NewVar(token.NoPos, pkg, "args", anySlice)
		sig := types.NewSignatureType(nil, nil, nil, types.NewTuple(param), nil, true)
		for fnName := range specs {
			pkg.Scope().Insert(types.NewFunc(token.NoPos, pkg, fnName, sig))
		}
	}
	switch path {
	case "github.com/egoist/mygo/ui":
		registerPainted(paintedUIFuncs)
	case "whaleisle/internal/ui/pagekit":
		registerPainted(paintedPagekitFuncs)
	case "whaleisle/internal/ui/coss":
		registerPainted(paintedCossFuncs)
	}
	pkg.MarkComplete()
	imp.pkgs[path] = pkg
	return pkg, nil
}

type paintedTarget struct {
	pkgKind string
	name    string
	idxs    []int
}

func paintedTargetByPkgPath(pkgPath, fnName string) (paintedTarget, bool) {
	switch pkgPath {
	case "github.com/egoist/mygo/ui":
		if idxs := paintedUIFuncs[fnName]; len(idxs) > 0 {
			return paintedTarget{pkgKind: "ui", name: fnName, idxs: idxs}, true
		}
	case "whaleisle/internal/ui/pagekit":
		if idxs := paintedPagekitFuncs[fnName]; len(idxs) > 0 {
			return paintedTarget{pkgKind: "pagekit", name: fnName, idxs: idxs}, true
		}
	case "whaleisle/internal/ui/coss":
		if idxs := paintedCossFuncs[fnName]; len(idxs) > 0 {
			return paintedTarget{pkgKind: "coss", name: fnName, idxs: idxs}, true
		}
	}
	return paintedTarget{}, false
}

func unwrapParen(expr ast.Expr) ast.Expr {
	for {
		p, ok := expr.(*ast.ParenExpr)
		if !ok {
			return expr
		}
		expr = p.X
	}
}

func resolvePaintedCallee(expr ast.Expr, info *types.Info, localVars map[types.Object]paintedTarget, aliases map[string]string) (string, []int, paintedTarget, bool) {
	expr = unwrapParen(expr)
	switch node := expr.(type) {
	case *ast.SelectorExpr:
		if info != nil {
			if obj := info.Uses[node.Sel]; obj != nil {
				if fn, ok := obj.(*types.Func); ok && fn.Pkg() != nil {
					if pt, matched := paintedTargetByPkgPath(fn.Pkg().Path(), fn.Name()); matched {
						prefix := node.Sel.Name
						if id, ok := unwrapParen(node.X).(*ast.Ident); ok {
							prefix = id.Name + "." + node.Sel.Name
						}
						return prefix, pt.idxs, pt, true
					}
				}
				return "", nil, paintedTarget{}, false
			}
			if pkgIdent, ok := unwrapParen(node.X).(*ast.Ident); ok {
				if pkgObj := info.Uses[pkgIdent]; pkgObj != nil {
					pkgName, isPkg := pkgObj.(*types.PkgName)
					if !isPkg {
						return "", nil, paintedTarget{}, false
					}
					if pt, matched := paintedTargetByPkgPath(pkgName.Imported().Path(), node.Sel.Name); matched {
						return pkgIdent.Name + "." + node.Sel.Name, pt.idxs, pt, true
					}
					return "", nil, paintedTarget{}, false
				}
			}
		}
		pkgIdent, ok := unwrapParen(node.X).(*ast.Ident)
		if !ok {
			return "", nil, paintedTarget{}, false
		}
		kind := aliases[pkgIdent.Name]
		var copyIdxs []int
		switch kind {
		case "ui":
			copyIdxs = paintedUIFuncs[node.Sel.Name]
		case "pagekit":
			copyIdxs = paintedPagekitFuncs[node.Sel.Name]
		case "coss":
			copyIdxs = paintedCossFuncs[node.Sel.Name]
		}
		if len(copyIdxs) == 0 {
			return "", nil, paintedTarget{}, false
		}
		return pkgIdent.Name + "." + node.Sel.Name, copyIdxs, paintedTarget{pkgKind: kind, name: node.Sel.Name, idxs: copyIdxs}, true
	case *ast.Ident:
		if info == nil {
			return "", nil, paintedTarget{}, false
		}
		obj := info.Uses[node]
		if obj == nil {
			return "", nil, paintedTarget{}, false
		}
		if fn, ok := obj.(*types.Func); ok && fn.Pkg() != nil {
			if pt, matched := paintedTargetByPkgPath(fn.Pkg().Path(), fn.Name()); matched {
				return node.Name, pt.idxs, pt, true
			}
			return "", nil, paintedTarget{}, false
		}
		if pt, ok := localVars[obj]; ok {
			return node.Name + " (" + pt.pkgKind + "." + pt.name + ")", pt.idxs, pt, true
		}
	}
	return "", nil, paintedTarget{}, false
}

func collectLocalPaintedFuncVars(f *ast.File, info *types.Info, aliases map[string]string) map[types.Object]paintedTarget {
	localVars := map[types.Object]paintedTarget{}
	if info == nil {
		return localVars
	}
	record := func(lhs ast.Expr, rhs ast.Expr) {
		id, ok := unwrapParen(lhs).(*ast.Ident)
		if !ok || id.Name == "_" {
			return
		}
		obj := info.Defs[id]
		if obj == nil {
			obj = info.Uses[id]
		}
		if obj == nil {
			return
		}
		if _, _, pt, matched := resolvePaintedCallee(rhs, info, localVars, aliases); matched {
			localVars[obj] = pt
		}
	}
	for pass := 0; pass < 2; pass++ {
		ast.Inspect(f, func(n ast.Node) bool {
			switch stmt := n.(type) {
			case *ast.AssignStmt:
				for i, lhs := range stmt.Lhs {
					if i < len(stmt.Rhs) {
						record(lhs, stmt.Rhs[i])
					}
				}
			case *ast.ValueSpec:
				for i, nameIdent := range stmt.Names {
					if i < len(stmt.Values) {
						record(nameIdent, stmt.Values[i])
					}
				}
			}
			return true
		})
	}
	return localVars
}

func isWelcomeModelGoType(t types.Type, isWelcomePkg bool, checkPkgPath string) bool {
	for t != nil {
		t = types.Unalias(t)
		if ptr, ok := t.(*types.Pointer); ok {
			t = ptr.Elem()
			continue
		}
		break
	}
	named, ok := t.(*types.Named)
	if !ok {
		return false
	}
	obj := named.Obj()
	if obj == nil || obj.Name() != "Model" {
		return false
	}
	pkg := obj.Pkg()
	if pkg == nil {
		return false
	}
	if pkg.Path() == welcomePkgImportPath {
		return true
	}
	return isWelcomePkg && pkg.Path() == checkPkgPath
}

func selectorTargetsWelcomeModel(sel *ast.SelectorExpr, info *types.Info, isWelcomePkg bool, checkPkgPath string) bool {
	if sel == nil || info == nil {
		return false
	}
	if isWelcomeModelGoType(info.TypeOf(sel.X), isWelcomePkg, checkPkgPath) {
		return true
	}
	selection := info.Selections[sel]
	if selection == nil || selection.Kind() != types.FieldVal {
		return false
	}
	idx := selection.Index()
	if len(idx) < 2 {
		return false
	}
	cur := selection.Recv()
	for _, fieldIdx := range idx[:len(idx)-1] {
		for cur != nil {
			cur = types.Unalias(cur)
			if ptr, ok := cur.(*types.Pointer); ok {
				cur = ptr.Elem()
				continue
			}
			break
		}
		if cur == nil {
			return false
		}
		st, ok := cur.Underlying().(*types.Struct)
		if !ok || fieldIdx < 0 || fieldIdx >= st.NumFields() {
			return false
		}
		cur = st.Field(fieldIdx).Type()
		if isWelcomeModelGoType(cur, isWelcomePkg, checkPkgPath) {
			return true
		}
	}
	return false
}

var (
	carrierKnownGOOS = map[string]bool{
		"aix": true, "android": true, "darwin": true, "dragonfly": true,
		"freebsd": true, "hurd": true, "illumos": true, "ios": true,
		"js": true, "linux": true, "netbsd": true, "openbsd": true,
		"plan9": true, "solaris": true, "wasip1": true, "windows": true,
	}
	carrierKnownGOARCH = map[string]bool{
		"386": true, "amd64": true, "arm": true, "arm64": true,
		"loong64": true, "mips": true, "mips64": true, "mips64le": true,
		"mipsle": true, "ppc64": true, "ppc64le": true, "riscv64": true,
		"s390x": true, "wasm": true,
	}
)

func isStandardCarrierBuildTag(tag string) bool {
	if carrierKnownGOOS[tag] || carrierKnownGOARCH[tag] || tag == "unix" ||
		tag == "gc" || tag == "gccgo" || tag == "cgo" || tag == "ignore" {
		return true
	}
	if strings.HasPrefix(tag, "amd64.v") || strings.HasPrefix(tag, "arm64.v") ||
		strings.HasPrefix(tag, "go1.") || strings.HasPrefix(tag, "goexperiment.") {
		return true
	}
	for _, tt := range build.Default.ToolTags {
		if tag == tt {
			return true
		}
	}
	return false
}

func carrierToolTagsForArch(arch string) []string {
	seen := map[string]bool{}
	var tags []string
	for _, tt := range build.Default.ToolTags {
		if strings.HasPrefix(tt, "amd64.v") || strings.HasPrefix(tt, "arm64.v") ||
			strings.HasPrefix(tt, "386.") || strings.HasPrefix(tt, "ppc64.") || strings.HasPrefix(tt, "riscv64.") {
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
	return tags
}

type fileBuildHints struct {
	hasConstraint bool
	oses          []string
	arches        []string
	customTags    []string
	exprs         []constraint.Expr
}

func carrierFileHasOSArchSuffix(name string) bool {
	base := strings.TrimSuffix(filepath.Base(name), ".go")
	if strings.HasSuffix(base, "_test") {
		base = strings.TrimSuffix(base, "_test")
	}
	parts := strings.Split(base, "_")
	if len(parts) < 2 {
		return false
	}
	last := parts[len(parts)-1]
	prev := parts[len(parts)-2]
	if carrierKnownGOOS[last] || carrierKnownGOARCH[last] || last == "unix" {
		return true
	}
	return len(parts) >= 3 && (carrierKnownGOOS[prev] || prev == "unix") && carrierKnownGOARCH[last]
}

func extractFileBuildHints(name string, src []byte) fileBuildHints {
	var hints fileBuildHints
	hints.hasConstraint = carrierFileHasOSArchSuffix(name)
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, name, src, parser.PackageClauseOnly|parser.ParseComments)
	if err != nil || f == nil {
		return hints
	}
	var goBuildExprs []constraint.Expr
	var plusBuildExprs []constraint.Expr
	for _, cg := range f.Comments {
		for _, c := range cg.List {
			if f.Package.IsValid() && c.Pos() >= f.Package {
				break
			}
			if constraint.IsGoBuild(c.Text) {
				if expr, err := constraint.Parse(c.Text); err == nil {
					goBuildExprs = append(goBuildExprs, expr)
				}
			} else if constraint.IsPlusBuild(c.Text) {
				if expr, err := constraint.Parse(c.Text); err == nil {
					plusBuildExprs = append(plusBuildExprs, expr)
				}
			}
		}
	}
	exprs := goBuildExprs
	if len(exprs) == 0 {
		exprs = plusBuildExprs
	}
	if len(exprs) > 0 {
		hints.hasConstraint = true
		hints.exprs = exprs
	}
	seenOS := map[string]bool{}
	seenArch := map[string]bool{}
	seenCustom := map[string]bool{}
	var walk func(e constraint.Expr, negated bool)
	walk = func(e constraint.Expr, negated bool) {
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
			switch {
			case carrierKnownGOOS[node.Tag]:
				if !seenOS[node.Tag] {
					seenOS[node.Tag] = true
					hints.oses = append(hints.oses, node.Tag)
				}
			case carrierKnownGOARCH[node.Tag]:
				if !seenArch[node.Tag] {
					seenArch[node.Tag] = true
					hints.arches = append(hints.arches, node.Tag)
				}
			case !isStandardCarrierBuildTag(node.Tag):
				if !seenCustom[node.Tag] {
					seenCustom[node.Tag] = true
					hints.customTags = append(hints.customTags, node.Tag)
				}
			}
		}
	}
	for _, e := range exprs {
		walk(e, false)
	}
	return hints
}

func isUnresolvedCarrierType(t types.Type) bool {
	for t != nil {
		t = types.Unalias(t)
		if ptr, ok := t.(*types.Pointer); ok {
			t = ptr.Elem()
			continue
		}
		break
	}
	if t == nil {
		return true
	}
	if basic, ok := t.(*types.Basic); ok {
		return basic.Kind() == types.Invalid
	}
	return false
}

func isUnixCarrierGOOS(goos string) bool {
	switch goos {
	case "aix", "android", "darwin", "dragonfly", "freebsd", "hurd",
		"illumos", "ios", "linux", "netbsd", "openbsd", "solaris":
		return true
	}
	return false
}

func evalStdCarrierTag(tag, goos, goarch string, cgo bool, toolSet, releaseTagSet map[string]bool) (val, isStd bool) {
	if !isStandardCarrierBuildTag(tag) {
		return false, false
	}
	switch {
	case tag == goos || tag == goarch:
		return true, true
	case goos == "android" && tag == "linux":
		return true, true
	case goos == "ios" && tag == "darwin":
		return true, true
	case goos == "illumos" && tag == "solaris":
		return true, true
	case tag == "cgo":
		return cgo, true
	case tag == "unix":
		return isUnixCarrierGOOS(goos), true
	case tag == "gc":
		return true, true
	case strings.HasPrefix(tag, "go1."):
		return releaseTagSet[tag], true
	case toolSet[tag]:
		return true, true
	default:
		return false, true
	}
}

func partitionPackageByBuildConfig(files map[string][]byte) ([]map[string][]byte, error) {
	if len(files) <= 1 {
		return []map[string][]byte{files}, nil
	}
	var allNames []string
	byBase := make(map[string][]byte, len(files))
	fileHints := make(map[string]fileBuildHints, len(files))
	customTagSet := map[string]bool{}
	extraOSSet := map[string]bool{}
	extraArchSet := map[string]bool{}
	for name, src := range files {
		allNames = append(allNames, name)
		byBase[filepath.Base(name)] = src
	}
	sort.Strings(allNames)
	for _, name := range allNames {
		h := extractFileBuildHints(name, files[name])
		fileHints[name] = h
		for _, ct := range h.customTags {
			customTagSet[ct] = true
		}
		for _, osName := range h.oses {
			if osName != "windows" && osName != "darwin" && osName != "linux" {
				extraOSSet[osName] = true
			}
		}
		for _, archName := range h.arches {
			if archName != "amd64" && archName != "arm64" {
				extraArchSet[archName] = true
			}
		}
	}

	var customTags []string
	customTagSet["release"] = true
	for ct := range customTagSet {
		customTags = append(customTags, ct)
	}
	sort.Strings(customTags)

	var osArches [][2]string
	seenOA := map[[2]string]bool{}
	addOA := func(osName, archName string) {
		k := [2]string{osName, archName}
		if !seenOA[k] {
			seenOA[k] = true
			osArches = append(osArches, k)
		}
	}
	for _, oa := range [][2]string{
		{"windows", "amd64"},
		{"windows", "arm64"},
		{"darwin", "amd64"},
		{"darwin", "arm64"},
		{"linux", "amd64"},
		{"linux", "arm64"},
	} {
		addOA(oa[0], oa[1])
	}
	var extraOSes, extraArches []string
	for osName := range extraOSSet {
		extraOSes = append(extraOSes, osName)
	}
	sort.Strings(extraOSes)
	for _, osName := range extraOSes {
		addOA(osName, "amd64")
		addOA(osName, "arm64")
	}
	allOSes := map[string]bool{"windows": true, "darwin": true, "linux": true}
	for osName := range extraOSSet {
		allOSes[osName] = true
	}
	var allOSList []string
	for osName := range allOSes {
		allOSList = append(allOSList, osName)
	}
	sort.Strings(allOSList)
	for archName := range extraArchSet {
		extraArches = append(extraArches, archName)
	}
	sort.Strings(extraArches)
	for _, osName := range allOSList {
		for _, archName := range extraArches {
			addOA(osName, archName)
		}
	}

	const maxSubsets = 512
	type targetCfg struct {
		os   string
		arch string
		cgo  bool
		tags []string
	}
	var subsets []map[string][]byte
	seenKeys := map[string]bool{}
	covered := make(map[string]bool, len(allNames))
	tryConfig := func(cfg targetCfg) error {
		ctxt := build.Context{
			GOOS:        cfg.os,
			GOARCH:      cfg.arch,
			Compiler:    "gc",
			CgoEnabled:  cfg.cgo,
			ReleaseTags: build.Default.ReleaseTags,
			BuildTags:   cfg.tags,
			ToolTags:    carrierToolTagsForArch(cfg.arch),
			OpenFile: func(p string) (io.ReadCloser, error) {
				if src, ok := byBase[filepath.Base(p)]; ok {
					return io.NopCloser(bytes.NewReader(src)), nil
				}
				return nil, os.ErrNotExist
			},
		}
		var matched []string
		for _, name := range allNames {
			if ok, err := ctxt.MatchFile(".", filepath.Base(name)); err == nil && ok {
				matched = append(matched, name)
				covered[name] = true
			}
		}
		if len(matched) == 0 {
			return nil
		}
		key := strings.Join(matched, "\x00")
		if seenKeys[key] {
			return nil
		}
		if len(subsets) >= maxSubsets {
			return fmt.Errorf("partitionPackageByBuildConfig: exceeded maximum %d build file subsets", maxSubsets)
		}
		seenKeys[key] = true
		sub := make(map[string][]byte, len(matched))
		for _, name := range matched {
			sub[name] = files[name]
		}
		subsets = append(subsets, sub)
		return nil
	}

	if len(customTags) <= 8 {
		var tagProfiles [][]string
		masks := 1 << len(customTags)
		for mask := 0; mask < masks; mask++ {
			var tags []string
			for i, ct := range customTags {
				if (mask & (1 << i)) != 0 {
					tags = append(tags, ct)
				}
			}
			tagProfiles = append(tagProfiles, tags)
		}
		for _, oa := range osArches {
			for _, cgo := range []bool{false, true} {
				for _, tags := range tagProfiles {
					if err := tryConfig(targetCfg{os: oa[0], arch: oa[1], cgo: cgo, tags: tags}); err != nil {
						return nil, err
					}
				}
			}
		}
	} else {
		const (
			maxDNFTerms    = 256
			maxSearchSteps = 4096
		)
		releaseTagSet := make(map[string]bool, len(build.Default.ReleaseTags))
		for _, rt := range build.Default.ReleaseTags {
			releaseTagSet[rt] = true
		}
		type tagTerm struct {
			pos map[string]bool
			neg map[string]bool
		}
		cloneTerm := func(t tagTerm) tagTerm {
			out := tagTerm{
				pos: make(map[string]bool, len(t.pos)),
				neg: make(map[string]bool, len(t.neg)),
			}
			for k := range t.pos {
				out.pos[k] = true
			}
			for k := range t.neg {
				out.neg[k] = true
			}
			return out
		}
		mergeTerms := func(a, b tagTerm) (tagTerm, bool) {
			for k := range a.pos {
				if b.neg[k] {
					return tagTerm{}, false
				}
			}
			for k := range b.pos {
				if a.neg[k] {
					return tagTerm{}, false
				}
			}
			out := cloneTerm(a)
			for k := range b.pos {
				out.pos[k] = true
			}
			for k := range b.neg {
				out.neg[k] = true
			}
			return out, true
		}
		subsumes := func(a, b tagTerm) bool {
			if len(a.pos) > len(b.pos) || len(a.neg) > len(b.neg) {
				return false
			}
			for k := range a.pos {
				if !b.pos[k] {
					return false
				}
			}
			for k := range a.neg {
				if !b.neg[k] {
					return false
				}
			}
			return true
		}
		simplifyDNF := func(in []tagTerm) []tagTerm {
			var out []tagTerm
			for _, t := range in {
				coveredTerm := false
				for _, prev := range out {
					if subsumes(prev, t) {
						coveredTerm = true
						break
					}
				}
				if coveredTerm {
					continue
				}
				kept := out[:0]
				for _, prev := range out {
					if !subsumes(t, prev) {
						kept = append(kept, prev)
					}
				}
				out = append(kept, t)
			}
			return out
		}
		dnfOr := func(a, b []tagTerm) ([]tagTerm, error) {
			combined := make([]tagTerm, 0, len(a)+len(b))
			combined = append(combined, a...)
			combined = append(combined, b...)
			out := simplifyDNF(combined)
			if len(out) > maxDNFTerms {
				return nil, fmt.Errorf("partitionPackageByBuildConfig: build constraint disjunction exceeded %d DNF terms", maxDNFTerms)
			}
			return out, nil
		}
		dnfAnd := func(a, b []tagTerm) ([]tagTerm, error) {
			if len(a) == 0 || len(b) == 0 {
				return nil, nil
			}
			var combined []tagTerm
			for _, ta := range a {
				for _, tb := range b {
					if merged, ok := mergeTerms(ta, tb); ok {
						combined = append(combined, merged)
						if len(combined) > maxDNFTerms*4 {
							combined = simplifyDNF(combined)
							if len(combined) > maxDNFTerms {
								return nil, fmt.Errorf("partitionPackageByBuildConfig: build constraint conjunction exceeded %d DNF terms", maxDNFTerms)
							}
						}
					}
				}
			}
			out := simplifyDNF(combined)
			if len(out) > maxDNFTerms {
				return nil, fmt.Errorf("partitionPackageByBuildConfig: build constraint conjunction exceeded %d DNF terms", maxDNFTerms)
			}
			return out, nil
		}
		var exprToDNF func(e constraint.Expr, negated bool, stdEval func(string) (bool, bool)) ([]tagTerm, error)
		exprToDNF = func(e constraint.Expr, negated bool, stdEval func(string) (bool, bool)) ([]tagTerm, error) {
			switch node := e.(type) {
			case *constraint.TagExpr:
				if val, isStd := stdEval(node.Tag); isStd {
					if negated {
						val = !val
					}
					if val {
						return []tagTerm{{}}, nil
					}
					return nil, nil
				}
				t := tagTerm{pos: map[string]bool{}, neg: map[string]bool{}}
				if negated {
					t.neg[node.Tag] = true
				} else {
					t.pos[node.Tag] = true
				}
				return []tagTerm{t}, nil
			case *constraint.NotExpr:
				return exprToDNF(node.X, !negated, stdEval)
			case *constraint.AndExpr:
				if !negated {
					left, err := exprToDNF(node.X, false, stdEval)
					if err != nil {
						return nil, err
					}
					right, err := exprToDNF(node.Y, false, stdEval)
					if err != nil {
						return nil, err
					}
					return dnfAnd(left, right)
				}
				left, err := exprToDNF(node.X, true, stdEval)
				if err != nil {
					return nil, err
				}
				right, err := exprToDNF(node.Y, true, stdEval)
				if err != nil {
					return nil, err
				}
				return dnfOr(left, right)
			case *constraint.OrExpr:
				if !negated {
					left, err := exprToDNF(node.X, false, stdEval)
					if err != nil {
						return nil, err
					}
					right, err := exprToDNF(node.Y, false, stdEval)
					if err != nil {
						return nil, err
					}
					return dnfOr(left, right)
				}
				left, err := exprToDNF(node.X, true, stdEval)
				if err != nil {
					return nil, err
				}
				right, err := exprToDNF(node.Y, true, stdEval)
				if err != nil {
					return nil, err
				}
				return dnfAnd(left, right)
			default:
				return nil, fmt.Errorf("partitionPackageByBuildConfig: unsupported constraint node %T", e)
			}
		}
		termPos := func(t tagTerm) []string {
			if len(t.pos) == 0 {
				return nil
			}
			pos := make([]string, 0, len(t.pos))
			for k := range t.pos {
				pos = append(pos, k)
			}
			sort.Strings(pos)
			return pos
		}
		termKey := func(t tagTerm) string {
			pos := termPos(t)
			var neg []string
			for k := range t.neg {
				neg = append(neg, k)
			}
			sort.Strings(neg)
			return strings.Join(pos, ",") + "|" + strings.Join(neg, ",")
		}
		for _, oa := range osArches {
			goos, goarch := oa[0], oa[1]
			toolSet := map[string]bool{}
			for _, tt := range carrierToolTagsForArch(goarch) {
				toolSet[tt] = true
			}
			for _, cgo := range []bool{false, true} {
				steps := 0
				stdEvalCGO := func(tag string) (bool, bool) {
					return evalStdCarrierTag(tag, goos, goarch, cgo, toolSet, releaseTagSet)
				}
				type fileDNFEntry struct {
					name   string
					posDNF []tagTerm
					negDNF []tagTerm
				}
				var constrained []fileDNFEntry
				for _, name := range allNames {
					h := fileHints[name]
					if len(h.exprs) == 0 || len(h.customTags) == 0 {
						continue
					}
					posDNF := []tagTerm{{}}
					var negDNF []tagTerm
					for _, ex := range h.exprs {
						posEx, err := exprToDNF(ex, false, stdEvalCGO)
						if err != nil {
							return nil, fmt.Errorf("%s: %w", name, err)
						}
						posDNF, err = dnfAnd(posDNF, posEx)
						if err != nil {
							return nil, fmt.Errorf("%s: %w", name, err)
						}
						negEx, err := exprToDNF(ex, true, stdEvalCGO)
						if err != nil {
							return nil, fmt.Errorf("%s: %w", name, err)
						}
						negDNF, err = dnfOr(negDNF, negEx)
						if err != nil {
							return nil, fmt.Errorf("%s: %w", name, err)
						}
					}
					if len(posDNF) > 0 {
						constrained = append(constrained, fileDNFEntry{name: name, posDNF: posDNF, negDNF: negDNF})
					}
				}
				visited := map[string]bool{}
				var search func(idx int, cur tagTerm) error
				search = func(idx int, cur tagTerm) error {
					stateKey := fmt.Sprintf("%d:%s", idx, termKey(cur))
					if visited[stateKey] {
						return nil
					}
					visited[stateKey] = true
					steps++
					if steps > maxSearchSteps {
						return fmt.Errorf("partitionPackageByBuildConfig: cross-file build-constraint search exceeded %d steps", maxSearchSteps)
					}
					if idx == len(constrained) {
						return tryConfig(targetCfg{os: goos, arch: goarch, cgo: cgo, tags: termPos(cur)})
					}
					for _, t := range constrained[idx].posDNF {
						if merged, ok := mergeTerms(cur, t); ok {
							if err := search(idx+1, merged); err != nil {
								return err
							}
						}
					}
					for _, nt := range constrained[idx].negDNF {
						if merged, ok := mergeTerms(cur, nt); ok {
							if err := search(idx+1, merged); err != nil {
								return err
							}
						}
					}
					return nil
				}
				if err := search(0, tagTerm{}); err != nil {
					return nil, err
				}
			}
		}
	}

	// Pair any still-unmatched file with all unconstrained package files so it never compiles isolated.
	var unmatched []string
	var unconstrained []string
	for _, name := range allNames {
		if !covered[name] {
			unmatched = append(unmatched, name)
		}
		if !fileHints[name].hasConstraint {
			unconstrained = append(unconstrained, name)
		}
	}
	if len(unmatched) > 0 {
		sub := make(map[string][]byte, len(unmatched)+len(unconstrained))
		for _, name := range unconstrained {
			sub[name] = files[name]
		}
		for _, name := range unmatched {
			sub[name] = files[name]
		}
		subsets = append(subsets, sub)
	}
	if len(subsets) == 0 {
		return []map[string][]byte{files}, nil
	}
	return subsets, nil
}

func scanPackageASTPaintedCarriers(files map[string][]byte) ([]string, error) {
	fset := token.NewFileSet()
	type fileCtx struct {
		path    string
		astFile *ast.File
		aliases map[string]string
	}
	var names []string
	for name := range files {
		names = append(names, name)
	}
	sort.Strings(names)

	var ctxs []*fileCtx
	var astFiles []*ast.File
	pkgName := ""
	declaresModelType := false
	pkgImportsWelcome := false
	for _, name := range names {
		f, err := parser.ParseFile(fset, name, files[name], parser.ParseComments)
		if err != nil {
			return nil, err
		}
		if f.Name != nil && pkgName == "" {
			pkgName = f.Name.Name
		}
		if pkgName == "welcome" {
			for _, decl := range f.Decls {
				gd, ok := decl.(*ast.GenDecl)
				if !ok || gd.Tok != token.TYPE {
					continue
				}
				for _, spec := range gd.Specs {
					if ts, ok := spec.(*ast.TypeSpec); ok && ts.Name != nil && ts.Name.Name == "Model" {
						declaresModelType = true
					}
				}
			}
		}
		fc := &fileCtx{
			path:    name,
			astFile: f,
			aliases: map[string]string{},
		}
		for _, imp := range f.Imports {
			pathVal, err := strconv.Unquote(imp.Path.Value)
			if err != nil {
				continue
			}
			if pathVal == welcomePkgImportPath && (imp.Name == nil || imp.Name.Name != "_") {
				pkgImportsWelcome = true
			}
			local := filepath.Base(pathVal)
			if imp.Name != nil && imp.Name.Name != "" {
				if imp.Name.Name == "." || imp.Name.Name == "_" {
					continue
				}
				local = imp.Name.Name
			}
			switch pathVal {
			case "github.com/egoist/mygo/ui":
				fc.aliases[local] = "ui"
			case "whaleisle/internal/ui/pagekit":
				fc.aliases[local] = "pagekit"
			case "whaleisle/internal/ui/coss":
				fc.aliases[local] = "coss"
			}
		}
		ctxs = append(ctxs, fc)
		astFiles = append(astFiles, f)
	}

	isWelcomePkg := pkgName == "welcome"
	checkPkgPath := "carriercheck/" + pkgName
	if isWelcomePkg {
		checkPkgPath = welcomePkgImportPath
	}
	checkASTs := append([]*ast.File(nil), astFiles...)
	if isWelcomePkg && !declaresModelType {
		stub, err := parser.ParseFile(fset, "<welcome_model_stub.go>", "package welcome\ntype Model struct{ Note string; NoteError bool }\n", 0)
		if err == nil {
			checkASTs = append(checkASTs, stub)
		}
	}

	info := &types.Info{
		Types:      map[ast.Expr]types.TypeAndValue{},
		Defs:       map[*ast.Ident]types.Object{},
		Uses:       map[*ast.Ident]types.Object{},
		Selections: map[*ast.SelectorExpr]*types.Selection{},
	}
	conf := types.Config{
		Importer:                 newCarrierTypeImporter(),
		Error:                    func(error) {},
		DisableUnusedImportCheck: true,
	}
	_, _ = conf.Check(checkPkgPath, fset, checkASTs, info)

	var hits []string
	for _, fc := range ctxs {
		f := fc.astFile
		file := fc.path
		localVars := collectLocalPaintedFuncVars(f, info, fc.aliases)
		hasVerbatimComment := func(startLine, endLine int) bool {
			for _, cg := range f.Comments {
				cStart := fset.Position(cg.Pos()).Line
				cEnd := fset.Position(cg.End()).Line
				if cEnd < startLine || cStart > endLine {
					continue
				}
				for _, comment := range cg.List {
					if strings.Contains(comment.Text, verbatimDiagnostics) {
						return true
					}
				}
			}
			return false
		}
		ast.Inspect(f, func(n ast.Node) bool {
			switch node := n.(type) {
			case *ast.CompositeLit:
				t := info.TypeOf(node)
				if t == nil && node.Type != nil {
					t = info.TypeOf(node.Type)
				}
				targetDesc := "welcome.Model.Note"
				if !isWelcomeModelGoType(t, isWelcomePkg, checkPkgPath) {
					if !(pkgImportsWelcome || isWelcomePkg) || !isUnresolvedCarrierType(t) {
						return true
					}
					targetDesc = "unresolved type .Note in welcome-importing package"
				}
				for _, elt := range node.Elts {
					kv, ok := elt.(*ast.KeyValueExpr)
					if !ok {
						continue
					}
					keyID, ok := kv.Key.(*ast.Ident)
					if !ok || keyID.Name != "Note" || !exprHasRawError(kv.Value) {
						continue
					}
					startLine := fset.Position(kv.Pos()).Line
					endLine := fset.Position(kv.End()).Line
					if !hasVerbatimComment(startLine, endLine) {
						hits = append(hits, file+":"+strconvLine(startLine)+" passes raw error to "+targetDesc)
					}
				}
				return true
			case *ast.AssignStmt:
				for i, lhs := range node.Lhs {
					if i >= len(node.Rhs) {
						continue
					}
					for {
						p, ok := lhs.(*ast.ParenExpr)
						if !ok {
							break
						}
						lhs = p.X
					}
					sel, ok := lhs.(*ast.SelectorExpr)
					if !ok || sel.Sel.Name != "Note" {
						continue
					}
					targetDesc := "welcome.Model.Note"
					if !selectorTargetsWelcomeModel(sel, info, isWelcomePkg, checkPkgPath) {
						if !(pkgImportsWelcome || isWelcomePkg) || !isUnresolvedCarrierType(info.TypeOf(sel.X)) {
							continue
						}
						targetDesc = "unresolved type .Note in welcome-importing package"
					}
					if !exprHasRawError(node.Rhs[i]) {
						continue
					}
					startLine := fset.Position(node.Pos()).Line
					endLine := fset.Position(node.End()).Line
					if !hasVerbatimComment(startLine, endLine) {
						hits = append(hits, file+":"+strconvLine(startLine)+" assigns raw error to "+targetDesc)
					}
				}
				return true
			case *ast.CallExpr:
				calleeName, copyIdxs, _, matched := resolvePaintedCallee(node.Fun, info, localVars, fc.aliases)
				if !matched || len(copyIdxs) == 0 {
					return true
				}
				var bad bool
				for _, idx := range copyIdxs {
					if idx < len(node.Args) && exprHasRawError(node.Args[idx]) {
						bad = true
						break
					}
				}
				if !bad {
					return true
				}
				startLine := fset.Position(node.Pos()).Line
				endLine := fset.Position(node.End()).Line
				if hasVerbatimComment(startLine, endLine) {
					return true
				}
				hits = append(hits, file+":"+strconvLine(startLine)+" passes raw error to "+calleeName+"()")
				return true
			}
			return true
		})
	}
	return hits, nil
}

func strconvLine(n int) string {
	if n == 0 {
		return "0"
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	return string(buf[i:])
}

func TestPaintedCarriersNeverTakeARawError(t *testing.T) {
	scanned := 0
	for _, scan := range carrierScan {
		entries, err := os.ReadDir(scan.dir)
		if err != nil {
			t.Fatalf("read %s: %v", scan.dir, err)
		}
		for _, entry := range entries {
			name := entry.Name()
			if entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
				continue
			}
			source, err := os.ReadFile(scan.dir + "/" + name)
			if err != nil {
				t.Fatalf("read %s/%s: %v", scan.dir, name, err)
			}
			scanned++
			for _, hit := range scanRawCarrierViolations(scan.dir, name, source, scan.carrier) {
				t.Errorf("%s/%s\n  use internal/errcopy.Sentence/Under (or *state.Fault) instead of raw error strings; add // %s only in explicit technical diagnostic panels",
					scan.dir, hit, verbatimDiagnostics)
			}
		}
	}
	if scanned == 0 {
		t.Fatal("scanned no source files")
	}

	scanTree := func(root string, skipExemptions bool) error {
		pkgFiles := map[string]map[string][]byte{}
		if err := filepath.WalkDir(root, func(p string, d os.DirEntry, walkErr error) error {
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
			pkgDir := filepath.Dir(p)
			if skipExemptions {
				rel, err := filepath.Rel(root, pkgDir)
				if err != nil {
					return err
				}
				if carrierScanExemptions["../"+filepath.ToSlash(rel)] != "" {
					return nil
				}
			}
			source, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			if pkgFiles[pkgDir] == nil {
				pkgFiles[pkgDir] = map[string][]byte{}
			}
			pkgFiles[pkgDir][filepath.ToSlash(p)] = source
			return nil
		}); err != nil {
			return err
		}
		var dirs []string
		for dir := range pkgFiles {
			dirs = append(dirs, dir)
		}
		sort.Strings(dirs)
		seenHits := map[string]bool{}
		for _, dir := range dirs {
			subsets, err := partitionPackageByBuildConfig(pkgFiles[dir])
			if err != nil {
				return fmt.Errorf("partition package %s: %w", dir, err)
			}
			for _, subset := range subsets {
				astHits, err := scanPackageASTPaintedCarriers(subset)
				if err != nil {
					t.Errorf("parse package %s: %v", dir, err)
					continue
				}
				for _, hit := range astHits {
					if seenHits[hit] {
						continue
					}
					seenHits[hit] = true
					t.Errorf("%s\n  use internal/errcopy.Sentence/Under (or *state.Fault) instead of raw error strings; add // %s only in explicit technical diagnostic panels",
						hit, verbatimDiagnostics)
				}
			}
		}
		return nil
	}
	if err := scanTree("..", true); err != nil {
		t.Fatal(err)
	}
	if err := scanTree("../../hoststate", false); err != nil {
		t.Fatal(err)
	}
	if err := scanTree("../../../cmd/whaleisle", false); err != nil {
		t.Fatal(err)
	}
}

// TestAllUIPackagesCoveredByCarrierGuard enforces that every Go package under
// internal/ui with production source files is registered in carrierScan, has a
// local carrier guard test, or carries an explicit reason in carrierScanExemptions.
func TestAllUIPackagesCoveredByCarrierGuard(t *testing.T) {
	covered := make(map[string]bool, len(carrierScan)+len(localCarrierGuardFiles)+len(carrierScanExemptions))
	for _, scan := range carrierScan {
		covered[scan.dir] = true
	}
	for dir, guardFile := range localCarrierGuardFiles {
		if _, err := os.Stat(filepath.Join(dir, guardFile)); err != nil {
			t.Fatalf("local carrier guard %s/%s missing: %v", dir, guardFile, err)
		}
		covered[dir] = true
	}

	uiRoot := ".."
	prodDirs := map[string]bool{}
	err := filepath.WalkDir(uiRoot, func(p string, d os.DirEntry, err error) error {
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
		rel, err := filepath.Rel(uiRoot, filepath.Dir(p))
		if err != nil {
			return err
		}
		prodDirs["../"+filepath.ToSlash(rel)] = true
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	var missing []string
	for dir := range prodDirs {
		if !covered[dir] && carrierScanExemptions[dir] == "" {
			missing = append(missing, dir)
		}
	}
	sort.Strings(missing)
	if len(missing) > 0 {
		t.Fatalf("UI packages missing raw-error carrier guard coverage: %v\nRegister each painting package in internal/ui/i18n/carriers_test.go carrierScan (or explain why it renders no copy in carrierScanExemptions).", missing)
	}

	var stale []string
	for dir, reason := range carrierScanExemptions {
		if strings.TrimSpace(reason) == "" {
			stale = append(stale, dir+" (empty reason)")
		} else if !prodDirs[dir] {
			stale = append(stale, dir+" (no production .go files)")
		} else if covered[dir] {
			stale = append(stale, dir+" (already covered by carrierScan/local guard)")
		}
	}
	sort.Strings(stale)
	if len(stale) > 0 {
		t.Fatalf("stale carrierScanExemptions entries: %v", stale)
	}
}

func TestCarrierScannerCatchesRawErrors(t *testing.T) {
	pat := regexp.MustCompile(`Label\(`)
	bad := []byte("Label(\"fail: \" + err.Error())\n")
	if hits := scanRawCarrierViolations("../demo", "demo.go", bad, pat); len(hits) != 1 {
		t.Fatalf("expected 1 line carrier violation, got %v", hits)
	}
	var welcomePat *regexp.Regexp
	for _, entry := range carrierScan {
		if entry.dir == "../welcome" {
			welcomePat = entry.carrier
			break
		}
	}
	if welcomePat == nil {
		t.Fatal("missing ../welcome entry in carrierScan")
	}
	if hits := scanRawCarrierViolations("../welcome", "model.go", []byte("return Model{Note: err.Error()}\n"), welcomePat); len(hits) != 1 {
		t.Fatalf("expected ../welcome carrierScan to catch Model{Note: err.Error()}, got %v", hits)
	}
	var projectsPat *regexp.Regexp
	for _, entry := range carrierScan {
		if entry.dir == "../projects" {
			projectsPat = entry.carrier
			break
		}
	}
	if projectsPat == nil {
		t.Fatal("missing ../projects entry in carrierScan")
	}
	legacyBad := []byte(strings.Join([]string{
		"m := LegacyModel{Error: err.Error()}",
		"m = LegacyModel{Notice: err.Error()}",
		"m.Error = err.Error()",
		"m.Notice = err.Error()",
		"st.MaterialBodies[key] = err.Error()",
	}, "\n") + "\n")
	if hits := scanRawCarrierViolations("../projects", "legacy.go", legacyBad, projectsPat); len(hits) != 5 {
		t.Fatalf("expected ../projects carrierScan to catch all 5 LegacyView raw error injections, got %d: %v", len(hits), hits)
	}
	ok := []byte("ui.Text(c, \"ok\"); log.Print(err.Error())\ncoss.Alert(c, \"ok\", \"\", coss.AlertOptions{}); log.Print(err.Error())\nLabel(err.Error()) // verbatim-diagnostics\n")
	if hits := scanRawCarrierViolations("../demo", "demo.go", ok, pat); len(hits) != 0 {
		t.Fatalf("unexpected line carrier violations: %v", hits)
	}

	astSrc := []byte(`package demo
import (
	"log"
	"github.com/egoist/mygo/ui"
	"whaleisle/internal/ui/coss"
	pk "whaleisle/internal/ui/pagekit"
)
func paint(c *ui.Context, err error) {
	coss.Alert(c, "Failed",
		err.Error(),
		coss.AlertOptions{})
	pk.FaultSentence(c, coss.AlertError, "prefix: "+err.Error(), nil)
	pk.Muted(c, UnsupportedReason)
	ui.Text(c, "verbatim-diagnostics: "+err.Error())
	ui.Text(c, "llm-deepseek: raw provider token overflow")
	ui.Text(c, "ok"); log.Print(err.Error())
	coss.Alert(c, "ok", "", coss.AlertOptions{}); log.Print(err.Error())
	ui.Text(c,
		err.Error(),
	) // verbatim-diagnostics
}
`)
	assertExactHits := func(t *testing.T, got []string, wantExact []string, forbidSubstrs []string) {
		t.Helper()
		seen := make(map[string]bool, len(got))
		for _, h := range got {
			seen[h] = true
		}
		for _, w := range wantExact {
			if !seen[w] {
				t.Fatalf("missing expected carrier hit %q in %v", w, got)
			}
		}
		for _, f := range forbidSubstrs {
			for _, h := range got {
				if strings.Contains(h, f) {
					t.Fatalf("unexpected false-positive carrier hit containing %q: %q", f, h)
				}
			}
		}
		if len(got) != len(wantExact) {
			t.Fatalf("got %d carrier hits (%v), want %d (%v)", len(got), got, len(wantExact), wantExact)
		}
	}

	astHits, err := scanASTPaintedCarriers("demo.go", astSrc)
	if err != nil {
		t.Fatal(err)
	}
	assertExactHits(t, astHits, []string{
		"demo.go:9 passes raw error to coss.Alert()",
		"demo.go:12 passes raw error to pk.FaultSentence()",
		"demo.go:13 passes raw error to pk.Muted()",
		"demo.go:14 passes raw error to ui.Text()",
		"demo.go:15 passes raw error to ui.Text()",
	}, []string{"demo.go:16", "demo.go:17", "demo.go:18", "log.Print"})

	welcomePkgAST := []byte(`package welcome
func build(err error) Model {
	m := Model{
		Note: err.Error(),
	}
	m.Note = err.Error()
	return m
}
`)
	wHits, err := scanASTPaintedCarriers("welcome.go", welcomePkgAST)
	if err != nil {
		t.Fatal(err)
	}
	assertExactHits(t, wHits, []string{
		"welcome.go:4 passes raw error to welcome.Model.Note",
		"welcome.go:6 assigns raw error to welcome.Model.Note",
	}, nil)

	welcomeCallerAST := []byte(`package main
import (
	"log"
	"github.com/egoist/mygo/ui"
	"whaleisle/internal/ui/coss"
	pk "whaleisle/internal/ui/pagekit"
	"whaleisle/internal/ui/welcome"
)
func makeModel() welcome.Model { return welcome.Model{} }
func build(err error) {
	m := welcome.Model{
		Note: err.Error(),
	}
	m.Note, m.NoteError = err.Error(), true
	m = loadUnknownModel()
	m.Note = err.Error()
}
func fromFactory(err error) {
	m := makeModel()
	m.Note = err.Error()
}
func updateParam(m *welcome.Model, err error) {
	m.Note = err.Error()
}
func callbacksSafeAndPainted(c *ui.Context, err error) {
	pk.FaultSentence(c, "Title", "Safe copy", "Retry", func() {
		log.Print(err.Error())
	})
	coss.Alert(c, "Safe", "Body", coss.AlertOptions{
		Action: func() { log.Print(err.Error()) },
	})
	pk.FaultSentence(c, "Title", "Safe copy", "Retry", func() {
		ui.Text(c, err.Error())
	})
}
type welcomeWindow struct{}
func (w *welcomeWindow) model() welcome.Model { return welcome.Model{} }
func (w *welcomeWindow) paintBad(err error) {
	m := w.model()
	m.Note = err.Error()
}
func paintFromCompositeWin(err error) {
	ww := &welcomeWindow{}
	m := ww.model()
	m.Note = err.Error()
}
type otherWindow struct{}
type fakeModel struct{ Note string }
func (o *otherWindow) model() fakeModel { return fakeModel{} }
func (o *otherWindow) paintSafe(err error) {
	m := o.model()
	m.Note = err.Error()
	oo := &otherWindow{}
	m2 := oo.model()
	m2.Note = err.Error()
}
func paintUnknownRecvFailsClosed(err error) {
	m := externalUnknown.model()
	m.Note = err.Error()
}
func unrelatedSameName(err error) {
	{
		scoped := welcome.Model{}
		_ = scoped
	}
	m := struct{ Note string }{}
	m.Note = err.Error()
	scoped := struct{ Note string }{}
	scoped.Note = err.Error()
}
`)
	wcHits, err := scanASTPaintedCarriers("welcome_window.go", welcomeCallerAST)
	if err != nil {
		t.Fatal(err)
	}
	assertExactHits(t, wcHits, []string{
		"welcome_window.go:12 passes raw error to welcome.Model.Note",
		"welcome_window.go:14 assigns raw error to welcome.Model.Note",
		"welcome_window.go:16 assigns raw error to welcome.Model.Note",
		"welcome_window.go:20 assigns raw error to welcome.Model.Note",
		"welcome_window.go:23 assigns raw error to welcome.Model.Note",
		"welcome_window.go:33 passes raw error to ui.Text()",
		"welcome_window.go:40 assigns raw error to welcome.Model.Note",
		"welcome_window.go:45 assigns raw error to welcome.Model.Note",
		"welcome_window.go:59 assigns raw error to unresolved type .Note in welcome-importing package",
	}, []string{":27", ":30", ":52", ":55", ":67", ":69"})

	// Cross-file package resolution: method/struct/transitive-alias declared in a.go, called in b.go; unresolved external type fails closed in welcome-importing package.
	crossHits, err := scanPackageASTPaintedCarriers(map[string][]byte{
		"a.go": []byte(`package main
import "whaleisle/internal/ui/welcome"
type alias2 = aliasModel
type aliasModel = welcome.Model
type holder struct {
	m alias2
}
type welcomeWindow struct{}
func (w *welcomeWindow) model() welcome.Model { return welcome.Model{} }
func getWin() *welcomeWindow { return &welcomeWindow{} }
type desktopApp struct {
	welcome *welcomeWindow
}
type otherWindow struct{}
type fakeModel struct{ Note string }
func (o *otherWindow) model() fakeModel { return fakeModel{} }
`),
		"b.go": []byte(`package main
func crossBad(app *desktopApp, h *holder, err error) {
	m1 := getWin().model()
	m1.Note = err.Error()
	m2 := app.welcome.model()
	m2.Note = err.Error()
	h.m.Note = err.Error()
}
func crossSafeAndUnresolved(o *otherWindow, err error) {
	m1 := o.model()
	m1.Note = err.Error()
	m2 := unknownExternalThing.model()
	m2.Note = err.Error()
}
`),
	})
	if err != nil {
		t.Fatal(err)
	}
	assertExactHits(t, crossHits, []string{
		"b.go:4 assigns raw error to welcome.Model.Note",
		"b.go:6 assigns raw error to welcome.Model.Note",
		"b.go:7 assigns raw error to welcome.Model.Note",
		"b.go:13 assigns raw error to unresolved type .Note in welcome-importing package",
	}, []string{"b.go:11", "a.go"})

	// Packages that do NOT import welcome stay safe even on external/unresolved .Note assignments.
	noWelcomeHits, err := scanPackageASTPaintedCarriers(map[string][]byte{
		"no_welcome.go": []byte(`package other
func safeWithoutWelcomeImport(err error) {
	m := unknownExternalThing.model()
	m.Note = err.Error()
	x := missingPkg.Config{Note: err.Error()}
	_ = x
}
`),
	})
	if err != nil {
		t.Fatal(err)
	}
	assertExactHits(t, noWelcomeHits, nil, []string{"no_welcome.go"})

	// Defined types keep their own methods/identity distinct from '=' aliases, range elements resolve, and platform build files stay isolated.
	typeAwareHits, err := scanPackageASTPaintedCarriers(map[string][]byte{
		"types.go": []byte(`package main
import "whaleisle/internal/ui/welcome"
type fakeModel struct{ Note string }
type definedWrap welcome.Model
func (d *definedWrap) model() fakeModel { return fakeModel{} }
type embeddedWrap struct {
	welcome.Model
}
func testTypeAware(dw *definedWrap, ew *embeddedWrap, models []welcome.Model, ptrs []*welcome.Model, byID map[string]welcome.Model, err error) {
	safeM := dw.model()
	safeM.Note = err.Error()
	dw.Note = err.Error()
	ew.Note = err.Error()
	for _, m := range models {
		m.Note = err.Error()
	}
	for _, pm := range ptrs {
		pm.Note = err.Error()
	}
	for _, mm := range byID {
		mm.Note = err.Error()
	}
	models[0].Note = err.Error()
}
`),
	})
	if err != nil {
		t.Fatal(err)
	}
	assertExactHits(t, typeAwareHits, []string{
		"types.go:13 assigns raw error to welcome.Model.Note",
		"types.go:15 assigns raw error to welcome.Model.Note",
		"types.go:18 assigns raw error to welcome.Model.Note",
		"types.go:21 assigns raw error to welcome.Model.Note",
		"types.go:23 assigns raw error to welcome.Model.Note",
	}, []string{"types.go:11", "types.go:12"})

	// Mutually exclusive build tags in one package never leak signatures across platforms.
	platPkg := map[string][]byte{
		"plat_windows.go": []byte(`//go:build windows
package main
type fakePlatModel struct{ Note string }
func platModel() fakePlatModel { return fakePlatModel{} }
`),
		"plat_linux.go": []byte(`//go:build linux
package main
import "whaleisle/internal/ui/welcome"
func platModel() welcome.Model { return welcome.Model{} }
`),
		"use.go": []byte(`package main
func usePlat(err error) {
	m := platModel()
	m.Note = err.Error()
}
`),
	}
	var platHits []string
	seenPlat := map[string]bool{}
	platSubs, err := partitionPackageByBuildConfig(platPkg)
	if err != nil {
		t.Fatal(err)
	}
	for _, sub := range platSubs {
		subHits, err := scanPackageASTPaintedCarriers(sub)
		if err != nil {
			t.Fatal(err)
		}
		for _, h := range subHits {
			if !seenPlat[h] {
				seenPlat[h] = true
				platHits = append(platHits, h)
			}
		}
	}
	assertExactHits(t, platHits, []string{
		"use.go:4 assigns raw error to welcome.Model.Note",
	}, []string{"plat_windows.go", "plat_linux.go"})

	// Custom and release build-tagged files compile alongside unconstrained package files.
	releasePkg := map[string][]byte{
		"common.go": []byte(`package main
import "whaleisle/internal/ui/welcome"
type relWindow struct{}
func (w *relWindow) model() welcome.Model { return welcome.Model{} }
type fakeRelModel struct{ Note string }
func safeRelModel() fakeRelModel { return fakeRelModel{} }
`),
		"diag_release.go": []byte(`//go:build release
package main
func leakInRelease(w *relWindow, err error) {
	m := w.model()
	m.Note = err.Error()
	safe := safeRelModel()
	safe.Note = err.Error()
}
`),
		"diag_custom.go": []byte(`//go:build mycustom
package main
func leakInCustom(w *relWindow, err error) {
	m := w.model()
	m.Note = err.Error()
}
`),
	}
	var releaseHits []string
	seenRel := map[string]bool{}
	releaseSubs, err := partitionPackageByBuildConfig(releasePkg)
	if err != nil {
		t.Fatal(err)
	}
	for _, sub := range releaseSubs {
		subHits, err := scanPackageASTPaintedCarriers(sub)
		if err != nil {
			t.Fatal(err)
		}
		for _, h := range subHits {
			if !seenRel[h] {
				seenRel[h] = true
				releaseHits = append(releaseHits, h)
			}
		}
	}
	assertExactHits(t, releaseHits, []string{
		"diag_release.go:5 assigns raw error to welcome.Model.Note",
		"diag_custom.go:5 assigns raw error to welcome.Model.Note",
	}, []string{"diag_release.go:7", "common.go"})

	// Combinatorial custom build tags (featA && featB active simultaneously) still typecheck together with unconstrained files.
	comboPkg := map[string][]byte{
		"common.go": []byte(`package main
type commonSafe struct{ Note string }
func makeCommonSafe() commonSafe { return commonSafe{} }
`),
		"feat_a.go": []byte(`//go:build featA
package main
import "whaleisle/internal/ui/welcome"
func makeFeatModel() welcome.Model { return welcome.Model{} }
`),
		"feat_b.go": []byte(`//go:build featB
package main
func leakCombined(err error) {
	m := makeFeatModel()
	m.Note = err.Error()
	s := makeCommonSafe()
	s.Note = err.Error()
}
`),
		"unmatchable.go": []byte(`//go:build windows && linux
package main
func unmatchableSafe(err error) {
	s := makeCommonSafe()
	s.Note = err.Error()
}
`),
	}
	var comboHits []string
	seenCombo := map[string]bool{}
	comboSubs, err := partitionPackageByBuildConfig(comboPkg)
	if err != nil {
		t.Fatal(err)
	}
	for _, sub := range comboSubs {
		subHits, err := scanPackageASTPaintedCarriers(sub)
		if err != nil {
			t.Fatal(err)
		}
		for _, h := range subHits {
			if !seenCombo[h] {
				seenCombo[h] = true
				comboHits = append(comboHits, h)
			}
		}
	}
	assertExactHits(t, comboHits, []string{
		"feat_b.go:5 assigns raw error to welcome.Model.Note",
	}, []string{"feat_b.go:7", "unmatchable.go", "common.go"})

	// Packages with > 8 custom tags still cover compatible multi-tag file combinations with negations.
	manyTagPkg := map[string][]byte{
		"common.go": []byte(`package main
type manySafe struct{ Note string }
func makeManySafe() manySafe { return manySafe{} }
`),
		"types_a.go": []byte(`//go:build t1 && t2 && t3 && !t9
package main
import "whaleisle/internal/ui/welcome"
type aliasWelcome = welcome.Model
`),
		"use_b.go": []byte(`//go:build t4 && t5 && t6 && !t10
package main
func leakManyTags(err error) {
	var m aliasWelcome
	m.Note = err.Error()
	s := makeManySafe()
	s.Note = err.Error()
}
`),
		"extra_tags.go": []byte(`//go:build t7 && t8 && t9 && t10
package main
func extraSafe(err error) {
	s := makeManySafe()
	s.Note = err.Error()
}
`),
	}
	var manyHits []string
	seenMany := map[string]bool{}
	manySubs, err := partitionPackageByBuildConfig(manyTagPkg)
	if err != nil {
		t.Fatal(err)
	}
	for _, sub := range manySubs {
		subHits, err := scanPackageASTPaintedCarriers(sub)
		if err != nil {
			t.Fatal(err)
		}
		for _, h := range subHits {
			if !seenMany[h] {
				seenMany[h] = true
				manyHits = append(manyHits, h)
			}
		}
	}
	assertExactHits(t, manyHits, []string{
		"use_b.go:5 assigns raw error to welcome.Model.Note",
	}, []string{"use_b.go:7", "extra_tags.go", "common.go"})

	// darwin/amd64 target matrix entry pairs darwin_amd64 declarations with unconstrained consumers.
	darwinAMD64Pkg := map[string][]byte{
		"def_darwin_amd64.go": []byte(`//go:build darwin && amd64
package main
import "whaleisle/internal/ui/welcome"
func darwinAMD64Model() welcome.Model { return welcome.Model{} }
`),
		"def_other.go": []byte(`//go:build !(darwin && amd64)
package main
type safeDarwinStub struct{ Note string }
func darwinAMD64Model() safeDarwinStub { return safeDarwinStub{} }
`),
		"use_darwin.go": []byte(`package main
func useDarwinModel(err error) {
	m := darwinAMD64Model()
	m.Note = err.Error()
}
`),
	}
	darwinSubs, err := partitionPackageByBuildConfig(darwinAMD64Pkg)
	if err != nil {
		t.Fatal(err)
	}
	var darwinHits []string
	seenDarwin := map[string]bool{}
	for _, sub := range darwinSubs {
		subHits, err := scanPackageASTPaintedCarriers(sub)
		if err != nil {
			t.Fatal(err)
		}
		for _, h := range subHits {
			if !seenDarwin[h] {
				seenDarwin[h] = true
				darwinHits = append(darwinHits, h)
			}
		}
	}
	assertExactHits(t, darwinHits, []string{
		"use_darwin.go:4 assigns raw error to welcome.Model.Note",
	}, []string{"def_darwin_amd64.go", "def_other.go"})

	// >8 custom tags preserve isolated disjunction branches without collapsing OR into AND,
	// and fail closed when DNF term budget is exceeded.
	disjPkg := map[string][]byte{
		"common.go": []byte(`package main
import "whaleisle/internal/ui/welcome"
type aliasWelcome = welcome.Model
`),
		"branch_bad.go": []byte(`//go:build (d1 && !d2) || (d2 && d3) || d4 || d5 || d6 || d7 || d8 || d9 || d10
package main
func useDisj(err error) {
	var m aliasWelcome
	m.Note = err.Error()
}
`),
	}
	disjSubs, err := partitionPackageByBuildConfig(disjPkg)
	if err != nil {
		t.Fatal(err)
	}
	var disjHits []string
	for _, sub := range disjSubs {
		subHits, err := scanPackageASTPaintedCarriers(sub)
		if err != nil {
			t.Fatal(err)
		}
		disjHits = append(disjHits, subHits...)
	}
	assertExactHits(t, disjHits, []string{
		"branch_bad.go:5 assigns raw error to welcome.Model.Note",
	}, []string{"common.go"})

	explodePkg := map[string][]byte{
		"common.go": []byte(`package main
func xCommon() {}
`),
		"explode.go": []byte(`//go:build (e1 || e2) && (e3 || e4) && (e5 || e6) && (e7 || e8) && (e9 || e10) && (e11 || e12) && (e13 || e14) && (e15 || e16) && (e17 || e18) && (e19 || e20)
package main
func xExplode() {}
`),
	}
	if _, err := partitionPackageByBuildConfig(explodePkg); err == nil {
		t.Fatal("expected partitionPackageByBuildConfig to fail closed when DNF budget is exceeded")
	}

	// Codex 3-file cross-file conjunction with blocking disjunction files must not miss a & b & c & !release.
	threeFileChainPkg := map[string][]byte{
		"common.go": []byte(`package main
type safeChain struct{ Note string }
`),
		"z_block0.go": []byte(`//go:build (!a || !b || !c) && x1 && x2
package main
func b0() {}
`),
		"f1.go": []byte(`//go:build a && !release
package main
import "whaleisle/internal/ui/welcome"
type aliasA = welcome.Model
`),
		"f2.go": []byte(`//go:build b && !release
package main
type aliasB = aliasA
`),
		"f3.go": []byte(`//go:build c && !release
package main
func useThreeChain(err error) {
	var m aliasB
	m.Note = err.Error()
}
`),
		"z_block1.go": []byte(`//go:build (!a || !b || !c) && x3 && x4 && x5 && x6
package main
func b1() {}
`),
	}
	chainSubs, err := partitionPackageByBuildConfig(threeFileChainPkg)
	if err != nil {
		t.Fatal(err)
	}
	var chainHits []string
	seenChain := map[string]bool{}
	for _, sub := range chainSubs {
		subHits, err := scanPackageASTPaintedCarriers(sub)
		if err != nil {
			t.Fatal(err)
		}
		for _, h := range subHits {
			if !seenChain[h] {
				seenChain[h] = true
				chainHits = append(chainHits, h)
			}
		}
	}
	assertExactHits(t, chainHits, []string{
		"f3.go:5 assigns raw error to welcome.Model.Note",
		"f3.go:5 assigns raw error to unresolved type .Note in welcome-importing package",
	}, []string{"common.go", "z_block0.go", "z_block1.go"})

	// android GOOS satisfies //go:build linux in go/build.
	androidLinuxPkg := map[string][]byte{
		"def_android.go": []byte(`//go:build android
package main
import "whaleisle/internal/ui/welcome"
func makeAndroidModel() welcome.Model { return welcome.Model{} }
`),
		"use_linux.go": []byte(`//go:build linux
package main
func useOnAndroid(err error) {
	m := makeAndroidModel()
	m.Note = err.Error()
}
`),
	}
	andSubs, err := partitionPackageByBuildConfig(androidLinuxPkg)
	if err != nil {
		t.Fatal(err)
	}
	var andHits []string
	for _, sub := range andSubs {
		subHits, err := scanPackageASTPaintedCarriers(sub)
		if err != nil {
			t.Fatal(err)
		}
		andHits = append(andHits, subHits...)
	}
	assertExactHits(t, andHits, []string{
		"use_linux.go:5 assigns raw error to welcome.Model.Note",
	}, []string{"def_android.go"})

	// M6: exclusion constraint must explore all-9-tags-true subset even when common.go has no build tags.
	nineExclPkg := map[string][]byte{
		"common.go": []byte(`package main
import "whaleisle/internal/ui/welcome"
type fakeNineModel struct{ Note string }
func useNineExcl(err error) {
	m := getNineModel()
	m.Note = err.Error()
}
`),
		"safe_nine.go": []byte(`//go:build !t1 || !t2 || !t3 || !t4 || !t5 || !t6 || !t7 || !t8 || !t9
package main
func getNineModel() fakeNineModel { return fakeNineModel{} }
`),
	}
	nineExclSubs, err := partitionPackageByBuildConfig(nineExclPkg)
	if err != nil {
		t.Fatal(err)
	}
	var nineExclHits []string
	seenNineExcl := map[string]bool{}
	for _, sub := range nineExclSubs {
		subHits, err := scanPackageASTPaintedCarriers(sub)
		if err != nil {
			t.Fatal(err)
		}
		for _, h := range subHits {
			if !seenNineExcl[h] {
				seenNineExcl[h] = true
				nineExclHits = append(nineExclHits, h)
			}
		}
	}
	assertExactHits(t, nineExclHits, []string{
		"common.go:6 assigns raw error to unresolved type .Note in welcome-importing package",
	}, []string{"safe_nine.go"})

	// M6: negated GOOS tag (!android) must include android in target matrix even without positive android tag.
	negAndroidPkg := map[string][]byte{
		"use_linux.go": []byte(`//go:build linux
package main
import "whaleisle/internal/ui/welcome"
type safeNegAndModel struct{ Note string }
func useOnNegAndroid(err error) {
	m := getLinuxNegAndModel()
	m.Note = err.Error()
}
`),
		"safe_non_android.go": []byte(`//go:build linux && !android
package main
func getLinuxNegAndModel() safeNegAndModel { return safeNegAndModel{} }
`),
	}
	negAndSubs, err := partitionPackageByBuildConfig(negAndroidPkg)
	if err != nil {
		t.Fatal(err)
	}
	var negAndHits []string
	seenNegAnd := map[string]bool{}
	for _, sub := range negAndSubs {
		subHits, err := scanPackageASTPaintedCarriers(sub)
		if err != nil {
			t.Fatal(err)
		}
		for _, h := range subHits {
			if !seenNegAnd[h] {
				seenNegAnd[h] = true
				negAndHits = append(negAndHits, h)
			}
		}
	}
	assertExactHits(t, negAndHits, []string{
		"use_linux.go:7 assigns raw error to unresolved type .Note in welcome-importing package",
	}, []string{"safe_non_android.go"})

	// M6: supported windows/arm64 and linux/arm64 pairs must remain covered even with !os || !arm64 helpers.
	for _, tc := range []struct {
		name      string
		helperTag string
	}{
		{"linux-arm64", "//go:build !linux || !arm64"},
		{"windows-arm64", "//go:build !windows || !arm64"},
	} {
		pkg := map[string][]byte{
			"common.go": []byte(`package main
import "whaleisle/internal/ui/welcome"
type armModel struct{ Note string }
func useArm(err error) {
	m := getArmModel()
	m.Note = err.Error()
}
`),
			"helper.go": []byte(tc.helperTag + `
package main
func getArmModel() armModel { return armModel{} }
`),
		}
		subs, err := partitionPackageByBuildConfig(pkg)
		if err != nil {
			t.Fatalf("%s partition: %v", tc.name, err)
		}
		var hits []string
		seen := map[string]bool{}
		for _, sub := range subs {
			subHits, err := scanPackageASTPaintedCarriers(sub)
			if err != nil {
				t.Fatalf("%s scan: %v", tc.name, err)
			}
			for _, h := range subHits {
				if !seen[h] {
					seen[h] = true
					hits = append(hits, h)
				}
			}
		}
		assertExactHits(t, hits, []string{
			"common.go:6 assigns raw error to unresolved type .Note in welcome-importing package",
		}, []string{"helper.go"})
	}

	// Medium 3 (Round-10): sanitizer tags (race, msan, asan) must be varied across subsets
	// rather than treated as fixed standard tags so !race helpers and race-only files are covered.
	for _, sanitizerTag := range []string{"race", "msan", "asan"} {
		negSanPkg := map[string][]byte{
			"common.go": []byte(`package main
import "whaleisle/internal/ui/welcome"
type sanModel struct{ Note string }
func useSan(err error) {
	m := getSanModel()
	m.Note = err.Error()
}
`),
			"helper.go": []byte("//go:build !" + sanitizerTag + `
package main
func getSanModel() sanModel { return sanModel{} }
`),
		}
		subs, err := partitionPackageByBuildConfig(negSanPkg)
		if err != nil {
			t.Fatalf("!%s partition: %v", sanitizerTag, err)
		}
		var hits []string
		seen := map[string]bool{}
		for _, sub := range subs {
			subHits, err := scanPackageASTPaintedCarriers(sub)
			if err != nil {
				t.Fatalf("!%s scan: %v", sanitizerTag, err)
			}
			for _, h := range subHits {
				if !seen[h] {
					seen[h] = true
					hits = append(hits, h)
				}
			}
		}
		assertExactHits(t, hits, []string{
			"common.go:6 assigns raw error to unresolved type .Note in welcome-importing package",
		}, []string{"helper.go"})

		posSanPkg := map[string][]byte{
			"base.go": []byte(`package main
func baseOK() {}
`),
			"use_san.go": []byte("//go:build " + sanitizerTag + `
package main
import "whaleisle/internal/ui/welcome"
func useSanViolation(err error) {
	var m welcome.Model
	m.Note = err.Error()
}
`),
		}
		posSubs, err := partitionPackageByBuildConfig(posSanPkg)
		if err != nil {
			t.Fatalf("%s partition: %v", sanitizerTag, err)
		}
		var sawWithoutTag, sawWithTag bool
		for _, sub := range posSubs {
			_, hasBase := sub["base.go"]
			_, hasUse := sub["use_san.go"]
			if hasBase && !hasUse {
				sawWithoutTag = true
			}
			if hasBase && hasUse {
				sawWithTag = true
			}
		}
		if !sawWithoutTag || !sawWithTag {
			t.Fatalf("%s partition did not cover both disabled and enabled states: sawWithout=%v sawWith=%v len=%d", sanitizerTag, sawWithoutTag, sawWithTag, len(posSubs))
		}
		var posHits []string
		seenPos := map[string]bool{}
		for _, sub := range posSubs {
			subHits, err := scanPackageASTPaintedCarriers(sub)
			if err != nil {
				t.Fatalf("%s scan: %v", sanitizerTag, err)
			}
			for _, h := range subHits {
				if !seenPos[h] {
					seenPos[h] = true
					posHits = append(posHits, h)
				}
			}
		}
		assertExactHits(t, posHits, []string{
			"use_san.go:6 assigns raw error to welcome.Model.Note",
		}, nil)
	}

	// Shadowing an import alias with a local struct/var must not false-positive; function values pointing at ui/pagekit funcs must be flagged.
	identityHits, err := scanPackageASTPaintedCarriers(map[string][]byte{
		"shadow_and_fnval.go": []byte(`package shadowfn
import (
	"github.com/egoist/mygo/ui"
	"whaleisle/internal/ui/pagekit"
)
type fakeUI struct{ Text func(any, string) }
func check(err error, ctx any) {
	{
		ui := fakeUI{Text: func(any, string) {}}
		ui.Text(ctx, err.Error())
	}
	draw := ui.Text
	draw(ctx, err.Error())
	var warn = pagekit.Danger
	warnAlias := warn
	warnAlias(ctx, err.Error())
}
`),
	})
	if err != nil {
		t.Fatalf("shadow_and_fnval scan: %v", err)
	}
	assertExactHits(t, identityHits, []string{
		"shadow_and_fnval.go:13 passes raw error to draw (ui.Text)()",
		"shadow_and_fnval.go:16 passes raw error to warnAlias (pagekit.Danger)()",
	}, nil)
}
