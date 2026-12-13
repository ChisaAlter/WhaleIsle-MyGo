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

func TestContentSearchFileCacheHitTTLExpirationAndCancel(t *testing.T) {
	root := t.TempDir()
	writeFixture(t, root, "initial.txt", []byte("seed_token\n"))

	now := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	var nowMu atomic.Int64
	nowMu.Store(now.UnixNano())

	cs := &ContentSearch{}
	cs.SetDebounce(0)
	cs.setFileCacheTTL(5 * time.Second)
	cs.setClock(func() time.Time { return time.Unix(0, nowMu.Load()).UTC() })
	t.Cleanup(cs.Cancel)

	opts := ContentSearchOptions{}

	// 1. Prime cache with full non-truncated scan.
	cs.Ensure("b1", root, "seed_token", opts, false, nil, nil)
	snap := waitContentSearch(t, cs)
	if snap.Problem != nil || snap.TotalMatches != 1 {
		t.Fatalf("initial search got problem=%v total=%d, want nil / 1", snap.Problem, snap.TotalMatches)
	}
	cs.mu.Lock()
	ready := cs.fileCacheReady
	cachedCount := len(cs.fileCachePaths)
	cs.mu.Unlock()
	if !ready || cachedCount != 1 {
		t.Fatalf("expected warm file cache with 1 entry, got ready=%v count=%d", ready, cachedCount)
	}

	// 2. Add a new file while cache is still fresh (+2s < 5s TTL): cache hit skips re-walk.
	writeFixture(t, root, "added_warm.txt", []byte("warm_only_token\n"))
	nowMu.Store(now.Add(2 * time.Second).UnixNano())
	cs.Ensure("b1", root, "warm_only_token", opts, false, nil, nil)
	snap = waitContentSearch(t, cs)
	if snap.TotalMatches != 0 {
		t.Fatalf("warm cache should skip re-walk and not see newly added file, got %+v", snap.Groups)
	}

	// 3. Advance clock past TTL (+6s >= 5s): cache expires, re-walk discovers added_warm.txt.
	nowMu.Store(now.Add(6 * time.Second).UnixNano())
	cs.Ensure("b1", root, "warm_only_token", ContentSearchOptions{CaseSensitive: true}, false, nil, nil)
	snap = waitContentSearch(t, cs)
	if snap.TotalFiles != 1 || snap.Groups[0].Path != "added_warm.txt" {
		t.Fatalf("expired cache should re-walk and find added_warm.txt, got %+v", snap.Groups)
	}

	// 4. Add another file and call Cancel(): cache is invalidated immediately without waiting for TTL.
	writeFixture(t, root, "added_cancel.txt", []byte("cancel_invalidation_token\n"))
	cs.Cancel()
	cs.mu.Lock()
	readyAfterCancel := cs.fileCacheReady
	cs.mu.Unlock()
	if readyAfterCancel {
		t.Fatal("Cancel() must clear fileCacheReady")
	}
	cs.Ensure("b1", root, "cancel_invalidation_token", opts, false, nil, nil)
	snap = waitContentSearch(t, cs)
	if snap.TotalFiles != 1 || snap.Groups[0].Path != "added_cancel.txt" {
		t.Fatalf("post-Cancel search should re-walk and find added_cancel.txt, got %+v", snap.Groups)
	}

	// 5. Scope change (IncludeHidden) clears cache and re-walks immediately.
	writeFixture(t, root, ".hidden_scope.txt", []byte("hidden_scope_token\n"))
	cs.Ensure("b1", root, "hidden_scope_token", ContentSearchOptions{IncludeHidden: true}, false, nil, nil)
	snap = waitContentSearch(t, cs)
	if snap.TotalFiles != 1 || snap.Groups[0].Path != ".hidden_scope.txt" {
		t.Fatalf("scope change should invalidate cache and find .hidden_scope.txt, got %+v", snap.Groups)
	}
}

