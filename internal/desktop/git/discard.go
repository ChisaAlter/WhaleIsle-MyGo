package git

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// DiscardPlan is a review of exactly one file. Its private token binds the
// repository, HEAD, selected index entry, status, and on-disk contents.
type DiscardPlan struct {
	Path        string
	Untracked   bool
	root, token string
}

func discardPath(root, path string) (string, string, error) {
	if cleanWorkspaceRoot(root) == "" {
		return "", "", ErrNotRepo
	}
	if err := literalPath(path); err != nil {
		return "", "", err
	}
	rel := filepath.FromSlash(path)
	if filepath.Clean(rel) != rel || strings.Contains(path, "\\") || strings.Contains(path, ":") {
		return "", "", errors.New("select a literal workspace-relative file")
	}
	for _, part := range strings.Split(filepath.ToSlash(rel), "/") {
		if strings.EqualFold(part, ".git") {
			return "", "", errors.New("Git metadata cannot be discarded")
		}
	}
	canonical, err := filepath.Abs(root)
	if err != nil {
		return "", "", err
	}
	canonical, err = filepath.EvalSymlinks(canonical)
	if err != nil {
		return "", "", err
	}
	current := canonical
	parts := strings.Split(filepath.ToSlash(rel), "/")
	for i, part := range parts {
		current = filepath.Join(current, part)
		info, err := os.Lstat(current)
		if os.IsNotExist(err) && i == len(parts)-1 {
			break
		}
		if err != nil {
			return "", "", err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return "", "", errors.New("linked paths cannot be discarded")
		}
		if i < len(parts)-1 && !info.IsDir() {
			return "", "", errors.New("invalid parent directory")
		}
		if i == len(parts)-1 && !info.Mode().IsRegular() {
			return "", "", errors.New("select one regular file; directories and submodules cannot be discarded")
		}
	}
	return canonical, filepath.Join(canonical, rel), nil
}

// PrepareDiscard reads state only. Canceling by dropping this plan changes no files.
func PrepareDiscard(root, path string) (DiscardPlan, error) {
	return PrepareDiscardContext(context.Background(), root, path)
}

// PrepareDiscardContext reads state only under ctx. Canceling terminates any
// in-flight git child without changing repository files.
func PrepareDiscardContext(ctx context.Context, root, path string) (DiscardPlan, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return DiscardPlan{}, err
	}
	canonical, full, err := discardPath(root, path)
	if err != nil {
		return DiscardPlan{}, err
	}
	changes, err := ChangesContext(ctx, canonical)
	if err != nil {
		return DiscardPlan{}, err
	}
	var selected *Change
	for _, change := range changes {
		if change.Path == filepath.ToSlash(path) {
			c := change
			selected = &c
			break
		}
	}
	if selected == nil || !selected.Unstaged() {
		return DiscardPlan{}, errors.New("file has no unstaged changes; refresh before reviewing")
	}
	xy := string([]byte{selected.Index, selected.Worktree})
	if strings.ContainsAny(xy, "U") || xy == "AA" || xy == "DD" {
		return DiscardPlan{}, errors.New("resolve this merge conflict explicitly before discarding")
	}
	gitDir, err := localReadCommandContext(ctx, canonical, "rev-parse", "--absolute-git-dir")
	if err != nil {
		return DiscardPlan{}, err
	}
	head, err := localReadCommandContext(ctx, canonical, "symbolic-ref", "-q", "HEAD")
	if err != nil {
		if ctx.Err() != nil {
			return DiscardPlan{}, ctx.Err()
		}
		head = "detached"
	}
	oid, _ := localReadCommandContext(ctx, canonical, "rev-parse", "--verify", "HEAD")
	if ctx.Err() != nil {
		return DiscardPlan{}, ctx.Err()
	}
	index, err := localReadCommandContext(ctx, canonical, "--literal-pathspecs", "ls-files", "--stage", "--", path)
	if err != nil {
		return DiscardPlan{}, err
	}
	h := sha256.New()
	fmt.Fprintf(h, "%s\x00%s\x00%s\x00%s\x00%s\x00%s\x00%s\x00%s\x00", canonical, gitDir, head, oid, path, xy, selected.Original, index)
	info, err := os.Lstat(full)
	if os.IsNotExist(err) {
		if xy == "??" {
			return DiscardPlan{}, errors.New("file is missing")
		}
		io.WriteString(h, "missing")
	} else if err != nil {
		return DiscardPlan{}, err
	} else {
		if !info.Mode().IsRegular() {
			return DiscardPlan{}, errors.New("file changed; review again")
		}
		fmt.Fprintf(h, "%d\x00", info.Mode())
		file, err := os.Open(full)
		if err != nil {
			return DiscardPlan{}, err
		}
		opened, statErr := file.Stat()
		if statErr != nil || !os.SameFile(info, opened) {
			file.Close()
			return DiscardPlan{}, errors.New("file changed; review again")
		}
		_, readErr := io.Copy(h, file)
		file.Close()
		if readErr != nil {
			return DiscardPlan{}, readErr
		}
	}
	return DiscardPlan{Path: path, Untracked: xy == "??", root: canonical, token: hex.EncodeToString(h.Sum(nil))}, nil
}

