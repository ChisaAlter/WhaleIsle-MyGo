package captain

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"whaleisle/internal/desktop/git"
)

// Worktree lifecycle: the Go port of worktree-runner.js's isolation setup and
// path-guard.mjs's workspace boundary rules. System-dir/home/user-data
// checkouts are never valid worker roots; new-worktree executions run in an
// app-owned clone of the repo so the owner's tree is never mutated.

// ValidateWorkerCwd mirrors validateWorkerCwd in worktree-runner.js plus the
// path-guard boundary: cwd must be an existing directory inside a git work
// tree, and must not be the user's home, the DSH home, the app user-data
// directory, the os temp root, or a filesystem/system root. forbiddenRoots
// carries the app-specific roots (home, dshHome, userData); each is compared
// cleaned and case-insensitively on Windows.
func ValidateWorkerCwd(ctx context.Context, cwd string, forbiddenRoots ...string) error {
	trimmed := strings.TrimSpace(cwd)
	if trimmed == "" {
		return fail(ErrCodeInvalidArgument, "cwd is required")
	}
	info, err := os.Stat(trimmed)
	if err != nil || !info.IsDir() {
		return fail(ErrCodeInvalidArgument, fmt.Sprintf("cwd %q is not an existing directory", cwd))
	}
	abs, err := filepath.Abs(trimmed)
	if err != nil {
		return fail(ErrCodeInvalidArgument, fmt.Sprintf("cwd %q cannot be resolved", cwd))
	}
	clean := filepath.Clean(abs)
	volumeRoot := filepath.VolumeName(clean) + string(filepath.Separator)
	if clean == volumeRoot || clean == string(filepath.Separator) {
		return fail(ErrCodeInvalidArgument, "cwd must not be a filesystem root")
	}
	if clean == filepath.Clean(os.TempDir()) {
		return fail(ErrCodeInvalidArgument, "cwd must not be the shared temporary directory")
	}
	for _, root := range forbiddenRoots {
		root = strings.TrimSpace(root)
		if root == "" {
			continue
		}
		rootAbs, err := filepath.Abs(root)
		if err != nil {
			continue
		}
		if pathsEqual(clean, rootAbs) {
			return fail(ErrCodeInvalidArgument, fmt.Sprintf("cwd %q is a protected application or home directory", cwd))
		}
	}
	if !git.IsGitRepo(ctx, clean) {
		return fail(ErrCodeInvalidArgument, fmt.Sprintf("cwd %q is not inside a git repository", cwd))
	}
	return nil
}

func pathsEqual(a, b string) bool {
	a, b = filepath.Clean(a), filepath.Clean(b)
	if a == b {
		return true
	}
	// Windows volume paths compare case-insensitively; on other platforms the
	// exact check above already answered, making this a harmless no-op.
	return strings.EqualFold(a, b) && os.PathSeparator == '\\'
}

// WorktreeLayout is the prepared isolation for one execution.
type WorktreeLayout struct {
	RepoRoot     string
	WorktreePath string
	Branch       string
	BaseRef      string
	BaseSHA      string
	Isolated     bool
}

// WorktreeRoot is the app-owned parent every captain worktree lives under:
// <userData>/captain/worktrees/.
func WorktreeRoot(userData string) string {
	return filepath.Join(userData, "captain", "worktrees")
}

