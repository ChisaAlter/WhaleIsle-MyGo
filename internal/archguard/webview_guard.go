package archguard

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

const (
	mygoImportPath           = "github.com/egoist/mygo"
	desktopWebViewImportPath = "whaleisle/internal/desktop/webview"
	previewProcessImportPath = "whaleisle/internal/desktop/previewprocess"
)

// WebViewWindowSite records one production call site that creates a MyGo window
// configured with WindowOptions.URL, WindowOptions.Page, missing/nil Content,
// opaque WindowOptions, indirect mygo.NewWindow references, or secondary
// WebView2 entrypoints (desktopwebview.NewHost / desktopwebview.newHost bypass /
// previewprocess.CaptureExperimental / previewprocess.OpenExperimental /
// previewprocess.StartInteractive / previewprocess.OpenUIWorkbench.Open).
type WebViewWindowSite struct {
	File          string
	Line          int
	EnclosingFunc string
	Callee        string
	Reason        string
}

// Key returns the stable, line-number-independent allowlist key for this site.
func (s WebViewWindowSite) Key() string {
	return s.File + " :: " + s.EnclosingFunc
}

func (s WebViewWindowSite) String() string {
	return fmt.Sprintf("%s:%d (%s) calls %s: %s", s.File, s.Line, s.EnclosingFunc, s.Callee, s.Reason)
}

type webViewParsedFile struct {
	rel                string
	pkgDir             string
	fset               *token.FileSet
	file               *ast.File
	mygoNames          map[string]bool
	mygoDot            bool
	desktopWebViewName map[string]bool
	desktopWebViewDot  bool
	previewProcNames   map[string]bool
	previewProcDot     bool
}

type pkgOptsFunc struct {
	pf     *webViewParsedFile
	decl   *ast.FuncDecl
	retIdx int
}

type optsVerdict struct {
	hasURL           bool
	hasPage          bool
	hasNonNilContent bool
	contentCleared   bool
	opaque           bool
	detail           string
}

func (v optsVerdict) flagged() bool {
	return v.hasURL || v.hasPage || v.opaque || v.contentCleared || !v.hasNonNilContent
}

func (v *optsVerdict) merge(other optsVerdict) {
	if other.hasURL {
		v.hasURL = true
	}
	if other.hasPage {
		v.hasPage = true
	}
	if other.opaque {
		v.opaque = true
	}
	if other.contentCleared || !other.hasNonNilContent {
		v.contentCleared = true
		v.hasNonNilContent = false
	}
	if v.detail == "" && other.detail != "" {
		v.detail = other.detail
	}
}

func (v optsVerdict) reason() string {
	var parts []string
	if v.hasURL {
		parts = append(parts, "WindowOptions.URL")
	}
	if v.hasPage {
		parts = append(parts, "WindowOptions.Page")
	}
	if v.opaque {
		if v.detail != "" {
			parts = append(parts, v.detail)
		} else {
			parts = append(parts, "opaque WindowOptions")
		}
	}
	if !v.opaque && (!v.hasNonNilContent || v.contentCleared) {
		if v.detail != "" {
			parts = append(parts, v.detail)
		} else {
			parts = append(parts, "missing non-nil WindowOptions.Content")
		}
	}
	if len(parts) == 0 {
		return ""
	}
	return strings.Join(parts, ", ")
}

// CheckWebViewWindowSites scans all production Go files under cmd/ and internal/
// (regardless of OS build tags) for mygo.NewWindow calls, aliases, and indirect
// references that configure WindowOptions.URL, WindowOptions.Page, missing/nil
// WindowOptions.Content, or opaque WindowOptions.
func CheckWebViewWindowSites(repoRoot string) ([]WebViewWindowSite, error) {
	pkgFiles, pkgDirs, err := parseProductionPackages(repoRoot)
	if err != nil {
		return nil, err
	}

	var sites []WebViewWindowSite
	for _, dir := range pkgDirs {
		files := pkgFiles[dir]
		pkgSites := inspectPackageForWebViewWindows(files)
		sites = append(sites, pkgSites...)
	}

	sortWebViewSites(sites)
	return sites, nil
}

// CheckSecondaryWebViewEntrypoints scans all production Go files under cmd/ and
// internal/ (regardless of OS build tags) for direct calls, aliases, and
// indirect references to secondary WebView2 entrypoints:
//   - whaleisle/internal/desktop/webview.NewHost
//   - whaleisle/internal/desktop/webview.newHost (outside NewHost)
//   - whaleisle/internal/desktop/previewprocess.CaptureExperimental
//   - whaleisle/internal/desktop/previewprocess.OpenExperimental
//   - whaleisle/internal/desktop/previewprocess.StartInteractive
//   - whaleisle/internal/desktop/previewprocess.OpenUIWorkbench.Open
func CheckSecondaryWebViewEntrypoints(repoRoot string) ([]WebViewWindowSite, error) {
	pkgFiles, pkgDirs, err := parseProductionPackages(repoRoot)
	if err != nil {
		return nil, err
	}

	var sites []WebViewWindowSite
	for _, dir := range pkgDirs {
		files := pkgFiles[dir]
		pkgSites := inspectPackageForSecondaryEntrypoints(files)
		sites = append(sites, pkgSites...)
	}

	sortWebViewSites(sites)
	return sites, nil
}

func sortWebViewSites(sites []WebViewWindowSite) {
	sort.Slice(sites, func(i, j int) bool {
		if sites[i].File != sites[j].File {
			return sites[i].File < sites[j].File
		}
		if sites[i].Line != sites[j].Line {
			return sites[i].Line < sites[j].Line
		}
		if sites[i].EnclosingFunc != sites[j].EnclosingFunc {
			return sites[i].EnclosingFunc < sites[j].EnclosingFunc
		}
		if sites[i].Callee != sites[j].Callee {
			return sites[i].Callee < sites[j].Callee
		}
		return sites[i].Reason < sites[j].Reason
	})
}

