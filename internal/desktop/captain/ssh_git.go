package captain

import (
	"context"
	"fmt"
	"strconv"
	"strings"
)

// Remote git operations over SSH exec. Each mirrors one internal/desktop/git
// primitive with the same validation rules (refsafe-checked refs/branches,
// --end-of-options/-- where git accepts them) and runs in the remote repo or
// worktree through a hardened shell line whose every word is POSIX-quoted.

// sshGitEnv lists non-persistent environment overrides applied to every remote
// git invocation so untrusted repositories or remote shell profiles cannot
// trigger interactive prompts, system config, or external SSH/askpass helpers.
var sshGitEnv = []string{
	"GIT_TERMINAL_PROMPT=0",
	"GIT_CONFIG_NOSYSTEM=1",
	"GIT_SSH=",
	"GIT_SSH_COMMAND=",
	"GIT_ASKPASS=",
	"SSH_ASKPASS=",
}

// sshGitSafeConfig lists per-invocation git -c overrides that neutralize
// repository-level executable config (.git/config) and hooks (.git/hooks/)
// without modifying the remote host's ~/.gitconfig or the target repository.
var sshGitSafeConfig = []string{
	"-c", "core.fsmonitor=false",
	"-c", "core.hooksPath=/dev/null",
	"-c", "core.sshCommand=false",
	"-c", "core.gitProxy=false",
	"-c", "core.pager=cat",
	"-c", "core.editor=false",
	"-c", "core.askPass=",
	"-c", "diff.external=",
	"-c", "protocol.ext.allow=never",
	"-c", "gpg.program=false",
	"-c", "commit.gpgSign=false",
	"-c", "credential.helper=",
	"-c", "merge.default=text",
	"-c", "filter.lfs.clean=",
	"-c", "filter.lfs.smudge=",
	"-c", "filter.lfs.process=",
	"-c", "filter.lfs.required=false",
}

// sshGitCommand builds one POSIX-quoted remote shell command that runs git with
// hardened environment variables and -c config overrides. When repo is
// non-empty, "-C <repo>" is inserted before subcommandArgs.
func sshGitCommand(repo string, subcommandArgs ...string) string {
	argv := make([]string, 0, 2+len(sshGitEnv)+len(sshGitSafeConfig)+2+len(subcommandArgs))
	argv = append(argv, "env")
	argv = append(argv, sshGitEnv...)
	argv = append(argv, "git")
	argv = append(argv, sshGitSafeConfig...)
	if repo != "" {
		argv = append(argv, "-C", repo)
	}
	argv = append(argv, subcommandArgs...)
	return shellJoin(argv)
}

// sshGitError is a remote command's failure verdict: exit code plus the
// trimmed stderr/stdout evidence. Never a transport error — those come from
// the executor itself.
func sshGitError(op string, stdout, stderr string, code int) error {
	detail := strings.TrimSpace(stderr)
	if detail == "" {
		detail = strings.TrimSpace(stdout)
	}
	if len(detail) > 400 {
		detail = detail[:400]
	}
	return fmt.Errorf("%s failed on the remote machine (exit %d): %s", op, code, detail) // detail-ok: remote command evidence for the outcome comment, not view state
}

// sshProbeHome resolves the remote account's home once so worktree paths are
// absolute in every later command.
func sshProbeHome(ctx context.Context, ex SSHExecutor) (string, error) {
	stdout, _, code, err := sshRun(ctx, ex, `printf '%s' "$HOME"`)
	if err != nil {
		return "", err
	}
	if code != 0 {
		return "", sshGitError("home resolution", stdout, "", code)
	}
	home := strings.TrimSpace(stdout)
	if home == "" {
		return "", fmt.Errorf("remote home resolution returned an empty path")
	}
	return home, nil
}

// sshIsGitWorkTree rejects a remote repo path that is not a git work tree.
func sshIsGitWorkTree(ctx context.Context, ex SSHExecutor, repo string) (bool, error) {
	stdout, _, code, err := sshRun(ctx, ex, sshGitCommand(repo, "rev-parse", "--is-inside-work-tree"))
	if err != nil {
		return false, err
	}
	return code == 0 && strings.TrimSpace(stdout) == "true", nil
}

// sshRevParse resolves one ref remotely; empty output means unresolvable.
func sshRevParse(ctx context.Context, ex SSHExecutor, repo, ref string) (string, error) {
	stdout, stderr, code, err := sshRun(ctx, ex, sshGitCommand(repo, "rev-parse", "--verify", "--end-of-options", ref+"^{commit}"))
	if err != nil {
		return "", err
	}
	if code != 0 {
		return "", sshGitError("rev-parse "+ref, stdout, stderr, code)
	}
	return strings.TrimSpace(stdout), nil
}

// sshTreeOf reads the tree oid of one commit, the merge CAS token.
func sshTreeOf(ctx context.Context, ex SSHExecutor, repo, ref string) (string, error) {
	stdout, stderr, code, err := sshRun(ctx, ex, sshGitCommand(repo, "rev-parse", "--verify", "--end-of-options", ref+"^{tree}"))
	if err != nil {
		return "", err
	}
	if code != 0 {
		return "", sshGitError("tree of "+ref, stdout, stderr, code)
	}
	return strings.TrimSpace(stdout), nil
}