func TestContentSearchStreamingTruncationDoesNotPolluteCache(t *testing.T) {
	root := t.TempDir()
	// Create 25 files at depth 1 with 50 matches each (1250 > ContentSearchMaxTotalMatches=1000)
	// plus a deep file with a unique token.
	var commonBuf strings.Builder
	for i := range ContentSearchMaxFileMatches {
		fmt.Fprintf(&commonBuf, "line %d common_overflow_token\n", i+1)
	}
	for i := range 25 {
		writeFixture(t, root, fmt.Sprintf("a_%02d.txt", i), []byte(commonBuf.String()))
	}
	writeFixture(t, root, "z_deep/l1/l2/l3/rare.txt", []byte("deep_rare_survivor_token\n"))

	cs := &ContentSearch{}
	cs.SetDebounce(0)
	t.Cleanup(cs.Cancel)

	// Cold-start query hits 1000-match cap and must NOT populate the file cache.
	cs.Ensure("b1", root, "common_overflow_token", ContentSearchOptions{}, false, nil, nil)
	snap := waitContentSearch(t, cs)
	if snap.Problem != nil {
		t.Fatalf("unexpected error: %v", snap.Problem)
	}
	if !snap.Truncated || snap.TotalMatches != ContentSearchMaxTotalMatches {
		t.Fatalf("expected truncated %d matches, got truncated=%v total=%d", ContentSearchMaxTotalMatches, snap.Truncated, snap.TotalMatches)
	}
	cs.mu.Lock()
	readyAfterTrunc := cs.fileCacheReady
	cs.mu.Unlock()
	if readyAfterTrunc {
		t.Fatal("truncated cold-start streaming search must not populate file cache")
	}

	// Subsequent query for deep rare token must still find it and then populate cache cleanly.
	cs.Ensure("b1", root, "deep_rare_survivor_token", ContentSearchOptions{}, false, nil, nil)
	snap = waitContentSearch(t, cs)
	if snap.Problem != nil || snap.TotalFiles != 1 || snap.Groups[0].Path != "z_deep/l1/l2/l3/rare.txt" {
		t.Fatalf("subsequent query missed deep file: %+v", snap)
	}
	cs.mu.Lock()
	readyAfterFull := cs.fileCacheReady
	cachedLen := len(cs.fileCachePaths)
	cs.mu.Unlock()
	if !readyAfterFull || cachedLen != 26 {
		t.Fatalf("expected full walk to populate cache with 26 files, got ready=%v len=%d", readyAfterFull, cachedLen)
	}
}

