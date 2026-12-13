package designguard

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// silentFocusRingAllowlist lists intentional FocusRing(false) controls whose
// focus indicator is provided by a parent frame (embedded text inputs) or an
// active-descendant popup host rather than the inner element itself.
// Keys are "relpath:funcName" (or "relpath:funcName:varName" when a function
// also contains other FocusRing(false) controls that must remain guarded),
// where relpath is a repo-relative POSIX path.
var silentFocusRingAllowlist = map[string]string{
	// Parent-framed text inputs: the enclosing card/field container draws the focus ring.
	"internal/ui/composer/composer.go:ViewPtr:ta": "parent-framed composer textarea; focus treatment belongs to composer card",
	"internal/ui/coss/command.go:commandPanel:in": "parent-framed command palette search input",
	"internal/ui/coss/controls.go:NumberField:in": "parent-framed number field input",
	"internal/ui/coss/input.go:Input:in":          "parent-framed coss input",
	"internal/ui/coss/input.go:Textarea:in":       "parent-framed coss textarea",
	"internal/ui/coss/layout.go:InputGroup:in":    "parent-framed input group text input",
	// Active-descendant popup rows: keyboard focus stays on the host input while rows highlight via active index.
	"internal/ui/coss/command.go:commandPanel:row":   "active-descendant command palette row controlled by search input",
	"internal/ui/coss/composer.go:composerList:item": "active-descendant composer list row controlled by editor input",
}

func TestNoSilentFocusRingFalse(t *testing.T) {
	violations, stale, err := scanSilentFocusRingFiles(collectGuardFiles(t), silentFocusRingAllowlist)
	if err != nil {
		t.Fatal(err)
	}
	if len(violations) > 0 {
		lines := make([]string, len(violations))
		for i, v := range violations {
			lines[i] = v.String()
		}
		t.Fatalf("unsupplemented FocusRing(false) call detected (call coss.ApplyFocusRing or render a custom focus indicator with FocusVisible()/Focused()/FocusWithin()):\n  %s", strings.Join(lines, "\n  "))
	}
	if len(stale) > 0 {
		t.Fatalf("stale silentFocusRingAllowlist entries no longer match any unsupplemented FocusRing(false) violation (remove them):\n  %s", strings.Join(stale, "\n  "))
	}
}

func scanSilentFocusRingFiles(files []guardFile, allowlist map[string]string) ([]guardViolation, []string, error) {
	var violations []guardViolation
	usedAllowlist := map[string]bool{}
	for _, gf := range files {
		vs, err := scanSilentFocusRingFalseWithAllowlist(gf.path, gf.rel, nil, allowlist, usedAllowlist)
		if err != nil {
			return nil, nil, err
		}
		violations = append(violations, vs...)
	}
	sort.Slice(violations, func(i, j int) bool {
		if violations[i].File != violations[j].File {
			return violations[i].File < violations[j].File
		}
		return violations[i].Line < violations[j].Line
	})
	var stale []string
	for k := range allowlist {
		if !usedAllowlist[k] {
			stale = append(stale, k)
		}
	}
	sort.Strings(stale)
	return violations, stale, nil
}

func scanSilentFocusRingFalse(path, rel string, src any) ([]guardViolation, error) {
	return scanSilentFocusRingFalseWithAllowlist(path, rel, src, silentFocusRingAllowlist, nil)
}

func scanSilentFocusRingFalseWithAllowlist(path, rel string, src any, allowlist map[string]string, usedAllowlist map[string]bool) ([]guardViolation, error) {
	fs := token.NewFileSet()
	f, err := parser.ParseFile(fs, path, src, parser.ParseComments)
	if err != nil {
		return nil, err
	}
	for _, cg := range f.Comments {
		if strings.Contains(cg.Text(), "Code generated") {
			return nil, nil
		}
	}

	isCossPkg := strings.HasPrefix(rel, "internal/ui/coss/") || strings.HasPrefix(rel, "coss/")
	var violations []guardViolation
	for _, decl := range f.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Body == nil {
			continue
		}
		scanFocusRingBlock(fs, rel, fn.Name.Name, isCossPkg, fn.Body, fn.Body, allowlist, usedAllowlist, &violations)
	}
	return violations, nil
}

