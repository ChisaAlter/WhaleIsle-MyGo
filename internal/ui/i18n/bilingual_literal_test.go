package i18n

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// bilingualLiteralZHFirst matches "中文 / English" inside a string literal.
// bilingualLiteralENFirst matches "English / 中文" inside a string literal.
// One joined string cannot switch with the locale, so both forms are forbidden.
var (
	bilingualLiteralZHFirst = regexp.MustCompile(`\p{Han}[^\n]* */ +[A-Za-z]`)
	bilingualLiteralENFirst = regexp.MustCompile(`[A-Za-z][^\n]* */ +\p{Han}`)
)

// literalTrees are the roots whose copy must come from a catalog key or a
// ZH/EN pair, never from a joined bilingual string.
var literalTrees = []string{"..", filepath.Join("..", "..", "..", "cmd", "whaleisle")}

// literalCatalog reports whether a file is itself the catalog: locales tables
// legitimately hold "edit 修改 / pause 暂停" style text in their ZH fields, and
// guarding them would ban the mechanism instead of the bypass.
func literalCatalog(name string) bool {
	switch {
	case strings.HasSuffix(name, "_test.go"):
		return true
	case name == "locales.go", strings.HasPrefix(name, "catalog_"):
		return true
	case strings.HasPrefix(name, "locales_"), strings.HasSuffix(name, "_locales.go"):
		return true
	}
	return false
}

func isBilingualLiteral(s string) bool {
	return bilingualLiteralZHFirst.MatchString(s) || bilingualLiteralENFirst.MatchString(s)
}

func scanBilingualLiteralViolations(path string, source []byte) ([]string, error) {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, path, source, parser.SkipObjectResolution)
	if err != nil {
		return nil, err
	}
	var hits []string
	ast.Inspect(file, func(n ast.Node) bool {
		lit, ok := n.(*ast.BasicLit)
		if !ok || lit.Kind != token.STRING {
			return true
		}
		val, err := strconv.Unquote(lit.Value)
		if err != nil {
			return true
		}
		if !isBilingualLiteral(val) {
			return true
		}
		lineNum := fset.Position(lit.Pos()).Line
		hits = append(hits, filepath.ToSlash(path)+":"+strconv.Itoa(lineNum)+" keeps a bilingual literal: "+strconv.Quote(val))
		return true
	})
	return hits, nil
}

func TestNoBilingualLiteralStrings(t *testing.T) {
	scanned := 0
	for _, root := range literalTrees {
		err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() {
				if d.Name() == "i18n" || strings.HasPrefix(d.Name(), ".") {
					return filepath.SkipDir
				}
				return nil
			}
			name := d.Name()
			if !strings.HasSuffix(name, ".go") || literalCatalog(name) {
				return nil
			}
			source, err := os.ReadFile(path)
			if err != nil {
				t.Fatalf("read %s: %v", path, err)
			}
			scanned++
			hits, err := scanBilingualLiteralViolations(path, source)
			if err != nil {
				t.Fatalf("parse %s: %v", path, err)
			}
			for _, hit := range hits {
				t.Errorf("%s\n  move the copy into a catalog entry or a ZH/EN pair so it follows the locale", hit)
			}
			return nil
		})
		if err != nil {
			t.Fatalf("walk %s: %v", root, err)
		}
	}
	if scanned == 0 {
		t.Fatal("scanned no source files")
	}
}

func TestScanBilingualLiteralViolations(t *testing.T) {
	src := []byte("package sample\n\n" +
		"var (\n" +
		"\ta = \"打开 / Open\"\n" +
		"\tb = `保存 / Save`\n" +
		"\tc = \"Open / 打开\"\n" +
		"\td = `Close / 关闭`\n" +
		"\te = \"纯中文文案\"\n" +
		"\tf = \"Pure English copy\"\n" +
		"\tg = \"https://example.com/docs\"\n" +
		")\n")
	hits, err := scanBilingualLiteralViolations("sample.go", src)
	if err != nil {
		t.Fatalf("parse sample: %v", err)
	}
	if len(hits) != 4 {
		t.Fatalf("expected 4 bilingual literal violations, got %d: %v", len(hits), hits)
	}
}
