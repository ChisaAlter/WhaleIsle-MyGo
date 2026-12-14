package workspacefs

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestComputeTextReplacementsLiteralRegexAndExcludedHits(t *testing.T) {
	src := "foo bar foo foo\r\nfoo_extra foo\n"
	opts := ContentSearchOptions{CaseSensitive: true, WholeWord: true}

	// Exclude the 2nd "foo" on line 1 (column 9).
	excluded := map[string]bool{
		ContentMatchKey("a.txt", 1, 9): true,
	}
	got, spans, err := ComputeTextReplacements(src, "foo", "baz", opts, "a.txt", excluded)
	if err != nil {
		t.Fatalf("ComputeTextReplacements: %v", err)
	}
	want := "baz bar foo baz\r\nfoo_extra baz\n"
	if got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
	if len(spans) != 3 {
		t.Fatalf("len(spans) = %d, want 3: %+v", len(spans), spans)
	}

	// Regex capture group expansion ($1 and ${name}).
	regexSrc := "user_12=alice user_34=bob\n"
	gotRegex, spansRegex, err := ComputeTextReplacements(
		regexSrc,
		`user_(?P<id>\d+)=([a-z]+)`,
		`$2(#${id})`,
		ContentSearchOptions{Regex: true, CaseSensitive: true},
		"b.txt",
		nil,
	)
	if err != nil {
		t.Fatalf("ComputeTextReplacements regex: %v", err)
	}
	if gotRegex != "alice(#12) bob(#34)\n" || len(spansRegex) != 2 {
		t.Fatalf("regex got %q (%d spans), want %q (2 spans)", gotRegex, len(spansRegex), "alice(#12) bob(#34)\n")
	}
}

func TestExecuteAndUndoLocalContentReplace(t *testing.T) {
	root := t.TempDir()
	writeFixture(t, root, "a.go", []byte("oldName := oldName + 1\n"))
	writeFixture(t, root, "sub/b.go", []byte("return oldName\n"))
	writeFixture(t, root, "sub/b_test.go", []byte("test oldName\n"))
	writeFixture(t, root, "dirty.go", []byte("dirty oldName\n"))
	writeFixture(t, root, "bin.dat", []byte("oldName\x00binary\n"))

	// Preserve non-default file permissions on Unix.
	aPath := filepath.Join(root, "a.go")
	if runtime.GOOS != "windows" {
		if err := os.Chmod(aPath, 0o750); err != nil {
			t.Fatal(err)
		}
	}

	req := ContentReplaceRequest{
		Query:       "oldName",
		Replacement: "newName",
		Options: ContentSearchOptions{
			CaseSensitive: true,
			IncludeGlobs:  []string{"**/*.go"},
			ExcludeGlobs:  []string{"**/*_test.go"},
		},
		SkipPaths: map[string]bool{"dirty.go": true},
	}
	res, err := ExecuteLocalContentReplace(context.Background(), root, req, nil)
	if err != nil {
		t.Fatalf("ExecuteLocalContentReplace: %v", err)
	}
	if len(res.ReplacedFiles) != 2 || res.TotalMatches != 3 {
		t.Fatalf("replaced = %d files / %d matches, want 2 / 3", len(res.ReplacedFiles), res.TotalMatches)
	}
	if len(res.SkippedPaths) != 1 || res.SkippedPaths[0] != "dirty.go" {
		t.Fatalf("skipped = %v, want [dirty.go]", res.SkippedPaths)
	}
	if res.Record == nil {
		t.Fatal("expected non-nil undo record")
	}

	gotA, _ := os.ReadFile(aPath)
	if string(gotA) != "newName := newName + 1\n" {
		t.Fatalf("a.go = %q", string(gotA))
	}
	if runtime.GOOS != "windows" {
		st, _ := os.Stat(aPath)
		if st.Mode().Perm() != 0o750 {
			t.Fatalf("a.go perm = %o, want 0750", st.Mode().Perm())
		}
	}
	gotTest, _ := os.ReadFile(filepath.Join(root, "sub/b_test.go"))
	if string(gotTest) != "test oldName\n" {
		t.Fatalf("excluded test file was modified: %q", string(gotTest))
	}
	gotDirty, _ := os.ReadFile(filepath.Join(root, "dirty.go"))
	if string(gotDirty) != "dirty oldName\n" {
		t.Fatalf("skipped dirty file was modified: %q", string(gotDirty))
	}

	// Externally modify sub/b.go before undo to verify conflict detection.
	bPath := filepath.Join(root, "sub/b.go")
	if err := os.WriteFile(bPath, []byte("return newName // external edit\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	undoRes, err := UndoLocalContentReplace(context.Background(), res.Record, nil)
	if err != nil {
		t.Fatalf("UndoLocalContentReplace: %v", err)
	}
	if len(undoRes.RestoredFiles) != 1 || undoRes.RestoredFiles[0].Path != "a.go" {
		t.Fatalf("restored = %+v, want [a.go]", undoRes.RestoredFiles)
	}
	if len(undoRes.ConflictPaths) != 1 || undoRes.ConflictPaths[0] != "sub/b.go" {
		t.Fatalf("conflicts = %v, want [sub/b.go]", undoRes.ConflictPaths)
	}

	gotA, _ = os.ReadFile(aPath)
	if string(gotA) != "oldName := oldName + 1\n" {
		t.Fatalf("a.go not restored: %q", string(gotA))
	}
	gotB, _ := os.ReadFile(bPath)
	if string(gotB) != "return newName // external edit\n" {
		t.Fatalf("externally modified sub/b.go should not be overwritten: %q", string(gotB))
	}
}

func TestLocalContentReplaceOnlyPathAndCancellation(t *testing.T) {
	root := t.TempDir()
	writeFixture(t, root, "one.txt", []byte("alpha alpha\n"))
	writeFixture(t, root, "two.txt", []byte("alpha\n"))

	res, err := ExecuteLocalContentReplace(context.Background(), root, ContentReplaceRequest{
		Query:       "alpha",
		Replacement: "beta",
		OnlyPath:    "one.txt",
	}, nil)
	if err != nil {
		t.Fatalf("ExecuteLocalContentReplace OnlyPath: %v", err)
	}
	if len(res.ReplacedFiles) != 1 || res.ReplacedFiles[0].Path != "one.txt" {
		t.Fatalf("replaced = %+v, want only one.txt", res.ReplacedFiles)
	}
	gotTwo, _ := os.ReadFile(filepath.Join(root, "two.txt"))
	if string(gotTwo) != "alpha\n" {
		t.Fatalf("two.txt should be untouched: %q", string(gotTwo))
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := ExecuteLocalContentReplace(ctx, root, ContentReplaceRequest{Query: "alpha", Replacement: "gamma"}, nil); err == nil {
		t.Fatal("expected cancellation error")
	}
}
