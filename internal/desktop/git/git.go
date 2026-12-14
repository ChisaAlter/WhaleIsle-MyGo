// Package git reads lightweight workspace Git state for M7 chrome (branch, dirty)
// and runs fetch/pull/push via the git CLI.
package git

import (
	"bytes"
	"context"
	"errors"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"whaleisle/internal/processutil"
)

// ErrNotRepo means workspaceRoot is empty or not inside a Git work tree.
var ErrNotRepo = errors.New("git: not a repository")

// ErrEmptyCommitMessage means CommitAll was called with a blank message.
var ErrEmptyCommitMessage = errors.New("git: empty commit message")

// DefaultCommandTimeout bounds fetch/pull/push when no deadline is passed.
const DefaultCommandTimeout = 2 * time.Minute

func isGitExecutable(name string) bool {
	base := strings.ToLower(filepath.Base(strings.TrimSpace(name)))
	return base == "git" || base == "git.exe"
}

// gitCommand is the single place a git child is constructed: every git call
// must carry the shared pipe grace, or a descendant that inherited the output
// pipe keeps CombinedOutput blocked long after the deadline killed the child.
// It also disables core.fsmonitor for every git invocation so inspecting
// untrusted repositories cannot silently execute external commands.
func gitCommand(ctx context.Context, name string, args ...string) *exec.Cmd {
	if isGitExecutable(name) {
		prefixed := make([]string, 0, len(args)+2)
		prefixed = append(prefixed, "-c", "core.fsmonitor=false")
		prefixed = append(prefixed, args...)
		args = prefixed
	}
	cmd := processutil.CommandContext(ctx, name, args...)
	configureGitProcess(cmd)
	return cmd
}

// Snapshot is branch name plus whether the work tree has local changes.
type Snapshot struct {
	Branch string
	Dirty  bool
	Status *RepositoryStatus
}

type runner func(dir string, name string, args ...string) ([]byte, error)

type combinedRunner func(ctx context.Context, dir, name string, args ...string) ([]byte, error)

func combinedExecRunner(ctx context.Context, dir, name string, args ...string) ([]byte, error) {
	if ctx != nil && ctx.Err() != nil {
		return nil, ctx.Err()
	}
	cmd := gitCommand(ctx, name, args...)
	cmd.Dir = dir
	cmd.Env = gitChildEnv()
	return observedCombinedOutput(ctx, cmd)
}

func combinedReadExecRunner(ctx context.Context, dir, name string, args ...string) ([]byte, error) {
	if ctx != nil && ctx.Err() != nil {
		return nil, ctx.Err()
	}
	cmd := gitCommand(ctx, name, args...)
	cmd.Dir = dir
	cmd.Env = append(gitChildEnv(), "GIT_OPTIONAL_LOCKS=0")
	return observedCombinedOutput(ctx, cmd)
}

// stdoutReadExecRunner captures stdout cleanly without folding git stderr
// warnings (such as CRLF notices) into diff patches or porcelain streams.
// When the child fails, any stderr output is preserved in the returned error.
func stdoutReadExecRunner(ctx context.Context, dir, name string, args ...string) ([]byte, error) {
	if ctx != nil && ctx.Err() != nil {
		return nil, ctx.Err()
	}
	cmd := gitCommand(ctx, name, args...)
	cmd.Dir = dir
	cmd.Env = append(gitChildEnv(), "GIT_OPTIONAL_LOCKS=0")
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	if err != nil && stderr.Len() > 0 {
		msg := strings.TrimSpace(stderr.String())
		if msg != "" {
			return stdout.Bytes(), errors.New(err.Error() + ": " + msg)
		}
	}
	return stdout.Bytes(), err
}

func cleanWorkspaceRoot(workspaceRoot string) string {
	root := strings.TrimSpace(workspaceRoot)
	if root == "" {
		return ""
	}
	return filepath.Clean(root)
}

// WorkspaceSnapshot reads local branch, dirtiness and divergence for the
// selected repository. It does not fetch or consult an account.
func WorkspaceSnapshot(workspaceRoot string) (Snapshot, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	status, err := ReadRepositoryStatus(ctx, workspaceRoot)
	if err != nil {
		return Snapshot{}, err
	}
	branch := status.Branch
	if branch == "" {
		branch = "HEAD"
	}
	return Snapshot{Branch: branch, Dirty: status.Dirty, Status: &status}, nil
}

