package layoutstability

import (
	"bytes"
	"go/ast"
	"go/parser"
	"go/printer"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// A line of text that is inserted into a page while something loads, saves or applies, and
// removed when it is done, moves everything below it twice. Progress belongs in the state of
// the controls (widgets.ButtonSpec Busy/Feedback, coss.ButtonOptions Loading/Feedback), in a
// fixed-height status seat, or in an overlay; never inserted into the flow of a page.
//
// This test walks the UI sources and rejects `if`/`else-if` blocks guarded by loading, saving,
// busy, notice, or async request/task conditions that insert in-flow `ui.Text(...)` without an
// unconditional fallback branch of matching flow role. Out-of-flow elements (.Absolute/.Attach/
// .AttachTo), overlay wrappers, early-return replacements, and fixed-height status containers
// are not the problem and are not flagged.

var (
	stateWord = regexp.MustCompile(`(?i)(loading|saving|busy|applying|checking|syncing|preparing|updating|downloading|installing|verifying|refreshing|connecting)`)
	negated   = regexp.MustCompile(`(?i)!\s*[\w\.\*\(\)]*(loading|saving|busy|applying|checking|syncing|preparing|updating|downloading|installing|verifying|refreshing|connecting)`)
	// "Saved" / "Copied" acknowledgements arrive and clear by themselves: the same jump.
	noticeCond = regexp.MustCompile(`(?i)\.\w*(notice|lastaction)\w*\s*!=\s*""`)
	// Non-nil async request/task pointers (e.g. branchesRequest, comparison, Generation, Task).
	asyncPtrCond = regexp.MustCompile(`(?i)\b\w*(request|comparison|generation|task|operation|inflight|loader)\w*\s*!=\s*nil`)
	// Progressive loading/saving copy inside ui.Text(...) arguments.
	loadingCopy = regexp.MustCompile(`(?i)("(loading|saving|comparing|generating|preparing|fetching|reading|checking|syncing|applying|updating|downloading|installing|verifying|refreshing|connecting)(\s|\.\.\.|…|;)|正在(加载|保存|读取|比较|生成|准备|获取|检查|同步|应用|更新|下载|安装|验证|刷新|连接)|loading\b)`)
	overlay     = regexp.MustCompile(`(?i)(popup|dialog|modal|overlay|popover|menu|toast|tooltip|floating|sheet|drawer|picker|attach)`)
)

func code(fset *token.FileSet, n ast.Node) string {
	var b bytes.Buffer
	_ = printer.Fprint(&b, fset, n)
	return strings.Join(strings.Fields(b.String()), " ")
}

// hasReturn reports whether b unconditionally returns (a direct return
// statement in b.List, not a conditional return buried inside an inner if).
func hasReturn(b *ast.BlockStmt) bool {
	if b == nil {
		return false
	}
	for _, st := range b.List {
		if _, ok := st.(*ast.ReturnStmt); ok {
			return true
		}
	}
	return false
}

func isLoadingCond(cond string) bool {
	if stateWord.MatchString(cond) && !negated.MatchString(cond) {
		return true
	}
	if noticeCond.MatchString(cond) {
		return true
	}
	return asyncPtrCond.MatchString(cond)
}

func uiTextCallInStmt(st ast.Stmt) *ast.CallExpr {
	switch s := st.(type) {
	case *ast.ExprStmt:
		if call, ok := s.X.(*ast.CallExpr); ok && startsWithUIText(call) {
			return call
		}
	case *ast.AssignStmt:
		for _, rhs := range s.Rhs {
			if call, ok := rhs.(*ast.CallExpr); ok && startsWithUIText(call) {
				return call
			}
		}
	}
	return nil
}

// terminalElseBlock walks an if/else-if chain and returns its unconditional
// else block, or nil if the chain has no unconditional fallback.
func terminalElseBlock(s *ast.IfStmt) *ast.BlockStmt {
	cur := s
	for cur != nil && cur.Else != nil {
		switch e := cur.Else.(type) {
		case *ast.BlockStmt:
			return e
		case *ast.IfStmt:
			cur = e
		default:
			return nil
		}
	}
	return nil
}

// hasMatchingFallback reports whether elseBlock is an unconditional content
// replacement of matching flow role (e.g. a fallback ui.Text, single-call
// placeholder/item renderer, or empty-state list loop), rather than a
// multi-branch form workflow that collapses and expands around loading text.
func hasMatchingFallback(elseBlock *ast.BlockStmt) bool {
	if elseBlock == nil || len(elseBlock.List) == 0 {
		return false
	}
	// A multi-branch else block (nested if/switch statements) does not share a
	// single-role placeholder slot with a loading ui.Text line.
	for _, st := range elseBlock.List {
		switch st.(type) {
		case *ast.IfStmt, *ast.SwitchStmt:
			return false
		}
	}
	return true
}

// insideExemptContainer reports whether the current AST stack is inside an
// out-of-flow overlay, popup/dialog/menu/picker helper, early-return
// replacement branch, or fixed-height status container (.Height(...) / .Size(...)).
func insideExemptContainer(stack []ast.Node) bool {
	for i := len(stack) - 2; i >= 0; i-- {
		switch a := stack[i].(type) {
		case *ast.IfStmt:
			// An enclosing if block that returns early is a full-view
			// replacement (e.g. `if !loaded { if busy { ui.Text(...) }; return }`).
			if hasReturn(a.Body) {
				return true
			}
		case *ast.CallExpr:
			if chainHas(a, "Absolute", "Attach", "AttachTo", "Height", "Size") {
				return true
			}
			switch fn := a.Fun.(type) {
			case *ast.SelectorExpr:
				if overlay.MatchString(fn.Sel.Name) {
					return true
				}
			case *ast.Ident:
				if overlay.MatchString(fn.Name) {
					return true
				}
			}
		case *ast.FuncDecl:
			if overlay.MatchString(a.Name.Name) {
				return true
			}
		}
	}
	return false
}

func isElseIfArm(stack []ast.Node, s *ast.IfStmt) bool {
	if len(stack) < 2 {
		return false
	}
	parent, ok := stack[len(stack)-2].(*ast.IfStmt)
	return ok && parent.Else == ast.Stmt(s)
}

func scanFile(fset *token.FileSet, f *ast.File) []string {
	var violations []string
	var stack []ast.Node
	ast.Inspect(f, func(n ast.Node) bool {
		if n == nil {
			stack = stack[:len(stack)-1]
			return true
		}
		stack = append(stack, n)
		s, ok := n.(*ast.IfStmt)
		if !ok || hasReturn(s.Body) {
			return true
		}
		if insideExemptContainer(stack) {
			return true
		}
		cond := code(fset, s.Cond)
		if !isLoadingCond(cond) {
			return true
		}
		elseIfArm := isElseIfArm(stack, s)
		var matchedText *ast.CallExpr
		for _, st := range s.Body.List {
			call := uiTextCallInStmt(st)
			if call == nil {
				continue
			}
			if chainHas(call, "Absolute", "Attach", "AttachTo") {
				continue // floating: it takes no space in the flow
			}
			// For else-if arms (e.g. non-loading edit-disabled hints in a shared
			// status chain), require progressive loading copy so non-loading
			// explanations are not false-positived.
			if elseIfArm && !loadingCopy.MatchString(code(fset, call)) {
				continue
			}
			matchedText = call
			break
		}
		if matchedText == nil {
			return true
		}
		// An unconditional else block with a matching flow role replaces the
		// same slot in-place; only exempt when the loading branch itself does
		// not also insert extra controls (e.g. a Cancel button).
		elseBlock := terminalElseBlock(s)
		if elseBlock != nil && len(s.Body.List) == 1 && hasMatchingFallback(elseBlock) {
			return true
		}
		p := fset.Position(s.Pos())
		violations = append(violations, filepath.ToSlash(p.Filename)+":"+itoa(p.Line)+": if "+cond)
		return true
	})
	return violations
}

func scanSource(filename, src string) ([]string, error) {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, filename, src, 0)
	if err != nil {
		return nil, err
	}
	return scanFile(fset, f), nil
}

