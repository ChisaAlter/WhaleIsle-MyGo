package i18n

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// renderedCopyRoots are the directory trees whose rendered UI copy is scanned
// recursively. Walking the entire trees ensures newly added UI packages are
// automatically guarded.
var renderedCopyRoots = []string{"..", "../../../cmd/whaleisle"}

// renderedCopyExemptions lists non-painting packages under internal/ui that
// intentionally do not paint user-facing copy.
var renderedCopyExemptions = map[string]string{
	"../design":                 "design tokens only; renders no UI",
	"../design/gen":             "CLI code generator for design tokens",
	"../designguard":            "design literal AST guard package",
	"../settings/failurepolicy": "AST guard helper for settings failures",
	"../toastpolicy":            "AST guard helper prohibiting floating toasts",
}

// visibleCopyExemptions lists packages exempted from TestVisibleCopyIsLocalized
// (while still checked by TestRenderedCopyCarriesNoRawInternals).
var visibleCopyExemptions = map[string]string{
	"../i18n": "translation catalog package holds English entries by design",
}

// rawInternal is a string the transport, the environment or the file system
// wrote. None of it is copy: a gateway envelope, an internal variable, a status
// code, or a path on this machine. Each one has a sentence that says what
// happened, and the raw text belongs in the log or behind a details disclosure.
var rawInternal = regexp.MustCompile(`gateway/|\$DSH_HOME|\$cwd\b|\bHTTP_\d{3}\b|[A-Za-z]:\\|/(?:Users|home)/|\.jsonl\b|\b[A-Z][A-Z0-9]*(?:_[A-Z0-9]+){2,}\b`)

// allowance is the one way a raw string may sit on a painted line: the trailing
// comment says why, and a details-only string says so in its own word.
var allowance = regexp.MustCompile(`//\s*(raw-ok|detail-ok):\s*\S`)

func allowed(line string) bool { return allowance.MatchString(line) }

func uiRelativeDir(path string) string {
	dir := filepath.Dir(path)
	rel, err := filepath.Rel("..", dir)
	if err != nil || strings.HasPrefix(rel, "..") {
		return ""
	}
	if rel == "." {
		return ".."
	}
	return "../" + filepath.ToSlash(rel)
}

func copySourceFiles(t *testing.T, extraExemptions map[string]string) []string {
	t.Helper()
	var files []string
	for _, root := range renderedCopyRoots {
		err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() {
				if d.Name() == "testdata" || (strings.HasPrefix(d.Name(), ".") && d.Name() != "." && d.Name() != "..") {
					return filepath.SkipDir
				}
				return nil
			}
			name := d.Name()
			if !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
				return nil
			}
			if uiDir := uiRelativeDir(path); uiDir != "" {
				if renderedCopyExemptions[uiDir] != "" || extraExemptions[uiDir] != "" {
					return nil
				}
			}
			files = append(files, filepath.ToSlash(path))
			return nil
		})
		if err != nil {
			t.Fatalf("walk %s: %v", root, err)
		}
	}
	sort.Strings(files)
	return files
}

