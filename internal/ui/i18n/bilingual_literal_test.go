package i18n

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"whaleisle/internal/guardscope"
)

// bilingualLiteralZHFirst matches "中文 / English" inside a string literal.
// bilingualLiteralENFirst matches "English / 中文" inside a string literal.
// One joined string cannot switch with the locale, so both forms are forbidden.
var (
	bilingualLiteralZHFirst = regexp.MustCompile(`\p{Han}[^\n]* */ +[A-Za-z]`)
	bilingualLiteralENFirst = regexp.MustCompile(`\b[A-Za-z]{2,}[A-Za-z0-9 .,'"-]* +/ +\p{Han}`)
)

// bilingualLiteralSkipDirs lists packages excluded from bilingual literal checks.
var bilingualLiteralSkipDirs = map[string]string{
	"internal/ui/i18n": "translation catalog package holds bilingual entries by design",
}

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
	repoRoot, err := guardscope.RepoRoot()
	if err != nil {
		t.Fatal(err)
	}
	files, err := guardscope.UIFiles(repoRoot, guardscope.UIFileOptions{
		SkipDirs: bilingualLiteralSkipDirs,
	})
	if err != nil {
		t.Fatalf("discover UI files: %v", err)
	}
	scanned := 0
	for _, gf := range files {
		if literalCatalog(path.Base(gf.Rel)) {
			continue
		}
		source, err := os.ReadFile(gf.Path)
		if err != nil {
			t.Fatalf("read %s: %v", gf.Rel, err)
		}
		scanned++
		hits, err := scanBilingualLiteralViolations(gf.Rel, source)
		if err != nil {
			t.Fatalf("parse %s: %v", gf.Rel, err)
		}
		for _, hit := range hits {
			t.Errorf("%s\n  move the copy into a catalog entry or a ZH/EN pair so it follows the locale", hit)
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
		"\th = \"显示 %d / 共 %s 个路径\"\n" +
		"\ti = \"复制整个 attachments/ 目录\"\n" +
		"\tj = \"请输入以 http:// 或 https:// 开头的地址\"\n" +
		")\n")
	hits, err := scanBilingualLiteralViolations("sample.go", src)
	if err != nil {
		t.Fatalf("parse sample: %v", err)
	}
	if len(hits) != 4 {
		t.Fatalf("expected 4 bilingual literal violations, got %d: %v", len(hits), hits)
	}
}
