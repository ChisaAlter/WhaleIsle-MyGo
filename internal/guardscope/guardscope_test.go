package guardscope

import (
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func mustWriteFile(t *testing.T, root, rel, src string) string {
	t.Helper()
	p := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func relPaths(files []File) []string {
	out := make([]string, len(files))
	for i, f := range files {
		out[i] = f.Rel
	}
	return out
}

func TestFindRepoRootAndRepoRoot(t *testing.T) {
	root, err := RepoRoot()
	if err != nil {
		t.Fatalf("RepoRoot failed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "go.mod")); err != nil {
		t.Fatalf("RepoRoot %q missing go.mod: %v", root, err)
	}

	tmp := t.TempDir()
	mustWriteFile(t, tmp, "go.mod", "module example.com/test\n")
	nested := filepath.Join(tmp, "a", "b", "c")
	if err := os.MkdirAll(nested, 0o755); err != nil {
		t.Fatal(err)
	}
	got, err := FindRepoRoot(nested)
	if err != nil {
		t.Fatalf("FindRepoRoot nested: %v", err)
	}
	if got != tmp {
		t.Fatalf("FindRepoRoot = %q, want %q", got, tmp)
	}

	if _, err := FindRepoRoot(""); err == nil {
		t.Fatal("expected error for empty startDir")
	}
}

func TestCollectProdGoFilesSkipsStandardAndCustomDirs(t *testing.T) {
	root := t.TempDir()
	mustWriteFile(t, root, "cmd/app/main.go", "package main\n")
	mustWriteFile(t, root, "cmd/app/main_test.go", "package main\n")
	mustWriteFile(t, root, "internal/a/a.go", "package a\n")
	mustWriteFile(t, root, "internal/a/testdata/fixture.go", "package fixture\n")
	mustWriteFile(t, root, "internal/exempt/e.go", "package exempt\n")
	mustWriteFile(t, root, "third_party/mygo/ui/ui.go", "package ui\n")
	mustWriteFile(t, root, "node_modules/pkg/x.go", "package x\n")
	mustWriteFile(t, root, "tmp/scratch.go", "package tmp\n")
	mustWriteFile(t, root, "reference/ref.go", "package ref\n")
	mustWriteFile(t, root, "native/nat.go", "package nat\n")
	mustWriteFile(t, root, "assets/a.go", "package a\n")
	mustWriteFile(t, root, "resources/r.go", "package r\n")
	mustWriteFile(t, root, "docs/d.go", "package d\n")
	mustWriteFile(t, root, ".git/hook.go", "package hook\n")

	files, err := CollectProdGoFiles(root, map[string]string{
		"internal/exempt": "explicitly exempted for test",
	})
	if err != nil {
		t.Fatalf("CollectProdGoFiles failed: %v", err)
	}
	want := []string{
		"cmd/app/main.go",
		"internal/a/a.go",
	}
	if got := relPaths(files); !reflect.DeepEqual(got, want) {
		t.Fatalf("CollectProdGoFiles = %v, want %v", got, want)
	}
}

func TestUIFilesDiscoveryAndOptions(t *testing.T) {
	root := t.TempDir()
	mustWriteFile(t, root, "internal/ui/chat/view.go", "package chat\n")
	mustWriteFile(t, root, "internal/ui/design/tokens.go", "package design\n")
	mustWriteFile(t, root, "cmd/whaleisle/helper.go", "package main\n")
	mustWriteFile(t, root, "cmd/whaleisle/view.go", "package main\nimport \"github.com/egoist/mygo/ui\"\nvar _ = ui.Box\n")
	mustWriteFile(t, root, "internal/desktop/pet/quickchat_view.go", "package pet\nimport myui \"github.com/egoist/mygo/ui\"\nvar _ = myui.Box\n")
	mustWriteFile(t, root, "internal/desktop/worker/bg.go", "package worker\n")
	mustWriteFile(t, root, "third_party/mygo/ui/box.go", "package ui\nimport \"github.com/egoist/mygo/ui\"\n")

	// Default options: internal/ui/, cmd/whaleisle/, plus any file importing mygo/ui.
	files, err := UIFiles(root, UIFileOptions{})
	if err != nil {
		t.Fatalf("UIFiles default failed: %v", err)
	}
	wantDefault := []string{
		"cmd/whaleisle/helper.go",
		"cmd/whaleisle/view.go",
		"internal/desktop/pet/quickchat_view.go",
		"internal/ui/chat/view.go",
		"internal/ui/design/tokens.go",
	}
	if got := relPaths(files); !reflect.DeepEqual(got, wantDefault) {
		t.Fatalf("UIFiles default = %v, want %v", got, wantDefault)
	}

	// Custom IncludePrefixes + SkipDirs (designguard-style).
	files, err = UIFiles(root, UIFileOptions{
		IncludePrefixes: []string{"internal/ui/"},
		SkipDirs: map[string]string{
			"internal/ui/design": "design tokens",
		},
	})
	if err != nil {
		t.Fatalf("UIFiles custom failed: %v", err)
	}
	wantCustom := []string{
		"cmd/whaleisle/view.go",
		"internal/desktop/pet/quickchat_view.go",
		"internal/ui/chat/view.go",
	}
	if got := relPaths(files); !reflect.DeepEqual(got, wantCustom) {
		t.Fatalf("UIFiles custom = %v, want %v", got, wantCustom)
	}
}

func TestUIFilesFailsOnParseError(t *testing.T) {
	root := t.TempDir()
	mustWriteFile(t, root, "internal/desktop/broken/bad.go", "package broken\nimport (\n")

	if _, err := UIFiles(root, UIFileOptions{}); err == nil {
		t.Fatal("expected parse error from UIFiles, got nil")
	}
}

func TestRepoProdGoFiles(t *testing.T) {
	root := t.TempDir()
	mustWriteFile(t, root, "cmd/whaleisle/main.go", "package main\n")
	mustWriteFile(t, root, "cmd/whaleisle/main_test.go", "package main\n")
	mustWriteFile(t, root, "cmd/whaleisle-preview/main.go", "package main\n")
	mustWriteFile(t, root, "internal/shortcuts/recording.go", "package shortcuts\n")
	mustWriteFile(t, root, "internal/shortcuts/testdata/sample.go", "package sample\n")
	mustWriteFile(t, root, "internal/skipme/s.go", "package skipme\n")
	mustWriteFile(t, root, "tools/gen/main.go", "package main\n")
	mustWriteFile(t, root, "scripts/s.go", "package scripts\n")

	files, err := RepoProdGoFiles(root, map[string]string{
		"internal/skipme": "exempted in test",
	})
	if err != nil {
		t.Fatalf("RepoProdGoFiles failed: %v", err)
	}
	want := []string{
		"cmd/whaleisle-preview/main.go",
		"cmd/whaleisle/main.go",
		"internal/shortcuts/recording.go",
	}
	if got := relPaths(files); !reflect.DeepEqual(got, want) {
		t.Fatalf("RepoProdGoFiles = %v, want %v", got, want)
	}
}

func TestParseFileAndImportsPackage(t *testing.T) {
	root := t.TempDir()
	good := mustWriteFile(t, root, "good.go", "package p\nimport \"github.com/egoist/mygo/ui\"\n")
	badBody := mustWriteFile(t, root, "bad_body.go", "package p\nfunc broken( {\n")
	badHeader := mustWriteFile(t, root, "bad_header.go", "package p\nimport (\n")

	fset := token.NewFileSet()
	f, err := ParseFile(fset, good, nil, 0)
	if err != nil {
		t.Fatalf("ParseFile good failed: %v", err)
	}
	if !ImportsPackage(f, MyGoUIImportPath) {
		t.Fatal("expected ImportsPackage to be true")
	}
	if ImportsPackage(f, "time") {
		t.Fatal("expected ImportsPackage(time) to be false")
	}

	ok, err := FileImportsPackage(good, MyGoUIImportPath)
	if err != nil || !ok {
		t.Fatalf("FileImportsPackage good = (%v, %v), want (true, nil)", ok, err)
	}

	if _, err := ParseFile(fset, badBody, nil, 0); err == nil {
		t.Fatal("expected ParseFile error on syntax error")
	} else if !strings.Contains(err.Error(), "bad_body.go") {
		t.Fatalf("ParseFile error %q missing filename", err)
	}

	if _, err := FileImportsPackage(badHeader, MyGoUIImportPath); err == nil {
		t.Fatal("expected FileImportsPackage error on header syntax error")
	}
}

func TestResolveImportAliases(t *testing.T) {
	cases := []struct {
		name      string
		src       string
		pkgPath   string
		wantNames []string
		wantDot   bool
		wantEmpty bool
	}{
		{
			name:      "default package name",
			src:       "package p\nimport \"github.com/egoist/mygo/ui\"\n",
			pkgPath:   MyGoUIImportPath,
			wantNames: []string{"ui"},
		},
		{
			name:      "explicit alias",
			src:       "package p\nimport myui \"github.com/egoist/mygo/ui\"\n",
			pkgPath:   MyGoUIImportPath,
			wantNames: []string{"myui"},
		},
		{
			name:      "dot import",
			src:       "package p\nimport . \"github.com/egoist/mygo/ui\"\n",
			pkgPath:   MyGoUIImportPath,
			wantDot:   true,
			wantEmpty: false,
		},
		{
			name:      "blank import ignored",
			src:       "package p\nimport _ \"github.com/egoist/mygo/ui\"\n",
			pkgPath:   MyGoUIImportPath,
			wantEmpty: true,
		},
		{
			name:      "mixed default alias dot and blank",
			src:       "package p\nimport (\n\t\"github.com/egoist/mygo/ui\"\n\talt \"github.com/egoist/mygo/ui\"\n\t. \"github.com/egoist/mygo/ui\"\n\t_ \"github.com/egoist/mygo/ui\"\n\t\"time\"\n)\n",
			pkgPath:   MyGoUIImportPath,
			wantNames: []string{"ui", "alt"},
			wantDot:   true,
		},
		{
			name:      "not imported",
			src:       "package p\nimport \"time\"\n",
			pkgPath:   MyGoUIImportPath,
			wantEmpty: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f, err := ParseFile(token.NewFileSet(), "sample.go", tc.src, parser.ImportsOnly)
			if err != nil {
				t.Fatalf("ParseFile: %v", err)
			}
			got := ResolveImportAliases(f, tc.pkgPath)
			if got.Dot != tc.wantDot {
				t.Errorf("Dot = %v, want %v", got.Dot, tc.wantDot)
			}
			if got.Empty() != tc.wantEmpty {
				t.Errorf("Empty() = %v, want %v", got.Empty(), tc.wantEmpty)
			}
			if len(got.Names) != len(tc.wantNames) {
				t.Errorf("Names = %v, want %v", got.Names, tc.wantNames)
			}
			for _, name := range tc.wantNames {
				if !got.MatchesIdent(name) {
					t.Errorf("expected MatchesIdent(%q) == true", name)
				}
			}
		})
	}
}