func scanFocusRingBlock(fs *token.FileSet, rel, funcName string, isCossPkg bool, scopeBlock, block *ast.BlockStmt, allowlist map[string]string, usedAllowlist map[string]bool, out *[]guardViolation) {
	if block == nil {
		return
	}
	for _, stmt := range block.List {
		// Check statements directly in this block for FocusRing(false) calls.
		calls := findDirectFocusRingFalseCalls(stmt)
		for _, fc := range calls {
			target := fc.varName
			if fc.wrappedInHelper {
				continue
			}
			if target != "" && blockHasFocusHandlingFor(scopeBlock, target, isCossPkg) {
				continue
			}
			if key, ok := matchFocusRingAllowlist(allowlist, rel, funcName, target); ok {
				if usedAllowlist != nil {
					usedAllowlist[key] = true
				}
				continue
			}
			line := fs.Position(fc.call.Pos()).Line
			reason := "FocusRing(false) without custom focus indicator (FocusVisible/Focused/FocusWithin or coss.ApplyFocusRing)"
			if target != "" {
				reason = fmt.Sprintf("FocusRing(false) on %q without custom focus indicator (FocusVisible/Focused/FocusWithin or coss.ApplyFocusRing)", target)
			}
			*out = append(*out, guardViolation{
				File:   rel,
				Line:   line,
				Reason: reason,
			})
		}
		// Recurse into nested blocks (keeping scopeBlock) and closures (starting a new scopeBlock).
		visitNestedBlocks(stmt,
			func(nested *ast.BlockStmt) {
				scanFocusRingBlock(fs, rel, funcName, isCossPkg, scopeBlock, nested, allowlist, usedAllowlist, out)
			},
			func(closureBody *ast.BlockStmt) {
				scanFocusRingBlock(fs, rel, funcName, isCossPkg, closureBody, closureBody, allowlist, usedAllowlist, out)
			},
		)
	}
}

type focusRingCallSite struct {
	call            *ast.CallExpr
	varName         string
	wrappedInHelper bool
}

func matchFocusRingAllowlist(allowlist map[string]string, rel, funcName, varName string) (string, bool) {
	if varName != "" {
		key := rel + ":" + funcName + ":" + varName
		if _, ok := allowlist[key]; ok {
			return key, true
		}
	}
	key := rel + ":" + funcName
	if _, ok := allowlist[key]; ok {
		return key, true
	}
	return "", false
}

// findDirectFocusRingFalseCalls finds FocusRing(false) calls directly owned by
// stmt (without descending into nested FuncLit bodies or child statement blocks).
func findDirectFocusRingFalseCalls(stmt ast.Stmt) []focusRingCallSite {
	var out []focusRingCallSite
	switch s := stmt.(type) {
	case *ast.AssignStmt:
		for i, rhs := range s.Rhs {
			lhsName := ""
			if i < len(s.Lhs) {
				if id, ok := s.Lhs[i].(*ast.Ident); ok && id.Name != "_" {
					lhsName = id.Name
				}
			}
			collectExprFocusRingFalse(rhs, lhsName, false, &out)
		}
	case *ast.ExprStmt:
		collectExprFocusRingFalse(s.X, "", false, &out)
	case *ast.ReturnStmt:
		for _, res := range s.Results {
			collectExprFocusRingFalse(res, "", false, &out)
		}
	case *ast.DeclStmt:
		if gd, ok := s.Decl.(*ast.GenDecl); ok {
			for _, spec := range gd.Specs {
				if vs, ok := spec.(*ast.ValueSpec); ok {
					for i, val := range vs.Values {
						name := ""
						if i < len(vs.Names) && vs.Names[i].Name != "_" {
							name = vs.Names[i].Name
						}
						collectExprFocusRingFalse(val, name, false, &out)
					}
				}
			}
		}
	case *ast.IfStmt:
		if s.Init != nil {
			out = append(out, findDirectFocusRingFalseCalls(s.Init)...)
		}
		collectExprFocusRingFalse(s.Cond, "", false, &out)
	}
	return out
}