func parseProductionPackages(repoRoot string) (map[string][]*webViewParsedFile, []string, error) {
	fset := token.NewFileSet()
	pkgFiles := map[string][]*webViewParsedFile{}

	for _, top := range []string{"cmd", "internal"} {
		root := filepath.Join(repoRoot, top)
		if _, err := os.Stat(root); os.IsNotExist(err) {
			continue
		}
		err := filepath.WalkDir(root, func(p string, d os.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if d.IsDir() {
				name := d.Name()
				if name == "testdata" || name == ".git" || strings.HasPrefix(name, ".") {
					return filepath.SkipDir
				}
				return nil
			}
			name := d.Name()
			if !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
				return nil
			}
			file, parseErr := parser.ParseFile(fset, p, nil, 0)
			if parseErr != nil {
				return parseErr
			}
			rel, relErr := filepath.Rel(repoRoot, p)
			if relErr != nil {
				return relErr
			}
			relSlash := filepath.ToSlash(rel)
			pkgDir := filepath.ToSlash(filepath.Dir(rel))
			pf := &webViewParsedFile{
				rel:                relSlash,
				pkgDir:             pkgDir,
				fset:               fset,
				file:               file,
				mygoNames:          map[string]bool{},
				desktopWebViewName: map[string]bool{},
				previewProcNames:   map[string]bool{},
			}
			for _, imp := range file.Imports {
				path, unqErr := strconv.Unquote(imp.Path.Value)
				if unqErr != nil {
					continue
				}
				switch path {
				case mygoImportPath:
					recordImportBinding(imp, "mygo", pf.mygoNames, &pf.mygoDot)
				case desktopWebViewImportPath:
					recordImportBinding(imp, "webview", pf.desktopWebViewName, &pf.desktopWebViewDot)
				case previewProcessImportPath:
					recordImportBinding(imp, "previewprocess", pf.previewProcNames, &pf.previewProcDot)
				}
			}
			pkgFiles[pkgDir] = append(pkgFiles[pkgDir], pf)
			return nil
		})
		if err != nil {
			return nil, nil, err
		}
	}

	pkgDirs := make([]string, 0, len(pkgFiles))
	for dir := range pkgFiles {
		pkgDirs = append(pkgDirs, dir)
	}
	sort.Strings(pkgDirs)
	return pkgFiles, pkgDirs, nil
}

func recordImportBinding(imp *ast.ImportSpec, defaultName string, names map[string]bool, dot *bool) {
	if imp.Name == nil {
		names[defaultName] = true
	} else if imp.Name.Name == "." {
		*dot = true
	} else if imp.Name.Name != "_" {
		names[imp.Name.Name] = true
	}
}

func unwrapParens(expr ast.Expr) ast.Expr {
	for {
		p, ok := expr.(*ast.ParenExpr)
		if !ok {
			return expr
		}
		expr = p.X
	}
}

func (pf *webViewParsedFile) isMygoNewWindowExpr(expr ast.Expr) bool {
	expr = unwrapParens(expr)
	switch node := expr.(type) {
	case *ast.SelectorExpr:
		id, ok := node.X.(*ast.Ident)
		return ok && pf.mygoNames[id.Name] && node.Sel.Name == "NewWindow"
	case *ast.Ident:
		return pf.mygoDot && node.Name == "NewWindow"
	}
	return false
}

func (pf *webViewParsedFile) isMygoWindowOptionsType(expr ast.Expr) bool {
	expr = unwrapParens(expr)
	switch node := expr.(type) {
	case *ast.SelectorExpr:
		id, ok := node.X.(*ast.Ident)
		return ok && pf.mygoNames[id.Name] && node.Sel.Name == "WindowOptions"
	case *ast.Ident:
		return pf.mygoDot && node.Name == "WindowOptions"
	}
	return false
}

func inspectPackageForWebViewWindows(files []*webViewParsedFile) []WebViewWindowSite {
	// 1. Collect package-level mygo.NewWindow aliases to fixpoint.
	pkgAliases := map[string]bool{}
	for changed := true; changed; {
		changed = false
		for _, pf := range files {
			for _, decl := range pf.file.Decls {
				gd, ok := decl.(*ast.GenDecl)
				if !ok || gd.Tok != token.VAR {
					continue
				}
				for _, spec := range gd.Specs {
					vs, ok := spec.(*ast.ValueSpec)
					if !ok {
						continue
					}
					for i, val := range vs.Values {
						if i >= len(vs.Names) {
							break
						}
						name := vs.Names[i].Name
						if name == "_" || pkgAliases[name] {
							continue
						}
						if isNewWindowAliasExpr(pf, val, pkgAliases, nil) {
							pkgAliases[name] = true
							changed = true
						}
					}
				}
			}
			// Also pick up assignments inside init() to package-level vars.
			for _, decl := range pf.file.Decls {
				fn, ok := decl.(*ast.FuncDecl)
				if !ok || fn.Recv != nil || fn.Name.Name != "init" || fn.Body == nil {
					continue
				}
				ast.Inspect(fn.Body, func(n ast.Node) bool {
					assign, ok := n.(*ast.AssignStmt)
					if !ok || assign.Tok != token.ASSIGN {
						return true
					}
					for i, rhs := range assign.Rhs {
						if i >= len(assign.Lhs) {
							break
						}
						lhsID, ok := assign.Lhs[i].(*ast.Ident)
						if !ok || lhsID.Name == "_" || pkgAliases[lhsID.Name] {
							continue
						}
						if isNewWindowAliasExpr(pf, rhs, pkgAliases, nil) {
							pkgAliases[lhsID.Name] = true
							changed = true
						}
					}
					return true
				})
			}
		}
	}

	// 2. Collect same-package helper functions returning mygo.WindowOptions.
	pkgOptsFuncs := map[string]*pkgOptsFunc{}
	for _, pf := range files {
		for _, decl := range pf.file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Recv != nil || fn.Body == nil || fn.Type.Results == nil {
				continue
			}
			retIdx := 0
			for _, field := range fn.Type.Results.List {
				count := len(field.Names)
				if count == 0 {
					count = 1
				}
				if pf.isMygoWindowOptionsType(field.Type) {
					pkgOptsFuncs[fn.Name.Name] = &pkgOptsFunc{
						pf:     pf,
						decl:   fn,
						retIdx: retIdx,
					}
					break
				}
				retIdx += count
			}
		}
	}

	// 3. Inspect package-level var initializers and all function/method bodies.
	var sites []WebViewWindowSite
	for _, pf := range files {
		for _, decl := range pf.file.Decls {
			switch node := decl.(type) {
			case *ast.GenDecl:
				if node.Tok != token.VAR {
					continue
				}
				for _, spec := range node.Specs {
					vs, ok := spec.(*ast.ValueSpec)
					if !ok {
						continue
					}
					for i, val := range vs.Values {
						enclosing := "<pkg-init>"
						if i < len(vs.Names) && vs.Names[i].Name != "_" {
							enclosing = "var " + vs.Names[i].Name
						}
						sites = append(sites, inspectNodeForCalls(pf, val, enclosing, pkgAliases, nil, nil, pkgOptsFuncs)...)
					}
				}
			case *ast.FuncDecl:
				if node.Body == nil {
					continue
				}
				enclosing := formatFuncDeclName(node)
				localAliases := collectLocalNewWindowAliases(pf, node.Body, pkgAliases)
				localOpts := analyzeLocalWindowOptions(pf, node.Body, pkgOptsFuncs, map[string]bool{})
				sites = append(sites, inspectNodeForCalls(pf, node.Body, enclosing, pkgAliases, localAliases, localOpts, pkgOptsFuncs)...)
			}
		}
	}
	return sites
}

