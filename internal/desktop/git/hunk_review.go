package git

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

var ErrHunkStale = errors.New("Git index, HEAD, or working file changed; refresh and review the hunk again")
var ErrHunkUnsupported = errors.New("single-hunk staging requires an ordinary tracked text modification")
var ErrHunkMergeConflict = errors.New("resolve this merge conflict explicitly before discarding")

const hunkVersionByteLimit = 64 << 20

type hunkAction uint8

const (
	hunkActionStage hunkAction = iota
	hunkActionUnstage
	hunkActionDiscard
)

// HunkReview is opaque outside this package. Only a new local Git read can
// produce the one-file patch and the versions needed to publish it.
type HunkReview struct {
	target  hunkTarget
	version hunkVersion
	patch   string
	staged  bool
	action  hunkAction
}

type hunkTarget struct {
	root, repo, gitDir, index, repoPath, workspacePath string
}

type hunkVersion struct {
	head  string
	file  [32]byte
	index [32]byte
}

// CanReviewHunkSource cheaply identifies the ordinary in-place text patch
// headers in a displayed file. Actual write admission re-reads Git separately.
func CanReviewHunkSource(path, source string) bool {
	_, _, ok := hunkFileHeader(path, source)
	return ok
}

func hunkFileHeader(path, source string) (header, body string, ok bool) {
	if path == "" || strings.ContainsAny(path, "\x00\r\n\t\\:") {
		return "", "", false
	}
	first, rest, found := strings.Cut(source, "\n")
	if !found || !strings.HasPrefix(first, "diff --git ") {
		return "", "", false
	}
	index, rest, found := strings.Cut(rest, "\n")
	indexParts := strings.Fields(index)
	if !found || len(indexParts) != 3 || indexParts[0] != "index" ||
		(indexParts[2] != "100644" && indexParts[2] != "100755") {
		return "", "", false
	}
	old, rest, found := strings.Cut(rest, "\n")
	if !found || !matchesHunkPath(old, "--- ", "a/"+path) {
		return "", "", false
	}
	new, rest, found := strings.Cut(rest, "\n")
	if !found || !matchesHunkPath(new, "+++ ", "b/"+path) || !strings.HasPrefix(rest, "@@ ") {
		return "", "", false
	}
	return first + "\n" + old + "\n" + new + "\n", rest, true
}

func matchesHunkPath(line, marker, want string) bool {
	name, found := strings.CutPrefix(line, marker)
	if !found {
		return false
	}
	name = strings.TrimSuffix(name, "\t")
	if strings.HasPrefix(name, "\"") {
		value, err := strconv.Unquote(name)
		return err == nil && value == want
	}
	return name == want
}

func singleHunk(path, source string, ordinal int) (string, error) {
	header, body, ok := hunkFileHeader(path, source)
	if !ok || ordinal < 0 {
		return "", ErrHunkUnsupported
	}
	hunk := -1
	var selected strings.Builder
	for line := range strings.SplitSeq(body, "\n") {
		if strings.HasPrefix(line, "@@ ") {
			hunk++
			if hunk > ordinal {
				break
			}
		} else if line == "" || (!strings.ContainsRune(" +-", rune(line[0])) && line != "\\ No newline at end of file") {
			return "", ErrHunkUnsupported
		}
		if hunk == ordinal {
			selected.WriteString(line)
			selected.WriteByte('\n')
		}
	}
	if selected.Len() == 0 {
		return "", ErrHunkStale
	}
	return header + selected.String(), nil
}

// StartHunkReview owns the cancellable Git read off the native UI thread.
func StartHunkReview(root, path, displayed string, ordinal int, staged bool, onDone func(HunkReview, error)) AsyncTask {
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer cancel()
		plan, err := PrepareHunkReview(ctx, root, path, displayed, ordinal, staged)
		if onDone != nil {
			onDone(plan, err)
		}
	}()
	return AsyncTask{cancel: cancel, done: done}
}