func collectExprFocusRingFalse(expr ast.Expr, assignedName string, inHelper bool, out *[]focusRingCallSite) {
	if expr == nil {
		return
	}
	switch e := expr.(type) {
	case *ast.FuncLit:
		// Nested closures are scanned separately as their own blocks.
		return
	case *ast.CallExpr:
		wrapped := inHelper || isFocusHelperCall(e)
		if isFocusRingFalseCall(e) {
			target := assignedName
			if target == "" {
				target = rootIdentName(e.Fun)
			}
			*out = append(*out, focusRingCallSite{
				call:            e,
				varName:         target,
				wrappedInHelper: wrapped,
			})
		}
		collectExprFocusRingFalse(e.Fun, assignedName, wrapped, out)
		for _, arg := range e.Args {
			collectExprFocusRingFalse(arg, "", wrapped, out)
		}
	case *ast.SelectorExpr:
		collectExprFocusRingFalse(e.X, assignedName, inHelper, out)
	case *ast.ParenExpr:
		collectExprFocusRingFalse(e.X, assignedName, inHelper, out)
	case *ast.UnaryExpr:
		collectExprFocusRingFalse(e.X, "", inHelper, out)
	case *ast.BinaryExpr:
		collectExprFocusRingFalse(e.X, "", inHelper, out)
		collectExprFocusRingFalse(e.Y, "", inHelper, out)
	case *ast.CompositeLit:
		for _, elt := range e.Elts {
			collectExprFocusRingFalse(elt, "", inHelper, out)
		}
	case *ast.KeyValueExpr:
		collectExprFocusRingFalse(e.Value, "", inHelper, out)
	}
}

func isFocusRingFalseCall(call *ast.CallExpr) bool {
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok || sel.Sel.Name != "FocusRing" || len(call.Args) != 1 {
		return false
	}
	id, ok := call.Args[0].(*ast.Ident)
	return ok && id.Name == "false"
}

func isFocusHelperCall(call *ast.CallExpr) bool {
	switch fn := call.Fun.(type) {
	case *ast.Ident:
		return fn.Name == "ApplyFocusRing"
	case *ast.SelectorExpr:
		if id, ok := fn.X.(*ast.Ident); ok && id.Name == "coss" && fn.Sel.Name == "ApplyFocusRing" {
			return true
		}
	}
	return false
}

// rootIdentName returns the root local variable name of a method-call chain
// such as `btn.Role(...).FocusRing(false)`, ignoring package-qualified
// constructors like `ui.ButtonBase(c).FocusRing(false)`.
func rootIdentName(expr ast.Expr) string {
	cur := expr
	for {
		switch x := cur.(type) {
		case *ast.SelectorExpr:
			if id, ok := x.X.(*ast.Ident); ok {
				// Package-qualified constructor (e.g. ui.ButtonBase, coss.Button, pagekit.Header)
				// or parts struct field (parts.Trigger) is not a standalone local element variable.
				if isPackageLikeIdent(id.Name) {
					return ""
				}
				return id.Name
			}
			cur = x.X
		case *ast.CallExpr:
			cur = x.Fun
		case *ast.ParenExpr:
			cur = x.X
		default:
			return ""
		}
	}
}

func isPackageLikeIdent(name string) bool {
	switch name {
	case "ui", "coss", "pagekit", "design", "chrome", "widgets", "parts":
		return true
	}
	return false
}