// DiscardReviewed restores one tracked file from the index (preserving staged
// changes), or removes exactly one reviewed untracked file. It never resets the
// repository, recurses into a directory, or accepts an unchecked path list.
func DiscardReviewed(root string, plan DiscardPlan) (string, error) {
	release, err := acquireBackgroundWrite(root, WorktreeWrite)
	if err != nil {
		return "", err
	}
	defer release()
	if plan.token == "" {
		return "", errors.New("review the selected file before discarding")
	}
	current, err := PrepareDiscard(root, plan.Path)
	if err != nil {
		return "", err
	}
	if current.root != plan.root || current.token != plan.token || current.Untracked != plan.Untracked {
		return "", errors.New("repository or file changed since review; review again before discarding")
	}
	if plan.Untracked {
		// The literal, checked leaf is used directly: there is no recursive removal
		// or Git pathspec expansion, including for names containing wildcard syntax.
		_, full, err := discardPath(root, plan.Path)
		if err != nil {
			return "", err
		}
		if err = os.Remove(full); err != nil {
			return "", err
		}
		return plan.Path, nil
	}
	return localCommand(root, "--literal-pathspecs", "checkout", "--", plan.Path)
}

// HunkDiscardPlan is a review of exactly one unstaged hunk in a tracked file.
// Its private token binds the repository, HEAD, index entry, status, on-disk
// file contents, and the exact patch text to reverse-apply.
type HunkDiscardPlan struct {
	Path        string
	Header      string
	Patch       string
	root, token string
}

func normalizeHunkPatch(patch string) (string, error) {
	if strings.TrimSpace(patch) == "" {
		return "", errors.New("patch is empty")
	}
	if !strings.HasSuffix(patch, "\n") {
		patch += "\n"
	}
	return patch, nil
}

func extractHunkHeaderLine(patch string) string {
	for _, line := range strings.Split(patch, "\n") {
		if strings.HasPrefix(line, "@@") {
			return line
		}
	}
	return ""
}

// PrepareDiscardHunk reads state and checks patch reversibility without modifying files.
func PrepareDiscardHunk(root, path, patch string) (HunkDiscardPlan, error) {
	return PrepareDiscardHunkContext(context.Background(), root, path, patch)
}