func isNewWindowAliasExpr(pf *webViewParsedFile, expr ast.Expr, pkgAliases, localAliases map[string]bool) bool {
	expr = unwrapParens(expr)
	if pf.isMygoNewWindowExpr(expr) {
		return true
	}
	if id, ok := expr.(*ast.Ident); ok {
		return pkgAliases[id.Name] || localAliases[id.Name]
	}
	return false
}

func collectLocalNewWindowAliases(pf *webViewParsedFile, body *ast.BlockStmt, pkgAliases map[string]bool) map[string]bool {
	localAliases := map[string]bool{}
	for changed := true; changed; {
		changed = false
		ast.Inspect(body, func(n ast.Node) bool {
			switch node := n.(type) {
			case *ast.AssignStmt:
				for i, rhs := range node.Rhs {
					if i >= len(node.Lhs) {
						break
					}
					lhsID, ok := node.Lhs[i].(*ast.Ident)
					if !ok || lhsID.Name == "_" || localAliases[lhsID.Name] {
						continue
					}
					if isNewWindowAliasExpr(pf, rhs, pkgAliases, localAliases) {
						localAliases[lhsID.Name] = true
						changed = true
					}
				}
			case *ast.ValueSpec:
				for i, rhs := range node.Values {
					if i >= len(node.Names) {
						break
					}
					name := node.Names[i].Name
					if name == "_" || localAliases[name] {
						continue
					}
					if isNewWindowAliasExpr(pf, rhs, pkgAliases, localAliases) {
						localAliases[name] = true
						changed = true
					}
				}
			}
			return true
		})
	}
	return localAliases
}

func analyzeLocalWindowOptions(pf *webViewParsedFile, body *ast.BlockStmt, pkgOptsFuncs map[string]*pkgOptsFunc, visiting map[string]bool) map[string]optsVerdict {
	locals := map[string]optsVerdict{}
	declBlock := map[string]*ast.BlockStmt{}
	stmtBlock := map[ast.Stmt]*ast.BlockStmt{}

	// Map direct statements to their immediately enclosing BlockStmt so we can
	// tell unconditional opts.Content = <non-nil> assignments in the declaring
	// block apart from conditional assignments inside if/switch/for/select.
	ast.Inspect(body, func(n ast.Node) bool {
		if blk, ok := n.(*ast.BlockStmt); ok {
			for _, st := range blk.List {
				stmtBlock[st] = blk
			}
		}
		return true
	})

	recordLocal := func(name string, v optsVerdict, blk *ast.BlockStmt) {
		if cur, exists := locals[name]; exists {
			cur.merge(v)
			locals[name] = cur
			if declBlock[name] != blk {
				declBlock[name] = nil
			}
			return
		}
		locals[name] = v
		declBlock[name] = blk
	}

	// Pass 1: find local variables initialized or declared as WindowOptions.
	var walkPass1 func(n ast.Node, curBlk *ast.BlockStmt)
	walkPass1 = func(n ast.Node, curBlk *ast.BlockStmt) {
		if n == nil {
			return
		}
		if blk, ok := n.(*ast.BlockStmt); ok {
			for _, st := range blk.List {
				walkPass1(st, blk)
			}
			return
		}
		switch node := n.(type) {
		case *ast.DeclStmt:
			if gd, ok := node.Decl.(*ast.GenDecl); ok && gd.Tok == token.VAR {
				for _, spec := range gd.Specs {
					vs, ok := spec.(*ast.ValueSpec)
					if !ok {
						continue
					}
					if pf.isMygoWindowOptionsType(vs.Type) && len(vs.Values) == 0 {
						for _, id := range vs.Names {
							if id.Name != "_" {
								recordLocal(id.Name, optsVerdict{}, curBlk)
							}
						}
						continue
					}
					for i, rhs := range vs.Values {
						if i >= len(vs.Names) {
							break
						}
						name := vs.Names[i].Name
						if name == "_" {
							continue
						}
						if v, ok := evalWindowOptionsInit(pf, rhs, locals, pkgOptsFuncs, visiting); ok {
							recordLocal(name, v, curBlk)
						}
					}
				}
			}
			return
		case *ast.AssignStmt:
			if node.Tok == token.DEFINE {
				for i, rhs := range node.Rhs {
					if i >= len(node.Lhs) {
						break
					}
					lhsID, ok := node.Lhs[i].(*ast.Ident)
					if !ok || lhsID.Name == "_" {
						continue
					}
					if v, ok := evalWindowOptionsInit(pf, rhs, locals, pkgOptsFuncs, visiting); ok {
						recordLocal(lhsID.Name, v, curBlk)
					}
				}
			}
		}
		ast.Inspect(n, func(child ast.Node) bool {
			if child == n || child == nil {
				return true
			}
			if blk, ok := child.(*ast.BlockStmt); ok {
				walkPass1(blk, blk)
				return false
			}
			if _, ok := child.(*ast.DeclStmt); ok {
				walkPass1(child, curBlk)
				return false
			}
			if assign, ok := child.(*ast.AssignStmt); ok && assign.Tok == token.DEFINE {
				walkPass1(assign, curBlk)
				return false
			}
			return true
		})
	}
	walkPass1(body, body)

	// Pass 2: propagate mutations, field writes, reassignments, and address-taking.
	for changed := true; changed; {
		changed = false
		ast.Inspect(body, func(n ast.Node) bool {
			switch node := n.(type) {
			case *ast.AssignStmt:
				unconditionalBlk := stmtBlock[node]
				for i, lhs := range node.Lhs {
					// Direct reassignment: opts = <rhs>
					if lhsID, ok := lhs.(*ast.Ident); ok {
						if cur, tracked := locals[lhsID.Name]; tracked && node.Tok == token.ASSIGN && i < len(node.Rhs) {
							before := cur
							v := evalWindowOptionsExpr(pf, node.Rhs[i], locals, pkgOptsFuncs, visiting)
							cur.merge(v)
							if cur != before {
								locals[lhsID.Name] = cur
								changed = true
							}
						}
						continue
					}
					// Field mutation: opts.URL = ..., opts.Page = ..., opts.Content = ...
					if rootName, fieldName := rootAndTopField(lhs); rootName != "" {
						if cur, tracked := locals[rootName]; tracked {
							before := cur
							switch fieldName {
							case "URL":
								cur.hasURL = true
							case "Page":
								cur.hasPage = true
							case "Content":
								var rhs ast.Expr
								if i < len(node.Rhs) {
									rhs = node.Rhs[i]
								}
								if rhs == nil || isExplicitNilExpr(rhs) {
									cur.contentCleared = true
									cur.hasNonNilContent = false
									if cur.detail == "" {
										cur.detail = "WindowOptions.Content set to nil"
									}
								} else if !cur.contentCleared && unconditionalBlk != nil && declBlock[rootName] == unconditionalBlk {
									cur.hasNonNilContent = true
								}
							}
							if cur != before {
								locals[rootName] = cur
								changed = true
							}
						}
					}
				}
			case *ast.UnaryExpr:
				if node.Op == token.AND {
					if rootName := rootIdentName(node.X); rootName != "" {
						if cur, tracked := locals[rootName]; tracked && !cur.opaque {
							cur.opaque = true
							cur.detail = "address taken of " + rootName
							locals[rootName] = cur
							changed = true
						}
					}
				}
			}
			return true
		})
	}

	return locals
}