// PrepareHunkReview checks the displayed per-file diff and captures both sides
// before the user confirms. staged is the direction: reverse on confirmation
// for HEAD->index and forward for index->worktree.
func PrepareHunkReview(ctx context.Context, root, path, displayed string, ordinal int, staged bool) (HunkReview, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	target, err := resolveHunkTarget(ctx, root, path)
	if err != nil {
		return HunkReview{}, err
	}
	before, _, err := captureHunkVersion(ctx, target)
	if err != nil {
		return HunkReview{}, err
	}
	args := []string{"-c", "core.fsmonitor=false", "--literal-pathspecs", "diff", "--no-color", "--no-ext-diff", "--no-textconv"}
	if staged {
		args = append(args, "--cached")
	}
	args = append(args, "--", target.workspacePath)
	raw, err := stdoutReadExecRunner(ctx, target.root, "git", args...)
	if err != nil {
		return HunkReview{}, err
	}
	// Display strips terminal CR/LFs. Compare presentation consistently,
	// but build the staged patch from the original bytes (including CRLF).
	source := strings.TrimSuffix(string(raw), "\n")
	if strings.TrimRight(source, "\r\n") != strings.TrimRight(displayed, "\r\n") {
		return HunkReview{}, ErrHunkStale
	}
	patch, err := singleHunk(path, source, ordinal)
	if err != nil {
		return HunkReview{}, err
	}
	after, _, err := captureHunkVersion(ctx, target)
	if err != nil {
		return HunkReview{}, err
	}
	if before != after {
		return HunkReview{}, ErrHunkStale
	}
	action := hunkActionStage
	if staged {
		action = hunkActionUnstage
	}
	return HunkReview{target: target, version: after, patch: patch, staged: staged, action: action}, nil
}

// StartHunkDiscard owns the cancellable Git pre-check for single-hunk worktree
// discard off the native UI thread.
func StartHunkDiscard(root, path, displayed string, ordinal int, onDone func(HunkReview, error)) AsyncTask {
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer cancel()
		plan, err := PrepareHunkDiscard(ctx, root, path, displayed, ordinal)
		if onDone != nil {
			onDone(plan, err)
		}
	}()
	return AsyncTask{cancel: cancel, done: done}
}

// PrepareHunkDiscard validates the displayed unstaged per-file diff, rejects
// unsafe paths and merge conflicts, verifies reverse applicability without
// modifying any files, and captures version hashes before user confirmation.
func PrepareHunkDiscard(ctx context.Context, root, path, displayed string, ordinal int) (HunkReview, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	target, err := resolveHunkTarget(ctx, root, path)
	if err != nil {
		return HunkReview{}, err
	}
	if _, _, err := discardPath(target.root, target.workspacePath); err != nil {
		return HunkReview{}, err
	}
	changes, err := ChangesContext(ctx, target.root)
	if err != nil {
		return HunkReview{}, err
	}
	var selected *Change
	repoSlash := filepath.ToSlash(target.repoPath)
	wsSlash := filepath.ToSlash(target.workspacePath)
	for _, change := range changes {
		if change.Path == repoSlash || change.Path == wsSlash {
			c := change
			selected = &c
			break
		}
	}
	if selected == nil || !selected.Unstaged() {
		return HunkReview{}, ErrHunkStale
	}
	xy := string([]byte{selected.Index, selected.Worktree})
	if strings.ContainsAny(xy, "U") || xy == "AA" || xy == "DD" {
		return HunkReview{}, ErrHunkMergeConflict
	}
	if xy == "??" {
		return HunkReview{}, ErrHunkUnsupported
	}
	before, _, err := captureHunkVersion(ctx, target)
	if err != nil {
		return HunkReview{}, err
	}
	args := []string{"-c", "core.fsmonitor=false", "--literal-pathspecs", "diff", "--no-color", "--no-ext-diff", "--no-textconv", "--", target.workspacePath}
	raw, err := stdoutReadExecRunner(ctx, target.root, "git", args...)
	if err != nil {
		return HunkReview{}, err
	}
	source := strings.TrimSuffix(string(raw), "\n")
	if strings.TrimRight(source, "\r\n") != strings.TrimRight(displayed, "\r\n") {
		return HunkReview{}, ErrHunkStale
	}
	patch, err := singleHunk(path, source, ordinal)
	if err != nil {
		return HunkReview{}, err
	}
	hooks, err := os.MkdirTemp(target.gitDir, "mygo-hunk-empty-hooks-")
	if err != nil {
		return HunkReview{}, err
	}
	defer os.RemoveAll(hooks)
	checkCmd, cleanup := prepareGitCommand(ctx, target.repo, "git", "-c", "core.fsmonitor=false", "-c", "core.hooksPath="+hooks, "apply", "--check", "--reverse", "--whitespace=nowarn", "-")
	defer cleanup()
	checkCmd.Dir = target.repo
	checkCmd.Env = append(gitChildEnv(), "GIT_OPTIONAL_LOCKS=0")
	checkCmd.Stdin = strings.NewReader(patch)
	if _, err := checkCmd.Output(); err != nil {
		return HunkReview{}, fmt.Errorf("Git rejected the reviewed hunk; refresh the difference: %w", err)
	}
	after, _, err := captureHunkVersion(ctx, target)
	if err != nil {
		return HunkReview{}, err
	}
	if before != after {
		return HunkReview{}, ErrHunkStale
	}
	return HunkReview{target: target, version: after, patch: patch, staged: false, action: hunkActionDiscard}, nil
}