// sshWorktreeAdd creates the remote worktree on a new branch from base.
func sshWorktreeAdd(ctx context.Context, ex SSHExecutor, repo, worktree, branch, base string) error {
	stdout, stderr, code, err := sshRun(ctx, ex, sshGitCommand(repo, "worktree", "add", "-b", branch, "--", worktree, base))
	if err != nil {
		return err
	}
	if code != 0 {
		return sshGitError("worktree add", stdout, stderr, code)
	}
	return nil
}

// sshPathExists probes one remote path without shell globbing.
func sshPathExists(ctx context.Context, ex SSHExecutor, path string) (bool, error) {
	_, _, code, err := sshRun(ctx, ex, "test -d "+shq(path))
	if err != nil {
		return false, err
	}
	return code == 0, nil
}

// sshWorktreeRemove force-removes one remote worktree.
func sshWorktreeRemove(ctx context.Context, ex SSHExecutor, repo, worktree string) error {
	stdout, stderr, code, err := sshRun(ctx, ex, sshGitCommand(repo, "worktree", "remove", "--force", "--", worktree))
	if err != nil {
		return err
	}
	if code != 0 {
		return sshGitError("worktree remove", stdout, stderr, code)
	}
	return nil
}

// sshBranchDelete force-deletes one remote branch.
func sshBranchDelete(ctx context.Context, ex SSHExecutor, repo, branch string) error {
	stdout, stderr, code, err := sshRun(ctx, ex, sshGitCommand(repo, "branch", "-D", "--end-of-options", branch))
	if err != nil {
		return err
	}
	if code != 0 {
		return sshGitError("branch -D", stdout, stderr, code)
	}
	return nil
}

// sshStatusPorcelain reports whether the remote checkout is clean.
func sshStatusPorcelain(ctx context.Context, ex SSHExecutor, repo string) (clean bool, err error) {
	stdout, stderr, code, err := sshRun(ctx, ex, sshGitCommand(repo, "status", "--porcelain", "-uall"))
	if err != nil {
		return false, err
	}
	if code != 0 {
		return false, sshGitError("status", stdout, stderr, code)
	}
	return strings.TrimSpace(stdout) == "", nil
}

// sshDiffStatShort collects the shortstat and ahead count of the remote
// worktree against base, the retained-worktree receipt evidence.
func sshDiffStatShort(ctx context.Context, ex SSHExecutor, worktree, base string) (stat string, ahead int, err error) {
	stdout, stderr, code, err := sshRun(ctx, ex, sshGitCommand(worktree, "diff", "--no-ext-diff", "--no-textconv", "--shortstat", "--end-of-options", base+"...HEAD", "--"))
	if err != nil {
		return "", 0, err
	}
	if code != 0 {
		return "", 0, sshGitError("diffstat", stdout, stderr, code)
	}
	stat = strings.TrimSpace(stdout)
	revOut, revErr, revCode, err := sshRun(ctx, ex, sshGitCommand(worktree, "rev-list", "--count", "--end-of-options", base+"..HEAD", "--"))
	if err != nil {
		return stat, 0, err
	}
	if revCode == 0 {
		if n, parseErr := strconv.Atoi(strings.TrimSpace(revOut)); parseErr == nil {
			ahead = n
		}
	} else {
		return stat, 0, sshGitError("rev-list", revOut, revErr, revCode)
	}
	return stat, ahead, nil
}

// sshMergeNoFF merges branch into the remote repo checkout with --no-ff,
// mirroring git-worktree.mjs's merge: conflicts abort so the remote repo is
// never left mid-merge, and the conflicted file list comes back as evidence.
func sshMergeNoFF(ctx context.Context, ex SSHExecutor, repo, branch, message string) (conflictFiles []string, err error) {
	stdout, stderr, code, err := sshRun(ctx, ex, sshGitCommand(repo, "merge", "--no-ff", "-m", message, "--end-of-options", branch))
	if err != nil {
		return nil, err
	}
	if code == 0 {
		return nil, nil
	}
	// Conflict or failure: list unmerged paths and always attempt the abort,
	// mirroring the local MergeNoFF.
	files := []string{}
	if out, _, listCode, listErr := sshRun(ctx, ex, sshGitCommand(repo, "diff", "--no-ext-diff", "--no-textconv", "--name-only", "--diff-filter=U")); listErr == nil && listCode == 0 {
		for _, line := range strings.Split(out, "\n") {
			if trimmed := strings.TrimSpace(line); trimmed != "" {
				files = append(files, trimmed)
			}
		}
	}
	_, _, _, _ = sshRun(ctx, ex, sshGitCommand(repo, "merge", "--abort"))
	if len(files) > 0 {
		return files, nil
	}
	return nil, sshGitError("merge", stdout, stderr, code)
}

// sshCurrentBranch reads the remote repo's checked-out branch.
func sshCurrentBranch(ctx context.Context, ex SSHExecutor, repo string) (string, error) {
	stdout, stderr, code, err := sshRun(ctx, ex, sshGitCommand(repo, "branch", "--show-current"))
	if err != nil {
		return "", err
	}
	if code != 0 {
		return "", sshGitError("branch --show-current", stdout, stderr, code)
	}
	return strings.TrimSpace(stdout), nil
}

// sshIsAncestor reports whether base is an ancestor of head remotely.
func sshIsAncestor(ctx context.Context, ex SSHExecutor, repo, base, head string) (bool, error) {
	_, _, code, err := sshRun(ctx, ex, sshGitCommand(repo, "merge-base", "--is-ancestor", "--end-of-options", base, head))
	if err != nil {
		return false, err
	}
	return code == 0, nil
}
