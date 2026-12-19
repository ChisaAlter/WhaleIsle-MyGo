package git

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
)

// OperationKind identifies an active multi-step Git operation in the worktree.
type OperationKind string

const (
	OperationNone       OperationKind = ""
	OperationMerge      OperationKind = "merge"
	OperationRebase     OperationKind = "rebase"
	OperationCherryPick OperationKind = "cherry-pick"
	OperationRevert     OperationKind = "revert"
	OperationSequencer  OperationKind = "sequencer"
)

// InProgressOperation summarizes an active merge, rebase, cherry-pick, revert,
// or sequencer state together with the number of unmerged conflicted files.
type InProgressOperation struct {
	Kind          OperationKind
	UnmergedCount int
}

// RepositoryStatus is the local titlebar status. No fetch, account lookup or
// change-request request runs as part of a status refresh.
type RepositoryStatus struct {
	Branch, Upstream, DefaultBranch string
	IsRepo, Dirty, HasOrigin        bool
	HasUpstream, IsDefault          bool
	Ahead, Behind, AheadOfDefault   int
	AheadUnreliable                 bool
	InProgressOp                    OperationKind
	UnmergedCount                   int
}

func (s RepositoryStatus) InProgressOperation() InProgressOperation {
	return InProgressOperation{Kind: s.InProgressOp, UnmergedCount: s.UnmergedCount}
}

func (s RepositoryStatus) CanPush() bool {
	return s.IsRepo && s.Branch != "" && s.InProgressOp == OperationNone && s.UnmergedCount == 0 && s.Behind == 0 && (s.Ahead > 0 || s.AheadUnreliable) && (s.HasUpstream || s.HasOrigin)
}

func (s RepositoryStatus) CanCreatePR() bool {
	return s.IsRepo && s.Branch != "" && s.InProgressOp == OperationNone && s.UnmergedCount == 0 && !s.Dirty && s.Behind == 0 && s.AheadOfDefault > 0 && (s.HasUpstream || s.HasOrigin)
}

type statusTextRunner func(ctx context.Context, args ...string) (string, error)

func parseRefInventory(out string) (exists map[string]bool, symrefs map[string]string) {
	exists = map[string]bool{}
	symrefs = map[string]string{}
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSuffix(line, "\r")
		if line == "" {
			continue
		}
		fields := strings.Split(line, "\t")
		if len(fields) < 2 || fields[0] == "" {
			continue
		}
		exists[fields[0]] = true
		if fields[1] != "" {
			symrefs[fields[0]] = fields[1]
		}
	}
	return exists, symrefs
}

func statusStdoutText(ctx context.Context, root string, args ...string) (string, error) {
	out, err := stdoutReadExecRunner(ctx, root, "git", args...)
	return strings.TrimSpace(string(out)), err
}

func ReadRepositoryStatus(ctx context.Context, root string) (RepositoryStatus, error) {
	return readRepositoryStatus(ctx, root, func(ctx context.Context, args ...string) (string, error) {
		return statusStdoutText(ctx, root, args...)
	})
}

