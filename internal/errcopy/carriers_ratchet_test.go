package errcopy_test

import (
	"flag"
	"fmt"
	"go/ast"
	"go/format"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
)

// updateCarriers rewrites testdata/carriers_baseline.txt with the current
// counts: `go test ./internal/errcopy -run CarriersRatchet -update-carriers`.
var updateCarriers = flag.Bool("update-carriers", false, "rewrite the carriers ratchet baseline")

// updateAllowances rewrites testdata/allowances_baseline.txt with the current
// counts: `go test ./internal/errcopy -run TestCarrierAllowancesRatchet -update-allowances`.
var updateAllowances = flag.Bool("update-allowances", false, "rewrite the carrier allowances ratchet baseline")

// ratchetDirs are the repo-relative layers whose view state must speak
// classified failures (internal/state.Fault), never a raw .Error() string.
// The scan is a ratchet: every known violation is counted, new ones fail the
// test, and shrinking a count without -update-carriers also fails so the
// baseline locks each improvement in.
var ratchetDirs = []string{
	"cmd/whaleisle",
	"internal/store",
	"internal/app",
	"internal/ui",
	"internal/state",
	"internal/hoststate",
	"internal/desktop",
}

// detailOKAllowance and verbatimDiagnosticsAllowance match explicit inline
// allowances for lines that intentionally retain err.Error() behind expandable
// 详情 disclosures, diagnostic log drawers, or non-UI error plumbing.
var (
	detailOKAllowance            = regexp.MustCompile(`//\s*detail-ok:\s*\S`)
	verbatimDiagnosticsAllowance = regexp.MustCompile(`//\s*verbatim-diagnostics\b`)
	carrierAllowance             = regexp.MustCompile(`//\s*(?:detail-ok:\s*\S|verbatim-diagnostics\b)`)
)

// carrierViolation is one assignment, return, or direct UI-state/dialog call
// carrying a failure's own text: x.Err = err.Error(), Err: err.Error(),
// return err.Error(), host.NotifyUser(win, err.Error()), or a fmt string built
// from an error. View-state/snapshot structs must carry *state.Fault or errcopy
// copy, never raw failure wording.
type carrierViolation struct {
	file string
	line int
	rule string // "rawerr", "fmt", or "detail-ok-disallowed"
	text string
}

type carrierAllowanceHit struct {
	file string
	line int
	kind string // "detail-ok" or "verbatim-diagnostics"
	text string
}

func isAppOrUIFile(name string) bool {
	return strings.HasPrefix(name, "internal/app/") || strings.HasPrefix(name, "internal/ui/")
}

func isDefaultCallScanFile(name string) bool {
	return isAppOrUIFile(name) || strings.HasPrefix(name, "cmd/whaleisle/")
}

func buildParentMap(file *ast.File) map[ast.Node]ast.Node {
	parents := map[ast.Node]ast.Node{}
	var stack []ast.Node
	ast.Inspect(file, func(n ast.Node) bool {
		if n == nil {
			if len(stack) > 0 {
				stack = stack[:len(stack)-1]
			}
			return false
		}
		if len(stack) > 0 {
			parents[n] = stack[len(stack)-1]
		}
		stack = append(stack, n)
		return true
	})
	return parents
}

func isDetailFieldName(name string) bool {
	l := strings.ToLower(name)
	return l == "detail" || l == "details" || strings.HasSuffix(l, "detail") || strings.HasSuffix(l, "details")
}

func isLogFieldName(name string) bool {
	l := strings.ToLower(name)
	return l == "log" || strings.HasSuffix(l, "log") || strings.HasPrefix(l, "log") || strings.Contains(l, "diag")
}

func isAllowedDetailLocalName(name string) bool {
	l := strings.ToLower(name)
	return l == "raw" || isDetailFieldName(name) || isLogFieldName(name)
}

func isFmtErrorfCall(call *ast.CallExpr) bool {
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok {
		return false
	}
	pkg, ok := sel.X.(*ast.Ident)
	return ok && pkg.Name == "fmt" && sel.Sel.Name == "Errorf"
}

