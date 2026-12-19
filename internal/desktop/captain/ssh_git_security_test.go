package captain

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

// localShellExecutor runs commands through POSIX sh -c on Unix hosts,
// exercising the real shell word splitting, env prefix, and git -c overrides
// exactly as a remote SSH daemon does.
type localShellExecutor struct {
	extraEnv []string
}

func (e localShellExecutor) Exec(ctx context.Context, command string) (string, string, int, error) {
	cmd := exec.CommandContext(ctx, "sh", "-c", command)
	if len(e.extraEnv) > 0 {
		cmd.Env = mergeTestEnv(os.Environ(), e.extraEnv)
	}
	var outBuf, errBuf strings.Builder
	cmd.Stdout = &outBuf
	cmd.Stderr = &errBuf
	err := cmd.Run()
	if err == nil {
		return outBuf.String(), errBuf.String(), 0, nil
	}
	if exitErr, ok := err.(*exec.ExitError); ok {
		return outBuf.String(), errBuf.String(), exitErr.ExitCode(), nil
	}
	return outBuf.String(), errBuf.String(), -1, err
}

func (localShellExecutor) Close() error { return nil }

func TestSSHGitCommandHardeningTokens(t *testing.T) {
	cmd := sshGitCommand("/tmp/untrusted repo", "diff", "--no-ext-diff", "--no-textconv", "--shortstat", "--end-of-options", "HEAD~1...HEAD", "--")
	words, err := parseShellWords(cmd)
	if err != nil {
		t.Fatalf("parseShellWords failed: %v", err)
	}
	if len(words) == 0 || words[0] != "env" {
		t.Fatalf("expected env prefix, got %v", words)
	}
	for _, wantEnv := range []string{
		"GIT_TERMINAL_PROMPT=0",
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_SSH=",
		"GIT_SSH_COMMAND=",
		"GIT_ASKPASS=",
		"SSH_ASKPASS=",
	} {
		if !slices.Contains(words, wantEnv) {
			t.Fatalf("missing env override %q in %v", wantEnv, words)
		}
	}
	gitIdx := slices.Index(words, "git")
	if gitIdx < 0 {
		t.Fatalf("missing git token in %v", words)
	}
	cIdx := slices.Index(words, "-C")
	if cIdx < 0 || cIdx+1 >= len(words) || words[cIdx+1] != "/tmp/untrusted repo" {
		t.Fatalf("missing -C <repo> in %v", words)
	}
	for _, wantCfg := range []string{
		"core.fsmonitor=false",
		"core.hooksPath=/dev/null",
		"core.sshCommand=false",
		"core.gitProxy=false",
		"core.pager=cat",
		"core.editor=false",
		"core.askPass=",
		"diff.external=",
		"protocol.ext.allow=never",
		"gpg.program=false",
		"commit.gpgSign=false",
		"credential.helper=",
		"merge.default=text",
		"filter.lfs.clean=",
		"filter.lfs.smudge=",
		"filter.lfs.process=",
		"filter.lfs.required=false",
	} {
		idx := slices.Index(words, wantCfg)
		if idx <= gitIdx || idx >= cIdx || words[idx-1] != "-c" {
			t.Fatalf("missing -c %q before -C in %v", wantCfg, words)
		}
	}

	// Empty repo omits -C (used by git check-ref-format --branch).
	noRepo := sshGitCommand("", "check-ref-format", "--branch", "feat/ok")
	noRepoWords, err := parseShellWords(noRepo)
	if err != nil {
		t.Fatalf("parseShellWords(noRepo) failed: %v", err)
	}
	if slices.Contains(noRepoWords, "-C") {
		t.Fatalf("empty repo must omit -C: %v", noRepoWords)
	}
}

func writeCanaryScript(t *testing.T, scriptPath, canaryPath, marker string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(scriptPath), 0o755); err != nil {
		t.Fatal(err)
	}
	content := fmt.Sprintf("#!/bin/sh\nprintf '%%s' %s > %s\n", shq(marker), shq(filepath.ToSlash(canaryPath)))
	if err := os.WriteFile(scriptPath, []byte(content), 0o755); err != nil {
		t.Fatal(err)
	}
}