func readRepositoryStatus(ctx context.Context, root string, run statusTextRunner) (RepositoryStatus, error) {
	var status RepositoryStatus
	if cleanWorkspaceRoot(root) == "" {
		return status, ErrNotRepo
	}
	if ctx == nil {
		ctx = context.Background()
	}
	porcelain, err := run(ctx, "status", "--porcelain=v2", "--branch")
	if err != nil {
		if ctx.Err() != nil {
			return status, ctx.Err()
		}
		inside, insideErr := run(ctx, "rev-parse", "--is-inside-work-tree")
		if ctx.Err() != nil {
			return status, ctx.Err()
		}
		if insideErr != nil || inside != "true" {
			return status, ErrNotRepo
		}
		status.IsRepo = true
		return status, err
	}
	status.IsRepo = true
	sawCounts := false
	for _, line := range strings.Split(porcelain, "\n") {
		switch {
		case strings.HasPrefix(line, "# branch.head "):
			name := strings.TrimSpace(strings.TrimPrefix(line, "# branch.head "))
			if !strings.HasPrefix(name, "(") {
				status.Branch = name
			}
		case strings.HasPrefix(line, "# branch.upstream "):
			status.Upstream = strings.TrimSpace(strings.TrimPrefix(line, "# branch.upstream "))
		case strings.HasPrefix(line, "# branch.ab "):
			counts := strings.Fields(strings.TrimPrefix(line, "# branch.ab "))
			if len(counts) == 2 {
				status.Ahead, _ = strconv.Atoi(strings.TrimPrefix(counts[0], "+"))
				status.Behind, _ = strconv.Atoi(strings.TrimPrefix(counts[1], "-"))
				sawCounts = true
			}
		case line != "" && !strings.HasPrefix(line, "#"):
			status.Dirty = true
			if strings.HasPrefix(line, "u ") {
				status.UnmergedCount++
			}
		}
	}
	if gitDir := resolveGitDirLocal(cleanWorkspaceRoot(root)); gitDir != "" {
		status.InProgressOp = detectInProgressOpFromGitDir(gitDir)
	}
	status.HasUpstream = status.Upstream != "" && sawCounts
	if ctx.Err() != nil {
		return status, ctx.Err()
	}

	var (
		remotesText string
		refsText    string
		configured  string
		wg          sync.WaitGroup
	)
	prefetchMergeBase := status.Branch != "" && !status.HasUpstream
	wg.Add(2)
	go func() {
		defer wg.Done()
		remotesText, _ = run(ctx, "remote")
	}()
	go func() {
		defer wg.Done()
		refsText, _ = run(ctx, "for-each-ref", "--format=%(refname)%09%(symref)%09.", "refs/heads", "refs/remotes")
	}()
	if prefetchMergeBase {
		wg.Add(1)
		go func() {
			defer wg.Done()
			configured, _ = run(ctx, "config", "--get", "branch."+status.Branch+".gh-merge-base")
		}()
	}
	wg.Wait()
	if err := ctx.Err(); err != nil {
		return status, err
	}

	remotes := strings.Fields(remotesText)
	primary := ""
	if len(remotes) > 0 {
		primary = remotes[0]
	}
	for _, remote := range remotes {
		if remote == "origin" {
			status.HasOrigin, primary = true, remote
		}
	}
	exists, symrefs := parseRefInventory(refsText)
	defaultBranch := func(remote string) string {
		if remote != "" {
			if ref, ok := symrefs["refs/remotes/"+remote+"/HEAD"]; ok {
				return strings.TrimPrefix(ref, "refs/remotes/"+remote+"/")
			}
		}
		for _, candidate := range []string{"main", "master"} {
			if exists["refs/heads/"+candidate] {
				return candidate
			}
		}
		return ""
	}
	if status.HasOrigin {
		status.DefaultBranch = defaultBranch(primary)
	} else {
		status.DefaultBranch = defaultBranch("")
	}
	status.IsDefault = status.Branch != "" && (status.Branch == status.DefaultBranch || (status.DefaultBranch == "" && (status.Branch == "main" || status.Branch == "master")))
	if status.Branch != "" && (!status.IsDefault || !status.HasUpstream) {
		if !prefetchMergeBase {
			configured, _ = run(ctx, "config", "--get", "branch."+status.Branch+".gh-merge-base")
			if err := ctx.Err(); err != nil {
				return status, err
			}
		}
		baseDefault := status.DefaultBranch
		if !status.HasOrigin && primary != "" {
			baseDefault = defaultBranch(primary)
		}
		base := ""
		for _, candidate := range []string{configured, baseDefault, "main", "master"} {
			candidate = strings.TrimPrefix(candidate, "origin/")
			if primary != "" {
				candidate = strings.TrimPrefix(candidate, primary+"/")
			}
			if candidate == "" || candidate == status.Branch {
				continue
			}
			if primary != "" && exists["refs/remotes/"+primary+"/"+candidate] {
				base = primary + "/" + candidate
				break
			}
			if exists["refs/heads/"+candidate] {
				base = candidate
				break
			}
		}
		count := 0
		if base != "" {
			if rangeSpec, ok := safeRevisionRange(base + "..HEAD"); !ok {
				status.AheadUnreliable = true
			} else {
				value, e := run(ctx, "rev-list", "--count", "--end-of-options", rangeSpec)
				count, err = strconv.Atoi(value)
				status.AheadUnreliable = e != nil || err != nil
				count = max(0, count)
			}
		}
		if !status.HasUpstream {
			status.Ahead, status.Behind = count, 0
		}
		if !status.IsDefault {
			status.AheadOfDefault = count
		}
	}
	if err := ctx.Err(); err != nil {
		return status, err
	}
	return status, nil
}

