package designguard

import (
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// counts are a file's design literals.
type counts struct {
	Colors  int `json:"colors"`
	Metrics int `json:"metrics"`
}

var (
	hexString = regexp.MustCompile(`^#[0-9a-fA-F]{3,8}$`)
	rgbString = regexp.MustCompile(`^rgba?\(`)
	// metricMethods take radii and spacing: a number literal there is a
	// metric that belongs to design tokens.
	metricMethods = map[string]bool{
		"Radius": true, "Padding": true, "PaddingX": true, "PaddingY": true,
		"Gap": true, "GapX": true, "GapY": true, "Margin": true, "MarginX": true, "MarginY": true,
	}
	colorFuncs = map[string]bool{"RGB": true, "RGBA": true, "Hex": true}
)

// scan counts the design literals of one Go file.
func scan(path string) (counts, error) {
	var n counts
	fs := token.NewFileSet()
	f, err := parser.ParseFile(fs, path, nil, parser.ParseComments)
	if err != nil {
		return n, err
	}
	for _, cg := range f.Comments {
		if strings.Contains(cg.Text(), "Code generated") {
			return counts{}, nil
		}
	}
	uiAliases, dotUI := collectMyGoUIAliases(f)
	ast.Inspect(f, func(node ast.Node) bool {
		switch x := node.(type) {
		case *ast.CallExpr:
			if sel, ok := x.Fun.(*ast.SelectorExpr); ok {
				if id, ok := sel.X.(*ast.Ident); ok && uiAliases[id.Name] && colorFuncs[sel.Sel.Name] {
					n.Colors++
					return false // its string argument is the same color
				}
				if metricMethods[sel.Sel.Name] {
					for _, a := range x.Args {
						if lit, ok := a.(*ast.BasicLit); ok && (lit.Kind == token.INT || lit.Kind == token.FLOAT) {
							if v, err := strconv.ParseFloat(lit.Value, 64); err == nil && v != 0 {
								n.Metrics++
							}
						}
					}
				}
			} else if dotUI {
				if id, ok := x.Fun.(*ast.Ident); ok && colorFuncs[id.Name] {
					n.Colors++
					return false
				}
			}
		case *ast.CompositeLit:
			if sel, ok := x.Type.(*ast.SelectorExpr); ok && sel.Sel.Name == "Color" {
				if id, ok := sel.X.(*ast.Ident); ok && uiAliases[id.Name] && len(x.Elts) > 0 {
					n.Colors++
				}
			} else if dotUI {
				if id, ok := x.Type.(*ast.Ident); ok && id.Name == "Color" && len(x.Elts) > 0 {
					n.Colors++
				}
			}
		case *ast.BasicLit:
			if x.Kind == token.STRING {
				if s, err := strconv.Unquote(x.Value); err == nil && (hexString.MatchString(s) || rgbString.MatchString(s)) {
					n.Colors++
				}
			}
		}
		return true
	})
	return n, nil
}

func collectMyGoUIAliases(f *ast.File) (aliases map[string]bool, dotImport bool) {
	aliases = map[string]bool{}
	for _, spec := range f.Imports {
		p, err := strconv.Unquote(spec.Path.Value)
		if err != nil || p != mygoUIImportPath {
			continue
		}
		if spec.Name == nil {
			aliases["ui"] = true
			continue
		}
		switch spec.Name.Name {
		case "_":
			// Blank import cannot be referenced.
		case ".":
			dotImport = true
		default:
			aliases[spec.Name.Name] = true
		}
	}
	return aliases, dotImport
}

const mygoUIImportPath = "github.com/egoist/mygo/ui"

type guardFile struct {
	path string
	rel  string
}

// fileImportsPackage reports whether the Go source file at path imports pkgPath.
func fileImportsPackage(path, pkgPath string) (bool, error) {
	fs := token.NewFileSet()
	f, err := parser.ParseFile(fs, path, nil, parser.ImportsOnly)
	if err != nil {
		return false, err
	}
	for _, spec := range f.Imports {
		p, err := strconv.Unquote(spec.Path.Value)
		if err == nil && p == pkgPath {
			return true, nil
		}
	}
	return false, nil
}

// collectGuardFiles returns all non-test Go files in internal/ui (including
// internal/ui/coss, excluding internal/ui/design, internal/ui/designguard, and
// testdata) plus all non-test Go files anywhere else in the repository that
// import github.com/egoist/mygo/ui (covering cmd/whaleisle, internal/desktop/*,
// etc.), keyed by repo-relative POSIX slash paths.
func collectGuardFiles(t *testing.T) []guardFile {
	t.Helper()
	repoRoot := filepath.Join("..", "..", "..")
	files, err := collectGuardFilesFromRoot(repoRoot)
	if err != nil {
		t.Fatal(err)
	}
	return files
}

func collectGuardFilesFromRoot(repoRoot string) ([]guardFile, error) {
	skipDirs := map[string]bool{
		".git":                    true,
		"third_party":             true,
		"node_modules":            true,
		"tmp":                     true,
		"reference":               true,
		"native":                  true,
		"assets":                  true,
		"resources":               true,
		"docs":                    true,
		"internal/ui/design":      true,
		"internal/ui/designguard": true,
	}

	var files []guardFile
	err := filepath.WalkDir(repoRoot, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(repoRoot, path)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if d.IsDir() {
			if rel == "." {
				return nil
			}
			if skipDirs[rel] || d.Name() == "testdata" {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(rel, ".go") || strings.HasSuffix(rel, "_test.go") {
			return nil
		}
		if !strings.HasPrefix(rel, "internal/ui/") {
			ok, err := fileImportsPackage(path, mygoUIImportPath)
			if err != nil {
				return err
			}
			if !ok {
				return nil
			}
		}
		files = append(files, guardFile{path: path, rel: rel})
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Slice(files, func(i, j int) bool { return files[i].rel < files[j].rel })
	return files, nil
}

// walk counts every scanned Go file in internal/ui (outside design/designguard)
// and UI-importing cmd/whaleisle files.
func walk(t *testing.T) map[string]counts {
	t.Helper()
	out := map[string]counts{}
	for _, gf := range collectGuardFiles(t) {
		n, err := scan(gf.path)
		if err != nil {
			t.Fatal(err)
		}
		if n != (counts{}) {
			out[gf.rel] = n
		}
	}
	return out
}

func compareRatchet(got, base map[string]counts) (grew, shrank []string) {
	files := make([]string, 0, len(got))
	for f := range got {
		files = append(files, f)
	}
	sort.Strings(files)
	for _, f := range files {
		g, b := got[f], base[f]
		if g.Colors > b.Colors || g.Metrics > b.Metrics {
			grew = append(grew, f+": colors "+strconv.Itoa(b.Colors)+"→"+strconv.Itoa(g.Colors)+", metrics "+strconv.Itoa(b.Metrics)+"→"+strconv.Itoa(g.Metrics))
		}
	}
	baseFiles := make([]string, 0, len(base))
	for f := range base {
		baseFiles = append(baseFiles, f)
	}
	sort.Strings(baseFiles)
	for _, f := range baseFiles {
		b := base[f]
		if g := got[f]; g.Colors < b.Colors || g.Metrics < b.Metrics {
			shrank = append(shrank, f+": colors "+strconv.Itoa(b.Colors)+"→"+strconv.Itoa(g.Colors)+", metrics "+strconv.Itoa(b.Metrics)+"→"+strconv.Itoa(g.Metrics))
		}
	}
	return grew, shrank
}

const baselinePath = "testdata/baseline.json"

func TestDesignLiteralsOnlyShrink(t *testing.T) {
	got := walk(t)
	if os.Getenv("DESIGNGUARD_UPDATE") != "" {
		data, _ := json.MarshalIndent(got, "", "  ")
		if err := os.WriteFile(baselinePath, append(data, '\n'), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	data, err := os.ReadFile(baselinePath)
	if err != nil {
		t.Fatal(err)
	}
	var base map[string]counts
	if err := json.Unmarshal(data, &base); err != nil {
		t.Fatal(err)
	}
	grew, shrank := compareRatchet(got, base)
	if len(grew) > 0 {
		t.Fatalf("new hard-coded colors or radius/spacing literals; use internal/ui/design tokens or internal/ui/coss components:\n  %s", strings.Join(grew, "\n  "))
	}
	if len(shrank) > 0 {
		t.Fatalf("%d files have fewer literals than the baseline; lock the gain with DESIGNGUARD_UPDATE=1 go test ./internal/ui/designguard:\n  %s", len(shrank), strings.Join(shrank, "\n  "))
	}
}

func TestCompareRatchetFailsOnShrinkAndGrowth(t *testing.T) {
	base := map[string]counts{
		"internal/ui/a.go":   {Colors: 3, Metrics: 2},
		"cmd/whaleisle/b.go": {Colors: 1, Metrics: 0},
	}

	// Exact match passes.
	grew, shrank := compareRatchet(map[string]counts{
		"internal/ui/a.go":   {Colors: 3, Metrics: 2},
		"cmd/whaleisle/b.go": {Colors: 1, Metrics: 0},
	}, base)
	if len(grew) != 0 || len(shrank) != 0 {
		t.Fatalf("exact match: got grew=%v shrank=%v, want empty", grew, shrank)
	}

	// Reduction (both partial and reduced to zero/absent) is flagged as shrank.
	grew, shrank = compareRatchet(map[string]counts{
		"internal/ui/a.go": {Colors: 2, Metrics: 2},
	}, base)
	if len(grew) != 0 {
		t.Fatalf("shrink case: unexpected grew=%v", grew)
	}
	if len(shrank) != 2 {
		t.Fatalf("shrink case: got %d shrank entries (%v), want 2", len(shrank), shrank)
	}

	// Growth in existing or new file is flagged as grew.
	grew, shrank = compareRatchet(map[string]counts{
		"internal/ui/a.go":   {Colors: 3, Metrics: 3},
		"cmd/whaleisle/b.go": {Colors: 1, Metrics: 0},
		"cmd/whaleisle/c.go": {Colors: 1, Metrics: 0},
	}, base)
	if len(grew) != 2 || len(shrank) != 0 {
		t.Fatalf("growth case: got grew=%v shrank=%v, want 2 grew and 0 shrank", grew, shrank)
	}
}

func TestFileImportsPackage(t *testing.T) {
	dir := t.TempDir()
	uiFile := filepath.Join(dir, "ui_view.go")
	if err := os.WriteFile(uiFile, []byte("package p\nimport \"github.com/egoist/mygo/ui\"\nvar _ = ui.Box\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	nonUIFile := filepath.Join(dir, "main_wiring.go")
	if err := os.WriteFile(nonUIFile, []byte("package p\nimport \"os\"\nvar _ = os.Args\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	ok, err := fileImportsPackage(uiFile, mygoUIImportPath)
	if err != nil || !ok {
		t.Fatalf("uiFile: got ok=%v err=%v, want true, nil", ok, err)
	}
	ok, err = fileImportsPackage(nonUIFile, mygoUIImportPath)
	if err != nil || ok {
		t.Fatalf("nonUIFile: got ok=%v err=%v, want false, nil", ok, err)
	}
}

// TestScanCounts pins what the scanner counts.
func TestScanCounts(t *testing.T) {
	dir := t.TempDir()
	src := `package x

import "github.com/egoist/mygo/ui"

func f(c *ui.Context) {
	_ = ui.RGBA(1, 2, 3, 0.5)
	_ = ui.Hex("#fff")
	_ = ui.Color{R: 1}
	_ = "#123456"
	_ = "rgba(0, 0, 0, 0.1)"
	ui.Box(c).Radius(6).Padding(4, 8).Gap(0).Margin(x)
}

var x float32
`
	p := filepath.Join(dir, "x.go")
	if err := os.WriteFile(p, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	n, err := scan(p)
	if err != nil {
		t.Fatal(err)
	}
	if n.Colors != 5 || n.Metrics != 3 {
		t.Fatalf("scan = %+v, want 5 colors and 3 metrics", n)
	}
}

func TestScanCountsAliasedAndDotMyGoUIImports(t *testing.T) {
	dir := t.TempDir()

	aliasedPath := filepath.Join(dir, "aliased.go")
	aliasedSrc := `package x

import myui "github.com/egoist/mygo/ui"

func f(c *myui.Context) {
	_ = myui.RGB(10, 20, 30)
	_ = myui.RGBA(1, 2, 3, 0.5)
	_ = myui.Hex("#abcdef")
	_ = myui.Color{R: 1, G: 2, B: 3}
	myui.Box(c).Padding(12)
}
`
	if err := os.WriteFile(aliasedPath, []byte(aliasedSrc), 0o644); err != nil {
		t.Fatal(err)
	}
	n, err := scan(aliasedPath)
	if err != nil {
		t.Fatal(err)
	}
	if n.Colors != 4 || n.Metrics != 1 {
		t.Fatalf("aliased scan = %+v, want 4 colors and 1 metric", n)
	}

	dotPath := filepath.Join(dir, "dot.go")
	dotSrc := `package x

import . "github.com/egoist/mygo/ui"

func f() {
	_ = RGBA(1, 2, 3, 0.5)
	_ = Color{R: 1}
}
`
	if err := os.WriteFile(dotPath, []byte(dotSrc), 0o644); err != nil {
		t.Fatal(err)
	}
	n, err = scan(dotPath)
	if err != nil {
		t.Fatal(err)
	}
	if n.Colors != 2 || n.Metrics != 0 {
		t.Fatalf("dot-import scan = %+v, want 2 colors and 0 metrics", n)
	}
}

func TestCollectGuardFilesFromRootDiscoversDesktopUI(t *testing.T) {
	root := t.TempDir()
	mustWrite := func(rel, src string) {
		t.Helper()
		p := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	mustWrite("internal/ui/chat/view.go", "package chat\n")
	mustWrite("internal/ui/design/tokens.go", "package design\n")
	mustWrite("internal/desktop/pet/quickchat_view.go", "package pet\nimport myui \"github.com/egoist/mygo/ui\"\nvar _ = myui.Box\n")
	mustWrite("internal/desktop/worker/bg.go", "package worker\n")
	mustWrite("cmd/whaleisle/main.go", "package main\nimport \"github.com/egoist/mygo/ui\"\nvar _ = ui.Box\n")

	files, err := collectGuardFilesFromRoot(root)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]bool{}
	for _, gf := range files {
		got[gf.rel] = true
	}
	for _, want := range []string{
		"cmd/whaleisle/main.go",
		"internal/desktop/pet/quickchat_view.go",
		"internal/ui/chat/view.go",
	} {
		if !got[want] {
			t.Errorf("missing expected guard file %q in %+v", want, files)
		}
	}
	for _, reject := range []string{
		"internal/ui/design/tokens.go",
		"internal/desktop/worker/bg.go",
	} {
		if got[reject] {
			t.Errorf("unexpected guard file %q in %+v", reject, files)
		}
	}
}