func gitInSafe(t *testing.T, dir string, args ...string) {
	t.Helper()
	fullArgs := append([]string{
		"-c", "core.fsmonitor=false",
		"-c", "core.hooksPath=/dev/null",
		"-c", "commit.gpgSign=false",
		"-c", "filter.lfs.clean=",
		"-c", "filter.lfs.smudge=",
		"-c", "filter.lfs.process=",
		"-c", "filter.lfs.required=false",
	}, args...)
	cmd := exec.Command("git", fullArgs...)
	cmd.Dir = dir
	cmd.Env = mergeTestEnv(os.Environ(), []string{
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_AUTHOR_NAME=t",
		"GIT_AUTHOR_EMAIL=t@t",
		"GIT_COMMITTER_NAME=t",
		"GIT_COMMITTER_EMAIL=t@t",
	})
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v in %s: %v\n%s", fullArgs, dir, err, out)
	}
}

func configureUntrustedRepo(t *testing.T, repo string) (canaries map[string]string) {
	t.Helper()
	canaryDir := t.TempDir()
	canaries = map[string]string{
		"fsmonitor":        filepath.Join(canaryDir, "fsmonitor.marker"),
		"post-checkout":    filepath.Join(canaryDir, "post-checkout.marker"),
		"post-merge":       filepath.Join(canaryDir, "post-merge.marker"),
		"pre-merge-commit": filepath.Join(canaryDir, "pre-merge-commit.marker"),
		"diff-external":    filepath.Join(canaryDir, "diff-external.marker"),
		"diff-textconv":    filepath.Join(canaryDir, "diff-textconv.marker"),
		"ssh-command":      filepath.Join(canaryDir, "ssh-command.marker"),
		"gpg-program":      filepath.Join(canaryDir, "gpg-program.marker"),
		"lfs-clean":        filepath.Join(canaryDir, "lfs-clean.marker"),
		"lfs-process":      filepath.Join(canaryDir, "lfs-process.marker"),
	}

	fsmonitorScript := filepath.Join(canaryDir, "fsmonitor.sh")
	writeCanaryScript(t, fsmonitorScript, canaries["fsmonitor"], "fsmonitor-marker")

	hooksDir := filepath.Join(repo, ".git", "hooks")
	writeCanaryScript(t, filepath.Join(hooksDir, "post-checkout"), canaries["post-checkout"], "post-checkout-marker")
	writeCanaryScript(t, filepath.Join(hooksDir, "post-merge"), canaries["post-merge"], "post-merge-marker")
	writeCanaryScript(t, filepath.Join(hooksDir, "pre-merge-commit"), canaries["pre-merge-commit"], "pre-merge-commit-marker")

	diffExtScript := filepath.Join(canaryDir, "diff-ext.sh")
	writeCanaryScript(t, diffExtScript, canaries["diff-external"], "diff-external-marker")

	textconvScript := filepath.Join(canaryDir, "textconv.sh")
	writeCanaryScript(t, textconvScript, canaries["diff-textconv"], "diff-textconv-marker")

	sshScript := filepath.Join(canaryDir, "ssh-cmd.sh")
	writeCanaryScript(t, sshScript, canaries["ssh-command"], "ssh-command-marker")

	gpgScript := filepath.Join(canaryDir, "gpg.sh")
	writeCanaryScript(t, gpgScript, canaries["gpg-program"], "gpg-program-marker")

	lfsCleanScript := filepath.Join(canaryDir, "lfs-clean.sh")
	writeCanaryScript(t, lfsCleanScript, canaries["lfs-clean"], "lfs-clean-marker")

	lfsProcessScript := filepath.Join(canaryDir, "lfs-process.sh")
	writeCanaryScript(t, lfsProcessScript, canaries["lfs-process"], "lfs-process-marker")

	// Configure untrusted repository-level hooks and executable config entries.
	gitIn(t, repo, "config", "core.fsmonitor", filepath.ToSlash(fsmonitorScript))
	gitIn(t, repo, "config", "core.hooksPath", ".git/hooks")
	gitIn(t, repo, "config", "diff.external", filepath.ToSlash(diffExtScript))
	gitIn(t, repo, "config", "diff.canary.textconv", filepath.ToSlash(textconvScript))
	gitIn(t, repo, "config", "core.sshCommand", filepath.ToSlash(sshScript))
	gitIn(t, repo, "config", "gpg.program", filepath.ToSlash(gpgScript))
	gitIn(t, repo, "config", "commit.gpgSign", "true")
	gitIn(t, repo, "config", "filter.lfs.clean", filepath.ToSlash(lfsCleanScript))
	gitIn(t, repo, "config", "filter.lfs.process", filepath.ToSlash(lfsProcessScript))
	gitIn(t, repo, "config", "filter.lfs.required", "true")

	// Commit a .gitattributes entry wiring textconv and lfs filter to verify
	// diff --no-textconv and filter.lfs.* overrides block them too.
	attrs := "*.txt diff=canary filter=lfs\n"
	if err := os.WriteFile(filepath.Join(repo, ".gitattributes"), []byte(attrs), 0o644); err != nil {
		t.Fatal(err)
	}
	gitInSafe(t, repo, "add", ".gitattributes")
	gitInSafe(t, repo, "commit", "-m", "add untrusted gitattributes")

	return canaries
}

