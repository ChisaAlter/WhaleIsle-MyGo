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
	"sync"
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

func TestContentSearchBlocksStaticExternalAndGitSymlinks(t *testing.T) {
	outsideDir := t.TempDir()
	wsDir := t.TempDir()

	const externalCanary = "OUTSIDE_CANARY_TOKEN_9f1a"
	const gitCanary = "GIT_CONFIG_SECRET_7c3e"
	const safeToken = "SAFE_WORKSPACE_TOKEN_4b2d"

	outsideFile := filepath.Join(outsideDir, "canary.txt")
	if err := os.WriteFile(outsideFile, []byte(externalCanary+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	writeFixture(t, wsDir, "safe.txt", []byte(safeToken+"\n"))
	writeFixture(t, wsDir, ".git/config", []byte("[core]\n\tsecret = "+gitCanary+"\n"))
	if err := os.MkdirAll(filepath.Join(wsDir, "nested"), 0o755); err != nil {
		t.Fatal(err)
	}

	if err := os.Symlink(outsideFile, filepath.Join(wsDir, "ext_link.txt")); err != nil {
		t.Skipf("symlinks unsupported on host OS: %v", err)
	}
	if err := os.Symlink(outsideFile, filepath.Join(wsDir, "nested", "ext_nested.txt")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outsideDir, filepath.Join(wsDir, "ext_dir_link")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(wsDir, ".git", "config"), filepath.Join(wsDir, "git_cfg_link.txt")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(wsDir, ".git"), filepath.Join(wsDir, "git_dir_link")); err != nil {
		t.Fatal(err)
	}

	cs := &ContentSearch{}
	cs.SetDebounce(0)
	t.Cleanup(cs.Cancel)

	opts := ContentSearchOptions{IncludeHidden: true, RespectGitignore: false}

	// Legitimate file must still be found.
	cs.Ensure("static-safe", wsDir, safeToken, opts, false, nil, nil)
	snap := waitContentSearch(t, cs)
	if snap.Problem != nil {
		t.Fatalf("unexpected error: %v", snap.Problem)
	}
	if snap.TotalFiles != 1 || snap.Groups[0].Path != "safe.txt" {
		t.Fatalf("expected safe.txt match, got %+v", snap.Groups)
	}

	// External canary via root symlink, nested symlink, or symlinked dir must never leak.
	cs.Ensure("static-ext", wsDir, externalCanary, opts, false, nil, nil)
	snap = waitContentSearch(t, cs)
	if snap.Problem != nil {
		t.Fatalf("unexpected error: %v", snap.Problem)
	}
	if snap.TotalMatches != 0 || len(snap.Groups) != 0 {
		t.Fatalf("external symlink leaked content: %+v", snap.Groups)
	}

	// .git/config via symlink alias or .git dir alias must never leak.
	cs.Ensure("static-git", wsDir, gitCanary, opts, false, nil, nil)
	snap = waitContentSearch(t, cs)
	if snap.Problem != nil {
		t.Fatalf("unexpected error: %v", snap.Problem)
	}
	if snap.TotalMatches != 0 || len(snap.Groups) != 0 {
		t.Fatalf(".git symlink leaked content: %+v", snap.Groups)
	}

	// Defense-in-depth: direct scanFileContent calls must also reject all symlink & .git paths.
	realRoot, err := filepath.EvalSymlinks(wsDir)
	if err != nil {
		t.Fatal(err)
	}
	rootHandle, err := os.OpenRoot(realRoot)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = rootHandle.Close() })

	extMatcher, err := compileContentMatcher(externalCanary, true, false, false)
	if err != nil {
		t.Fatal(err)
	}
	for _, rel := range []string{"ext_link.txt", "nested/ext_nested.txt", "ext_dir_link/canary.txt"} {
		if matches, _ := scanFileContent(context.Background(), rootHandle, rel, extMatcher); len(matches) != 0 {
			t.Fatalf("scanFileContent(%q) leaked external matches: %+v", rel, matches)
		}
	}

	gitMatcher, err := compileContentMatcher(gitCanary, true, false, false)
	if err != nil {
		t.Fatal(err)
	}
	for _, rel := range []string{".git/config", "git_cfg_link.txt", "git_dir_link/config"} {
		if matches, _ := scanFileContent(context.Background(), rootHandle, rel, gitMatcher); len(matches) != 0 {
			t.Fatalf("scanFileContent(%q) leaked .git matches: %+v", rel, matches)
		}
	}
}

func TestContentSearchBlocksConcurrentAtomicSymlinkSwapTOCTOU(t *testing.T) {
	outsideDir := t.TempDir()
	wsDir := t.TempDir()

	const canary = "TOCTOU_EXTERNAL_CANARY_8e4b2c"
	canaryPath := filepath.Join(outsideDir, "canary.txt")
	if err := os.WriteFile(canaryPath, []byte(canary+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitCfgPath := filepath.Join(wsDir, ".git", "config")
	writeFixture(t, wsDir, ".git/config", []byte("[core]\n\tsecret = "+canary+"\n"))

	// Probe symlink support on host OS before starting race workers.
	probeLink := filepath.Join(wsDir, ".symlink_probe")
	if err := os.Symlink(canaryPath, probeLink); err != nil {
		t.Skipf("symlinks unsupported on host OS: %v", err)
	}
	_ = os.Remove(probeLink)

	const numFiles = 12
	targets := make([]string, numFiles)
	for i := range numFiles {
		rel := fmt.Sprintf("probe_%02d.txt", i)
		writeFixture(t, wsDir, rel, []byte("benign workspace line\n"))
		targets[i] = filepath.Join(wsDir, rel)
	}

	// Staging directory outside the workspace root so temporary swap links are not scanned.
	stageDir := t.TempDir()

	var stop atomic.Bool
	var swapWG sync.WaitGroup
	for idx, target := range targets {
		swapTarget := canaryPath
		if idx%2 == 1 {
			swapTarget = gitCfgPath
		}
		swapWG.Add(1)
		go func(i int, filePath, linkDest string) {
			defer swapWG.Done()
			tmpLink := filepath.Join(stageDir, fmt.Sprintf("link_%02d", i))
			tmpReg := filepath.Join(stageDir, fmt.Sprintf("reg_%02d", i))
			for !stop.Load() {
				_ = os.Remove(tmpLink)
				if err := os.Symlink(linkDest, tmpLink); err == nil {
					_ = os.Rename(tmpLink, filePath)
				}
				if err := os.WriteFile(tmpReg, []byte("benign workspace line\n"), 0o644); err == nil {
					_ = os.Rename(tmpReg, filePath)
				}
			}
		}(idx, target, swapTarget)
	}
	defer func() {
		stop.Store(true)
		swapWG.Wait()
	}()

	cs := &ContentSearch{}
	cs.SetDebounce(0)
	t.Cleanup(cs.Cancel)

	opts := ContentSearchOptions{RespectGitignore: false}
	for iter := range 40 {
		binding := fmt.Sprintf("toctou-%d", iter)
		cs.Ensure(binding, wsDir, canary, opts, false, nil, nil)
		snap := waitContentSearch(t, cs)
		if snap.Problem != nil {
			t.Fatalf("iter %d: unexpected error: %v", iter, snap.Problem)
		}
		if snap.TotalMatches != 0 || len(snap.Groups) != 0 {
			t.Fatalf("iter %d: TOCTOU race leaked canary content: %+v", iter, snap.Groups)
		}
	}
}