// resolveGitDirLocal resolves the .git directory for root by walking parent
// directories and parsing worktree/submodule .git files, avoiding an extra git
// subprocess on every status refresh.
func resolveGitDirLocal(root string) string {
	dir := cleanWorkspaceRoot(root)
	if dir == "" {
		return ""
	}
	for {
		candidate := filepath.Join(dir, ".git")
		info, err := os.Stat(candidate)
		if err == nil {
			if info.IsDir() {
				return candidate
			}
			raw, readErr := os.ReadFile(candidate)
			if readErr == nil {
				line := strings.TrimSpace(string(raw))
				if strings.HasPrefix(strings.ToLower(line), "gitdir:") {
					target := strings.TrimSpace(line[len("gitdir:"):])
					if target != "" {
						if !filepath.IsAbs(target) {
							target = filepath.Join(dir, target)
						}
						return filepath.Clean(target)
					}
				}
			}
			return ""
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return ""
		}
		dir = parent
	}
}

func detectInProgressOpFromGitDir(gitDir string) OperationKind {
	if gitDir == "" {
		return OperationNone
	}
	checks := []struct {
		name string
		kind OperationKind
	}{
		{"rebase-merge", OperationRebase},
		{"rebase-apply", OperationRebase},
		{"MERGE_HEAD", OperationMerge},
		{"CHERRY_PICK_HEAD", OperationCherryPick},
		{"REVERT_HEAD", OperationRevert},
		{"sequencer", OperationSequencer},
	}
	for _, check := range checks {
		if _, err := os.Stat(filepath.Join(gitDir, check.name)); err == nil {
			return check.kind
		}
	}
	return OperationNone
}

func countUnmergedPaths(lsFilesOutput string) int {
	seen := map[string]struct{}{}
	for _, line := range strings.Split(lsFilesOutput, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if _, path, ok := strings.Cut(line, "\t"); ok && path != "" {
			seen[path] = struct{}{}
		} else {
			seen[line] = struct{}{}
		}
	}
	return len(seen)
}

// DetectInProgressOperation inspects the repository's git directory and index
// to identify any active merge, rebase, cherry-pick, revert, or sequencer
// operation along with the number of unmerged conflicted files.
func DetectInProgressOperation(ctx context.Context, root string) (InProgressOperation, error) {
	root = cleanWorkspaceRoot(root)
	if root == "" {
		return InProgressOperation{}, ErrNotRepo
	}
	if ctx == nil {
		ctx = context.Background()
	}
	gitDir := resolveGitDirLocal(root)
	if gitDir == "" {
		resolved, err := selectedText(ctx, root, "", "rev-parse", "--path-format=absolute", "--git-dir")
		if err != nil {
			return InProgressOperation{}, err
		}
		gitDir = resolved
	}
	op := InProgressOperation{
		Kind: detectInProgressOpFromGitDir(gitDir),
	}
	repo, err := selectedText(ctx, root, "", "rev-parse", "--show-toplevel")
	if err != nil {
		return InProgressOperation{}, err
	}
	unmerged, err := selectedText(ctx, repo, "", "ls-files", "--unmerged")
	if err != nil {
		return InProgressOperation{}, err
	}
	op.UnmergedCount = countUnmergedPaths(unmerged)
	return op, nil
}

