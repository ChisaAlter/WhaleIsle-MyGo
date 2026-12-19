package workspacefs

import (
	"errors"
	"testing"
)

func TestParseGlobList(t *testing.T) {
	got := ParseGlobList(" internal/**/*.go , **/*_test.go, ./docs/*.md , [a,b].txt , ")
	want := []string{"internal/**/*.go", "**/*_test.go", "docs/*.md", "[a,b].txt"}
	if len(got) != len(want) {
		t.Fatalf("ParseGlobList = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("ParseGlobList[%d] = %q, want %q", i, got[i], want[i])
		}
	}
}

func TestGlobFilterMatchAndPrune(t *testing.T) {
	f, err := CompileGlobFilter(
		[]string{"internal/**/*.go", "cmd/*.go"},
		[]string{"**/*_test.go", "internal/gen/**", "vendor/"},
	)
	if err != nil {
		t.Fatalf("CompileGlobFilter: %v", err)
	}

	cases := []struct {
		rel  string
		want bool
	}{
		{"internal/ui/files/content_search.go", true},
		{"internal/main.go", true},
		{"cmd/app.go", true},
		{"cmd/sub/app.go", false},
		{"internal/ui/files/content_search_test.go", false},
		{"internal/gen/foo.go", false},
		{"vendor/pkg/a.go", false},
		{"README.md", false},
	}
	for _, tc := range cases {
		if got := f.MatchFile(tc.rel); got != tc.want {
			t.Errorf("MatchFile(%q) = %v, want %v", tc.rel, got, tc.want)
		}
	}

	if !f.PruneDir("internal/gen") {
		t.Error("expected internal/gen to be pruned")
	}
	if !f.PruneDir("vendor") {
		t.Error("expected vendor to be pruned")
	}
	if !f.PruneDir("a/b/vendor") {
		t.Error("expected a/b/vendor to be pruned by vendor/")
	}
	if f.PruneDir("internal/ui") {
		t.Error("internal/ui should not be pruned")
	}
}

func TestGlobFilterBasenameQuestionAndCharClass(t *testing.T) {
	f, err := CompileGlobFilter([]string{"file_[0-9]?.txt", "![x]*.md"}, []string{"*_test.go"})
	if err != nil {
		t.Fatalf("CompileGlobFilter: %v", err)
	}
	if !f.MatchFile("sub/file_3a.txt") {
		t.Error("expected sub/file_3a.txt to match")
	}
	if f.MatchFile("sub/file_3ab.txt") {
		t.Error("expected sub/file_3ab.txt not to match")
	}
	if f.MatchFile("sub/foo_test.go") {
		t.Error("expected *_test.go to be excluded")
	}

	neg, err := CompileGlobFilter([]string{"[!a-c].txt"}, nil)
	if err != nil {
		t.Fatalf("CompileGlobFilter negated class: %v", err)
	}
	if neg.MatchFile("a.txt") {
		t.Error("a.txt should not match [!a-c].txt")
	}
	if !neg.MatchFile("z.txt") {
		t.Error("z.txt should match [!a-c].txt")
	}
}

func TestGlobFilterInvalidSyntax(t *testing.T) {
	invalid := []string{
		"[unclosed",
		"foo/[z-a].go",
		"foo/[a/b].go",
		"/",
	}
	for _, pat := range invalid {
		if _, err := CompileGlobFilter([]string{pat}, nil); !errors.Is(err, ErrInvalidGlob) {
			t.Errorf("CompileGlobFilter(%q) err = %v, want ErrInvalidGlob", pat, err)
		}
		if _, err := CompileGlobFilter(nil, []string{pat}); !errors.Is(err, ErrInvalidGlob) {
			t.Errorf("CompileGlobFilter exclude(%q) err = %v, want ErrInvalidGlob", pat, err)
		}
	}
}