func rootIdentName(expr ast.Expr) string {
	expr = unwrapParens(expr)
	switch node := expr.(type) {
	case *ast.Ident:
		return node.Name
	case *ast.SelectorExpr:
		return rootIdentName(node.X)
	}
	return ""
}

func rootAndTopField(expr ast.Expr) (string, string) {
	expr = unwrapParens(expr)
	sel, ok := expr.(*ast.SelectorExpr)
	if !ok {
		return "", ""
	}
	var chain []string
	cur := ast.Expr(sel)
	for {
		cur = unwrapParens(cur)
		s, ok := cur.(*ast.SelectorExpr)
		if !ok {
			break
		}
		chain = append(chain, s.Sel.Name)
		cur = s.X
	}
	id, ok := cur.(*ast.Ident)
	if !ok || len(chain) == 0 {
		return "", ""
	}
	// chain is innermost-first, so chain[len(chain)-1] is the top-level field on id.
	return id.Name, chain[len(chain)-1]
}

func evalWindowOptionsInit(pf *webViewParsedFile, expr ast.Expr, locals map[string]optsVerdict, pkgOptsFuncs map[string]*pkgOptsFunc, visiting map[string]bool) (optsVerdict, bool) {
	expr = unwrapParens(expr)
	switch node := expr.(type) {
	case *ast.CompositeLit:
		if pf.isMygoWindowOptionsType(node.Type) {
			return evalWindowOptionsLiteral(node), true
		}
	case *ast.CallExpr:
		if id, ok := unwrapParens(node.Fun).(*ast.Ident); ok {
			if helper, exists := pkgOptsFuncs[id.Name]; exists {
				return evalPkgOptsFunc(id.Name, helper, pkgOptsFuncs, visiting), true
			}
		}
	case *ast.Ident:
		if v, exists := locals[node.Name]; exists {
			return v, true
		}
	}
	return optsVerdict{}, false
}

func isExplicitNilExpr(expr ast.Expr) bool {
	expr = unwrapParens(expr)
	switch node := expr.(type) {
	case *ast.Ident:
		return node.Name == "nil"
	case *ast.CallExpr:
		if len(node.Args) == 1 && isExplicitNilExpr(node.Args[0]) {
			return true
		}
	}
	return false
}

func evalWindowOptionsLiteral(lit *ast.CompositeLit) optsVerdict {
	var v optsVerdict
	for _, elt := range lit.Elts {
		kv, ok := elt.(*ast.KeyValueExpr)
		if !ok {
			v.opaque = true
			v.detail = "positional WindowOptions literal"
			continue
		}
		keyID, ok := kv.Key.(*ast.Ident)
		if !ok {
			continue
		}
		switch keyID.Name {
		case "URL":
			v.hasURL = true
		case "Page":
			v.hasPage = true
		case "Content":
			if isExplicitNilExpr(kv.Value) {
				v.contentCleared = true
				v.hasNonNilContent = false
				if v.detail == "" {
					v.detail = "WindowOptions.Content is nil"
				}
			} else if !v.contentCleared {
				v.hasNonNilContent = true
			}
		}
	}
	return v
}

func evalPkgOptsFunc(name string, helper *pkgOptsFunc, pkgOptsFuncs map[string]*pkgOptsFunc, visiting map[string]bool) optsVerdict {
	if visiting[name] {
		return optsVerdict{opaque: true, detail: "recursive helper " + name}
	}
	visiting[name] = true
	defer delete(visiting, name)

	locals := analyzeLocalWindowOptions(helper.pf, helper.decl.Body, pkgOptsFuncs, visiting)
	var combined optsVerdict
	foundReturn := false
	ast.Inspect(helper.decl.Body, func(n ast.Node) bool {
		// Don't descend into nested func literals' return statements.
		if _, isFuncLit := n.(*ast.FuncLit); isFuncLit {
			return false
		}
		ret, ok := n.(*ast.ReturnStmt)
		if !ok {
			return true
		}
		var v optsVerdict
		if helper.retIdx >= len(ret.Results) {
			v = optsVerdict{opaque: true, detail: "naked/forwarded return in " + name}
		} else {
			v = evalWindowOptionsExpr(helper.pf, ret.Results[helper.retIdx], locals, pkgOptsFuncs, visiting)
		}
		if !foundReturn {
			combined = v
			foundReturn = true
		} else {
			combined.merge(v)
		}
		return true
	})
	if !foundReturn {
		return optsVerdict{opaque: true, detail: "no return in " + name}
	}
	return combined
}

func evalWindowOptionsExpr(pf *webViewParsedFile, expr ast.Expr, locals map[string]optsVerdict, pkgOptsFuncs map[string]*pkgOptsFunc, visiting map[string]bool) optsVerdict {
	expr = unwrapParens(expr)
	switch node := expr.(type) {
	case *ast.CompositeLit:
		return evalWindowOptionsLiteral(node)
	case *ast.Ident:
		if v, exists := locals[node.Name]; exists {
			return v
		}
		return optsVerdict{opaque: true, detail: "opaque WindowOptions (" + node.Name + ")"}
	case *ast.CallExpr:
		if id, ok := unwrapParens(node.Fun).(*ast.Ident); ok {
			if helper, exists := pkgOptsFuncs[id.Name]; exists {
				v := evalPkgOptsFunc(id.Name, helper, pkgOptsFuncs, visiting)
				if v.flagged() && v.detail == "" {
					v.detail = "via " + id.Name
				}
				return v
			}
		}
		return optsVerdict{opaque: true, detail: "opaque WindowOptions call"}
	default:
		return optsVerdict{opaque: true, detail: "opaque WindowOptions expression"}
	}
}