func TestAllUIPackagesCoveredByRenderedCopyGuard(t *testing.T) {
	uiRoot := ".."
	prodDirs := map[string]bool{}
	err := filepath.WalkDir(uiRoot, func(p string, d fs.DirEntry, err error) error {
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
	if len(prodDirs) == 0 {
		t.Fatal("found no production packages under internal/ui")
	}

	var stale []string
	for dir, reason := range renderedCopyExemptions {
		if strings.TrimSpace(reason) == "" {
			stale = append(stale, dir+" (empty reason)")
		} else if !prodDirs[dir] {
			stale = append(stale, dir+" (no production .go files)")
		}
	}
	for dir, reason := range visibleCopyExemptions {
		if strings.TrimSpace(reason) == "" {
			stale = append(stale, dir+" (empty visibleCopyExemptions reason)")
		} else if !prodDirs[dir] {
			stale = append(stale, dir+" (no production .go files)")
		}
	}
	sort.Strings(stale)
	if len(stale) > 0 {
		t.Fatalf("stale rendered copy exemptions: %v", stale)
	}
}

var (
	rawInternalUIFuncs = map[string]bool{
		"Text": true, "RichText": true, "Button": true, "ButtonBase": true,
	}
	rawInternalCossFuncs = map[string]bool{
		"Button": true, "Alert": true, "FieldError": true,
		"Checkbox": true, "Switch": true, "Label": true,
		"FieldDescription": true, "Fieldset": true, "Badge": true,
	}
	rawInternalPagekitFuncs = map[string]bool{
		"Title": true, "SectionTitle": true, "Strong": true, "Body": true,
		"Muted": true, "Caption": true, "Danger": true, "Header": true,
		"Section": true, "Back": true, "Note": true, "Fault": true,
		"FaultSentence": true, "SkeletonRows": true,
	}
	rawInternalAttrMethods = map[string]bool{
		"Label": true, "Description": true, "Placeholder": true, "Tooltip": true,
	}
	rawInternalCopyHelpers = map[string]bool{
		"providerCopy": true, "marketText": true, "usageText": true,
		"voiceText": true, "settingsText": true, "directoryPickerText": true,
		"lifecycleText": true, "Register": true,
	}
)

func isRawInternalCall(call *ast.CallExpr) bool {
	switch fn := call.Fun.(type) {
	case *ast.Ident:
		return rawInternalCopyHelpers[fn.Name]
	case *ast.SelectorExpr:
		name := fn.Sel.Name
		if rawInternalAttrMethods[name] && len(call.Args) == 1 {
			return true
		}
		if name == "Item" && len(call.Args) == 1 {
			return true
		}
		if pkg, ok := fn.X.(*ast.Ident); ok {
			switch pkg.Name {
			case "ui":
				return rawInternalUIFuncs[name]
			case "coss":
				return rawInternalCossFuncs[name]
			case "pagekit":
				return rawInternalPagekitFuncs[name]
			case "widgets":
				return name == "Alert"
			case "i18n":
				return name == "Register"
			}
		}
	}
	return false
}

func scanRawInternalViolations(path string, source []byte) ([]string, error) {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, path, source, parser.SkipObjectResolution)
	if err != nil {
		return nil, err
	}
	lines := strings.Split(string(source), "\n")
	lineAllowed := func(pos token.Pos) bool {
		lineNum := fset.Position(pos).Line
		if lineNum >= 1 && lineNum <= len(lines) {
			return allowed(lines[lineNum-1])
		}
		return false
	}
	reported := map[token.Pos]bool{}
	var hits []string
	checkExpr := func(ownerPos token.Pos, expr ast.Expr) {
		ast.Inspect(expr, func(sub ast.Node) bool {
			if _, isFn := sub.(*ast.FuncLit); isFn {
				return false
			}
			lit, ok := sub.(*ast.BasicLit)
			if !ok || lit.Kind != token.STRING {
				return true
			}
			if reported[lit.Pos()] {
				return true
			}
			val, err := strconv.Unquote(lit.Value)
			if err != nil || !rawInternal.MatchString(val) {
				return true
			}
			if lineAllowed(ownerPos) || lineAllowed(lit.Pos()) {
				return true
			}
			reported[lit.Pos()] = true
			lineNum := fset.Position(lit.Pos()).Line
			hits = append(hits, filepath.ToSlash(path)+":"+strconv.Itoa(lineNum)+" paints an internal string: "+strconv.Quote(val))
			return true
		})
	}
	ast.Inspect(file, func(n ast.Node) bool {
		switch node := n.(type) {
		case *ast.CallExpr:
			if !isRawInternalCall(node) {
				return true
			}
			for _, arg := range node.Args {
				checkExpr(node.Pos(), arg)
			}
		case *ast.CompositeLit:
			isCossOpts := false
			if sel, ok := node.Type.(*ast.SelectorExpr); ok {
				if pkg, ok := sel.X.(*ast.Ident); ok && pkg.Name == "coss" && strings.HasSuffix(sel.Sel.Name, "Options") {
					isCossOpts = true
				}
			}
			for _, elt := range node.Elts {
				kv, ok := elt.(*ast.KeyValueExpr)
				if !ok {
					continue
				}
				key, ok := kv.Key.(*ast.Ident)
				if !ok {
					continue
				}
				if key.Name == "Message" || (isCossOpts && (key.Name == "Label" || key.Name == "Description" || key.Name == "Placeholder")) {
					checkExpr(kv.Pos(), kv.Value)
				}
			}
		}
		return true
	})
	return hits, nil
}

func TestRenderedCopyCarriesNoRawInternals(t *testing.T) {
	files := copySourceFiles(t, nil)
	if len(files) == 0 {
		t.Fatal("scanned no source files")
	}
	for _, path := range files {
		source, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read %s: %v", path, err)
		}
		hits, err := scanRawInternalViolations(path, source)
		if err != nil {
			t.Fatalf("parse %s: %v", path, err)
		}
		for _, hit := range hits {
			t.Errorf("%s\n  write the sentence a person acts on (zh and en), keep the raw text for the log, or put it behind a details disclosure and mark the line // detail-ok: <where it shows>", hit)
		}
	}
}

