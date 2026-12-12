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
// counts: `go test ./internal/errcopy -run CarriersRatchet -update`.
var updateCarriers = flag.Bool("update-carriers", false, "rewrite the carriers ratchet baseline")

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

// carrierAllowance matches explicit inline allowances for lines that
// intentionally retain err.Error() behind expandable 详情 disclosures,
// diagnostic log drawers, or non-UI error plumbing.
var carrierAllowance = regexp.MustCompile(`//\s*(?:detail-ok:\s*\S|verbatim-diagnostics\b)`)

// carrierViolation is one assignment, return, or direct UI-state/dialog call
// carrying a failure's own text: x.Err = err.Error(), Err: err.Error(),
// return err.Error(), host.NotifyUser(win, err.Error()), or a fmt string built
// from an error. View-state/snapshot structs must carry *state.Fault or errcopy
// copy, never raw failure wording.
type carrierViolation struct {
	file string
	line int
	rule string // "rawerr" for .Error(), "fmt" for Sprintf/Errorf/Sprint of an error
	text string
}

// errCarrierInspect flags assignment, composite-literal, return, and direct
// UI-state/dialog call values built from an error's own text, honoring explicit
// inline detail-ok / verbatim-diagnostics allowances.
func errCarrierInspect(file *ast.File, fset *token.FileSet, name string, lines []string, out *[]carrierViolation) {
	lineAllowed := func(pos token.Pos) bool {
		lineNum := fset.Position(pos).Line
		if lineNum >= 1 && lineNum <= len(lines) {
			return carrierAllowance.MatchString(lines[lineNum-1])
		}
		return false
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
			if !lineAllowed(e.Pos()) && !lineAllowed(call.Pos()) {
				flagValue(call.Pos(), call, rule)
			}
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
			if isUIStateOrDialogCall(x) {
				for _, arg := range x.Args {
					scan(arg, false)
				}
			}
		}
		return true
	})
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