func inspectNodeForCalls(
	pf *webViewParsedFile,
	node ast.Node,
	enclosing string,
	pkgAliases map[string]bool,
	localAliases map[string]bool,
	localOpts map[string]optsVerdict,
	pkgOptsFuncs map[string]*pkgOptsFunc,
) []WebViewWindowSite {
	var sites []WebViewWindowSite
	// Track AST nodes already consumed as direct CallExpr.Fun or simple alias RHS
	// so any remaining reference to mygo.NewWindow (or an alias) is flagged as an
	// indirect/escaping function reference (struct field, function arg, return, etc.).
	allowedExprs := map[ast.Node]bool{}
	markAllowed := func(expr ast.Expr) {
		for expr != nil {
			allowedExprs[expr] = true
			p, ok := expr.(*ast.ParenExpr)
			if !ok {
				break
			}
			expr = p.X
		}
	}
	ast.Inspect(node, func(n ast.Node) bool {
		switch stmt := n.(type) {
		case *ast.CallExpr:
			if _, matched := matchNewWindowCallee(pf, stmt.Fun, pkgAliases, localAliases); matched {
				markAllowed(stmt.Fun)
			}
		case *ast.ValueSpec:
			for i, rhs := range stmt.Values {
				if i < len(stmt.Names) && stmt.Names[i].Name != "_" && isNewWindowAliasExpr(pf, rhs, pkgAliases, localAliases) {
					markAllowed(rhs)
				}
			}
		case *ast.AssignStmt:
			for i, rhs := range stmt.Rhs {
				if i < len(stmt.Lhs) {
					if lhsID, ok := stmt.Lhs[i].(*ast.Ident); ok && lhsID.Name != "_" && isNewWindowAliasExpr(pf, rhs, pkgAliases, localAliases) {
						markAllowed(rhs)
					}
				}
			}
		}
		return true
	})

	// Also skip the root expression itself when inspecting a top-level var alias
	// initializer (e.g., `var openWin = mygo.NewWindow`).
	if rootExpr, ok := node.(ast.Expr); ok && strings.HasPrefix(enclosing, "var ") && isNewWindowAliasExpr(pf, rootExpr, pkgAliases, localAliases) {
		markAllowed(rootExpr)
	}

	var walk func(n ast.Node)
	walk = func(n ast.Node) {
		if n == nil {
			return
		}
		switch cur := n.(type) {
		case *ast.CallExpr:
			callee, matched := matchNewWindowCallee(pf, cur.Fun, pkgAliases, localAliases)
			if matched {
				var verdict optsVerdict
				if len(cur.Args) == 0 {
					verdict = optsVerdict{opaque: true, detail: "missing WindowOptions argument"}
				} else {
					verdict = evalWindowOptionsExpr(pf, cur.Args[0], localOpts, pkgOptsFuncs, map[string]bool{})
				}
				if verdict.flagged() {
					sites = append(sites, WebViewWindowSite{
						File:          pf.rel,
						Line:          pf.fset.Position(cur.Pos()).Line,
						EnclosingFunc: enclosing,
						Callee:        callee,
						Reason:        verdict.reason(),
					})
				}
				for _, arg := range cur.Args {
					walk(arg)
				}
				return
			}
		case *ast.SelectorExpr:
			if !allowedExprs[cur] {
				if callee, matched := matchNewWindowCallee(pf, cur, pkgAliases, localAliases); matched {
					sites = append(sites, WebViewWindowSite{
						File:          pf.rel,
						Line:          pf.fset.Position(cur.Pos()).Line,
						EnclosingFunc: enclosing,
						Callee:        callee,
						Reason:        "indirect reference to mygo.NewWindow",
					})
					return
				}
			}
			// Walk only cur.X, never cur.Sel (a field/method selector name is not a variable ref).
			walk(cur.X)
			return
		case *ast.Ident:
			if !allowedExprs[cur] {
				if callee, matched := matchNewWindowCallee(pf, cur, pkgAliases, localAliases); matched {
					sites = append(sites, WebViewWindowSite{
						File:          pf.rel,
						Line:          pf.fset.Position(cur.Pos()).Line,
						EnclosingFunc: enclosing,
						Callee:        callee,
						Reason:        "indirect reference to mygo.NewWindow",
					})
				}
			}
			return
		case *ast.KeyValueExpr:
			// Do not treat struct field keys as variable references.
			walk(cur.Value)
			return
		case *ast.ValueSpec:
			for _, v := range cur.Values {
				walk(v)
			}
			return
		case *ast.AssignStmt:
			for _, lhs := range cur.Lhs {
				if _, isIdent := lhs.(*ast.Ident); !isIdent {
					walk(lhs)
				}
			}
			for _, rhs := range cur.Rhs {
				walk(rhs)
			}
			return
		case *ast.Field:
			// Skip parameter/struct field names and types.
			return
		}
		ast.Inspect(n, func(child ast.Node) bool {
			if child == n {
				return true
			}
			walk(child)
			return false
		})
	}
	walk(node)
	return sites
}

type secondaryTarget struct {
	canonical             string
	pkgDir                string
	symbol                string
	onlyInPkgDir          string
	exemptFunc            string
	matchExpr             func(pf *webViewParsedFile, expr ast.Expr, pkgReceivers, localReceivers map[string]bool) (string, bool)
	collectPkgReceivers   func(files []*webViewParsedFile) map[string]bool
	collectLocalReceivers func(pf *webViewParsedFile, fn *ast.FuncDecl, pkgReceivers map[string]bool) map[string]bool
}

func matchPreviewProcessFunc(symbol string) func(pf *webViewParsedFile, expr ast.Expr, pkgReceivers, localReceivers map[string]bool) (string, bool) {
	return func(pf *webViewParsedFile, expr ast.Expr, _, _ map[string]bool) (string, bool) {
		expr = unwrapParens(expr)
		switch node := expr.(type) {
		case *ast.SelectorExpr:
			id, ok := node.X.(*ast.Ident)
			if ok && pf.previewProcNames[id.Name] && node.Sel.Name == symbol {
				return id.Name + "." + symbol, true
			}
		case *ast.Ident:
			if (pf.previewProcDot || pf.pkgDir == "internal/desktop/previewprocess") && node.Name == symbol {
				return symbol, true
			}
		}
		return "", false
	}
}

func isOpenUIWorkbenchType(pf *webViewParsedFile, expr ast.Expr) bool {
	for {
		expr = unwrapParens(expr)
		star, ok := expr.(*ast.StarExpr)
		if !ok {
			break
		}
		expr = star.X
	}
	switch node := expr.(type) {
	case *ast.SelectorExpr:
		id, ok := node.X.(*ast.Ident)
		return ok && pf.previewProcNames[id.Name] && node.Sel.Name == "OpenUIWorkbench"
	case *ast.Ident:
		return (pf.previewProcDot || pf.pkgDir == "internal/desktop/previewprocess") && node.Name == "OpenUIWorkbench"
	}
	return false
}

func isDefaultOpenUIWorkbenchExpr(pf *webViewParsedFile, expr ast.Expr) (string, bool) {
	expr = unwrapParens(expr)
	switch node := expr.(type) {
	case *ast.SelectorExpr:
		id, ok := node.X.(*ast.Ident)
		if ok && pf.previewProcNames[id.Name] && node.Sel.Name == "DefaultOpenUIWorkbench" {
			return id.Name + ".DefaultOpenUIWorkbench", true
		}
	case *ast.Ident:
		if (pf.previewProcDot || pf.pkgDir == "internal/desktop/previewprocess") && node.Name == "DefaultOpenUIWorkbench" {
			return "DefaultOpenUIWorkbench", true
		}
	}
	return "", false
}