// PrepareDiscardHunkContext validates path safety, tracked non-conflict status,
// and reverse patch applicability under ctx, returning a token-bound plan.
func PrepareDiscardHunkContext(ctx context.Context, root, path, patch string) (HunkDiscardPlan, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return HunkDiscardPlan{}, err
	}
	normalizedPatch, err := normalizeHunkPatch(patch)
	if err != nil {
		return HunkDiscardPlan{}, err
	}
	canonical, full, err := discardPath(root, path)
	if err != nil {
		return HunkDiscardPlan{}, err
	}
	changes, err := ChangesContext(ctx, canonical)
	if err != nil {
		return HunkDiscardPlan{}, err
	}
	var selected *Change
	for _, change := range changes {
		if change.Path == filepath.ToSlash(path) {
			c := change
			selected = &c
			break
		}
	}
	if selected == nil || !selected.Unstaged() {
		return HunkDiscardPlan{}, errors.New("file has no unstaged changes; refresh before reviewing")
	}
	xy := string([]byte{selected.Index, selected.Worktree})
	if xy == "??" {
		return HunkDiscardPlan{}, errors.New("untracked files do not support hunk discard")
	}
	if strings.ContainsAny(xy, "U") || xy == "AA" || xy == "DD" {
		return HunkDiscardPlan{}, errors.New("resolve this merge conflict explicitly before discarding")
	}
	if _, err := localStdinCommandContext(ctx, canonical, []byte(normalizedPatch), "apply", "--check", "-R", "--unidiff-zero", "-"); err != nil {
		return HunkDiscardPlan{}, err
	}
	gitDir, err := localReadCommandContext(ctx, canonical, "rev-parse", "--absolute-git-dir")
	if err != nil {
		return HunkDiscardPlan{}, err
	}
	head, err := localReadCommandContext(ctx, canonical, "symbolic-ref", "-q", "HEAD")
	if err != nil {
		if ctx.Err() != nil {
			return HunkDiscardPlan{}, ctx.Err()
		}
		head = "detached"
	}
	oid, _ := localReadCommandContext(ctx, canonical, "rev-parse", "--verify", "HEAD")
	if ctx.Err() != nil {
		return HunkDiscardPlan{}, ctx.Err()
	}
	index, err := localReadCommandContext(ctx, canonical, "--literal-pathspecs", "ls-files", "--stage", "--", path)
	if err != nil {
		return HunkDiscardPlan{}, err
	}
	h := sha256.New()
	fmt.Fprintf(h, "%s\x00%s\x00%s\x00%s\x00%s\x00%s\x00%s\x00%s\x00%s\x00", canonical, gitDir, head, oid, path, xy, selected.Original, index, normalizedPatch)
	info, err := os.Lstat(full)
	if os.IsNotExist(err) {
		io.WriteString(h, "missing")
	} else if err != nil {
		return HunkDiscardPlan{}, err
	} else {
		if !info.Mode().IsRegular() {
			return HunkDiscardPlan{}, errors.New("file changed; review again")
		}
		fmt.Fprintf(h, "%d\x00", info.Mode())
		file, err := os.Open(full)
		if err != nil {
			return HunkDiscardPlan{}, err
		}
		opened, statErr := file.Stat()
		if statErr != nil || !os.SameFile(info, opened) {
			file.Close()
			return HunkDiscardPlan{}, errors.New("file changed; review again")
		}
		_, readErr := io.Copy(h, file)
		file.Close()
		if readErr != nil {
			return HunkDiscardPlan{}, readErr
		}
	}
	return HunkDiscardPlan{
		Path:   path,
		Header: extractHunkHeaderLine(normalizedPatch),
		Patch:  normalizedPatch,
		root:   canonical,
		token:  hex.EncodeToString(h.Sum(nil)),
	}, nil
}

// DiscardHunkReviewed reverse-applies one reviewed hunk to the working tree
// after verifying the repository, index, file contents, and patch have not drifted.
func DiscardHunkReviewed(root string, plan HunkDiscardPlan) error {
	release, err := acquireBackgroundWrite(root, WorktreeWrite)
	if err != nil {
		return err
	}
	defer release()
	if plan.token == "" || strings.TrimSpace(plan.Patch) == "" {
		return errors.New("review the selected hunk before discarding")
	}
	current, err := PrepareDiscardHunk(root, plan.Path, plan.Patch)
	if err != nil {
		return err
	}
	if current.root != plan.root || current.token != plan.token {
		return errors.New("repository or file changed since review; review again before discarding")
	}
	_, err = localStdinCommand(root, []byte(plan.Patch), "apply", "-R", "--unidiff-zero", "--whitespace=nowarn", "-")
	return err
}