func enclosingReceiverNames(node ast.Node, parents map[ast.Node]ast.Node) map[string]bool {
	receivers := map[string]bool{}
	for cur := parents[node]; cur != nil; cur = parents[cur] {
		fn, ok := cur.(*ast.FuncDecl)
		if !ok {
			continue
		}
		if fn.Recv != nil {
			for _, field := range fn.Recv.List {
				for _, id := range field.Names {
					receivers[id.Name] = true
				}
			}
		}
		break
	}
	return receivers
}

func isNonReceiverPayloadVar(expr ast.Expr, receivers map[string]bool) bool {
	id, ok := expr.(*ast.Ident)
	if !ok || receivers[id.Name] {
		return false
	}
	switch strings.ToLower(id.Name) {
	case "body", "payload", "resp", "response", "outcome", "record", "entry", "event":
		return true
	}
	return isLogFieldName(id.Name)
}

func exprContainsNode(root ast.Node, target ast.Node) bool {
	found := false
	ast.Inspect(root, func(n ast.Node) bool {
		if found {
			return false
		}
		if n == target {
			found = true
			return false
		}
		return true
	})
	return found
}

// detailOKAllowedInAppOrUI enforces that // detail-ok: in internal/app and
// internal/ui is only used for explicit expandable detail fields (*Detail /
// detail), non-rendered lookup/log variables, wrapped Go errors, or non-view
// JSON/journal payload records — never controller primary error fields
// (loadErr, err) or bare view-body return values.
func detailOKAllowedInAppOrUI(call *ast.CallExpr, parents map[ast.Node]ast.Node) bool {
	receivers := enclosingReceiverNames(call, parents)
	for cur := parents[call]; cur != nil; cur = parents[cur] {
		switch p := cur.(type) {
		case *ast.KeyValueExpr:
			id, ok := p.Key.(*ast.Ident)
			return ok && isDetailFieldName(id.Name)
		case *ast.AssignStmt:
			if len(p.Lhs) != len(p.Rhs) {
				return false
			}
			idx := -1
			for i, rhs := range p.Rhs {
				if exprContainsNode(rhs, call) {
					idx = i
					break
				}
			}
			if idx < 0 {
				return false
			}
			switch lhs := p.Lhs[idx].(type) {
			case *ast.Ident:
				return isAllowedDetailLocalName(lhs.Name)
			case *ast.SelectorExpr:
				if isDetailFieldName(lhs.Sel.Name) || isLogFieldName(lhs.Sel.Name) {
					return true
				}
				if isFmtErrorfCall(call) {
					return true
				}
				if strings.EqualFold(lhs.Sel.Name, "error") && isNonReceiverPayloadVar(lhs.X, receivers) {
					return true
				}
				return false
			default:
				return false
			}
		case *ast.ValueSpec:
			for i, v := range p.Values {
				if exprContainsNode(v, call) && i < len(p.Names) {
					return isAllowedDetailLocalName(p.Names[i].Name)
				}
			}
			return false
		case *ast.CallExpr:
			if sel, ok := p.Fun.(*ast.SelectorExpr); ok {
				if sel.Sel.Name == "SetDetail" || sel.Sel.Name == "SetDetails" {
					return true
				}
				// Continue walking up if call is nested inside a formatting or string helper.
				if isFmtTextCall(sel, true) || isSkippedNonUICall(p) {
					continue
				}
			}
			return false
		case *ast.ReturnStmt:
			return isFmtErrorfCall(call)
		}
	}
	return false
}