func isOpenUIWorkbenchValueExpr(pf *webViewParsedFile, expr ast.Expr, pkgVars, localVars map[string]bool) bool {
	expr = unwrapParens(expr)
	if _, ok := isDefaultOpenUIWorkbenchExpr(pf, expr); ok {
		return true
	}
	switch node := expr.(type) {
	case *ast.UnaryExpr:
		if node.Op == token.AND {
			return isOpenUIWorkbenchValueExpr(pf, node.X, pkgVars, localVars)
		}
	case *ast.CompositeLit:
		return isOpenUIWorkbenchType(pf, node.Type)
	case *ast.CallExpr:
		if id, ok := unwrapParens(node.Fun).(*ast.Ident); ok && id.Name == "new" && len(node.Args) == 1 {
			return isOpenUIWorkbenchType(pf, node.Args[0])
		}
	case *ast.Ident:
		return pkgVars[node.Name] || localVars[node.Name]
	}
	return false
}

func collectOpenUIWorkbenchPkgVars(files []*webViewParsedFile) map[string]bool {
	vars := map[string]bool{}
	for changed := true; changed; {
		changed = false
		for _, pf := range files {
			for _, decl := range pf.file.Decls {
				gd, ok := decl.(*ast.GenDecl)
				if !ok || gd.Tok != token.VAR {
					continue
				}
				for _, spec := range gd.Specs {
					vs, ok := spec.(*ast.ValueSpec)
					if !ok {
						continue
					}
					if vs.Type != nil && isOpenUIWorkbenchType(pf, vs.Type) {
						for _, name := range vs.Names {
							if name.Name != "_" && !vars[name.Name] {
								vars[name.Name] = true
								changed = true
							}
						}
					}
					for i, val := range vs.Values {
						if i >= len(vs.Names) {
							break
						}
						name := vs.Names[i].Name
						if name == "_" || vars[name] {
							continue
						}
						if isOpenUIWorkbenchValueExpr(pf, val, vars, nil) {
							vars[name] = true
							changed = true
						}
					}
				}
			}
			for _, decl := range pf.file.Decls {
				fn, ok := decl.(*ast.FuncDecl)
				if !ok || fn.Recv != nil || fn.Name.Name != "init" || fn.Body == nil {
					continue
				}
				ast.Inspect(fn.Body, func(n ast.Node) bool {
					assign, ok := n.(*ast.AssignStmt)
					if !ok || assign.Tok != token.ASSIGN {
						return true
					}
					for i, rhs := range assign.Rhs {
						if i >= len(assign.Lhs) {
							break
						}
						lhsID, ok := assign.Lhs[i].(*ast.Ident)
						if !ok || lhsID.Name == "_" || vars[lhsID.Name] {
							continue
						}
						if isOpenUIWorkbenchValueExpr(pf, rhs, vars, nil) {
							vars[lhsID.Name] = true
							changed = true
						}
					}
					return true
				})
			}
		}
	}
	return vars
}

func collectOpenUIWorkbenchLocalVars(pf *webViewParsedFile, fn *ast.FuncDecl, pkgVars map[string]bool) map[string]bool {
	localVars := map[string]bool{}
	recordFieldList := func(fl *ast.FieldList) {
		if fl == nil {
			return
		}
		for _, field := range fl.List {
			if !isOpenUIWorkbenchType(pf, field.Type) {
				continue
			}
			for _, name := range field.Names {
				if name.Name != "_" {
					localVars[name.Name] = true
				}
			}
		}
	}
	if fn != nil {
		recordFieldList(fn.Recv)
		if fn.Type != nil {
			recordFieldList(fn.Type.Params)
		}
	}
	if fn == nil || fn.Body == nil {
		return localVars
	}
	for changed := true; changed; {
		changed = false
		ast.Inspect(fn.Body, func(n ast.Node) bool {
			switch node := n.(type) {
			case *ast.AssignStmt:
				for i, rhs := range node.Rhs {
					if i >= len(node.Lhs) {
						break
					}
					lhsID, ok := node.Lhs[i].(*ast.Ident)
					if !ok || lhsID.Name == "_" || localVars[lhsID.Name] {
						continue
					}
					if isOpenUIWorkbenchValueExpr(pf, rhs, pkgVars, localVars) {
						localVars[lhsID.Name] = true
						changed = true
					}
				}
			case *ast.ValueSpec:
				if node.Type != nil && isOpenUIWorkbenchType(pf, node.Type) {
					for _, name := range node.Names {
						if name.Name != "_" && !localVars[name.Name] {
							localVars[name.Name] = true
							changed = true
						}
					}
				}
				for i, rhs := range node.Values {
					if i >= len(node.Names) {
						break
					}
					name := node.Names[i].Name
					if name == "_" || localVars[name] {
						continue
					}
					if isOpenUIWorkbenchValueExpr(pf, rhs, pkgVars, localVars) {
						localVars[name] = true
						changed = true
					}
				}
			}
			return true
		})
	}
	return localVars
}

var secondaryWebViewTargets = []secondaryTarget{
	{
		canonical: "desktopwebview.NewHost",
		pkgDir:    "internal/desktop/webview",
		symbol:    "NewHost",
		matchExpr: func(pf *webViewParsedFile, expr ast.Expr, _, _ map[string]bool) (string, bool) {
			expr = unwrapParens(expr)
			switch node := expr.(type) {
			case *ast.SelectorExpr:
				id, ok := node.X.(*ast.Ident)
				if ok && pf.desktopWebViewName[id.Name] && node.Sel.Name == "NewHost" {
					return id.Name + ".NewHost", true
				}
			case *ast.Ident:
				if (pf.desktopWebViewDot || pf.pkgDir == "internal/desktop/webview") && node.Name == "NewHost" {
					return "NewHost", true
				}
			}
			return "", false
		},
	},
	{
		canonical:    "desktopwebview.newHost",
		pkgDir:       "internal/desktop/webview",
		symbol:       "newHost",
		onlyInPkgDir: "internal/desktop/webview",
		exemptFunc:   "NewHost",
		matchExpr: func(pf *webViewParsedFile, expr ast.Expr, _, _ map[string]bool) (string, bool) {
			expr = unwrapParens(expr)
			if id, ok := expr.(*ast.Ident); ok && pf.pkgDir == "internal/desktop/webview" && id.Name == "newHost" {
				return "newHost", true
			}
			return "", false
		},
	},
	{
		canonical: "previewprocess.CaptureExperimental",
		pkgDir:    "internal/desktop/previewprocess",
		symbol:    "CaptureExperimental",
		matchExpr: matchPreviewProcessFunc("CaptureExperimental"),
	},
	{
		canonical: "previewprocess.OpenExperimental",
		pkgDir:    "internal/desktop/previewprocess",
		symbol:    "OpenExperimental",
		matchExpr: matchPreviewProcessFunc("OpenExperimental"),
	},
	{
		canonical: "previewprocess.StartInteractive",
		pkgDir:    "internal/desktop/previewprocess",
		symbol:    "StartInteractive",
		matchExpr: matchPreviewProcessFunc("StartInteractive"),
	},
	{
		canonical:             "previewprocess.OpenUIWorkbench.Open",
		pkgDir:                "internal/desktop/previewprocess",
		symbol:                "OpenUIWorkbench.Open",
		collectPkgReceivers:   collectOpenUIWorkbenchPkgVars,
		collectLocalReceivers: collectOpenUIWorkbenchLocalVars,
		matchExpr: func(pf *webViewParsedFile, expr ast.Expr, pkgReceivers, localReceivers map[string]bool) (string, bool) {
			sel, ok := unwrapParens(expr).(*ast.SelectorExpr)
			if !ok || sel.Sel.Name != "Open" {
				return "", false
			}
			if recv, ok := isDefaultOpenUIWorkbenchExpr(pf, sel.X); ok {
				return recv + ".Open", true
			}
			if isOpenUIWorkbenchType(pf, sel.X) {
				return "(*OpenUIWorkbench).Open", true
			}
			if id, ok := unwrapParens(sel.X).(*ast.Ident); ok && (pkgReceivers[id.Name] || localReceivers[id.Name]) {
				return id.Name + ".Open", true
			}
			return "", false
		},
	},
}