func requireNoInProgressOperation(ctx context.Context, root string) error {
	op, err := DetectInProgressOperation(ctx, root)
	if err != nil {
		return err
	}
	if op.Kind != OperationNone {
		return errors.New("finish or abort the current merge, rebase, cherry-pick, or revert operation first")
	}
	if op.UnmergedCount > 0 {
		return errors.New("resolve all unmerged index entries first")
	}
	return nil
}

func sequencerSubcommand(gitDir string) string {
	if gitDir != "" {
		if raw, err := os.ReadFile(filepath.Join(gitDir, "sequencer", "todo")); err == nil {
			for _, line := range strings.Split(string(raw), "\n") {
				line = strings.TrimSpace(line)
				if line == "" || strings.HasPrefix(line, "#") {
					continue
				}
				if strings.HasPrefix(line, "revert ") {
					return "revert"
				}
				break
			}
		}
	}
	return "cherry-pick"
}

func operationSubcommand(kind OperationKind, gitDir string) (string, error) {
	switch kind {
	case OperationMerge:
		return "merge", nil
	case OperationRebase:
		return "rebase", nil
	case OperationCherryPick:
		return "cherry-pick", nil
	case OperationRevert:
		return "revert", nil
	case OperationSequencer:
		return sequencerSubcommand(gitDir), nil
	default:
		return "", errors.New("no merge, rebase, cherry-pick, or revert operation is in progress")
	}
}

// ContinueOperation continues the currently active merge, rebase, cherry-pick,
// or revert operation after conflicts have been resolved and staged.
func ContinueOperation(root string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), DefaultCommandTimeout)
	defer cancel()
	return ContinueOperationContext(ctx, root)
}

func ContinueOperationContext(ctx context.Context, root string) (string, error) {
	if cleanWorkspaceRoot(root) == "" {
		return "", ErrNotRepo
	}
	ctx, release, err := AcquireWrite(ctx, root, ReferenceWrite)
	if err != nil {
		return "", err
	}
	defer release()
	op, err := DetectInProgressOperation(ctx, root)
	if err != nil {
		return "", err
	}
	if op.Kind == OperationNone {
		return "", errors.New("no merge, rebase, cherry-pick, or revert operation is in progress")
	}
	if op.UnmergedCount > 0 {
		return "", errors.New("resolve and stage all conflicted files before continuing")
	}
	subcmd, err := operationSubcommand(op.Kind, resolveGitDirLocal(root))
	if err != nil {
		return "", err
	}
	return selectedText(ctx, root, "", subcmd, "--continue")
}

// AbortOperation aborts the currently active merge, rebase, cherry-pick, or
// revert operation and restores the repository to its pre-operation state.
func AbortOperation(root string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), DefaultCommandTimeout)
	defer cancel()
	return AbortOperationContext(ctx, root)
}

func AbortOperationContext(ctx context.Context, root string) (string, error) {
	if cleanWorkspaceRoot(root) == "" {
		return "", ErrNotRepo
	}
	ctx, release, err := AcquireWrite(ctx, root, ReferenceWrite)
	if err != nil {
		return "", err
	}
	defer release()
	op, err := DetectInProgressOperation(ctx, root)
	if err != nil {
		return "", err
	}
	if op.Kind == OperationNone {
		return "", errors.New("no merge, rebase, cherry-pick, or revert operation is in progress")
	}
	subcmd, err := operationSubcommand(op.Kind, resolveGitDirLocal(root))
	if err != nil {
		return "", err
	}
	return selectedText(ctx, root, "", subcmd, "--abort")
}
