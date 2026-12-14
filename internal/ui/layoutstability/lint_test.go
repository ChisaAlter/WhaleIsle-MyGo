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
// This test walks the UI sources and rejects `if`/`else-if` and `switch` blocks guarded by
// loading, saving, busy, pending, fetching, reading, notice, or async request/task conditions
// that insert in-flow `ui.Text(...)` (or loading indicators) without an unconditional fallback
// branch of matching flow role. Out-of-flow elements (.Absolute/.Attach/.AttachTo), overlay
// wrappers, early-return replacements, and fixed-height status containers are not the problem
// and are not flagged.

var (
	stateWord = regexp.MustCompile(`(?i)(loading|saving|busy|applying|checking|syncing|preparing|updating|downloading|installing|verifying|refreshing|connecting|fetching|reading)`)
	negated   = regexp.MustCompile(`(?i)!\s*[\w\.\*\(\)]*(loading|saving|busy|applying|checking|syncing|preparing|updating|downloading|installing|verifying|refreshing|connecting|fetching|reading)`)
	// "Saved" / "Copied" acknowledgements arrive and clear by themselves: the same jump.
	noticeCond = regexp.MustCompile(`(?i)\.\w*(notice|lastaction)\w*\s*!=\s*""`)
	// Non-nil async request/task pointers (e.g. branchesRequest, comparison, Generation, Task).
	asyncPtrCond = regexp.MustCompile(`(?i)\b\w*(request|comparison|generation|task|operation|inflight|loader)\w*\s*!=\s*nil`)
	// Progressive loading/saving copy inside ui.Text(...) arguments.
	loadingCopy = regexp.MustCompile(`(?i)("(loading|saving|comparing|generating|preparing|fetching|reading|checking|syncing|applying|updating|downloading|installing|verifying|refreshing|connecting)(\s|\.\.\.|…|;)|正在(加载|保存|读取|比较|生成|准备|获取|检查|同步|应用|更新|下载|安装|验证|刷新|连接)|loading\b)`)
	overlay     = regexp.MustCompile(`(?i)(popup|dialog|modal|overlay|popover|menu|toast|tooltip|floating|sheet|drawer|picker)`)
	// Positive pending waiting/activation expressions (e.g. `pending != ""`, `a.Activation.Pending`).
	pendingToken       = regexp.MustCompile(`(?i)[a-z0-9_.]*pending[a-z0-9_]*`)
	pendingConfirmWord = regexp.MustCompile(`(?i)(?:clear|reset)pending`)
	pendingNonEmpty    = regexp.MustCompile(`^!=\s*""`)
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

func isPendingLoadingCond(cond string) bool {
	for _, loc := range pendingToken.FindAllStringIndex(cond, -1) {
		start, end := loc[0], loc[1]
		if start > 0 && (cond[start-1] == '"' || cond[start-1] == '\'' || cond[start-1] == '`') {
			continue
		}
		tok := cond[start:end]
		if pendingConfirmWord.MatchString(tok) {
			continue
		}
		last := tok
		if dot := strings.LastIndexByte(tok, '.'); dot >= 0 {
			last = tok[dot+1:]
		}
		if !strings.Contains(strings.ToLower(last), "pending") {
			continue
		}
		prefix := strings.TrimRight(cond[:start], " \t")
		if strings.HasSuffix(prefix, "!") || strings.HasSuffix(prefix, "len(") {
			continue
		}
		suffix := strings.TrimLeft(cond[end:], " \t")
		if pendingNonEmpty.MatchString(suffix) {
			return true
		}
		if strings.HasPrefix(suffix, ".") || strings.HasPrefix(suffix, "==") || strings.HasPrefix(suffix, "!=") ||
			strings.HasPrefix(suffix, "<") || strings.HasPrefix(suffix, ">") {
			continue
		}
		return true
	}
	return false
}

func isLoadingCond(cond string) bool {
	if stateWord.MatchString(cond) && !negated.MatchString(cond) {
		return true
	}
	if isPendingLoadingCond(cond) {
		return true
	}
	if noticeCond.MatchString(cond) {
		return true
	}
	return asyncPtrCond.MatchString(cond)
}

func hasOutOfFlowChain(call *ast.CallExpr) bool {
	if chainHas(call, "Absolute", "Attach", "AttachTo") {
		return true
	}
	// Handle style wrappers like chrome.FrostSurface(ui.Row(c).Absolute()..., ...).Children(...)
	cur := call
	for cur != nil {
		if len(cur.Args) > 0 {
			if argCall, ok := cur.Args[0].(*ast.CallExpr); ok && chainHas(argCall, "Absolute", "Attach", "AttachTo") {
				return true
			}
		}
		sel, ok := cur.Fun.(*ast.SelectorExpr)
		if !ok {
			break
		}
		next, ok := sel.X.(*ast.CallExpr)
		if !ok {
			break
		}
		cur = next
	}
	return false
}

func isOverlayCall(call *ast.CallExpr) bool {
	if hasOutOfFlowChain(call) {
		return true
	}
	switch fn := call.Fun.(type) {
	case *ast.SelectorExpr:
		return overlay.MatchString(fn.Sel.Name)
	case *ast.Ident:
		return overlay.MatchString(fn.Name)
	}
	return false
}

func isLoadingIndicatorCall(call *ast.CallExpr) (isText bool, ok bool) {
	if startsWithCall(call, "ui", "Text") {
		return true, true
	}
	if startsWithCall(call, "widgets", "StateDot") || startsWithCall(call, "coss", "Spinner") {
		return false, true
	}
	return false, false
}

// findLoadingIndicator recursively searches body for in-flow loading indicator
// calls (ui.Text, widgets.StateDot, coss.Spinner), including calls nested inside
// container Children closures, while skipping out-of-flow and overlay subtrees.
func findLoadingIndicator(fset *token.FileSet, body *ast.BlockStmt, elseIfArm bool) *ast.CallExpr {
	if body == nil {
		return nil
	}
	var matched *ast.CallExpr
	ast.Inspect(body, func(n ast.Node) bool {
		if matched != nil || n == nil {
			return false
		}
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		if isOverlayCall(call) {
			return false
		}
		isText, isIndicator := isLoadingIndicatorCall(call)
		if !isIndicator {
			return true
		}
		// For else-if arms (e.g. non-loading edit-disabled hints in a shared
		// status chain), require progressive loading copy on ui.Text so
		// non-loading explanations are not false-positived.
		if elseIfArm && isText && !loadingCopy.MatchString(code(fset, call)) {
			return false
		}
		matched = call
		return false
	})
	return matched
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

// hasSiblingFlowStmt reports whether block contains any statement other than
// target that may emit sibling in-flow UI elements.
func hasSiblingFlowStmt(block *ast.BlockStmt, target ast.Stmt) bool {
	for _, st := range block.List {
		if st == target {
			continue
		}
		switch s := st.(type) {
		case *ast.ExprStmt, *ast.IfStmt, *ast.SwitchStmt, *ast.TypeSwitchStmt, *ast.ForStmt, *ast.RangeStmt:
			return true
		case *ast.AssignStmt:
			hasUICall := false
			for _, rhs := range s.Rhs {
				ast.Inspect(rhs, func(n ast.Node) bool {
					if hasUICall || n == nil {
						return false
					}
					call, ok := n.(*ast.CallExpr)
					if !ok {
						return true
					}
					if startsWithPkg(call, "ui") || startsWithPkg(call, "widgets") || startsWithPkg(call, "coss") {
						hasUICall = true
						return false
					}
					return true
				})
			}
			if hasUICall {
				return true
			}
		}
	}
	return false
}

// insideDirectFixedStatusSlot reports whether the current if/else-if chain is
// directly inside a fixed-height or fixed-size container (.Height / .Size)
// with no sibling flow statements that would shift when the condition toggles.
func insideDirectFixedStatusSlot(stack []ast.Node) bool {
	idx := len(stack) - 1
	for idx >= 1 {
		parent, ok := stack[idx-1].(*ast.IfStmt)
		if !ok || parent.Else != stack[idx] {
			break
		}
		idx--
	}
	topIf, ok := stack[idx].(ast.Stmt)
	if !ok || idx < 3 {
		return false
	}
	block, ok := stack[idx-1].(*ast.BlockStmt)
	if !ok {
		return false
	}
	fnLit, ok := stack[idx-2].(*ast.FuncLit)
	if !ok || fnLit.Body != block {
		return false
	}
	call, ok := stack[idx-3].(*ast.CallExpr)
	if !ok || !chainHas(call, "Height", "Size") {
		return false
	}
	if !hasSiblingFlowStmt(block, topIf) {
		return true
	}
	// A trailing conditional inside a fixed-height ui.Row (e.g. title.Grow(1)
	// followed by a status label) neither shifts preceding items horizontally
	// nor changes the fixed row height.
	if startsWithCall(call, "ui", "Row") && !chainHas(call, "Justify") && len(block.List) > 0 && block.List[len(block.List)-1] == topIf {
		return true
	}
	return false
}

// insideExemptContainer reports whether the current AST stack is inside an
// out-of-flow overlay, popup/dialog/menu/picker helper, early-return
// replacement branch, or a direct single-slot fixed-height status container.
func insideExemptContainer(stack []ast.Node) bool {
	if insideDirectFixedStatusSlot(stack) {
		return true
	}
	for i := len(stack) - 2; i >= 0; i-- {
		switch a := stack[i].(type) {
		case *ast.IfStmt:
			// An enclosing if block that returns early is a full-view
			// replacement (e.g. `if !loaded { if busy { ui.Text(...) }; return }`).
			if hasReturn(a.Body) {
				return true
			}
		case *ast.CallExpr:
			if isOverlayCall(a) {
				return true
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

func switchCaseCond(fset *token.FileSet, tag ast.Expr, list []ast.Expr) string {
	exprs := make([]string, 0, len(list))
	for _, e := range list {
		exprs = append(exprs, code(fset, e))
	}
	joined := strings.Join(exprs, ", ")
	if tag != nil {
		return code(fset, tag) + " == " + joined
	}
	return joined
}

func scanSwitchStmt(fset *token.FileSet, sw *ast.SwitchStmt, stack []ast.Node) []string {
	if sw.Body == nil || insideExemptContainer(stack) {
		return nil
	}
	var defaultBlock *ast.BlockStmt
	for _, st := range sw.Body.List {
		cc, ok := st.(*ast.CaseClause)
		if ok && len(cc.List) == 0 {
			defaultBlock = &ast.BlockStmt{List: cc.Body}
			break
		}
	}
	defaultMatches := defaultBlock != nil && hasMatchingFallback(defaultBlock)

	var violations []string
	for _, st := range sw.Body.List {
		cc, ok := st.(*ast.CaseClause)
		if !ok || len(cc.List) == 0 {
			continue
		}
		caseBody := &ast.BlockStmt{List: cc.Body}
		if hasReturn(caseBody) {
			continue
		}
		cond := switchCaseCond(fset, sw.Tag, cc.List)
		matchedIndicator := findLoadingIndicator(fset, caseBody, !isLoadingCond(cond))
		if matchedIndicator == nil {
			continue
		}
		if defaultMatches && len(cc.Body) == 1 {
			continue
		}
		p := fset.Position(cc.Pos())
		violations = append(violations, filepath.ToSlash(p.Filename)+":"+itoa(p.Line)+": case "+cond)
	}
	return violations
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
		switch s := n.(type) {
		case *ast.IfStmt:
			if hasReturn(s.Body) || insideExemptContainer(stack) {
				return true
			}
			cond := code(fset, s.Cond)
			if !isLoadingCond(cond) {
				return true
			}
			elseIfArm := isElseIfArm(stack, s)
			matchedIndicator := findLoadingIndicator(fset, s.Body, elseIfArm)
			if matchedIndicator == nil {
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
		case *ast.SwitchStmt:
			violations = append(violations, scanSwitchStmt(fset, s, stack)...)
		}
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

// startsWithCall reports whether call starts with pkg.fn(...) with any chain of methods after it.
func startsWithCall(call *ast.CallExpr, pkg, fn string) bool {
	for {
		sel, ok := call.Fun.(*ast.SelectorExpr)
		if !ok {
			return false
		}
		if id, ok := sel.X.(*ast.Ident); ok {
			return id.Name == pkg && sel.Sel.Name == fn
		}
		next, ok := sel.X.(*ast.CallExpr)
		if !ok {
			return false
		}
		call = next
	}
}

// startsWithPkg reports whether call starts with pkg.<any>(...) with any chain of methods after it.
func startsWithPkg(call *ast.CallExpr, pkg string) bool {
	for {
		sel, ok := call.Fun.(*ast.SelectorExpr)
		if !ok {
			return false
		}
		if id, ok := sel.X.(*ast.Ident); ok {
			return id.Name == pkg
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
