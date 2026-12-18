package git

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// Worktree helpers exported for the Captain execution engine. They are thin,
// read-mostly wrappers over the package's hardened git child plumbing
// (gitCommand's fsmonitor guard, pipe grace, and non-interactive environment);
// every ref argument passes the refsafe validators and every invocation ends
// ref arguments with --end-of-options where git supports it.

// ValidateWorkBranch reports whether name is safe to hand to git as a new
// branch name: the refsafe character rules plus git's own check.
func ValidateWorkBranch(ctx context.Context, repoRoot, name string) bool {
	if _, ok := safeRefArg(name); !ok || strings.HasSuffix(name, "/") || strings.Contains(name, "//") || strings.HasPrefix(name, "captain/") && len(strings.TrimPrefix(name, "captain/")) == 0 {
		return false
	}
	_, err := combinedReadExecRunner(ctx, repoRoot, "git", "check-ref-format", "--branch", name)
	return err == nil
}

// ValidateBaseRef reports whether ref is a safe revision endpoint to branch
// from.
func ValidateBaseRef(ref string) bool {
	_, ok := safeRevisionEndpoint(ref)
	return ok
}

// DetectRepoRoot resolves dir's repository root, or reports dir is not inside
// a work tree. The result is absolute and symlink-clean where git reports it.
func DetectRepoRoot(ctx context.Context, dir string) (string, error) {
	out, err := combinedReadExecRunner(ctx, dir, "git", "rev-parse", "--show-toplevel")
	if err != nil {
		return "", fmt.Errorf("not a git repository: %s", dir)
	}
	root := strings.TrimSpace(string(out))
	if root == "" {
		return "", fmt.Errorf("not a git repository: %s", dir)
	}
	return root, nil
}

// IsGitRepo reports whether dir sits inside a git work tree.
func IsGitRepo(ctx context.Context, dir string) bool {
	_, err := DetectRepoRoot(ctx, dir)
	return err == nil
}

// HeadSHA reads the repository's current HEAD object id.
func HeadSHA(ctx context.Context, dir string) (string, error) {
	out, err := combinedReadExecRunner(ctx, dir, "git", "rev-parse", "--verify", "--end-of-options", "HEAD")
	if err != nil {
		return "", fmt.Errorf("reading HEAD: %w", err)
	}
	return strings.TrimSpace(string(out)), nil
}

// WorktreeAdd creates a new worktree at target on a new branch starting at
// baseRef. target must not exist yet. The branch is created with the
// worktree; nothing is checked out anywhere else.
func WorktreeAdd(ctx context.Context, repoRoot, target, branch, baseRef string) error {
	if _, ok := safeRefArg(branch); !ok {
		return fmt.Errorf("unsafe branch name %q", branch)
	}
	if baseRef == "" {
		baseRef = "HEAD"
	}
	if _, ok := safeRevisionEndpoint(baseRef); !ok {
		return fmt.Errorf("unsafe base ref %q", baseRef)
	}
	if err := os.MkdirAll(filepath.Dir(target), 0700); err != nil {
		return err
	}
	_, err := combinedExecRunner(ctx, repoRoot, "git", "worktree", "add", "-b", branch, "--end-of-options", target, baseRef)
	if err != nil {
		return fmt.Errorf("git worktree add: %w", err)
	}
	return nil
}

// WorktreeRemove removes the worktree at target. force discards an unclean
// tree; execution leftovers are disposable scratch by design.
func WorktreeRemove(ctx context.Context, repoRoot, target string, force bool) error {
	args := []string{"worktree", "remove"}
	if force {
		args = append(args, "--force")
	}
	args = append(args, "--end-of-options", target)
	if _, err := combinedExecRunner(ctx, repoRoot, "git", args...); err != nil {
		return fmt.Errorf("git worktree remove: %w", err)
	}
	return nil
}

// WorktreeDiffStat summarizes baseRef...HEAD inside the worktree the same
// way Wisle's retained-worktree receipt does: shortstat plus ahead count.
func WorktreeDiffStat(ctx context.Context, dir, baseRef string) (shortstat string, ahead int, err error) {
	if _, ok := safeRevisionEndpoint(baseRef); !ok {
		return "", 0, fmt.Errorf("unsafe base ref %q", baseRef)
	}
	out, statErr := combinedReadExecRunner(ctx, dir, "git", "diff", "--shortstat", "--end-of-options", baseRef+"...HEAD", "--")
	if statErr == nil {
		shortstat = strings.TrimSpace(string(out))
	}
	revOut, revErr := combinedReadExecRunner(ctx, dir, "git", "rev-list", "--count", "--end-of-options", baseRef+"..HEAD")
	if revErr == nil {
		fmt.Sscanf(strings.TrimSpace(string(revOut)), "%d", &ahead)
	}
	if statErr != nil && revErr != nil {
		return "", 0, fmt.Errorf("diffstat: %w", statErr)
	}
	return shortstat, ahead, nil
}

// BranchHead reads the object id of a branch without checking anything out.
func BranchHead(ctx context.Context, repoRoot, branch string) (string, error) {
	if _, ok := safeRefArg(branch); !ok {
		return "", fmt.Errorf("unsafe branch name %q", branch)
	}
	out, err := combinedReadExecRunner(ctx, repoRoot, "git", "rev-parse", "--verify", "--end-of-options", branch)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}