var (
	reLowerWord = regexp.MustCompile(`[a-z]{2,}`)
	reKebabID   = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)+`)
	reAlphaWord = regexp.MustCompile(`[A-Za-z]{2,}`)
)

func englishSentence(text string) bool {
	if len(text) < 4 {
		return false
	}
	if strings.ContainsFunc(text, func(r rune) bool { return r >= 0x2E80 }) {
		return false
	}
	if !reLowerWord.MatchString(text) || !strings.ContainsAny(text, " \t\n") {
		return false
	}
	if reKebabID.MatchString(text) {
		return false
	}
	words := 0
	for _, word := range strings.Fields(text) {
		if reAlphaWord.MatchString(strings.Trim(word, `.,;:!?()"'…·`)) {
			words++
		}
	}
	return words >= 2
}

type visibleLiteral struct {
	text string
	pos  token.Pos
}

// extractVisibleLiteral returns the string literal painted by expr when expr is
// a direct string literal, a pure string concatenation (+), or
// fmt.Sprintf("<format>", ...).
func extractVisibleLiteral(expr ast.Expr) (string, token.Pos, bool) {
	switch e := expr.(type) {
	case *ast.ParenExpr:
		return extractVisibleLiteral(e.X)
	case *ast.BasicLit:
		if e.Kind == token.STRING {
			s, err := strconv.Unquote(e.Value)
			if err == nil {
				return s, e.Pos(), true
			}
		}
	case *ast.BinaryExpr:
		if e.Op != token.ADD {
			return "", token.NoPos, false
		}
		ls, lpos, lok := extractVisibleLiteral(e.X)
		rs, _, rok := extractVisibleLiteral(e.Y)
		if lok && rok {
			return ls + rs, lpos, true
		}
	case *ast.CallExpr:
		sel, ok := e.Fun.(*ast.SelectorExpr)
		if !ok || len(e.Args) == 0 {
			return "", token.NoPos, false
		}
		pkg, ok := sel.X.(*ast.Ident)
		if !ok || pkg.Name != "fmt" || sel.Sel.Name != "Sprintf" {
			return "", token.NoPos, false
		}
		return extractVisibleLiteral(e.Args[0])
	}
	return "", token.NoPos, false
}

// extractVisibleLiterals returns all maximal literal segments painted by expr,
// including direct literals, fmt.Sprintf format strings, and literal operands
// inside string concatenation (+) expressions (e.g. "Expand JSON " + path).
func extractVisibleLiterals(expr ast.Expr) []visibleLiteral {
	if s, pos, ok := extractVisibleLiteral(expr); ok {
		return []visibleLiteral{{text: s, pos: pos}}
	}
	switch e := expr.(type) {
	case *ast.ParenExpr:
		return extractVisibleLiterals(e.X)
	case *ast.BinaryExpr:
		if e.Op != token.ADD {
			return nil
		}
		var out []visibleLiteral
		out = append(out, extractVisibleLiterals(e.X)...)
		out = append(out, extractVisibleLiterals(e.Y)...)
		return out
	case *ast.CallExpr:
		sel, ok := e.Fun.(*ast.SelectorExpr)
		if !ok || len(e.Args) == 0 {
			return nil
		}
		pkg, ok := sel.X.(*ast.Ident)
		if !ok || pkg.Name != "fmt" || sel.Sel.Name != "Sprintf" {
			return nil
		}
		return extractVisibleLiterals(e.Args[0])
	}
	return nil
}

var (
	visibleCossFuncArgs = map[string][]int{
		"Button":           {1},
		"Alert":            {1, 2},
		"FieldError":       {1},
		"Checkbox":         {2},
		"Switch":           {2},
		"Label":            {1},
		"FieldDescription": {1},
		"Fieldset":         {1},
		"Badge":            {1},
	}
	visiblePagekitFuncArgs = map[string][]int{
		"Title":         {1},
		"SectionTitle":  {1},
		"Strong":        {1},
		"Body":          {1},
		"Muted":         {1},
		"Caption":       {1},
		"Danger":        {1},
		"Header":        {1, 2},
		"Section":       {1},
		"Back":          {1},
		"Note":          {2, 3},
		"Fault":         {1, 3},
		"FaultSentence": {1, 2, 3},
		"SkeletonRows":  {2},
	}
	visibleAttrMethods = map[string]bool{
		"Label":       true,
		"Tooltip":     true,
		"Placeholder": true,
		"Description": true,
	}
	visibleCossOptionFields = map[string]bool{
		"Label":       true,
		"Placeholder": true,
		"Description": true,
	}
)