func TestNoLoadingTextIsInsertedIntoTheFlow(t *testing.T) {
	root := ".." // internal/ui
	var violations []string
	fset := token.NewFileSet()
	err := filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		f, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			return nil
		}
		violations = append(violations, scanFile(fset, f)...)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(violations) > 0 {
		t.Fatalf("loading/saving text inserted into the page flow (it makes the UI jump; use widgets.ButtonSpec{Busy, Feedback}, coss.ButtonOptions{Loading, Feedback}, a fixed-height status seat, or an overlay):\n%s", strings.Join(violations, "\n"))
	}
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var d []byte
	for n > 0 {
		d = append([]byte{byte('0' + n%10)}, d...)
		n /= 10
	}
	return string(d)
}

// startsWithUIText reports whether call is ui.Text(...) with any chain of methods after it.
func startsWithUIText(call *ast.CallExpr) bool {
	for {
		sel, ok := call.Fun.(*ast.SelectorExpr)
		if !ok {
			return false
		}
		if id, ok := sel.X.(*ast.Ident); ok {
			return id.Name == "ui" && sel.Sel.Name == "Text"
		}
		next, ok := sel.X.(*ast.CallExpr)
		if !ok {
			return false
		}
		call = next
	}
}

// chainHas reports whether the method chain of call names one of methods.
func chainHas(call *ast.CallExpr, methods ...string) bool {
	for {
		sel, ok := call.Fun.(*ast.SelectorExpr)
		if !ok {
			return false
		}
		for _, m := range methods {
			if sel.Sel.Name == m {
				return true
			}
		}
		next, ok := sel.X.(*ast.CallExpr)
		if !ok {
			return false
		}
		call = next
	}
}