// errCarrierInspect flags assignment, composite-literal, return, and call
// values built from an error's own text, honoring explicit inline detail-ok /
// verbatim-diagnostics allowances (with flow restrictions in internal/app and
// internal/ui).
func errCarrierInspect(file *ast.File, fset *token.FileSet, name string, lines []string, out *[]carrierViolation) {
	parents := buildParentMap(file)
	lineText := func(pos token.Pos) string {
		lineNum := fset.Position(pos).Line
		if lineNum >= 1 && lineNum <= len(lines) {
			return lines[lineNum-1]
		}
		return ""
	}
	lineHasVerbatim := func(pos token.Pos) bool {
		return verbatimDiagnosticsAllowance.MatchString(lineText(pos))
	}
	lineHasDetailOK := func(pos token.Pos) bool {
		return detailOKAllowance.MatchString(lineText(pos))
	}
	flagValue := func(pos token.Pos, node ast.Expr, rule string) {
		p := fset.Position(pos)
		var b strings.Builder
		_ = format.Node(&b, fset, node)
		*out = append(*out, carrierViolation{
			file: name, line: p.Line, rule: rule,
			text: strings.TrimSpace(b.String()),
		})
	}
	seen := map[token.Pos]bool{}
	scan := func(e ast.Expr, allowErrorf bool) {
		ast.Inspect(e, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			if isDefaultCallScanFile(name) && isSkippedNonUICall(call) && !(allowErrorf && isFmtErrorfCall(call)) {
				return false
			}
			sel, ok := call.Fun.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			var rule string
			switch {
			case sel.Sel.Name == "Error" && len(call.Args) == 0:
				rule = "rawerr"
			case isFmtTextCall(sel, allowErrorf) && mentionsError(call.Args):
				rule = "fmt"
			}
			if rule == "" {
				return true
			}
			if seen[call.Pos()] {
				return false
			}
			seen[call.Pos()] = true
			if lineHasVerbatim(e.Pos()) || lineHasVerbatim(call.Pos()) {
				return false
			}
			if lineHasDetailOK(e.Pos()) || lineHasDetailOK(call.Pos()) {
				if isAppOrUIFile(name) && !detailOKAllowedInAppOrUI(call, parents) {
					flagValue(call.Pos(), call, "detail-ok-disallowed")
				}
				return false
			}
			flagValue(call.Pos(), call, rule)
			return false
		})
	}
	ast.Inspect(file, func(n ast.Node) bool {
		switch x := n.(type) {
		case *ast.AssignStmt:
			for _, rhs := range x.Rhs {
				scan(rhs, true)
			}
		case *ast.KeyValueExpr:
			scan(x.Value, true)
		case *ast.ValueSpec:
			for _, v := range x.Values {
				scan(v, true)
			}
		case *ast.ReturnStmt:
			for _, res := range x.Results {
				scan(res, false)
			}
		case *ast.CallExpr:
			if isDefaultCallScanFile(name) {
				if isSkippedNonUICall(x) {
					return false
				}
				if len(x.Args) > 0 && !isStandaloneFmtTextCall(x) {
					for _, arg := range x.Args {
						scan(arg, false)
					}
				}
			} else if isUIStateOrDialogCall(x) {
				for _, arg := range x.Args {
					scan(arg, false)
				}
			}
		}
		return true
	})
}

func isStandaloneFmtTextCall(call *ast.CallExpr) bool {
	sel, ok := call.Fun.(*ast.SelectorExpr)
	return ok && isFmtTextCall(sel, true)
}

func isSkippedNonUICall(call *ast.CallExpr) bool {
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok {
		return false
	}
	if isLogReceiver(sel.X) {
		return true
	}
	pkg, ok := sel.X.(*ast.Ident)
	if !ok {
		return false
	}
	switch pkg.Name {
	case "errors", "errcopy", "strings", "bytes", "regexp", "strconv", "unicode", "filepath", "path":
		return true
	case "fmt":
		if sel.Sel.Name == "Errorf" || strings.HasPrefix(sel.Sel.Name, "Print") || strings.HasPrefix(sel.Sel.Name, "Fprint") {
			return true
		}
	case "state":
		if strings.HasPrefix(sel.Sel.Name, "Fault") {
			return true
		}
	}
	return false
}

func isFmtTextCall(sel *ast.SelectorExpr, allowErrorf bool) bool {
	pkg, ok := sel.X.(*ast.Ident)
	if !ok || pkg.Name != "fmt" {
		return false
	}
	switch sel.Sel.Name {
	case "Sprint", "Sprintf", "Sprintln":
		return true
	case "Errorf":
		return allowErrorf
	}
	return false
}

var uiStateSetterNames = map[string]bool{
	"SetError":       true,
	"SetErr":         true,
	"SetFault":       true,
	"SetStatus":      true,
	"SetMessage":     true,
	"SetMsg":         true,
	"SetNotice":      true,
	"SetAlert":       true,
	"SetBanner":      true,
	"SetWarning":     true,
	"SetWarn":        true,
	"SetDetail":      true,
	"SetDetails":     true,
	"SetLastAction":  true,
	"SetHint":        true,
	"SetToast":       true,
	"SetFeedback":    true,
	"SetSummary":     true,
	"SetSubtitle":    true,
	"SetDescription": true,
	"SetCaption":     true,
	"SetText":        true,
	"SetLabel":       true,
	"SetTitle":       true,
	"SetBody":        true,
	"SetContent":     true,
	"SetCopy":        true,
}

