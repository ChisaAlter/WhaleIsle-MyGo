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

// renderedCall matches the calls that put a string in front of a person: a body
// of text, a control label, a help string, or a catalog entry.
var renderedCall = regexp.MustCompile(`ui\.(?:Text|RichText|Button|ButtonBase)\(|\.(?:Label|Description|Placeholder|Tooltip)\(|(?:providerCopy|marketText|usageText|voiceText|settingsText|directoryPickerText|lifecycleText)\(|i18n\.Register\(|Register\(|widgets\.Alert\(|\bMessage:`)

// rawInternal is a string the transport, the environment or the file system
// wrote. None of it is copy: a gateway envelope, an internal variable, a status
// code, or a path on this machine. Each one has a sentence that says what
// happened, and the raw text belongs in the log or behind a details disclosure.
var rawInternal = regexp.MustCompile(`gateway/|\$DSH_HOME|\$cwd\b|\bHTTP_\d{3}\b|"?[A-Za-z]:\\\\|/(?:Users|home)/|\.jsonl\b|\b[A-Z][A-Z0-9]*(?:_[A-Z0-9]+){2,}\b`)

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

func mayContainRenderedRawInternal(line string) bool {
	if !strings.Contains(line, "(") && !strings.Contains(line, "Message:") {
		return false
	}
	return strings.ContainsAny(line, "/$_\\") || strings.Contains(line, ".jsonl")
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
		for index, line := range strings.Split(string(source), "\n") {
			if !mayContainRenderedRawInternal(line) {
				continue
			}
			if !renderedCall.MatchString(line) || !rawInternal.MatchString(line) || allowed(line) {
				continue
			}
			t.Errorf("%s:%d paints an internal string: %s\n  write the sentence a person acts on (zh and en), keep the raw text for the log, or put it behind a details disclosure and mark the line // detail-ok: <where it shows>",
				path, index+1, strings.TrimSpace(line))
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
	return words >= 3
}

// extractVisibleLiteral returns the string literal painted by expr when expr is
// either a direct string literal or fmt.Sprintf("<format>", ...).
func extractVisibleLiteral(expr ast.Expr) (string, token.Pos, bool) {
	switch e := expr.(type) {
	case *ast.BasicLit:
		if e.Kind == token.STRING {
			s, err := strconv.Unquote(e.Value)
			if err == nil {
				return s, e.Pos(), true
			}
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
		if lit, ok := e.Args[0].(*ast.BasicLit); ok && lit.Kind == token.STRING {
			s, err := strconv.Unquote(lit.Value)
			if err == nil {
				return s, lit.Pos(), true
			}
		}
	}
	return "", token.NoPos, false
}

// scanVisibleCopyViolations parses Go source and reports unlocalized English
// literals or fmt.Sprintf format strings passed to ui.Text, ui.Button, or
// ui.Span{Text: ...}.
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
		text, litPos, ok := extractVisibleLiteral(expr)
		if !ok || !englishSentence(text) {
			return
		}
		if lineAllowed(callPos) || lineAllowed(litPos) {
			return
		}
		lineNum := fset.Position(litPos).Line
		hits = append(hits, filepath.ToSlash(path)+":"+strconv.Itoa(lineNum)+" paints English in the Chinese interface: "+strconv.Quote(text))
	}
	ast.Inspect(file, func(n ast.Node) bool {
		switch node := n.(type) {
		case *ast.CallExpr:
			sel, ok := node.Fun.(*ast.SelectorExpr)
			if !ok || len(node.Args) < 2 {
				return true
			}
			pkg, ok := sel.X.(*ast.Ident)
			if !ok || pkg.Name != "ui" {
				return true
			}
			if sel.Sel.Name == "Text" || sel.Sel.Name == "Button" {
				check(node.Pos(), node.Args[1])
			}
		case *ast.CompositeLit:
			sel, ok := node.Type.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			pkg, ok := sel.X.(*ast.Ident)
			if !ok || pkg.Name != "ui" || sel.Sel.Name != "Span" {
				return true
			}
			for _, elt := range node.Elts {
				kv, ok := elt.(*ast.KeyValueExpr)
				if !ok {
					continue
				}
				if key, ok := kv.Key.(*ast.Ident); ok && key.Name == "Text" {
					check(node.Pos(), kv.Value)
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
