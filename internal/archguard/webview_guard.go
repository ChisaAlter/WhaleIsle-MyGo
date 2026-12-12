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

const mygoImportPath = "github.com/egoist/mygo"

// WebViewWindowSite records one production call site that creates a MyGo window
// configured with WindowOptions.URL, WindowOptions.Page, or opaque WindowOptions
// (which can instantiate a WebView2/WebKit page).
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
	rel       string
	fset      *token.FileSet
	file      *ast.File
	mygoNames map[string]bool
	mygoDot   bool
}

type pkgOptsFunc struct {
	pf     *webViewParsedFile
	decl   *ast.FuncDecl
	retIdx int
}

type optsVerdict struct {
	hasURL  bool
	hasPage bool
	opaque  bool
	detail  string
}

func (v optsVerdict) flagged() bool {
	return v.hasURL || v.hasPage || v.opaque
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
	if len(parts) == 0 {
		return ""
	}
	return strings.Join(parts, ", ")
}

// CheckWebViewWindowSites scans all production Go files under cmd/ and internal/
// (regardless of OS build tags) for mygo.NewWindow calls and aliases that
// configure WindowOptions.URL, WindowOptions.Page, or opaque WindowOptions.
func CheckWebViewWindowSites(repoRoot string) ([]WebViewWindowSite, error) {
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
			pf := &webViewParsedFile{
				rel:       relSlash,
				fset:      fset,
				file:      file,
				mygoNames: map[string]bool{},
			}
			for _, imp := range file.Imports {
				path, unqErr := strconv.Unquote(imp.Path.Value)
				if unqErr != nil || path != mygoImportPath {
					continue
				}
				if imp.Name == nil {
					pf.mygoNames["mygo"] = true
				} else if imp.Name.Name == "." {
					pf.mygoDot = true
				} else if imp.Name.Name != "_" {
					pf.mygoNames[imp.Name.Name] = true
				}
			}
			pkgDir := filepath.ToSlash(filepath.Dir(rel))
			pkgFiles[pkgDir] = append(pkgFiles[pkgDir], pf)
			return nil
		})
		if err != nil {
			return nil, err
		}
	}

	var sites []WebViewWindowSite
	pkgDirs := make([]string, 0, len(pkgFiles))
	for dir := range pkgFiles {
		pkgDirs = append(pkgDirs, dir)
	}
	sort.Strings(pkgDirs)

	for _, dir := range pkgDirs {
		files := pkgFiles[dir]
		pkgSites := inspectPackageForWebViewWindows(files)
		sites = append(sites, pkgSites...)
	}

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
		return sites[i].Callee < sites[j].Callee
	})
	return sites, nil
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

	// Pass 1: find local variables initialized or declared as WindowOptions.
	ast.Inspect(body, func(n ast.Node) bool {
		switch node := n.(type) {
		case *ast.ValueSpec:
			if pf.isMygoWindowOptionsType(node.Type) && len(node.Values) == 0 {
				for _, id := range node.Names {
					if id.Name != "_" {
						if _, exists := locals[id.Name]; !exists {
							locals[id.Name] = optsVerdict{}
						}
					}
				}
				return true
			}
			for i, rhs := range node.Values {
				if i >= len(node.Names) {
					break
				}
				name := node.Names[i].Name
				if name == "_" {
					continue
				}
				if v, ok := evalWindowOptionsInit(pf, rhs, locals, pkgOptsFuncs, visiting); ok {
					cur := locals[name]
					cur.merge(v)
					locals[name] = cur
				}
			}
		case *ast.AssignStmt:
			if node.Tok != token.DEFINE {
				return true
			}
			for i, rhs := range node.Rhs {
				if i >= len(node.Lhs) {
					break
				}
				lhsID, ok := node.Lhs[i].(*ast.Ident)
				if !ok || lhsID.Name == "_" {
					continue
				}
				if v, ok := evalWindowOptionsInit(pf, rhs, locals, pkgOptsFuncs, visiting); ok {
					cur := locals[lhsID.Name]
					cur.merge(v)
					locals[lhsID.Name] = cur
				}
			}
		}
		return true
	})

	// Pass 2: propagate mutations, field writes, reassignments, and address-taking.
	for changed := true; changed; {
		changed = false
		ast.Inspect(body, func(n ast.Node) bool {
			switch node := n.(type) {
			case *ast.AssignStmt:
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
					// Field mutation: opts.URL = ... or opts.Page = ... or opts.Page.X = ...
					if rootName, fieldName := rootAndTopField(lhs); rootName != "" {
						if cur, tracked := locals[rootName]; tracked {
							before := cur
							switch fieldName {
							case "URL":
								cur.hasURL = true
							case "Page":
								cur.hasPage = true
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
		foundReturn = true
		if helper.retIdx >= len(ret.Results) {
			combined.merge(optsVerdict{opaque: true, detail: "naked/forwarded return in " + name})
			return true
		}
		v := evalWindowOptionsExpr(helper.pf, ret.Results[helper.retIdx], locals, pkgOptsFuncs, visiting)
		combined.merge(v)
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
	ast.Inspect(node, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		callee, matched := matchNewWindowCallee(pf, call.Fun, pkgAliases, localAliases)
		if !matched {
			return true
		}
		var verdict optsVerdict
		if len(call.Args) == 0 {
			verdict = optsVerdict{opaque: true, detail: "missing WindowOptions argument"}
		} else {
			verdict = evalWindowOptionsExpr(pf, call.Args[0], localOpts, pkgOptsFuncs, map[string]bool{})
		}
		if verdict.flagged() {
			sites = append(sites, WebViewWindowSite{
				File:          pf.rel,
				Line:          pf.fset.Position(call.Pos()).Line,
				EnclosingFunc: enclosing,
				Callee:        callee,
				Reason:        verdict.reason(),
			})
		}
		return true
	})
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
