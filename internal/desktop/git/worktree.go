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

// Merge/inspect primitives for the Captain owner actions, ported from
// vendor/dsh-shared/lib/git-worktree-ops.mjs mergeWorktreeOp and
// validateMergePreconditions: ref resolution, CAS drift checks, clean-tree
// precondition, abort-on-conflict.

// RepoClean reports whether the repository working tree and index carry no
// uncommitted changes, mirroring the `status --porcelain -uall` precondition.
func RepoClean(ctx context.Context, repoRoot string) (bool, error) {
	out, err := combinedReadExecRunner(ctx, repoRoot, "git", "status", "--porcelain", "-uall")
	if err != nil {
		return false, err
	}
	return strings.TrimSpace(string(out)) == "", nil
}

// DirtyFiles lists porcelain status lines of a worktree (untracked included).
func DirtyFiles(ctx context.Context, dir string) ([]string, error) {
	out, err := combinedReadExecRunner(ctx, dir, "git", "status", "--porcelain", "-uall")
	if err != nil {
		return nil, err
	}
	lines := []string{}
	for _, line := range strings.Split(string(out), "\n") {
		if trimmed := strings.TrimRight(line, " "); trimmed != "" {
			lines = append(lines, trimmed)
		}
	}
	return lines, nil
}

// ResolveCommit resolves ref^{commit} to its object id.
func ResolveCommit(ctx context.Context, repoRoot, ref string) (string, error) {
	if _, ok := safeRevisionEndpoint(ref); !ok {
		return "", fmt.Errorf("unsafe ref %q", ref)
	}
	out, err := combinedReadExecRunner(ctx, repoRoot, "git", "rev-parse", "--verify", "--end-of-options", ref+"^{commit}")
	if err != nil {
		return "", fmt.Errorf("cannot resolve ref %q", ref)
	}
	return strings.TrimSpace(string(out)), nil
}

// TreeOfCommit resolves oid^{tree}.
func TreeOfCommit(ctx context.Context, repoRoot, oid string) (string, error) {
	if !isHexOid(oid) {
		return "", fmt.Errorf("unsafe object id %q", oid)
	}
	out, err := combinedReadExecRunner(ctx, repoRoot, "git", "rev-parse", "--verify", "--end-of-options", oid+"^{tree}")
	if err != nil {
		return "", fmt.Errorf("cannot resolve tree of %q", oid)
	}
	return strings.TrimSpace(string(out)), nil
}

func isHexOid(s string) bool {
	if len(s) != 40 && len(s) != 64 {
		return false
	}
	for _, r := range s {
		if !(r >= '0' && r <= '9' || r >= 'a' && r <= 'f') {
			return false
		}
	}
	return true
}

// IsAncestor reports whether source is an ancestor of target, mirroring the
// already-merged short-circuit of mergeWorktreeOp.
func IsAncestor(ctx context.Context, repoRoot, sourceOid, targetOid string) bool {
	if !isHexOid(sourceOid) || !isHexOid(targetOid) {
		return false
	}
	_, err := combinedReadExecRunner(ctx, repoRoot, "git", "merge-base", "--is-ancestor", sourceOid, targetOid)
	return err == nil
}

// MergeResult mirrors mergeWorktreeOp's outcome payload.
type MergeResult struct {
	Merged           bool
	AlreadyMerged    bool
	Conflict         bool
	Aborted          bool
	ConflictFiles    []string
	PreviousTargetID string
	CommitID         string
	Reason           string
}

// MergeNoFF merges sourceRef into the checked-out target with --no-ff and a
// commit message, aborting cleanly on conflict and reporting the conflicted
// files, mirroring executeCheckedOutMerge. Callers validate the CAS
// preconditions first; this primitive only executes and classifies.
func MergeNoFF(ctx context.Context, repoRoot, sourceRef, message string) MergeResult {
	if _, ok := safeRefArg(sourceRef); !ok && !isHexOid(sourceRef) {
		return MergeResult{Reason: fmt.Sprintf("unsafe source ref %q", sourceRef)}
	}
	args := []string{"merge", "--no-ff"}
	if message != "" {
		args = append(args, "-m", message)
	} else {
		args = append(args, "--no-edit")
	}
	args = append(args, "--end-of-options", sourceRef)
	mergeOut, err := combinedExecRunner(ctx, repoRoot, "git", args...)
	if err == nil {
		head, headErr := HeadSHA(ctx, repoRoot)
		result := MergeResult{Merged: true}
		if headErr == nil {
			result.CommitID = head
		}
		return result
	}
	// Classify the failure and always attempt the abort, mirroring the
	// conflict -> merge --abort path.
	files := []string{}
	if out, diffErr := combinedReadExecRunner(ctx, repoRoot, "git", "diff", "--name-only", "--diff-filter=U"); diffErr == nil {
		for _, line := range strings.Split(string(out), "\n") {
			if trimmed := strings.TrimSpace(line); trimmed != "" {
				files = append(files, trimmed)
			}
		}
	}
	_, _ = combinedExecRunner(ctx, repoRoot, "git", "merge", "--abort")
	detail := strings.TrimSpace(string(mergeOut))
	if detail == "" {
		detail = err.Error() // detail-ok: merge failure detail surfaced as conflict reason evidence, not view state
	}
	return MergeResult{
		Conflict:      true,
		Aborted:       true,
		ConflictFiles: files,
		Reason:        detail,
	}
}

// DeleteBranch force-deletes a branch, mirroring reclaim's branch cleanup.
func DeleteBranch(ctx context.Context, repoRoot, branch string) error {
	if _, ok := safeRefArg(branch); !ok {
		return fmt.Errorf("unsafe branch name %q", branch)
	}
	if _, err := combinedExecRunner(ctx, repoRoot, "git", "branch", "-D", "--end-of-options", branch); err != nil {
		return fmt.Errorf("git branch -D: %w", err)
	}
	return nil
}

// CurrentBranch reads the checked-out branch name of a repository checkout,
// empty when detached.
func CurrentBranch(ctx context.Context, repoRoot string) (string, error) {
	out, err := stdoutReadExecRunner(ctx, repoRoot, "git", "symbolic-ref", "--short", "-q", "HEAD")
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}
