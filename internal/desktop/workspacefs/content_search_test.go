package workspacefs

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func waitContentSearch(t *testing.T, cs *ContentSearch) ContentSearchSnapshot {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		snap := cs.View()
		if !snap.Busy {
			return snap
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Fatalf("content search timed out: %+v", cs.View())
	return ContentSearchSnapshot{}
}

func writeFixture(t *testing.T, root, rel string, data []byte) {
	t.Helper()
	full := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, data, 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestContentSearchMatchingOptions(t *testing.T) {
	root := t.TempDir()
	writeFixture(t, root, "a.go", []byte("func EnsureScoped() {}\nfunc ensureScopedHelper() {}\n// scoped only\n"))
	writeFixture(t, root, "sub/b.txt", []byte("EnsureScoped_ext\nEnsureScoped\n"))

	cs := &ContentSearch{}
	cs.SetDebounce(0)
	t.Cleanup(cs.Cancel)

	// Case-insensitive literal search (default)
	cs.Ensure("b1", root, "ensurescoped", ContentSearchOptions{}, false, nil, nil)
	snap := waitContentSearch(t, cs)
	if snap.Problem != nil {
		t.Fatalf("unexpected error: %v", snap.Problem)
	}
	if snap.TotalFiles != 2 || snap.TotalMatches != 4 {
		t.Fatalf("case-insensitive got %d files / %d matches, want 2 / 4: %+v", snap.TotalFiles, snap.TotalMatches, snap.Groups)
	}
	// Verify 1-based line number and rune highlight offsets.
	first := snap.Groups[0].Matches[0]
	if first.Path != "a.go" || first.Line != 1 {
		t.Fatalf("unexpected first match: %+v", first)
	}
	runes := []rune(first.Text)
	if got := string(runes[first.MatchStart:first.MatchEnd]); got != "EnsureScoped" {
		t.Fatalf("highlight slice = %q, want %q (text=%q)", got, "EnsureScoped", first.Text)
	}

	// Case-sensitive search
	cs.Ensure("b1", root, "EnsureScoped", ContentSearchOptions{CaseSensitive: true}, false, nil, nil)
	snap = waitContentSearch(t, cs)
	if snap.TotalMatches != 3 {
		t.Fatalf("case-sensitive got %d matches, want 3: %+v", snap.TotalMatches, snap.Groups)
	}

	// Whole-word + case-sensitive search (excludes EnsureScoped_ext)
	cs.Ensure("b1", root, "EnsureScoped", ContentSearchOptions{CaseSensitive: true, WholeWord: true}, false, nil, nil)
	snap = waitContentSearch(t, cs)
	if snap.TotalMatches != 2 {
		t.Fatalf("whole-word got %d matches, want 2: %+v", snap.TotalMatches, snap.Groups)
	}

	// Regex search
	cs.Ensure("b1", root, `func\s+ensure\w+`, ContentSearchOptions{Regex: true}, false, nil, nil)
	snap = waitContentSearch(t, cs)
	if snap.TotalFiles != 1 || snap.TotalMatches != 2 {
		t.Fatalf("regex got %d files / %d matches, want 1 / 2: %+v", snap.TotalFiles, snap.TotalMatches, snap.Groups)
	}
}

func TestContentSearchInvalidRegexFailsImmediately(t *testing.T) {
	root := t.TempDir()
	writeFixture(t, root, "a.txt", []byte("hello\n"))

	cs := &ContentSearch{}
	cs.SetDebounce(50 * time.Millisecond)
	t.Cleanup(cs.Cancel)

	cs.Ensure("b1", root, "[unclosed", ContentSearchOptions{Regex: true}, false, nil, nil)
	snap := cs.View()
	if snap.Busy {
		t.Fatal("invalid regex should not start background scan")
	}
	if !errors.Is(snap.Problem, ErrInvalidRegex) {
		t.Fatalf("problem = %v, want ErrInvalidRegex", snap.Problem)
	}
}

func TestContentSearchSkipsBinaryAndOversizedFiles(t *testing.T) {
	root := t.TempDir()
	writeFixture(t, root, "text.txt", []byte("needle in text\n"))
	writeFixture(t, root, "bin.dat", []byte("needle\x00binary payload\n"))
	writeFixture(t, root, "late_bin.dat", append(bytes.Repeat([]byte("needle\n"), 2000), 0x00, 'x'))
	writeFixture(t, root, "huge.txt", bytes.Repeat([]byte("needle 1234567890\n"), (ContentSearchMaxFileBytes/18)+200))

	cs := &ContentSearch{}
	cs.SetDebounce(0)
	t.Cleanup(cs.Cancel)

	cs.Ensure("b1", root, "needle", ContentSearchOptions{}, false, nil, nil)
	snap := waitContentSearch(t, cs)
	if snap.Problem != nil {
		t.Fatalf("unexpected error: %v", snap.Problem)
	}
	if snap.TotalFiles != 1 || snap.Groups[0].Path != "text.txt" {
		t.Fatalf("expected only text.txt, got %+v", snap.Groups)
	}
}

func TestContentSearchHiddenGitignoreAndExclusions(t *testing.T) {
	root := t.TempDir()
	writeFixture(t, root, "visible.txt", []byte("target\n"))
	writeFixture(t, root, ".hidden.txt", []byte("target\n"))
	writeFixture(t, root, ".secret/inside.txt", []byte("target\n"))
	writeFixture(t, root, "node_modules/pkg/index.js", []byte("target\n"))
	writeFixture(t, root, "cache/gen/out.txt", []byte("target\n"))
	writeFixture(t, root, "ignored.log", []byte("target\n"))
	writeFixture(t, root, ".gitignore", []byte("ignored.log\n"))
	writeFixture(t, root, ".git/config", []byte("target\n"))

	// Initialize a real git repo if git is available so check-ignore works.
	hasGit := exec.Command("git", "-C", root, "init", "-q").Run() == nil

	cs := &ContentSearch{}
	cs.SetDebounce(0)
	t.Cleanup(cs.Cancel)

	// Default: hidden excluded, gitignore respected, excluded paths honored.
	cs.Ensure("b1", root, "target", ContentSearchOptions{
		IncludeHidden:    false,
		RespectGitignore: true,
		ExcludedPaths:    []string{"node_modules", "cache/gen"},
	}, false, nil, nil)
	snap := waitContentSearch(t, cs)
	if snap.Problem != nil {
		t.Fatalf("unexpected error: %v", snap.Problem)
	}
	var paths []string
	for _, g := range snap.Groups {
		paths = append(paths, g.Path)
	}
	if hasGit {
		if len(paths) != 1 || paths[0] != "visible.txt" {
			t.Fatalf("filtered paths = %v, want [visible.txt]", paths)
		}
	}

	// Include hidden and ignore .gitignore, still excluding .git and literal exclusions.
	cs.Ensure("b1", root, "target", ContentSearchOptions{
		IncludeHidden:    true,
		RespectGitignore: false,
		ExcludedPaths:    []string{"node_modules", "cache/gen"},
	}, false, nil, nil)
	snap = waitContentSearch(t, cs)
	found := map[string]bool{}
	for _, g := range snap.Groups {
		found[g.Path] = true
	}
	if !found["visible.txt"] || !found[".hidden.txt"] || !found[".secret/inside.txt"] || !found["ignored.log"] {
		t.Fatalf("missing expected files when hidden=true & gitignore=false: %v", found)
	}
	if found["node_modules/pkg/index.js"] || found["cache/gen/out.txt"] || found[".git/config"] {
		t.Fatalf("excluded or .git path leaked into results: %v", found)
	}
}

func TestContentSearchHostOnlyBoundary(t *testing.T) {
	root := t.TempDir()
	writeFixture(t, root, "local_secret.txt", []byte("topsecret\n"))

	cs := &ContentSearch{}
	cs.SetDebounce(0)
	t.Cleanup(cs.Cancel)

	// HostOnly without remote provider must refuse and never read local disk.
	cs.Ensure("remote-1", root, "topsecret", ContentSearchOptions{}, true, nil, nil)
	snap := cs.View()
	if snap.Busy {
		t.Fatal("HostOnly without remote should not be busy")
	}
	if !errors.Is(snap.Problem, ErrContentSearchUnavailable) {
		t.Fatalf("problem = %v, want ErrContentSearchUnavailable", snap.Problem)
	}
	if snap.TotalMatches != 0 || len(snap.Groups) != 0 {
		t.Fatalf("HostOnly leaked local matches: %+v", snap.Groups)
	}

	// HostOnly with remote provider uses remote only and sanitizes paths.
	var called atomic.Int32
	remote := func(ctx context.Context, req ContentSearchRequest) (ContentSearchResult, error) {
		called.Add(1)
		return ContentSearchResult{
			Groups: []ContentFileGroup{
				{Path: "../escape.txt", Matches: []ContentMatch{{Line: 1, Text: "bad"}}},
				{Path: "remote/main.go", Matches: []ContentMatch{{Line: 12, Text: "topsecret", MatchStart: 0, MatchEnd: 9}}},
			},
		}, nil
	}
	cs.Ensure("remote-1", root, "topsecret", ContentSearchOptions{}, true, remote, nil)
	snap = waitContentSearch(t, cs)
	if called.Load() != 1 {
		t.Fatalf("remote called %d times, want 1", called.Load())
	}
	if snap.Problem != nil || snap.TotalFiles != 1 || snap.Groups[0].Path != "remote/main.go" {
		t.Fatalf("unexpected remote snapshot: %+v", snap)
	}
}

func TestContentSearchPagingAndCancellation(t *testing.T) {
	root := t.TempDir()
	// Create 6 files x 45 matching lines = 270 matches (> ContentSearchPageSize=200)
	var buf strings.Builder
	for i := range 45 {
		fmt.Fprintf(&buf, "line %d alpha_token here\n", i+1)
	}
	for f := range 6 {
		writeFixture(t, root, fmt.Sprintf("f%02d.txt", f), []byte(buf.String()))
	}

	cs := &ContentSearch{}
	cs.SetDebounce(0)
	t.Cleanup(cs.Cancel)

	cs.Ensure("b1", root, "alpha_token", ContentSearchOptions{}, false, nil, nil)
	snap := waitContentSearch(t, cs)
	if snap.TotalMatches != 270 || snap.ShownMatches != ContentSearchPageSize {
		t.Fatalf("page 1 got shown=%d total=%d, want %d / 270", snap.ShownMatches, snap.TotalMatches, ContentSearchPageSize)
	}
	cs.More()
	snap = cs.View()
	if snap.ShownMatches != 270 {
		t.Fatalf("page 2 got shown=%d, want 270", snap.ShownMatches)
	}

	// Rapid cancel clears state and never panics under -race.
	cs.SetDebounce(30 * time.Millisecond)
	cs.Ensure("b1", root, "alpha", ContentSearchOptions{}, false, nil, nil)
	cs.Ensure("b1", root, "alpha_t", ContentSearchOptions{}, false, nil, nil)
	cs.Cancel()
	snap = cs.View()
	if snap.Busy || snap.TotalMatches != 0 || len(snap.Groups) != 0 {
		t.Fatalf("Cancel left stale state: %+v", snap)
	}
}

func TestContentSearchMultipleMatchesPerLineAndColumns(t *testing.T) {
	root := t.TempDir()
	// Include multi-byte UTF-8 runes before matches to verify 1-based rune Column.
	writeFixture(t, root, "multi.txt", []byte("你好 foo 和 foo 与 foo\n"))

	cs := &ContentSearch{}
	cs.SetDebounce(0)
	t.Cleanup(cs.Cancel)

	cs.Ensure("b1", root, "foo", ContentSearchOptions{CaseSensitive: true}, false, nil, nil)
	snap := waitContentSearch(t, cs)
	if snap.Problem != nil {
		t.Fatalf("unexpected error: %v", snap.Problem)
	}
	if snap.TotalFiles != 1 || snap.TotalMatches != 3 {
		t.Fatalf("got %d files / %d matches, want 1 / 3: %+v", snap.TotalFiles, snap.TotalMatches, snap.Groups)
	}
	wantCols := []int{4, 10, 16}
	for i, wantCol := range wantCols {
		m := snap.Groups[0].Matches[i]
		if m.Line != 1 || m.Column != wantCol {
			t.Fatalf("match[%d] = line %d col %d, want line 1 col %d", i, m.Line, m.Column, wantCol)
		}
		runes := []rune(m.Text)
		if got := string(runes[m.MatchStart:m.MatchEnd]); got != "foo" {
			t.Fatalf("match[%d] highlight = %q, want foo", i, got)
		}
	}

	// Zero-width regex must not loop infinitely and should not emit empty matches.
	cs.Ensure("b1", root, "z*", ContentSearchOptions{Regex: true}, false, nil, nil)
	snap = waitContentSearch(t, cs)
	if snap.Problem != nil || snap.TotalMatches != 0 {
		t.Fatalf("zero-width regex got matches=%d err=%v, want 0 / nil", snap.TotalMatches, snap.Problem)
	}
}

func TestContentSearchGlobIncludeExcludeAndRemoteForwarding(t *testing.T) {
	root := t.TempDir()
	writeFixture(t, root, "internal/ui/a.go", []byte("needle\n"))
	writeFixture(t, root, "internal/ui/a_test.go", []byte("needle\n"))
	writeFixture(t, root, "internal/gen/skip.go", []byte("needle\n"))
	writeFixture(t, root, "docs/readme.md", []byte("needle\n"))

	cs := &ContentSearch{}
	cs.SetDebounce(0)
	t.Cleanup(cs.Cancel)

	cs.Ensure("b1", root, "needle", ContentSearchOptions{
		IncludeGlobs: []string{"internal/**/*.go"},
		ExcludeGlobs: []string{"**/*_test.go", "internal/gen/**"},
	}, false, nil, nil)
	snap := waitContentSearch(t, cs)
	if snap.Problem != nil {
		t.Fatalf("unexpected error: %v", snap.Problem)
	}
	if snap.TotalFiles != 1 || snap.Groups[0].Path != "internal/ui/a.go" {
		t.Fatalf("glob filtered groups = %+v, want only internal/ui/a.go", snap.Groups)
	}

	// Invalid glob fails immediately with ErrInvalidGlob without background scan.
	cs.SetDebounce(50 * time.Millisecond)
	cs.Ensure("b1", root, "needle", ContentSearchOptions{
		IncludeGlobs: []string{"[unclosed"},
	}, false, nil, nil)
	snap = cs.View()
	if snap.Busy || !errors.Is(snap.Problem, ErrInvalidGlob) {
		t.Fatalf("invalid glob snap = %+v, want busy=false ErrInvalidGlob", snap)
	}

	// HostOnly forwards IncludeGlobs and ExcludeGlobs to RemoteContentSearch.
	cs.SetDebounce(0)
	var gotReq ContentSearchRequest
	cs.Ensure("remote-glob", root, "needle", ContentSearchOptions{
		IncludeGlobs: []string{"src/**/*.go"},
		ExcludeGlobs: []string{"*_test.go"},
	}, true, func(ctx context.Context, req ContentSearchRequest) (ContentSearchResult, error) {
		gotReq = req
		return ContentSearchResult{}, nil
	}, nil)
	_ = waitContentSearch(t, cs)
	if len(gotReq.Options.IncludeGlobs) != 1 || gotReq.Options.IncludeGlobs[0] != "src/**/*.go" ||
		len(gotReq.Options.ExcludeGlobs) != 1 || gotReq.Options.ExcludeGlobs[0] != "*_test.go" {
		t.Fatalf("remote request did not forward globs: %+v", gotReq.Options)
	}
}