func workspaceSnapshot(workspaceRoot string, run runner) (Snapshot, error) {
	root := cleanWorkspaceRoot(workspaceRoot)
	if root == "" {
		return Snapshot{}, ErrNotRepo
	}

	branchOut, err := run(root, "git", "branch", "--show-current")
	if err != nil {
		return Snapshot{}, ErrNotRepo
	}
	branch := strings.TrimSpace(string(branchOut))
	if branch == "" {
		branch = "HEAD"
	}

	statusOut, err := run(root, "git", "status", "-sb")
	if err != nil {
		return Snapshot{}, err
	}
	return Snapshot{
		Branch: branch,
		Dirty:  dirtyFromShortStatus(statusOut),
	}, nil
}

func dirtyFromShortStatus(out []byte) bool {
	lines := bytes.Split(bytes.TrimSpace(out), []byte("\n"))
	if len(lines) <= 1 {
		return false
	}
	for _, ln := range lines[1:] {
		if len(bytes.TrimSpace(ln)) > 0 {
			return true
		}
	}
	return false
}

// FormatBadge returns a compact title-bar label (branch plus dirty marker).
func FormatBadge(s Snapshot) string {
	if s.Branch == "" {
		return ""
	}
	if s.Dirty {
		return s.Branch + " •"
	}
	return s.Branch
}

// Fetch runs `git fetch` in workspaceRoot and returns combined stdout/stderr.
func Fetch(workspaceRoot string) (string, error) {
	release, err := acquireBackgroundWrite(workspaceRoot, ReferenceWrite)
	if err != nil {
		return "", err
	}
	defer release()
	return runGitCommand(workspaceRoot, DefaultCommandTimeout, combinedExecRunner, "fetch")
}

// Pull updates only by fast-forward; divergent history is left for explicit resolution.
func Pull(workspaceRoot string) (string, error) {
	release, err := acquireBackgroundWrite(workspaceRoot, ReferenceWrite)
	if err != nil {
		return "", err
	}
	defer release()
	return runGitCommand(workspaceRoot, DefaultCommandTimeout, combinedExecRunner, "pull", "--ff-only")
}

// PullRebase runs `git pull --rebase` in workspaceRoot under ReferenceWrite.
func PullRebase(workspaceRoot string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), DefaultCommandTimeout)
	defer cancel()
	return PullRebaseContext(ctx, workspaceRoot)
}

func PullRebaseContext(ctx context.Context, workspaceRoot string) (string, error) {
	root := cleanWorkspaceRoot(workspaceRoot)
	if root == "" {
		return "", ErrNotRepo
	}
	ctx, release, err := AcquireWrite(ctx, root, ReferenceWrite)
	if err != nil {
		return "", err
	}
	defer release()
	if err := requireNoInProgressOperation(ctx, root); err != nil {
		return "", err
	}
	return runGitCommandContext(ctx, root, DefaultCommandTimeout, combinedExecRunner, "pull", "--rebase")
}

// PullMerge runs `git pull --no-rebase --no-edit` in workspaceRoot under ReferenceWrite.
func PullMerge(workspaceRoot string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), DefaultCommandTimeout)
	defer cancel()
	return PullMergeContext(ctx, workspaceRoot)
}

func PullMergeContext(ctx context.Context, workspaceRoot string) (string, error) {
	root := cleanWorkspaceRoot(workspaceRoot)
	if root == "" {
		return "", ErrNotRepo
	}
	ctx, release, err := AcquireWrite(ctx, root, ReferenceWrite)
	if err != nil {
		return "", err
	}
	defer release()
	if err := requireNoInProgressOperation(ctx, root); err != nil {
		return "", err
	}
	return runGitCommandContext(ctx, root, DefaultCommandTimeout, combinedExecRunner, "pull", "--no-rebase", "--no-edit")
}

// Push runs `git push` in workspaceRoot and returns combined stdout/stderr.
func Push(workspaceRoot string) (string, error) {
	release, err := acquireBackgroundWrite(workspaceRoot, ReferenceWrite)
	if err != nil {
		return "", err
	}
	defer release()
	return runGitCommand(workspaceRoot, DefaultCommandTimeout, combinedExecRunner, "push")
}

// CommitAll runs `git add -A` then `git commit -m` in workspaceRoot.
func CommitAll(workspaceRoot, message string) (string, error) {
	if strings.TrimSpace(message) == "" {
		return "", ErrEmptyCommitMessage
	}
	release, err := acquireBackgroundWrite(workspaceRoot, ReferenceWrite)
	if err != nil {
		return "", err
	}
	defer release()
	return commitAll(workspaceRoot, message, DefaultCommandTimeout, combinedExecRunner)
}