func inspectPackageForSecondaryEntrypoints(files []*webViewParsedFile) []WebViewWindowSite {
	var sites []WebViewWindowSite
	for _, target := range secondaryWebViewTargets {
		sites = append(sites, inspectPackageForSecondaryTarget(files, target)...)
	}
	return sites
}

func isSecondaryAliasExpr(pf *webViewParsedFile, expr ast.Expr, target secondaryTarget, pkgAliases, localAliases, pkgReceivers, localReceivers map[string]bool) bool {
	expr = unwrapParens(expr)
	if _, ok := target.matchExpr(pf, expr, pkgReceivers, localReceivers); ok {
		return true
	}
	if id, ok := expr.(*ast.Ident); ok {
		return pkgAliases[id.Name] || localAliases[id.Name]
	}
	return false
}

func matchSecondaryCallee(pf *webViewParsedFile, expr ast.Expr, target secondaryTarget, pkgAliases, localAliases, pkgReceivers, localReceivers map[string]bool) (string, bool) {
	expr = unwrapParens(expr)
	if callee, ok := target.matchExpr(pf, expr, pkgReceivers, localReceivers); ok {
		return callee, true
	}
	if id, ok := expr.(*ast.Ident); ok {
		if pkgAliases[id.Name] || localAliases[id.Name] {
			return id.Name, true
		}
	}
	return "", false
}

func inspectPackageForSecondaryTarget(files []*webViewParsedFile, target secondaryTarget) []WebViewWindowSite {
	if target.onlyInPkgDir != "" {
		if len(files) == 0 || files[0].pkgDir != target.onlyInPkgDir {
			return nil
		}
	}

	var pkgReceivers map[string]bool
	if target.collectPkgReceivers != nil {
		pkgReceivers = target.collectPkgReceivers(files)
	}

	// 1. Collect package-level aliases to fixpoint.
	pkgAliases := map[string]bool{}
	for changed := true; changed; {
		changed = false
		for _, pf := range files {
			for _, decl := range pf.file.Decls {
				gd, ok := decl.(*ast.GenDecl)
				if !ok || gd.Tok != token.VAR {
					continue
				}
				for _, spec := range gd.Specs {
					vs, ok := spec.(*ast.ValueSpec)
					if !ok {
						continue
					}
					for i, val := range vs.Values {
						if i >= len(vs.Names) {
							break
						}
						name := vs.Names[i].Name
						if name == "_" || pkgAliases[name] {
							continue
						}
						if isSecondaryAliasExpr(pf, val, target, pkgAliases, nil, pkgReceivers, nil) {
							pkgAliases[name] = true
							changed = true
						}
					}
				}
			}
			for _, decl := range pf.file.Decls {
				fn, ok := decl.(*ast.FuncDecl)
				if !ok || fn.Recv != nil || fn.Name.Name != "init" || fn.Body == nil {
					continue
				}
				var localReceivers map[string]bool
				if target.collectLocalReceivers != nil {
					localReceivers = target.collectLocalReceivers(pf, fn, pkgReceivers)
				}
				ast.Inspect(fn.Body, func(n ast.Node) bool {
					assign, ok := n.(*ast.AssignStmt)
					if !ok || assign.Tok != token.ASSIGN {
						return true
					}
					for i, rhs := range assign.Rhs {
						if i >= len(assign.Lhs) {
							break
						}
						lhsID, ok := assign.Lhs[i].(*ast.Ident)
						if !ok || lhsID.Name == "_" || pkgAliases[lhsID.Name] {
							continue
						}
						if isSecondaryAliasExpr(pf, rhs, target, pkgAliases, nil, pkgReceivers, localReceivers) {
							pkgAliases[lhsID.Name] = true
							changed = true
						}
					}
					return true
				})
			}
		}
	}

	var sites []WebViewWindowSite
	for _, pf := range files {
		for _, decl := range pf.file.Decls {
			switch node := decl.(type) {
			case *ast.GenDecl:
				if node.Tok != token.VAR {
					continue
				}
				for _, spec := range node.Specs {
					vs, ok := spec.(*ast.ValueSpec)
					if !ok {
						continue
					}
					for i, val := range vs.Values {
						enclosing := "<pkg-init>"
						if i < len(vs.Names) && vs.Names[i].Name != "_" {
							enclosing = "var " + vs.Names[i].Name
						}
						sites = append(sites, inspectNodeForSecondaryTarget(pf, val, enclosing, target, pkgAliases, nil, pkgReceivers, nil)...)
					}
				}
			case *ast.FuncDecl:
				if node.Body == nil {
					continue
				}
				enclosing := formatFuncDeclName(node)
				if target.exemptFunc != "" && enclosing == target.exemptFunc {
					continue
				}
				var localReceivers map[string]bool
				if target.collectLocalReceivers != nil {
					localReceivers = target.collectLocalReceivers(pf, node, pkgReceivers)
				}
				localAliases := collectLocalSecondaryAliases(pf, node.Body, target, pkgAliases, pkgReceivers, localReceivers)
				sites = append(sites, inspectNodeForSecondaryTarget(pf, node.Body, enclosing, target, pkgAliases, localAliases, pkgReceivers, localReceivers)...)
			}
		}
	}
	return sites
}