func TestContentSearchASCIIAndNonASCIIMatcherBoundaries(t *testing.T) {
	root := t.TempDir()
	writeFixture(t, root, "ascii.txt", []byte(strings.Join([]string{
		"prefix _FooBar suffix",
		"standalone foo here",
		"foobar not whole",
		"afoo not whole",
		"foo_1 not whole",
		"「foo」 CJK punctuation boundary",
		"αfoo Greek prefix not whole",
		"fooβ Greek suffix not whole",
	}, "\n")+"\n"))
	writeFixture(t, root, "unicode_fold.txt", []byte(strings.Join([]string{
		"temperature in \u212aelvin units", // U+212A Kelvin sign folds to 'k'
		"archaic long\u017f letter",        // U+017F long s folds to 's'
		"french ÉCLAIR pastry",
		"CAFÉ! whole word",
		"CAFÉs not whole word",
	}, "\n")+"\n"))
	// Mix an invalid UTF-8 line with a valid UTF-8 line.
	writeFixture(t, root, "invalid_utf8.txt", []byte("bad \xff\xfe utf8_probe\ngood utf8_probe\n"))

	cs := &ContentSearch{}
	cs.SetDebounce(0)
	t.Cleanup(cs.Cancel)

	// Non-letter-leading ASCII case-insensitive literal.
	cs.Ensure("b1", root, "_foobar", ContentSearchOptions{}, false, nil, nil)
	snap := waitContentSearch(t, cs)
	if snap.TotalMatches != 1 || snap.Groups[0].Matches[0].Line != 1 {
		t.Fatalf("_foobar match = %+v, want ascii.txt line 1", snap.Groups)
	}

	// Whole-word ASCII case-insensitive with ASCII + Unicode boundaries.
	cs.Ensure("b1", root, "FOO", ContentSearchOptions{WholeWord: true}, false, nil, nil)
	snap = waitContentSearch(t, cs)
	if snap.TotalFiles != 1 || snap.TotalMatches != 2 {
		t.Fatalf("FOO whole-word got %+v, want 2 matches (lines 2 and 6)", snap.Groups)
	}
	if snap.Groups[0].Matches[0].Line != 2 || snap.Groups[0].Matches[1].Line != 6 {
		t.Fatalf("FOO whole-word lines = %d, %d; want 2, 6", snap.Groups[0].Matches[0].Line, snap.Groups[0].Matches[1].Line)
	}

	// Unicode fold fallback: ASCII 'k' matches U+212A Kelvin sign.
	cs.Ensure("b1", root, "kelvin", ContentSearchOptions{}, false, nil, nil)
	snap = waitContentSearch(t, cs)
	if snap.TotalFiles != 1 || snap.Groups[0].Path != "unicode_fold.txt" || snap.Groups[0].Matches[0].Line != 1 {
		t.Fatalf("kelvin Unicode fold match = %+v, want unicode_fold.txt line 1", snap.Groups)
	}

	// Unicode fold fallback: ASCII 's' matches U+017F long s.
	cs.Ensure("b1", root, "longs", ContentSearchOptions{}, false, nil, nil)
	snap = waitContentSearch(t, cs)
	if snap.TotalFiles != 1 || snap.Groups[0].Path != "unicode_fold.txt" || snap.Groups[0].Matches[0].Line != 2 {
		t.Fatalf("longs Unicode fold match = %+v, want unicode_fold.txt line 2", snap.Groups)
	}

	// Non-ASCII case-insensitive literal.
	cs.Ensure("b1", root, "éclair", ContentSearchOptions{}, false, nil, nil)
	snap = waitContentSearch(t, cs)
	if snap.TotalFiles != 1 || snap.Groups[0].Matches[0].Line != 3 {
		t.Fatalf("éclair match = %+v, want unicode_fold.txt line 3", snap.Groups)
	}

	// Non-ASCII whole-word case-insensitive literal.
	cs.Ensure("b1", root, "café", ContentSearchOptions{WholeWord: true}, false, nil, nil)
	snap = waitContentSearch(t, cs)
	if snap.TotalFiles != 1 || snap.TotalMatches != 1 || snap.Groups[0].Matches[0].Line != 4 {
		t.Fatalf("café whole-word match = %+v, want unicode_fold.txt line 4 only", snap.Groups)
	}

	// Invalid UTF-8 line is skipped while valid UTF-8 line in same file still matches.
	cs.Ensure("b1", root, "utf8_probe", ContentSearchOptions{}, false, nil, nil)
	snap = waitContentSearch(t, cs)
	if snap.TotalFiles != 1 || snap.TotalMatches != 1 || snap.Groups[0].Matches[0].Line != 2 {
		t.Fatalf("invalid UTF-8 filter got %+v, want line 2 only", snap.Groups)
	}
}

func TestContentSearchTrailingNULSkipsFileAfterMaxFileMatches(t *testing.T) {
	root := t.TempDir()
	manyLines := bytes.Repeat([]byte("probe_line_match\n"), ContentSearchMaxFileMatches+15)
	writeFixture(t, root, "plain_many.txt", manyLines)
	writeFixture(t, root, "trailing_nul.bin", append(append([]byte(nil), manyLines...), 0x00))

	cs := &ContentSearch{}
	cs.SetDebounce(0)
	t.Cleanup(cs.Cancel)

	cs.Ensure("b1", root, "probe_line_match", ContentSearchOptions{}, false, nil, nil)
	snap := waitContentSearch(t, cs)
	if snap.Problem != nil {
		t.Fatalf("unexpected error: %v", snap.Problem)
	}
	if snap.TotalFiles != 1 || snap.Groups[0].Path != "plain_many.txt" {
		t.Fatalf("expected only plain_many.txt, got %+v", snap.Groups)
	}
	if snap.TotalMatches != ContentSearchMaxFileMatches || !snap.Truncated {
		t.Fatalf("expected %d matches with Truncated=true, got %d / %v", ContentSearchMaxFileMatches, snap.TotalMatches, snap.Truncated)
	}
}