func resolveHunkTarget(ctx context.Context, root, path string) (hunkTarget, error) {
	if strings.TrimSpace(root) == "" || strings.ContainsAny(path, "\x00\r\n\t\\:") {
		return hunkTarget{}, ErrHunkUnsupported
	}
	root, err := filepath.Abs(root)
	if err != nil {
		return hunkTarget{}, err
	}
	root, err = filepath.EvalSymlinks(root)
	if err != nil {
		return hunkTarget{}, err
	}
	repo, err := selectedText(ctx, root, "", "rev-parse", "--show-toplevel")
	if err != nil {
		return hunkTarget{}, err
	}
	repo = filepath.Clean(repo)
	within, err := filepath.Rel(repo, root)
	if err != nil || within == ".." || strings.HasPrefix(within, ".."+string(filepath.Separator)) {
		return hunkTarget{}, ErrHunkUnsupported
	}
	workspacePath := path
	if within != "." {
		prefix := filepath.ToSlash(within) + "/"
		stripped, inside := strings.CutPrefix(path, prefix)
		if !inside {
			return hunkTarget{}, ErrHunkUnsupported
		}
		workspacePath = stripped
	}
	if err := selectedPath(root, workspacePath); err != nil {
		return hunkTarget{}, err
	}
	gitDir, err := selectedText(ctx, root, "", "rev-parse", "--absolute-git-dir")
	if err != nil {
		return hunkTarget{}, err
	}
	gitDir = filepath.Clean(gitDir)
	index, err := selectedText(ctx, root, "", "rev-parse", "--path-format=absolute", "--git-path", "index")
	if err != nil {
		return hunkTarget{}, err
	}
	index = filepath.Clean(index)
	if writePath(index) != writePath(filepath.Join(gitDir, "index")) {
		return hunkTarget{}, ErrHunkUnsupported
	}
	shared, err := selectedText(ctx, root, "", "rev-parse", "--shared-index-path")
	if err != nil || shared != "" {
		return hunkTarget{}, ErrHunkUnsupported
	}
	return hunkTarget{root, repo, gitDir, index, path, workspacePath}, nil
}

func boundedRegularHunkRead(f *os.File) ([]byte, os.FileMode, error) {
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, 0, err
	}
	if !info.Mode().IsRegular() || info.Size() > hunkVersionByteLimit {
		return nil, 0, ErrHunkUnsupported
	}
	body, err := io.ReadAll(io.LimitReader(f, hunkVersionByteLimit+1))
	if err == nil && len(body) > hunkVersionByteLimit {
		return nil, 0, ErrHunkUnsupported
	}
	return body, info.Mode(), err
}

func captureHunkVersion(ctx context.Context, target hunkTarget) (hunkVersion, []byte, error) {
	version, index, _, _, err := captureHunkState(ctx, target)
	return version, index, err
}