var uiDialogDisplayNames = map[string]bool{
	"NotifyUser":       true,
	"Notify":           true,
	"PushNotification": true,
	"SendNotification": true,
	"ShowError":        true,
	"ShowWarning":      true,
	"ShowAlert":        true,
	"ShowNotice":       true,
	"ShowToast":        true,
	"ShowBanner":       true,
	"ShowDialog":       true,
	"ShowMessage":      true,
	"ShowStatus":       true,
	"PushToast":        true,
	"AddToast":         true,
	"Toast":            true,
	"Alert":            true,
	"Banner":           true,
	"ErrorDialog":      true,
	"ConfirmDialog":    true,
	"InfoDialog":       true,
	"WarnDialog":       true,
	"ReportError":      true,
	"DisplayError":     true,
	"PresentError":     true,
	"OpenDialog":       true,
}

func isUIStateOrDialogCall(call *ast.CallExpr) bool {
	if len(call.Args) == 0 {
		return false
	}
	switch fn := call.Fun.(type) {
	case *ast.Ident:
		return uiStateSetterNames[fn.Name] || uiDialogDisplayNames[fn.Name]
	case *ast.SelectorExpr:
		if isLogReceiver(fn.X) {
			return false
		}
		name := fn.Sel.Name
		if uiStateSetterNames[name] || uiDialogDisplayNames[name] {
			return true
		}
		recv := strings.ToLower(selectorTailName(fn.X))
		if recv == "dialog" && (name == "Message" || name == "Error" || name == "Warning" || name == "Info" || name == "Confirm" || name == "Show") {
			return true
		}
		if name == "Show" && (strings.Contains(recv, "toast") || strings.Contains(recv, "dialog") || strings.Contains(recv, "alert") || strings.Contains(recv, "banner") || strings.Contains(recv, "notice") || strings.Contains(recv, "modal") || strings.Contains(recv, "popup") || strings.Contains(recv, "notification")) {
			return true
		}
	}
	return false
}

func isLogReceiver(expr ast.Expr) bool {
	name := strings.ToLower(selectorTailName(expr))
	return name == "log" || name == "slog" || name == "logger"
}

func selectorTailName(expr ast.Expr) string {
	switch x := expr.(type) {
	case *ast.Ident:
		return x.Name
	case *ast.SelectorExpr:
		return x.Sel.Name
	}
	return ""
}

// mentionsError reports whether an argument list builds text from an error:
// an identifier that names an error variable or a nested .Error() call.
// Calls to errcopy.* localized copy helpers are skipped.
func mentionsError(args []ast.Expr) bool {
	found := false
	for _, arg := range args {
		ast.Inspect(arg, func(n ast.Node) bool {
			if found {
				return false
			}
			switch x := n.(type) {
			case *ast.CallExpr:
				if sel, ok := x.Fun.(*ast.SelectorExpr); ok {
					if pkg, ok := sel.X.(*ast.Ident); ok && pkg.Name == "errcopy" {
						return false
					}
					if sel.Sel.Name == "Error" && len(x.Args) == 0 {
						found = true
						return false
					}
				}
			case *ast.Ident:
				l := strings.ToLower(x.Name)
				if l == "err" || strings.HasSuffix(l, "err") || strings.HasPrefix(l, "err") {
					found = true
					return false
				}
			}
			return true
		})
	}
	return found
}