func buildBenchmarkWorkspace(b *testing.B) (string, []string) {
	b.Helper()
	root := b.TempDir()
	// Initialize git repo so git check-ignore path is exercised like production.
	_ = exec.Command("git", "-C", root, "init", "-q").Run()
	if err := os.WriteFile(filepath.Join(root, ".gitignore"), []byte("*.ignored\nbuild/\n"), 0o644); err != nil {
		b.Fatal(err)
	}

	// Build a multi-level tree (~400 files across 4 levels, ~120 lines per file)
	// with common tokens ("return") and a single rare token ("zyxwvut_rare_symbol").
	var bodyBuilder strings.Builder
	for line := range 120 {
		fmt.Fprintf(&bodyBuilder, "\t// line %03d: func processWorkspaceItem_%d(ctx context.Context) error { return nil }\n", line, line)
	}
	baseBody := bodyBuilder.String()

	var relPaths []string
	fileIdx := 0
	for d1 := range 5 {
		for d2 := range 4 {
			for d3 := range 2 {
				for f := range 10 {
					rel := fmt.Sprintf("pkg%d/sub%d/leaf%d/file_%02d.go", d1, d2, d3, f)
					full := filepath.Join(root, filepath.FromSlash(rel))
					if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
						b.Fatal(err)
					}
					content := baseBody
					if fileIdx == 399 {
						content += "\t// zyxwvut_rare_symbol_hit\n"
					}
					if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
						b.Fatal(err)
					}
					relPaths = append(relPaths, rel)
					fileIdx++
				}
			}
		}
	}
	return root, relPaths
}

func waitContentSearchBench(b *testing.B, cs *ContentSearch) ContentSearchSnapshot {
	b.Helper()
	for {
		snap := cs.View()
		if !snap.Busy {
			return snap
		}
		time.Sleep(100 * time.Microsecond)
	}
}

func BenchmarkContentSearchLocal(b *testing.B) {
	root, relPaths := buildBenchmarkWorkspace(b)
	opts := ContentSearchOptions{
		IncludeHidden:    false,
		RespectGitignore: true,
	}

	b.Run("WarmCacheConsecutive", func(b *testing.B) {
		cs := &ContentSearch{}
		cs.SetDebounce(0)
		b.Cleanup(cs.Cancel)
		// Prime cache with a full non-truncated scan.
		cs.Ensure("bench", root, "zyxwvut_rare_symbol", opts, false, nil, nil)
		snap := waitContentSearchBench(b, cs)
		if snap.TotalMatches != 1 {
			b.Fatalf("prime got %d matches, want 1", snap.TotalMatches)
		}
		queries := []string{"zyxwvut_rare_symbol_a", "zyxwvut_rare_symbol_b"}
		b.ReportAllocs()
		b.ResetTimer()
		for i := range b.N {
			cs.Ensure("bench", root, queries[i&1], opts, false, nil, nil)
			_ = waitContentSearchBench(b, cs)
		}
	})

	b.Run("ColdStartCommonTruncate", func(b *testing.B) {
		cs := &ContentSearch{}
		cs.SetDebounce(0)
		b.Cleanup(cs.Cancel)
		b.ReportAllocs()
		b.ResetTimer()
		for range b.N {
			cs.Cancel()
			cs.Ensure("bench", root, "return", opts, false, nil, nil)
			snap := waitContentSearchBench(b, cs)
			if !snap.Truncated || snap.TotalMatches != ContentSearchMaxTotalMatches {
				b.Fatalf("expected truncated %d matches, got truncated=%v total=%d", ContentSearchMaxTotalMatches, snap.Truncated, snap.TotalMatches)
			}
		}
	})

	b.Run("SparseCaseInsensitive", func(b *testing.B) {
		matcher, err := compileContentMatcher("zyxwvut_rare_symbol", false, false, false)
		if err != nil {
			b.Fatal(err)
		}
		ctx := context.Background()
		b.ReportAllocs()
		b.ResetTimer()
		for range b.N {
			res, err := searchLocalContent(ctx, root, matcher, opts)
			if err != nil {
				b.Fatal(err)
			}
			if len(res.Groups) != 1 {
				b.Fatalf("expected 1 group, got %d", len(res.Groups))
			}
		}
	})

	b.Run("ScanFileContentSingleThread", func(b *testing.B) {
		matcher, err := compileContentMatcher("zyxwvut_rare_symbol", false, false, false)
		if err != nil {
			b.Fatal(err)
		}
		ctx := context.Background()
		b.ReportAllocs()
		b.ResetTimer()
		for range b.N {
			found := 0
			for _, rel := range relPaths {
				m, _ := scanFileContent(ctx, root, rel, matcher)
				found += len(m)
			}
			if found != 1 {
				b.Fatalf("expected 1 match, got %d", found)
			}
		}
	})
}