// blockHasFocusHandlingFor reports whether block (including nested closures)
// contains a custom focus indicator or focus state check for varName.
func blockHasFocusHandlingFor(block *ast.BlockStmt, varName string, isCossPkg bool) bool {
	found := false
	ast.Inspect(block, func(n ast.Node) bool {
		if found {
			return false
		}
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		// 1. Direct focus query on varName: varName.FocusVisible(), varName.Focused(), varName.FocusWithin().
		if sel, ok := call.Fun.(*ast.SelectorExpr); ok {
			switch sel.Sel.Name {
			case "FocusVisible", "Focused", "FocusWithin":
				if id, ok := sel.X.(*ast.Ident); ok && id.Name == varName {
					found = true
					return false
				}
			case "Draw", "DrawOver":
				// Draw / DrawOver attached to varName that queries FocusVisible/Focused/FocusWithin
				// (e.g. via c.Resolve(*handle).FocusVisible() in settings_switch.go).
				if id, ok := sel.X.(*ast.Ident); ok && id.Name == varName && len(call.Args) == 1 {
					if exprContainsFocusQuery(call.Args[0]) {
						found = true
						return false
					}
				}
			}
		}
		// 2. Shared coss focus helper: coss.ApplyFocusRing(c, varName, ...) or ApplyFocusRing(c, varName, ...).
		if isFocusHelperCall(call) && argsContainIdent(call.Args, varName) {
			found = true
			return false
		}
		// 3. Internal coss focus state helpers inside internal/ui/coss/.
		if isCossPkg {
			switch fn := call.Fun.(type) {
			case *ast.Ident:
				if (fn.Name == "interact" || fn.Name == "interactField") && argsContainIdent(call.Args, varName) {
					found = true
					return false
				}
			case *ast.SelectorExpr:
				if fn.Sel.Name == "setRing" && argsContainIdent(call.Args, varName) {
					found = true
					return false
				}
			}
		}
		return true
	})
	return found
}

func exprContainsFocusQuery(expr ast.Expr) bool {
	found := false
	ast.Inspect(expr, func(n ast.Node) bool {
		if found {
			return false
		}
		if call, ok := n.(*ast.CallExpr); ok {
			if sel, ok := call.Fun.(*ast.SelectorExpr); ok {
				switch sel.Sel.Name {
				case "FocusVisible", "Focused", "FocusWithin":
					found = true
					return false
				}
			}
		}
		return true
	})
	return found
}

func argsContainIdent(args []ast.Expr, name string) bool {
	for _, a := range args {
		if id, ok := a.(*ast.Ident); ok && id.Name == name {
			return true
		}
	}
	return false
}

func visitNestedBlocks(stmt ast.Stmt, visitBlock, visitClosure func(*ast.BlockStmt)) {
	switch s := stmt.(type) {
	case *ast.BlockStmt:
		visitBlock(s)
	case *ast.IfStmt:
		visitBlock(s.Body)
		if s.Else != nil {
			visitNestedBlocks(s.Else, visitBlock, visitClosure)
		}
		visitFuncLitsInNode(s.Cond, visitClosure)
	case *ast.ForStmt:
		visitBlock(s.Body)
	case *ast.RangeStmt:
		visitBlock(s.Body)
	case *ast.SwitchStmt:
		for _, cc := range s.Body.List {
			if clause, ok := cc.(*ast.CaseClause); ok {
				visitBlock(&ast.BlockStmt{List: clause.Body})
			}
		}
	case *ast.TypeSwitchStmt:
		for _, cc := range s.Body.List {
			if clause, ok := cc.(*ast.CaseClause); ok {
				visitBlock(&ast.BlockStmt{List: clause.Body})
			}
		}
	default:
		visitFuncLitsInNode(stmt, visitClosure)
	}
}

func visitFuncLitsInNode(node ast.Node, visit func(*ast.BlockStmt)) {
	if node == nil {
		return
	}
	ast.Inspect(node, func(n ast.Node) bool {
		if fl, ok := n.(*ast.FuncLit); ok {
			visit(fl.Body)
			return false
		}
		return true
	})
}