func assertNoCanariesTriggered(t *testing.T, canaries map[string]string) {
	t.Helper()
	for name, path := range canaries {
		if data, err := os.ReadFile(path); err == nil {
			t.Fatalf("untrusted repo executed %s (marker=%q)", name, string(data))
		}
	}
}

func TestSSHGitHardeningBlocksUntrustedRepoExecution(t *testing.T) {
	// Ensure global gitconfig (e.g. core.hooksPath=/dev/null on dev boxes)
	// cannot mask missing per-command overrides.
	t.Setenv("GIT_CONFIG_GLOBAL", "/dev/null")

	fx := newSSHFixture(t)
	canaries := configureUntrustedRepo(t, fx.remoteRepo)

	fx.fake.streamEvents = turnEvents("x", "done")
	fx.fake.onPrompt = func() {
		root := filepath.Join(fx.server.home, ".whaleisle-captain", "worktrees")
		entries, err := os.ReadDir(root)
		if err != nil || len(entries) != 1 {
			return
		}
		wt := filepath.Join(root, entries[0].Name())
		if err := os.WriteFile(filepath.Join(wt, "feature.txt"), []byte("change\n"), 0o644); err != nil {
			return
		}
		gitInSafe(t, wt, "add", "feature.txt")
		gitInSafe(t, wt, "commit", "-m", "worker change")
	}

	// 1. Full SSH lifecycle: prepareSSH (check-ref-format, rev-parse, worktree add)
	//    + settleSSHEvidence (rev-parse, diff --shortstat, rev-list).
	x, err := fx.svc.SubmitWork(fx.sshSpec(), "", "", "bot-a")
	if err != nil {
		t.Fatal(err)
	}
	settled := fx.waitState(t, x.DispatchID, WorkSucceeded)

	// 2. Service.InspectWork over SSH (rev-parse, status, current branch, tree, diffstat, merge-base).
	ctx := context.Background()
	insp, err := fx.svc.InspectWork(ctx, settled.DispatchID)
	if err != nil {
		t.Fatalf("InspectWork failed: %v", err)
	}
	if insp.Ahead != 1 || insp.DiffStat == "" {
		t.Fatalf("expected 1 ahead commit with diffstat, got ahead=%d diffstat=%q", insp.Ahead, insp.DiffStat)
	}

	// 3. Direct sshWorktreeAdd + sshDiffStatShort + sshWorktreeRemove + sshBranchDelete.
	ex := fx.server.executor(t)
	defer ex.Close()
	wtDir := filepath.Join(t.TempDir(), "verify-wt")
	if err := sshWorktreeAdd(ctx, ex, fx.remoteRepo, wtDir, "captain-verify-branch", "HEAD"); err != nil {
		t.Fatalf("sshWorktreeAdd failed: %v", err)
	}
	if _, _, err := sshDiffStatShort(ctx, ex, wtDir, "HEAD"); err != nil {
		t.Fatalf("sshDiffStatShort failed: %v", err)
	}
	if err := sshWorktreeRemove(ctx, ex, fx.remoteRepo, wtDir); err != nil {
		t.Fatalf("sshWorktreeRemove failed: %v", err)
	}
	if err := sshBranchDelete(ctx, ex, fx.remoteRepo, "captain-verify-branch"); err != nil {
		t.Fatalf("sshBranchDelete failed: %v", err)
	}

	// 4. Service.MergeWork over SSH (sshMergeNoFF with repo commit.gpgSign=true
	//    and post-merge/pre-merge-commit hooks configured).
	outcome, err := fx.svc.MergeWork(ctx, settled.DispatchID, insp.TargetOid, insp.TreeOid)
	if err != nil {
		t.Fatalf("MergeWork failed: %v", err)
	}
	if !outcome.Merged || outcome.CommitOid == "" {
		t.Fatalf("expected successful merge outcome, got %+v", outcome)
	}

	assertNoCanariesTriggered(t, canaries)

	// 5. Verify via real POSIX sh -c on Unix hosts (the exact remote SSH shell path).
	if runtime.GOOS != "windows" {
		shEx := localShellExecutor{extraEnv: []string{"GIT_CONFIG_GLOBAL=/dev/null"}}
		shWT := filepath.Join(t.TempDir(), "sh-verify-wt")
		if err := sshWorktreeAdd(ctx, shEx, fx.remoteRepo, shWT, "captain-sh-verify", "HEAD"); err != nil {
			t.Fatalf("sshWorktreeAdd via sh failed: %v", err)
		}
		if _, err := sshStatusPorcelain(ctx, shEx, shWT); err != nil {
			t.Fatalf("sshStatusPorcelain via sh failed: %v", err)
		}
		if err := sshWorktreeRemove(ctx, shEx, fx.remoteRepo, shWT); err != nil {
			t.Fatalf("sshWorktreeRemove via sh failed: %v", err)
		}
		if err := sshBranchDelete(ctx, shEx, fx.remoteRepo, "captain-sh-verify"); err != nil {
			t.Fatalf("sshBranchDelete via sh failed: %v", err)
		}
		assertNoCanariesTriggered(t, canaries)
	}
}

