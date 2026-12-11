package diffsurface

import "testing"

func TestParsePatchFilesPreservesNamesAndMetadata(t *testing.T) {
	text := "diff --git a/old name.txt b/new name.txt\nsimilarity index 80%\nrename from old name.txt\nrename to new name.txt\n--- a/old name.txt\n+++ b/new name.txt\n@@ -1 +1 @@\n-old\n+new\ndiff --git \"a/\\346\\226\\207.txt\" \"b/\\346\\226\\207.txt\"\n--- \"a/\\346\\226\\207.txt\"\n+++ /dev/null\n@@ -1 +0,0 @@\n-gone\ndiff --git a/image.bin b/image.bin\nBinary files a/image.bin and b/image.bin differ\n"
	files := parsePatchFiles(text)
	if len(files) != 3 || files[0].Path != "new name.txt" || files[1].Path != "文.txt" || files[2].Path != "image.bin" {
		t.Fatalf("files %#v", files)
	}
	if files[0].Source == "" || files[2].Source == "" {
		t.Fatal("metadata omitted")
	}
}
func TestSplitPatchRowsAlignUnequalChangesAndContext(t *testing.T) {
	rows := splitPatchRows("@@ -8,4 +8,3 @@\n context\n-old one\n-old two\n+new\n tail\n\\ No newline at end of file")
	if len(rows) != 6 {
		t.Fatalf("rows %#v", rows)
	}
	if rows[1].OldNumber != 8 || rows[1].NewNumber != 8 || rows[2].Old != "-old one" || rows[2].New != "+new" || rows[3].Old != "-old two" || rows[3].New != "" || rows[4].OldNumber != 11 || rows[4].NewNumber != 10 {
		t.Fatalf("alignment %#v", rows)
	}
}
func TestPatchViewFoldAndCacheState(t *testing.T) {
	var state patchViewState
	files := state.update("diff --git a/a b/a\n--- a/a\n+++ b/a\n@@ -1 +1 @@\n-a\n+b")
	if len(files) != 1 || state.Closed["a"] {
		t.Fatal("a fresh diff should show its lines")
	}
	state.setAllClosed(true)
	if !state.Closed["a"] {
		t.Fatal("collapse did not close file")
	}
	state.update(state.source)
	if !state.Closed["a"] {
		t.Fatal("same diff lost its collapsed file")
	}
	state.setAllClosed(false)
	if state.Closed["a"] {
		t.Fatal("expand did not open file")
	}
	state.toggleHunk("a", 0)
	if !state.foldedHunks("a")[0] {
		t.Fatal("hunk toggle did not fold the hunk")
	}
	state.setAllHunks(false)
	if state.foldedHunks("a")[0] {
		t.Fatal("expand-all did not unfold hunks")
	}
	if safePatchPath("../outside") || safePatchPath("/absolute") || safePatchPath(".git/config") || !safePatchPath("dir/a b.txt") {
		t.Fatal("unsafe open-file path")
	}
}

func TestBinaryRenameKeepsLiteralPathPrefix(t *testing.T) {
	files := parsePatchFiles("diff --git a/a/old.bin b/b/new.bin\nsimilarity index 100%\nrename from a/old.bin\nrename to b/new.bin")
	if len(files) != 1 || files[0].Path != "b/new.bin" {
		t.Fatalf("binary rename path: %#v", files)
	}
}

func TestExtractHunkPatchAndJumpLines(t *testing.T) {
	src := "diff --git a/multi.go b/multi.go\nindex 1111111..2222222 100644\n--- a/multi.go\n+++ b/multi.go\n@@ -2,3 +2,4 @@ func a() {\n keep1\n-old1\n+new1\n+new2\n keep2\n@@ -20,3 +21,2 @@ func b() {\n ctx\n-deletedOnly\n tail\n"
	files := parsePatchFiles(src)
	if len(files) != 1 {
		t.Fatalf("expected 1 file, got %d", len(files))
	}
	f := files[0]
	if len(f.Hunks) != 2 {
		t.Fatalf("expected 2 hunks, got %d", len(f.Hunks))
	}
	if f.Hunks[0].NewStart != 2 || f.Hunks[1].NewStart != 21 {
		t.Fatalf("unexpected hunk NewStart: %+v", f.Hunks)
	}

	p0, ok := ExtractHunkPatch(f, 0)
	if !ok {
		t.Fatal("ExtractHunkPatch(0) failed")
	}
	if p0 != "diff --git a/multi.go b/multi.go\nindex 1111111..2222222 100644\n--- a/multi.go\n+++ b/multi.go\n@@ -2,3 +2,4 @@ func a() {\n keep1\n-old1\n+new1\n+new2\n keep2\n" {
		t.Fatalf("unexpected hunk 0 patch:\n%s", p0)
	}
	p1, ok := ExtractHunkPatch(f, 1)
	if !ok {
		t.Fatal("ExtractHunkPatch(1) failed")
	}
	if p1 != "diff --git a/multi.go b/multi.go\nindex 1111111..2222222 100644\n--- a/multi.go\n+++ b/multi.go\n@@ -20,3 +21,2 @@ func b() {\n ctx\n-deletedOnly\n tail\n" {
		t.Fatalf("unexpected hunk 1 patch:\n%s", p1)
	}
	if _, ok := ExtractHunkPatch(f, -1); ok {
		t.Fatal("negative hunk index succeeded")
	}
	if _, ok := ExtractHunkPatch(f, 2); ok {
		t.Fatal("out-of-range hunk index succeeded")
	}

	// Verify jump lines: pure deletion in hunk 1 should jump to adjacent new line 22.
	foundPureDel := false
	for _, r := range f.Rows {
		if r.Old == "-deletedOnly" && r.New == "" {
			foundPureDel = true
			if r.JumpLine != 22 {
				t.Fatalf("pure deletion row JumpLine=%d, want 22", r.JumpLine)
			}
		}
	}
	if !foundPureDel {
		t.Fatal("did not find pure deletion row")
	}

	binFiles := parsePatchFiles("diff --git a/a.bin b/a.bin\nBinary files a/a.bin and b/a.bin differ\n")
	if len(binFiles) != 1 || !binFiles[0].Binary {
		t.Fatalf("binary file not flagged: %+v", binFiles)
	}
	if _, ok := ExtractHunkPatch(binFiles[0], 0); ok {
		t.Fatal("binary file should not extract hunk patch")
	}
}