func TestNoSilentFocusRingFalseFixtures(t *testing.T) {
	t.Run("accepts coss.ApplyFocusRing", func(t *testing.T) {
		src := `package sample
func ok(c *ui.Context) {
	btn := ui.ButtonBase(c).FocusRing(false)
	coss.ApplyFocusRing(c, btn, coss.FocusRingOptions{Radius: design.RadiusMD})
}
`
		vs, err := scanSilentFocusRingFalse("sample.go", "sample/sample.go", src)
		if err != nil {
			t.Fatal(err)
		}
		if len(vs) != 0 {
			t.Fatalf("expected 0 violations, got %v", vs)
		}
	})

	t.Run("accepts FocusVisible custom DrawOver", func(t *testing.T) {
		src := `package sample
func ok(c *ui.Context) {
	row := ui.ButtonBase(c).FocusRing(false)
	row.DrawOver(func(p *ui.Painter, r ui.Rect) {
		if row.FocusVisible() {
			p.Stroke(r, t.Ring, 4, 2)
		}
	})
}
`
		vs, err := scanSilentFocusRingFalse("sample.go", "sample/sample.go", src)
		if err != nil {
			t.Fatal(err)
		}
		if len(vs) != 0 {
			t.Fatalf("expected 0 violations, got %v", vs)
		}
	})

	t.Run("rejects unsupplemented FocusRing(false)", func(t *testing.T) {
		src := `package sample
func bad(c *ui.Context) {
	btn := ui.ButtonBase(c).FocusRing(false)
	btn.Background(t.Accent)
}
`
		vs, err := scanSilentFocusRingFalse("sample.go", "sample/sample.go", src)
		if err != nil {
			t.Fatal(err)
		}
		if len(vs) != 1 {
			t.Fatalf("expected 1 violation, got %v", vs)
		}
	})

	t.Run("rejects unsupplemented control alongside compliant sibling", func(t *testing.T) {
		src := `package sample
func mixed(c *ui.Context) {
	good := ui.ButtonBase(c).FocusRing(false)
	coss.ApplyFocusRing(c, good, coss.FocusRingOptions{})
	bad := ui.ButtonBase(c).FocusRing(false)
	bad.Cursor(ui.CursorPointer)
}
`
		vs, err := scanSilentFocusRingFalse("sample.go", "sample/sample.go", src)
		if err != nil {
			t.Fatal(err)
		}
		if len(vs) != 1 || !strings.Contains(vs[0].Reason, `"bad"`) {
			t.Fatalf("expected 1 violation on bad, got %v", vs)
		}
	})

	t.Run("rejects unassigned chained FocusRing(false)", func(t *testing.T) {
		src := `package sample
func chained(c *ui.Context) {
	ui.ButtonBase(c).Label("Silent").FocusRing(false)
}
`
		vs, err := scanSilentFocusRingFalse("sample.go", "sample/sample.go", src)
		if err != nil {
			t.Fatal(err)
		}
		if len(vs) != 1 {
			t.Fatalf("expected 1 violation, got %v", vs)
		}
	})

	t.Run("flags stale silentFocusRingAllowlist entries", func(t *testing.T) {
		dir := t.TempDir()
		cleanPath := filepath.Join(dir, "clean.go")
		cleanSrc := `package sample
func ok(c *ui.Context) {
	btn := ui.ButtonBase(c).FocusRing(false)
	coss.ApplyFocusRing(c, btn, coss.FocusRingOptions{})
}
`
		if err := os.WriteFile(cleanPath, []byte(cleanSrc), 0o644); err != nil {
			t.Fatal(err)
		}
		allowlist := map[string]string{
			"internal/ui/sample/clean.go:ok:btn":     "already fixed by ApplyFocusRing",
			"internal/ui/sample/missing.go:gone:btn": "file no longer exists",
		}
		vs, stale, err := scanSilentFocusRingFiles([]guardFile{{path: cleanPath, rel: "internal/ui/sample/clean.go"}}, allowlist)
		if err != nil {
			t.Fatal(err)
		}
		if len(vs) != 0 {
			t.Fatalf("expected 0 violations, got %v", vs)
		}
		if len(stale) != 2 {
			t.Fatalf("expected 2 stale allowlist entries, got %v", stale)
		}
	})
}