func captureHunkState(ctx context.Context, target hunkTarget) (hunkVersion, []byte, []byte, os.FileMode, error) {
	head, err := selectedText(ctx, target.root, "", "rev-parse", "--verify", "HEAD")
	if err != nil {
		return hunkVersion{}, nil, nil, 0, ErrHunkUnsupported
	}
	indexInfo, err := os.Lstat(target.index)
	if err != nil || !indexInfo.Mode().IsRegular() {
		return hunkVersion{}, nil, nil, 0, ErrHunkUnsupported
	}
	indexReader, err := os.Open(target.index)
	if err != nil {
		return hunkVersion{}, nil, nil, 0, err
	}
	index, _, err := boundedRegularHunkRead(indexReader)
	if err != nil {
		return hunkVersion{}, nil, nil, 0, err
	}
	if err := selectedPath(target.root, target.workspacePath); err != nil {
		return hunkVersion{}, nil, nil, 0, err
	}
	bound, err := os.OpenRoot(target.root)
	if err != nil {
		return hunkVersion{}, nil, nil, 0, err
	}
	defer bound.Close()
	fileReader, err := bound.Open(filepath.FromSlash(target.workspacePath))
	if err != nil {
		return hunkVersion{}, nil, nil, 0, err
	}
	file, mode, err := boundedRegularHunkRead(fileReader)
	if err != nil {
		return hunkVersion{}, nil, nil, 0, err
	}
	if err := ctx.Err(); err != nil {
		return hunkVersion{}, nil, nil, 0, err
	}
	return hunkVersion{head: head, file: sha256.Sum256(file), index: sha256.Sum256(index)}, index, file, mode, nil
}

// ApplyReviewedHunk applies an explicitly confirmed patch only to a copy of
// the current index. Git's real index lock covers revalidation and atomic
// replacement; no user file or other hunk is staged, unstaged or modified.
func ApplyReviewedHunk(ctx context.Context, review HunkReview) error {
	if review.patch == "" || review.target.index == "" || review.action == hunkActionDiscard {
		return ErrHunkUnsupported
	}
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	target := review.target
	ctx, release, err := AcquireWrite(ctx, target.root, WorktreeWrite)
	if err != nil {
		return err
	}
	defer release()
	current, err := resolveHunkTarget(ctx, target.root, target.repoPath)
	if err != nil || current != target {
		return ErrHunkStale
	}
	lockPath := target.index + ".lock"
	lock, err := os.OpenFile(lockPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return fmt.Errorf("repository index is busy: %w", err)
	}
	published := false
	defer func() {
		_ = lock.Close()
		if !published {
			_ = os.Remove(lockPath)
		}
	}()
	version, original, err := captureHunkVersion(ctx, target)
	if err != nil || version != review.version {
		return ErrHunkStale
	}
	scratch, err := os.CreateTemp(target.gitDir, "mygo-hunk-index-*")
	if err != nil {
		return err
	}
	defer removeIndex(scratch.Name())
	_, writeErr := scratch.Write(original)
	closeErr := scratch.Close()
	if err := errors.Join(writeErr, closeErr); err != nil {
		return err
	}
	// A post-index-change hook must not observe or act on a scratch index.
	hooks, err := os.MkdirTemp(target.gitDir, "mygo-hunk-empty-hooks-")
	if err != nil {
		return err
	}
	defer os.Remove(hooks)
	args := []string{"-c", "core.fsmonitor=false", "-c", "core.splitIndex=false", "-c", "core.hooksPath=" + hooks, "apply", "--cached", "--whitespace=nowarn"}
	if review.staged {
		args = append(args, "--reverse")
	}
	cmd, cleanup := prepareGitCommand(ctx, target.repo, "git", append(args, "-")...)
	defer cleanup()
	cmd.Dir = target.repo
	cmd.Env = append(gitChildEnv(), "GIT_INDEX_FILE="+scratch.Name(), "GIT_OPTIONAL_LOCKS=0")
	cmd.Stdin = strings.NewReader(review.patch)
	if _, err := cmd.Output(); err != nil {
		return fmt.Errorf("Git rejected the reviewed hunk; refresh the difference: %w", err)
	}
	indexReader, err := os.Open(scratch.Name())
	if err != nil {
		return err
	}
	updated, _, err := boundedRegularHunkRead(indexReader)
	if err != nil {
		return err
	}
	if bytes.Equal(original, updated) {
		return ErrHunkStale
	}
	if _, err := lock.Write(updated); err != nil {
		return err
	}
	if err := lock.Sync(); err != nil {
		return err
	}
	if err := lock.Close(); err != nil {
		return err
	}
	latest, _, err := captureHunkVersion(ctx, target)
	if err != nil || latest != review.version {
		return ErrHunkStale
	}
	if err := os.Rename(lockPath, target.index); err != nil {
		return fmt.Errorf("could not publish the reviewed hunk to the index: %w", err)
	}
	published = true
	return nil
}