// scanVisibleCopyViolations parses Go source and reports unlocalized English
// literals, string concatenations, or fmt.Sprintf format strings passed to
// ui.Text, ui.Button, ui.Span{Text: ...}, coss.* controls and options,
// pagekit.* text helpers (excluding pagekit.Code), menu.Item, and chained
// .Label/.Tooltip/.Placeholder/.Description calls.
func scanVisibleCopyViolations(path string, source []byte) ([]string, error) {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, path, source, parser.SkipObjectResolution)
	if err != nil {
		return nil, err
	}
	lines := strings.Split(string(source), "\n")
	lineAllowed := func(pos token.Pos) bool {
		lineNum := fset.Position(pos).Line
		if lineNum >= 1 && lineNum <= len(lines) {
			return allowed(lines[lineNum-1])
		}
		return false
	}
	var hits []string
	check := func(callPos token.Pos, expr ast.Expr) {
		for _, lit := range extractVisibleLiterals(expr) {
			if !englishSentence(lit.text) {
				continue
			}
			if lineAllowed(callPos) || lineAllowed(lit.pos) {
				continue
			}
			lineNum := fset.Position(lit.pos).Line
			hits = append(hits, filepath.ToSlash(path)+":"+strconv.Itoa(lineNum)+" paints English in the Chinese interface: "+strconv.Quote(lit.text))
		}
	}
	checkArgs := func(call *ast.CallExpr, idxs []int) {
		for _, idx := range idxs {
			if idx < len(call.Args) {
				check(call.Pos(), call.Args[idx])
			}
		}
	}
	ast.Inspect(file, func(n ast.Node) bool {
		switch node := n.(type) {
		case *ast.CallExpr:
			sel, ok := node.Fun.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			name := sel.Sel.Name
			if visibleAttrMethods[name] && len(node.Args) == 1 {
				check(node.Pos(), node.Args[0])
				return true
			}
			if name == "Item" && len(node.Args) == 1 {
				check(node.Pos(), node.Args[0])
				return true
			}
			pkg, ok := sel.X.(*ast.Ident)
			if !ok {
				return true
			}
			switch pkg.Name {
			case "ui":
				if (name == "Text" || name == "Button") && len(node.Args) >= 2 {
					check(node.Pos(), node.Args[1])
				}
			case "coss":
				if idxs := visibleCossFuncArgs[name]; len(idxs) > 0 {
					checkArgs(node, idxs)
				}
			case "pagekit":
				if idxs := visiblePagekitFuncArgs[name]; len(idxs) > 0 {
					checkArgs(node, idxs)
				}
			}
		case *ast.CompositeLit:
			sel, ok := node.Type.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			pkg, ok := sel.X.(*ast.Ident)
			if !ok {
				return true
			}
			switch {
			case pkg.Name == "ui" && sel.Sel.Name == "Span":
				for _, elt := range node.Elts {
					kv, ok := elt.(*ast.KeyValueExpr)
					if !ok {
						continue
					}
					if key, ok := kv.Key.(*ast.Ident); ok && key.Name == "Text" {
						check(node.Pos(), kv.Value)
					}
				}
			case pkg.Name == "coss" && strings.HasSuffix(sel.Sel.Name, "Options"):
				for _, elt := range node.Elts {
					kv, ok := elt.(*ast.KeyValueExpr)
					if !ok {
						continue
					}
					if key, ok := kv.Key.(*ast.Ident); ok && visibleCossOptionFields[key.Name] {
						check(kv.Pos(), kv.Value)
					}
				}
			}
		}
		return true
	})
	return hits, nil
}

func TestVisibleCopyIsLocalized(t *testing.T) {
	files := copySourceFiles(t, visibleCopyExemptions)
	if len(files) == 0 {
		t.Fatal("scanned no source files")
	}
	for _, path := range files {
		source, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read %s: %v", path, err)
		}
		hits, err := scanVisibleCopyViolations(path, source)
		if err != nil {
			t.Fatalf("parse %s: %v", path, err)
		}
		for _, hit := range hits {
			t.Errorf("%s\n  wrap the words in the page's copy helper with a zh and an en sentence, or pass a localized key when the text is not this shell's own", hit)
		}
	}
}