func collectCarrierViolations(t *testing.T) []carrierViolation {
	t.Helper()
	repoRoot := filepath.Join("..", "..")
	var out []carrierViolation
	for _, dir := range ratchetDirs {
		root := filepath.Join(repoRoot, filepath.FromSlash(dir))
		err := filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
			if err != nil {
				return err
			}
			name := d.Name()
			if d.IsDir() {
				if name == "testdata" {
					return filepath.SkipDir
				}
				return nil
			}
			if !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
				return nil
			}
			src, err := os.ReadFile(path)
			if err != nil {
				return fmt.Errorf("read %s: %w", path, err)
			}
			fset := token.NewFileSet()
			file, err := parser.ParseFile(fset, path, src, parser.SkipObjectResolution)
			if err != nil {
				return fmt.Errorf("parse %s: %w", path, err)
			}
			rel, err := filepath.Rel(repoRoot, path)
			if err != nil {
				return err
			}
			lines := strings.Split(string(src), "\n")
			errCarrierInspect(file, fset, filepath.ToSlash(rel), lines, &out)
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	return out
}

func TestCarriersRatchetHonorsInlineAllowances(t *testing.T) {
	src := `package sample

type state struct {
	err    string
	detail string
	log    string
}

func record(err error) state {
	s := state{
		err:    err.Error(),
		detail: err.Error(), // detail-ok: expandable details disclosure
	}
	s.log = err.Error() // verbatim-diagnostics
	return s
}
`
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "sample.go", src, parser.SkipObjectResolution)
	if err != nil {
		t.Fatalf("parse sample: %v", err)
	}
	var out []carrierViolation
	errCarrierInspect(file, fset, "sample.go", strings.Split(src, "\n"), &out)
	if len(out) != 1 || out[0].line != 11 || out[0].rule != "rawerr" {
		t.Fatalf("expected exactly 1 unannotated violation on line 11, got %+v", out)
	}
}

func TestCarriersRatchetReturnAndDirectCallPaths(t *testing.T) {
	src := `package sample

import (
	"fmt"
	"whaleisle/internal/errcopy"
)

func returnRawErr(err error) string {
	return err.Error()
}

func returnFmtErr(err error) string {
	return fmt.Sprintf("failed: %v", err)
}

func returnWrappedErr(err error) error {
	return fmt.Errorf("wrap: %w", err)
}

func returnAllowed(err error) string {
	return err.Error() // detail-ok: diagnostics
}

func directCalls(host interface{ NotifyUser(any, string) }, toast interface{ Show(string) }, sessions interface{ SetLastAction(string) }, err error) {
	host.NotifyUser(nil, err.Error())
	toast.Show(fmt.Sprintf("oops: %v", err))
	sessions.SetLastAction(fmt.Sprintf("ok: %s", errcopy.Sentence(err)))
}
`
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "sample.go", src, parser.SkipObjectResolution)
	if err != nil {
		t.Fatalf("parse sample: %v", err)
	}
	var out []carrierViolation
	errCarrierInspect(file, fset, "sample.go", strings.Split(src, "\n"), &out)
	want := []struct {
		line int
		rule string
	}{
		{line: 9, rule: "rawerr"},
		{line: 13, rule: "fmt"},
		{line: 25, rule: "rawerr"},
		{line: 26, rule: "fmt"},
	}
	if len(out) != len(want) {
		t.Fatalf("got %d violations (%+v), want %d", len(out), out, len(want))
	}
	for i, w := range want {
		if out[i].line != w.line || out[i].rule != w.rule {
			t.Errorf("violation[%d] = {line:%d rule:%s}, want {line:%d rule:%s}", i, out[i].line, out[i].rule, w.line, w.rule)
		}
	}
}