func collectLocalSecondaryAliases(pf *webViewParsedFile, body *ast.BlockStmt, target secondaryTarget, pkgAliases, pkgReceivers, localReceivers map[string]bool) map[string]bool {
	localAliases := map[string]bool{}
	for changed := true; changed; {
		changed = false
		ast.Inspect(body, func(n ast.Node) bool {
			switch node := n.(type) {
			case *ast.AssignStmt:
				for i, rhs := range node.Rhs {
					if i >= len(node.Lhs) {
						break
					}
					lhsID, ok := node.Lhs[i].(*ast.Ident)
					if !ok || lhsID.Name == "_" || localAliases[lhsID.Name] {
						continue
					}
					if isSecondaryAliasExpr(pf, rhs, target, pkgAliases, localAliases, pkgReceivers, localReceivers) {
						localAliases[lhsID.Name] = true
						changed = true
					}
				}
			case *ast.ValueSpec:
				for i, rhs := range node.Values {
					if i >= len(node.Names) {
						break
					}
					name := node.Names[i].Name
					if name == "_" || localAliases[name] {
						continue
					}
					if isSecondaryAliasExpr(pf, rhs, target, pkgAliases, localAliases, pkgReceivers, localReceivers) {
						localAliases[name] = true
						changed = true
					}
				}
			}
			return true
		})
	}
	return localAliases
}

func inspectNodeForSecondaryTarget(
	pf *webViewParsedFile,
	node ast.Node,
	enclosing string,
	target secondaryTarget,
	pkgAliases map[string]bool,
	localAliases map[string]bool,
	pkgReceivers map[string]bool,
	localReceivers map[string]bool,
) []WebViewWindowSite {
	var sites []WebViewWindowSite
	allowedExprs := map[ast.Node]bool{}
	markAllowed := func(expr ast.Expr) {
		for expr != nil {
			allowedExprs[expr] = true
			p, ok := expr.(*ast.ParenExpr)
			if !ok {
				break
			}
			expr = p.X
		}
	}
	ast.Inspect(node, func(n ast.Node) bool {
		switch stmt := n.(type) {
		case *ast.CallExpr:
			if _, matched := matchSecondaryCallee(pf, stmt.Fun, target, pkgAliases, localAliases, pkgReceivers, localReceivers); matched {
				markAllowed(stmt.Fun)
			}
		case *ast.ValueSpec:
			for i, rhs := range stmt.Values {
				if i < len(stmt.Names) && stmt.Names[i].Name != "_" && isSecondaryAliasExpr(pf, rhs, target, pkgAliases, localAliases, pkgReceivers, localReceivers) {
					markAllowed(rhs)
				}
			}
		case *ast.AssignStmt:
			for i, rhs := range stmt.Rhs {
				if i < len(stmt.Lhs) {
					if lhsID, ok := stmt.Lhs[i].(*ast.Ident); ok && lhsID.Name != "_" && isSecondaryAliasExpr(pf, rhs, target, pkgAliases, localAliases, pkgReceivers, localReceivers) {
						markAllowed(rhs)
					}
				}
			}
		}
		return true
	})

	if rootExpr, ok := node.(ast.Expr); ok && strings.HasPrefix(enclosing, "var ") && isSecondaryAliasExpr(pf, rootExpr, target, pkgAliases, localAliases, pkgReceivers, localReceivers) {
		markAllowed(rootExpr)
	}

	var walk func(n ast.Node)
	walk = func(n ast.Node) {
		if n == nil {
			return
		}
		switch cur := n.(type) {
		case *ast.CallExpr:
			if callee, matched := matchSecondaryCallee(pf, cur.Fun, target, pkgAliases, localAliases, pkgReceivers, localReceivers); matched {
				sites = append(sites, WebViewWindowSite{
					File:          pf.rel,
					Line:          pf.fset.Position(cur.Pos()).Line,
					EnclosingFunc: enclosing,
					Callee:        callee,
					Reason:        "secondary WebView2 entrypoint (" + target.canonical + ")",
				})
				for _, arg := range cur.Args {
					walk(arg)
				}
				return
			}
		case *ast.SelectorExpr:
			if !allowedExprs[cur] {
				if callee, matched := matchSecondaryCallee(pf, cur, target, pkgAliases, localAliases, pkgReceivers, localReceivers); matched {
					sites = append(sites, WebViewWindowSite{
						File:          pf.rel,
						Line:          pf.fset.Position(cur.Pos()).Line,
						EnclosingFunc: enclosing,
						Callee:        callee,
						Reason:        "indirect reference to " + target.canonical,
					})
					return
				}
			}
			walk(cur.X)
			return
		case *ast.Ident:
			if !allowedExprs[cur] {
				if callee, matched := matchSecondaryCallee(pf, cur, target, pkgAliases, localAliases, pkgReceivers, localReceivers); matched {
					sites = append(sites, WebViewWindowSite{
						File:          pf.rel,
						Line:          pf.fset.Position(cur.Pos()).Line,
						EnclosingFunc: enclosing,
						Callee:        callee,
						Reason:        "indirect reference to " + target.canonical,
					})
				}
			}
			return
		case *ast.KeyValueExpr:
			walk(cur.Value)
			return
		case *ast.ValueSpec:
			for _, v := range cur.Values {
				walk(v)
			}
			return
		case *ast.AssignStmt:
			for _, lhs := range cur.Lhs {
				if _, isIdent := lhs.(*ast.Ident); !isIdent {
					walk(lhs)
				}
			}
			for _, rhs := range cur.Rhs {
				walk(rhs)
			}
			return
		case *ast.Field:
			return
		}
		ast.Inspect(n, func(child ast.Node) bool {
			if child == n {
				return true
			}
			walk(child)
			return false
		})
	}
	walk(node)
	return sites
}

func matchNewWindowCallee(pf *webViewParsedFile, fun ast.Expr, pkgAliases, localAliases map[string]bool) (string, bool) {
	fun = unwrapParens(fun)
	if pf.isMygoNewWindowExpr(fun) {
		switch node := fun.(type) {
		case *ast.SelectorExpr:
			if id, ok := node.X.(*ast.Ident); ok {
				return id.Name + "." + node.Sel.Name, true
			}
		case *ast.Ident:
			return node.Name, true
		}
		return "mygo.NewWindow", true
	}
	if id, ok := fun.(*ast.Ident); ok {
		if pkgAliases[id.Name] || localAliases[id.Name] {
			return id.Name, true
		}
	}
	return "", false
}

func formatFuncDeclName(fn *ast.FuncDecl) string {
	if fn.Recv == nil || len(fn.Recv.List) == 0 {
		return fn.Name.Name
	}
	recv := formatRecvType(fn.Recv.List[0].Type)
	return "(" + recv + ")." + fn.Name.Name
}

func formatRecvType(expr ast.Expr) string {
	switch node := expr.(type) {
	case *ast.StarExpr:
		return "*" + formatRecvType(node.X)
	case *ast.Ident:
		return node.Name
	case *ast.IndexExpr:
		return formatRecvType(node.X)
	case *ast.IndexListExpr:
		return formatRecvType(node.X)
	default:
		return "?"
	}
}