// PrepareWorktree validates the execution cwd and either creates the isolated
// worktree (new-worktree) or clears the isolation fields (same-folder),
// mirroring prepareWorktree in worktree-runner.js. forbiddenRoots forwards
// the ValidateWorkerCwd boundary.
func PrepareWorktree(ctx context.Context, userData string, x *Execution, forbiddenRoots ...string) (*WorktreeLayout, error) {
	cwd := strings.TrimSpace(x.Spec.Cwd)
	if err := ValidateWorkerCwd(ctx, cwd, forbiddenRoots...); err != nil {
		return nil, err
	}
	repoRoot, err := git.DetectRepoRoot(ctx, cwd)
	if err != nil {
		return nil, fail(ErrCodeInvalidArgument, err.Error()) // detail-ok: coded domain error message detail, not view state
	}
	layout := &WorktreeLayout{RepoRoot: repoRoot}
	if x.Spec.Into == IntoSameFolder {
		layout.WorktreePath = filepath.Clean(cwd)
		return layout, nil
	}

	baseRef := strings.TrimSpace(x.Spec.BaseRef)
	if baseRef == "" {
		baseRef = "HEAD"
	}
	if !git.ValidateBaseRef(baseRef) {
		return nil, fail(ErrCodeInvalidArgument, fmt.Sprintf("baseRef %q is not a safe revision", x.Spec.BaseRef))
	}
	branch := strings.TrimSpace(x.Spec.BranchName)
	if branch == "" {
		branch = defaultWorkBranch(x)
	}
	if !git.ValidateWorkBranch(ctx, repoRoot, branch) {
		return nil, fail(ErrCodeInvalidArgument, fmt.Sprintf("branchName %q is not a valid git branch name", branch))
	}
	target := filepath.Join(WorktreeRoot(userData), x.DispatchID)
	if _, err := os.Stat(target); err == nil {
		return nil, fail(ErrCodeInvalidArgument, fmt.Sprintf("worktree target %q already exists", target))
	}
	baseSHA, err := resolveBaseSHA(ctx, repoRoot, baseRef)
	if err != nil {
		return nil, fail(ErrCodeInvalidArgument, fmt.Sprintf("baseRef %q does not resolve: %v", baseRef, err)) // detail-ok: coded domain error message detail, not view state
	}
	if err := git.WorktreeAdd(ctx, repoRoot, target, branch, baseRef); err != nil {
		return nil, fail(ErrCodeItemsUnavailable, err.Error()) // detail-ok: coded domain error message detail, not view state
	}
	layout.WorktreePath = target
	layout.Branch = branch
	layout.BaseRef = baseRef
	layout.BaseSHA = baseSHA
	layout.Isolated = true
	return layout, nil
}

// defaultWorkBranch mirrors execution-engine.js's captain/<n>-<slug> naming:
// the item number when linked, otherwise the dispatch sequence tail.
func defaultWorkBranch(x *Execution) string {
	slug := slugify(x.Spec.Title)
	if slug == "" {
		slug = "work"
	}
	seq := x.DispatchID
	if len(seq) > 12 {
		seq = seq[:12]
	}
	return fmt.Sprintf("captain/%s-%s", seq, slug)
}

func resolveBaseSHA(ctx context.Context, repoRoot, baseRef string) (string, error) {
	if baseRef == "HEAD" {
		return git.HeadSHA(ctx, repoRoot)
	}
	return git.BranchHead(ctx, repoRoot, baseRef)
}

// SettleWorktreeEvidence collects the retained-worktree receipt facts at
// settle time, mirroring collectRetainedWorktreeEvidence in
// worktree-runner.js: current head plus the diffstat against base.
func SettleWorktreeEvidence(ctx context.Context, x *Execution, layout *WorktreeLayout) *WorktreeReceipt {
	if layout == nil || !layout.Isolated {
		return nil
	}
	receipt := &WorktreeReceipt{
		Path:     layout.WorktreePath,
		Branch:   layout.Branch,
		BaseRef:  layout.BaseRef,
		BaseSHA:  layout.BaseSHA,
		Retained: true,
	}
	if head, err := git.HeadSHA(ctx, layout.WorktreePath); err == nil {
		receipt.Head = head
	}
	base := layout.BaseSHA
	if base == "" {
		base = layout.BaseRef
	}
	if base != "" {
		if stat, ahead, err := git.WorktreeDiffStat(ctx, layout.WorktreePath, base); err == nil {
			receipt.DiffStat = stat
			receipt.Ahead = ahead
		}
	}
	return receipt
}

// removeWorktree deletes one tracked worktree, falling back to a plain
// recursive remove when git refuses (mirror of cleanupWorktree's unlink
// fallback in worktree-runner.js).
func removeWorktree(ctx context.Context, row WorktreeCleanup) error {
	if err := git.WorktreeRemove(ctx, row.RepoRoot, row.Path, true); err != nil {
		if rmErr := os.RemoveAll(row.Path); rmErr != nil {
			return fmt.Errorf("worktree cleanup: %v; fallback remove: %w", err, rmErr)
		}
	}
	return nil
}