func commitAll(workspaceRoot, message string, timeout time.Duration, run combinedRunner) (string, error) {
	message = strings.TrimSpace(message)
	if message == "" {
		return "", ErrEmptyCommitMessage
	}
	root := cleanWorkspaceRoot(workspaceRoot)
	if root == "" {
		return "", ErrNotRepo
	}
	if _, err := runGitCommand(root, timeout, run, "add", "-A"); err != nil {
		return "", err
	}
	return runGitCommand(root, timeout, run, "commit", "-m", message)
}

// Diff runs `git diff` in workspaceRoot, optionally scoped to rel paths under the repo root.
// Git exits 1 when there are differences; that case is treated as success with output.
func Diff(workspaceRoot string, paths ...string) (string, error) {
	return runGitDiff(workspaceRoot, DefaultCommandTimeout, combinedDiffRunner, paths...)
}

func combinedDiffRunner(ctx context.Context, dir, name string, args ...string) ([]byte, error) {
	if ctx != nil && ctx.Err() != nil {
		return nil, ctx.Err()
	}
	cmd := gitCommand(ctx, name, args...)
	cmd.Dir = dir
	cmd.Env = append(gitChildEnv(), "GIT_OPTIONAL_LOCKS=0")
	out, err := cmd.CombinedOutput()
	if err == nil {
		return out, nil
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) && exitErr.ExitCode() == 1 {
		return out, nil
	}
	return out, err
}

func runGitDiff(workspaceRoot string, timeout time.Duration, run combinedRunner, paths ...string) (string, error) {
	root := cleanWorkspaceRoot(workspaceRoot)
	if root == "" {
		return "", ErrNotRepo
	}
	if timeout <= 0 {
		timeout = DefaultCommandTimeout
	}
	ctxCheck, cancelCheck := context.WithTimeout(context.Background(), timeout)
	defer cancelCheck()
	if _, err := run(ctxCheck, root, "git", "rev-parse", "--is-inside-work-tree"); err != nil {
		return "", ErrNotRepo
	}
	args := []string{"--literal-pathspecs", "diff", "--no-color", "--no-ext-diff", "--no-textconv"}
	if trimmed := trimPathArgs(paths); len(trimmed) > 0 {
		args = append(args, "--")
		args = append(args, trimmed...)
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	out, err := run(ctx, root, "git", args...)
	return strings.TrimRight(string(out), "\r\n"), err
}

func runGitDiffCommandContext(parent context.Context, workspaceRoot string, timeout time.Duration, run combinedRunner, subcommand string, extraArgs ...string) (string, error) {
	root := cleanWorkspaceRoot(workspaceRoot)
	if root == "" {
		return "", ErrNotRepo
	}
	if parent == nil {
		parent = context.Background()
	}
	if err := parent.Err(); err != nil {
		return "", err
	}
	if timeout <= 0 {
		timeout = DefaultCommandTimeout
	}
	args := gitCLIArgs(subcommand, extraArgs...)
	ctx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()
	out, err := run(ctx, root, "git", args...)
	return strings.TrimRight(string(out), "\r\n"), err
}

func trimPathArgs(paths []string) []string {
	var out []string
	for _, p := range paths {
		p = strings.TrimSpace(p)
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}

func runGitCommand(workspaceRoot string, timeout time.Duration, run combinedRunner, subcommand string, extraArgs ...string) (string, error) {
	return runGitCommandContext(context.Background(), workspaceRoot, timeout, run, subcommand, extraArgs...)
}

func runGitCommandContext(parent context.Context, workspaceRoot string, timeout time.Duration, run combinedRunner, subcommand string, extraArgs ...string) (string, error) {
	root := cleanWorkspaceRoot(workspaceRoot)
	if root == "" {
		return "", ErrNotRepo
	}
	if parent == nil {
		parent = context.Background()
	}
	if err := parent.Err(); err != nil {
		return "", err
	}
	if timeout <= 0 {
		timeout = DefaultCommandTimeout
	}
	args := gitCLIArgs(subcommand, extraArgs...)
	ctx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()
	out, err := run(ctx, root, "git", args...)
	return strings.TrimSpace(string(out)), err
}

// gitCLIArgs builds argv passed to the git executable (subcommand first).
func gitCLIArgs(subcommand string, extra ...string) []string {
	args := make([]string, 0, 1+len(extra))
	args = append(args, subcommand)
	args = append(args, extra...)
	return args
}