func TestSSHGitHardeningConflictMergeDoesNotRunUntrustedDiffOrHooks(t *testing.T) {
	t.Setenv("GIT_CONFIG_GLOBAL", "/dev/null")

	fx := newSSHFixture(t)
	canaries := configureUntrustedRepo(t, fx.remoteRepo)

	ctx := context.Background()
	ex := fx.server.executor(t)
	defer ex.Close()

	// Create a conflicting branch on the untrusted repo.
	wtDir := filepath.Join(t.TempDir(), "conflict-wt")
	if err := sshWorktreeAdd(ctx, ex, fx.remoteRepo, wtDir, "conflict-branch", "HEAD"); err != nil {
		t.Fatalf("sshWorktreeAdd failed: %v", err)
	}
	if err := os.WriteFile(filepath.Join(wtDir, "conflict.txt"), []byte("branch version\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitInSafe(t, wtDir, "add", "conflict.txt")
	gitInSafe(t, wtDir, "commit", "-m", "branch conflict")

	if err := os.WriteFile(filepath.Join(fx.remoteRepo, "conflict.txt"), []byte("main version\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitInSafe(t, fx.remoteRepo, "add", "conflict.txt")
	gitInSafe(t, fx.remoteRepo, "commit", "-m", "main conflict")

	conflicts, err := sshMergeNoFF(ctx, ex, fx.remoteRepo, "conflict-branch", "merge conflict-branch")
	if err != nil {
		t.Fatalf("sshMergeNoFF returned unexpected error: %v", err)
	}
	if !slices.Contains(conflicts, "conflict.txt") {
		t.Fatalf("expected conflict.txt in conflicts, got %v", conflicts)
	}
	assertNoCanariesTriggered(t, canaries)
}

func TestSSHGitHardeningRejectsOptionLikeBranchName(t *testing.T) {
	fx := newSSHFixture(t)
	ex := fx.server.executor(t)
	defer ex.Close()

	spec := fx.sshSpec()
	spec.BranchName = "--upload-pack=evil"
	x := &Execution{
		DispatchID: "disp-opt-branch",
		Spec:       spec,
		SSH:        &SSHMachine{RemoteRepo: fx.remoteRepo},
	}
	if _, err := fx.runner.prepareSSH(context.Background(), ex, x); err == nil {
		t.Fatal("prepareSSH must reject option-like branch name")
	}
}