func TestVisibleCopyCatchesUnlocalizedSprintf(t *testing.T) {
	src := []byte(`package sample

import (
	"fmt"
	"github.com/egoist/mygo/ui"
)

func render(c *ui.Context, n int) {
	ui.Text(c, fmt.Sprintf("%d workstreams with reports", n))
	ui.Button(c, fmt.Sprintf("Open %d pending items", n))
	_ = ui.Span{Text: fmt.Sprintf("Live phase: %s · Rounds started: %d", "run", n)}
	ui.Text(c, fmt.Sprintf(tr("共 %d 项", "%d items"), n))
	ui.Button(c, fmt.Sprintf("%d items remaining", n)) // raw-ok: deliberate test exemption
}
`)
	hits, err := scanVisibleCopyViolations("sample.go", src)
	if err != nil {
		t.Fatalf("parse sample: %v", err)
	}
	if len(hits) != 3 {
		t.Fatalf("expected 3 violations (Text, Button, Span with unlocalized fmt.Sprintf), got %d: %v", len(hits), hits)
	}
}

func TestVisibleCopyCatchesCossPagekitMenuAndAttrs(t *testing.T) {
	src := []byte(`package sample

import (
	"github.com/egoist/mygo/ui"
	"whaleisle/internal/ui/coss"
	"whaleisle/internal/ui/pagekit"
)

func render(c *ui.Context, menu *ui.Menu, on *bool, path string) {
	coss.Button(c, "Copy value", coss.ButtonOptions{Label: "Copy JSON"}).Label("Expand JSON " + path)
	coss.Alert(c, "Sync failed", "Check your network", coss.AlertOptions{})
	coss.FieldError(c, "Invalid port")
	coss.Checkbox(c, on, "Auto connect", coss.CheckOptions{})
	coss.Switch(c, on, "Dark mode", coss.CheckOptions{})
	pagekit.Title(c, "Recent jobs")
	pagekit.Code(c, "npm run build")
	menu.Item("Refresh applications")
	ui.Box(c).Tooltip("Show details").Placeholder("Enter value").Description("Optional note")
	coss.Button(c, "AI Office", coss.ButtonOptions{}) // raw-ok: product brand name
}
`)
	hits, err := scanVisibleCopyViolations("sample.go", src)
	if err != nil {
		t.Fatalf("parse sample: %v", err)
	}
	// Expected:
	// 1. coss.Button("Copy value")
	// 2. ButtonOptions{Label: "Copy JSON"}
	// 3. .Label("Expand JSON " + path)
	// 4. coss.Alert title "Sync failed"
	// 5. coss.Alert desc "Check your network"
	// 6. coss.FieldError("Invalid port")
	// 7. coss.Checkbox("Auto connect")
	// 8. coss.Switch("Dark mode")
	// 9. pagekit.Title("Recent jobs") (pagekit.Code excluded!)
	// 10. menu.Item("Refresh applications")
	// 11. .Tooltip("Show details")
	// 12. .Placeholder("Enter value")
	// 13. .Description("Optional note")
	// (coss.Button "AI Office" exempted via // raw-ok:)
	if len(hits) != 13 {
		t.Fatalf("expected 13 violations, got %d:\n%s", len(hits), strings.Join(hits, "\n"))
	}
}

func TestRawInternalsCatchesMultilineCossAndPagekit(t *testing.T) {
	src := []byte(`package sample

import (
	"github.com/egoist/mygo/ui"
	"whaleisle/internal/ui/coss"
	"whaleisle/internal/ui/pagekit"
)

func render(c *ui.Context) {
	coss.Alert(
		c,
		"Connection failed",
		"gateway/upstream returned HTTP_502",
		coss.AlertOptions{},
	)
	pagekit.Muted(
		c,
		"Read C:\\Users\\alice\\session.jsonl",
	)
	coss.Button(
		c,
		"Open $DSH_HOME", // raw-ok: deliberate test exemption
		coss.ButtonOptions{},
	)
}
`)
	hits, err := scanRawInternalViolations("sample.go", src)
	if err != nil {
		t.Fatalf("parse sample: %v", err)
	}
	if len(hits) != 2 {
		t.Fatalf("expected 2 multiline raw internal violations, got %d:\n%s", len(hits), strings.Join(hits, "\n"))
	}
}