// DiscardReviewedHunk reverts a single reviewed unstaged hunk in the working
// tree by applying the reverse patch to a temporary copy and atomically
// replacing the file. The Git index and all other hunks are untouched.
func DiscardReviewedHunk(ctx context.Context, review HunkReview) error {
	if review.patch == "" || review.target.index == "" || review.action != hunkActionDiscard {
		return ErrHunkUnsupported
	}
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	target := review.target
	ctx, release, err := AcquireWrite(ctx, target.root, WorktreeWrite)
	if err != nil {
		return err
	}
	defer release()
	current, err := resolveHunkTarget(ctx, target.root, target.repoPath)
	if err != nil || current != target {
		return ErrHunkStale
	}
	_, fullPath, err := discardPath(target.root, target.workspacePath)
	if err != nil {
		return err
	}
	version, _, originalFile, fileMode, err := captureHunkState(ctx, target)
	if err != nil || version != review.version {
		return ErrHunkStale
	}
	hooks, err := os.MkdirTemp(target.gitDir, "mygo-hunk-empty-hooks-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(hooks)
	scratchDir, err := os.MkdirTemp("", "mygo-hunk-discard-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(scratchDir)
	scratchFile := filepath.Join(scratchDir, filepath.FromSlash(target.repoPath))
	if err := os.MkdirAll(filepath.Dir(scratchFile), 0o700); err != nil {
		return err
	}
	if err := os.WriteFile(scratchFile, originalFile, fileMode.Perm()); err != nil {
		return err
	}
	cmd, cleanup := prepareGitCommand(ctx, target.repo, "git", "-c", "core.fsmonitor=false", "-c", "core.autocrlf=false", "-c", "core.hooksPath="+hooks, "apply", "--reverse", "--whitespace=nowarn", "-")
	defer cleanup()
	cmd.Dir = scratchDir
	cmd.Env = append(gitChildEnv(), "GIT_OPTIONAL_LOCKS=0")
	cmd.Stdin = strings.NewReader(review.patch)
	if _, err := cmd.Output(); err != nil {
		return fmt.Errorf("Git rejected the reviewed hunk; refresh the difference: %w", err)
	}
	patchedReader, err := os.Open(scratchFile)
	if err != nil {
		return err
	}
	updated, _, err := boundedRegularHunkRead(patchedReader)
	if err != nil {
		return err
	}
	if bytes.Equal(originalFile, updated) {
		return ErrHunkStale
	}
	stagedTemp, err := os.CreateTemp(filepath.Dir(fullPath), ".mygo-hunk-discard-*")
	if err != nil {
		return err
	}
	tempPath := stagedTemp.Name()
	published := false
	defer func() {
		_ = stagedTemp.Close()
		if !published {
			_ = os.Remove(tempPath)
		}
	}()
	if err := stagedTemp.Chmod(fileMode.Perm()); err != nil {
		return err
	}
	if _, err := stagedTemp.Write(updated); err != nil {
		return err
	}
	if err := stagedTemp.Sync(); err != nil {
		return err
	}
	if err := stagedTemp.Close(); err != nil {
		return err
	}
	latest, _, _, _, err := captureHunkState(ctx, target)
	if err != nil || latest != review.version {
		return ErrHunkStale
	}
	if err := os.Rename(tempPath, fullPath); err != nil {
		return fmt.Errorf("could not write the discarded hunk to the working tree: %w", err)
	}
	published = true
	return nil
}