func TestCarriersRatchet(t *testing.T) {
	violations := collectCarrierViolations(t)
	counts := map[string]int{}
	for _, v := range violations {
		counts[v.file+"\t"+v.rule]++
	}
	keys := make([]string, 0, len(counts))
	for k := range counts {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	baselinePath := filepath.Join("testdata", "carriers_baseline.txt")
	if *updateCarriers {
		var b strings.Builder
		for _, k := range keys {
			fmt.Fprintf(&b, "%s\t%d\n", k, counts[k])
		}
		if err := os.MkdirAll("testdata", 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(baselinePath, []byte(b.String()), 0o644); err != nil {
			t.Fatal(err)
		}
		t.Logf("wrote %s with %d entries", baselinePath, len(keys))
		return
	}

	raw, err := os.ReadFile(baselinePath)
	if err != nil {
		t.Fatalf("read baseline: %v (run with -update-carriers to create it)", err)
	}
	baseline := map[string]int{}
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		if line == "" {
			continue
		}
		tab := strings.LastIndex(line, "\t")
		if tab < 0 {
			t.Fatalf("bad baseline line %q", line)
		}
		var n int
		if _, err := fmt.Sscanf(line[tab+1:], "%d", &n); err != nil {
			t.Fatalf("bad baseline line %q: %v", line, err)
		}
		baseline[line[:tab]] = n
	}

	failed := false
	for _, k := range keys {
		base, ok := baseline[k]
		switch {
		case !ok:
			t.Errorf("new raw-error carrier in %s (count %d): view state must carry a classified Fault, not the failure's own text", k, counts[k])
			failed = true
		case counts[k] > base:
			t.Errorf("%s grew: %d > baseline %d — view state must carry a classified Fault, not the failure's own text", k, counts[k], base)
			failed = true
		case counts[k] < base:
			t.Errorf("%s shrank: %d < baseline %d — run `go test ./internal/errcopy -run CarriersRatchet -update-carriers` to lock the improvement in", k, counts[k], base)
			failed = true
		}
	}
	for k := range baseline {
		if _, ok := counts[k]; !ok {
			t.Errorf("%s is clean now — run `go test ./internal/errcopy -run CarriersRatchet -update-carriers` to lock the improvement in", k)
			failed = true
		}
	}
	if failed {
		for _, v := range violations {
			t.Logf("  %s:%d [%s] %s", v.file, v.line, v.rule, v.text)
		}
	}
}

func collectCarrierAllowances(t *testing.T) []carrierAllowanceHit {
	t.Helper()
	repoRoot := filepath.Join("..", "..")
	var out []carrierAllowanceHit
	for _, dir := range ratchetDirs {
		root := filepath.Join(repoRoot, filepath.FromSlash(dir))
		err := filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
			if err != nil {
				return err
			}
			name := d.Name()
			if d.IsDir() {
				if name == "testdata" {
					return filepath.SkipDir
				}
				return nil
			}
			if !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
				return nil
			}
			src, err := os.ReadFile(path)
			if err != nil {
				return fmt.Errorf("read %s: %w", path, err)
			}
			rel, err := filepath.Rel(repoRoot, path)
			if err != nil {
				return err
			}
			relSlash := filepath.ToSlash(rel)
			for i, line := range strings.Split(string(src), "\n") {
				if detailOKAllowance.MatchString(line) {
					out = append(out, carrierAllowanceHit{
						file: relSlash,
						line: i + 1,
						kind: "detail-ok",
						text: strings.TrimSpace(line),
					})
				}
				if verbatimDiagnosticsAllowance.MatchString(line) {
					out = append(out, carrierAllowanceHit{
						file: relSlash,
						line: i + 1,
						kind: "verbatim-diagnostics",
						text: strings.TrimSpace(line),
					})
				}
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	return out
}

func compareRatchetCounts(counts, baseline map[string]int) (newKeys, grewKeys, shrankKeys, cleanKeys []string) {
	keys := make([]string, 0, len(counts))
	for k := range counts {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		base, ok := baseline[k]
		switch {
		case !ok:
			newKeys = append(newKeys, k)
		case counts[k] > base:
			grewKeys = append(grewKeys, k)
		case counts[k] < base:
			shrankKeys = append(shrankKeys, k)
		}
	}
	baseKeys := make([]string, 0, len(baseline))
	for k := range baseline {
		baseKeys = append(baseKeys, k)
	}
	sort.Strings(baseKeys)
	for _, k := range baseKeys {
		if _, ok := counts[k]; !ok {
			cleanKeys = append(cleanKeys, k)
		}
	}
	return newKeys, grewKeys, shrankKeys, cleanKeys
}

func TestCarrierAllowancesRatchet(t *testing.T) {
	hits := collectCarrierAllowances(t)
	counts := map[string]int{}
	for _, h := range hits {
		counts[h.file+"\t"+h.kind]++
	}
	keys := make([]string, 0, len(counts))
	for k := range counts {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	baselinePath := filepath.Join("testdata", "allowances_baseline.txt")
	if *updateAllowances {
		var b strings.Builder
		for _, k := range keys {
			fmt.Fprintf(&b, "%s\t%d\n", k, counts[k])
		}
		if err := os.MkdirAll("testdata", 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(baselinePath, []byte(b.String()), 0o644); err != nil {
			t.Fatal(err)
		}
		t.Logf("wrote %s with %d entries (%d total allowances)", baselinePath, len(keys), len(hits))
		return
	}

	raw, err := os.ReadFile(baselinePath)
	if err != nil {
		t.Fatalf("read allowances baseline: %v (run `go test ./internal/errcopy -run TestCarrierAllowancesRatchet -update-allowances` to create it)", err)
	}
	baseline := map[string]int{}
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		if line == "" {
			continue
		}
		tab := strings.LastIndex(line, "\t")
		if tab < 0 {
			t.Fatalf("bad allowances baseline line %q", line)
		}
		var n int
		if _, err := fmt.Sscanf(line[tab+1:], "%d", &n); err != nil {
			t.Fatalf("bad allowances baseline line %q: %v", line, err)
		}
		baseline[line[:tab]] = n
	}

	newKeys, grewKeys, shrankKeys, cleanKeys := compareRatchetCounts(counts, baseline)
	failed := false
	for _, k := range newKeys {
		t.Errorf("new carrier allowance in %s (count %d): do not add // detail-ok: or // verbatim-diagnostics without review and updating allowances_baseline.txt", k, counts[k])
		failed = true
	}
	for _, k := range grewKeys {
		t.Errorf("%s allowances grew: %d > baseline %d — use *state.Fault or errcopy.Sentence instead of expanding escape hatches", k, counts[k], baseline[k])
		failed = true
	}
	for _, k := range shrankKeys {
		t.Errorf("%s allowances shrank: %d < baseline %d — run `go test ./internal/errcopy -run TestCarrierAllowancesRatchet -update-allowances` to lock the improvement in", k, counts[k], baseline[k])
		failed = true
	}
	for _, k := range cleanKeys {
		t.Errorf("%s allowances are clean now — run `go test ./internal/errcopy -run TestCarrierAllowancesRatchet -update-allowances` to lock the improvement in", k)
		failed = true
	}
	if failed {
		for _, h := range hits {
			t.Logf("  %s:%d [%s] %s", h.file, h.line, h.kind, h.text)
		}
	}
}

func TestCarriersRatchetDefaultCallScanInAppUIAndCmd(t *testing.T) {
	src := `package sample

import (
	"errors"
	"fmt"
	"log"
	"log/slog"
	"strings"
	"whaleisle/internal/errcopy"
	"whaleisle/internal/state"
)

type ctl struct{}

func (c *ctl) finish(notice, errText string) {}
func (c *ctl) botNotificationStatus(msg string) {}

func run(c *ctl, logger interface{ Printf(string, ...any) }, err error) error {
	c.finish("", err.Error())
	c.botNotificationStatus(err.Error())
	c.finish("", fmt.Sprintf("failed: %v", err))
	log.Printf("raw: %s", err.Error())
	slog.Error("raw", "err", err.Error())
	logger.Printf("raw: %s", err.Error())
	_ = strings.Contains(err.Error(), "timeout")
	_ = errcopy.Sentence(err)
	_ = state.FaultOf(err)
	_ = errors.New(err.Error())
	return fmt.Errorf("wrap: %s", err.Error())
}
`
	for _, filename := range []string{
		"internal/app/project/sample.go",
		"internal/ui/projects/sample.go",
		"cmd/whaleisle/sample.go",
	} {
		t.Run(filename, func(t *testing.T) {
			fset := token.NewFileSet()
			file, err := parser.ParseFile(fset, filename, src, parser.SkipObjectResolution)
			if err != nil {
				t.Fatalf("parse %s: %v", filename, err)
			}
			var out []carrierViolation
			errCarrierInspect(file, fset, filename, strings.Split(src, "\n"), &out)
			want := []struct {
				line int
				rule string
			}{
				{line: 19, rule: "rawerr"},
				{line: 20, rule: "rawerr"},
				{line: 21, rule: "fmt"},
			}
			if len(out) != len(want) {
				t.Fatalf("%s: got %d violations (%+v), want %d", filename, len(out), out, len(want))
			}
			for i, w := range want {
				if out[i].line != w.line || out[i].rule != w.rule {
					t.Errorf("%s violation[%d] = {line:%d rule:%s}, want {line:%d rule:%s}", filename, i, out[i].line, out[i].rule, w.line, w.rule)
				}
			}
		})
	}
}

func TestCarriersRatchetDetailOKFlowRestrictionsInAppAndUI(t *testing.T) {
	src := `package sample

import (
	"fmt"
	"whaleisle/internal/errcopy"
)

type failure struct {
	Sentence string
	Detail   string
}

type controller struct {
	loadErr      string
	err          string
	status       string
	statusDetail string
}

func (c *controller) badAndGood(err error) string {
	c.loadErr = err.Error() // detail-ok: misused on primary error field
	c.err = err.Error()     // detail-ok: misused on primary error field
	c.status, c.statusDetail = errcopy.Sentence(err), err.Error() // detail-ok: expandable details disclosure
	raw := err.Error()      // detail-ok: lookup key only
	_ = raw
	_ = failure{Sentence: err.Error()}                         // detail-ok: misused on primary sentence
	_ = failure{Sentence: errcopy.Sentence(err), Detail: err.Error()} // detail-ok: expandable details disclosure
	body := struct{ Error string }{}
	body.Error = err.Error() // detail-ok: JSON API response payload
	outcome := struct{ Error string }{}
	outcome.Error = err.Error() // detail-ok: journaled watch-failure record
	var skinFonts struct{ err error }
	skinFonts.err = fmt.Errorf("font: %w", err) // detail-ok: logged Go error
	return err.Error() // detail-ok: misused bare return as view body
}
`
	for _, filename := range []string{
		"internal/app/project/sample.go",
		"internal/ui/projects/sample.go",
	} {
		t.Run(filename, func(t *testing.T) {
			fset := token.NewFileSet()
			file, err := parser.ParseFile(fset, filename, src, parser.SkipObjectResolution)
			if err != nil {
				t.Fatalf("parse %s: %v", filename, err)
			}
			var out []carrierViolation
			errCarrierInspect(file, fset, filename, strings.Split(src, "\n"), &out)
			wantLines := []int{21, 22, 26, 34}
			if len(out) != len(wantLines) {
				t.Fatalf("%s: got %d violations (%+v), want %d on lines %v", filename, len(out), out, len(wantLines), wantLines)
			}
			for i, line := range wantLines {
				if out[i].line != line || out[i].rule != "detail-ok-disallowed" {
					t.Errorf("%s violation[%d] = {line:%d rule:%s}, want {line:%d rule:detail-ok-disallowed}", filename, i, out[i].line, out[i].rule, line)
				}
			}
		})
	}
}

func TestCarrierAllowancesRatchetDetectsGrowthAndShrink(t *testing.T) {
	baseline := map[string]int{
		"internal/ui/settings/notice.go\tdetail-ok": 1,
		"internal/desktop/bots/a2a.go\tdetail-ok":   2,
	}
	counts := map[string]int{
		"internal/ui/settings/notice.go\tdetail-ok": 2, // grew
		"internal/app/project/legacy.go\tdetail-ok": 1, // new
		"internal/desktop/bots/a2a.go\tdetail-ok":   1, // shrank
	}
	newKeys, grewKeys, shrankKeys, cleanKeys := compareRatchetCounts(counts, baseline)
	if len(newKeys) != 1 || newKeys[0] != "internal/app/project/legacy.go\tdetail-ok" {
		t.Fatalf("newKeys = %v, want [internal/app/project/legacy.go\\tdetail-ok]", newKeys)
	}
	if len(grewKeys) != 1 || grewKeys[0] != "internal/ui/settings/notice.go\tdetail-ok" {
		t.Fatalf("grewKeys = %v, want [internal/ui/settings/notice.go\\tdetail-ok]", grewKeys)
	}
	if len(shrankKeys) != 1 || shrankKeys[0] != "internal/desktop/bots/a2a.go\tdetail-ok" {
		t.Fatalf("shrankKeys = %v, want [internal/desktop/bots/a2a.go\\tdetail-ok]", shrankKeys)
	}
	if len(cleanKeys) != 0 {
		t.Fatalf("cleanKeys = %v, want empty", cleanKeys)
	}
}
