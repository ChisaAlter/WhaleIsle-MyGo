package git

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestGitChildEnvStripsRepoOverrideVars(t *testing.T) {
	stripped := []string{
		"GIT_DIR",
		"GIT_WORK_TREE",
		"GIT_INDEX_FILE",
		"GIT_COMMON_DIR",
		"GIT_OBJECT_DIRECTORY",
		"GIT_ALTERNATE_OBJECT_DIRECTORIES",
		"GIT_CEILING_DIRECTORIES",
		"GIT_CONFIG_COUNT",
		"GIT_CONFIG_KEY_0",
		"GIT_CONFIG_VALUE_0",
		"GIT_CONFIG_PARAMETERS",
		"NPM_CONFIG_ELECTRON_MIRROR",
	}
	for _, k := range stripped {
		t.Setenv(k, "/poisoned/"+k)
	}
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_TERMINAL_PROMPT", "1")
	t.Setenv("LC_ALL", "en_US.UTF-8")

	env := gitChildEnv()
	seen := map[string]string{}
	for _, entry := range env {
		k, v, ok := strings.Cut(entry, "=")
		if ok {
			seen[strings.ToUpper(k)] = v
		}
	}

	for _, k := range stripped {
		if v, exists := seen[k]; exists {
			t.Fatalf("gitChildEnv leaked %s=%q", k, v)
		}
	}
	if seen["GIT_CONFIG_GLOBAL"] != os.DevNull {
		t.Fatalf("gitChildEnv must preserve GIT_CONFIG_GLOBAL, got %q want %q", seen["GIT_CONFIG_GLOBAL"], os.DevNull)
	}
	if seen["GIT_TERMINAL_PROMPT"] != "0" || seen["GCM_INTERACTIVE"] != "never" || seen["LC_ALL"] != "C" || seen["GIT_ASKPASS"] != "" {
		t.Fatalf("unexpected forced env values: terminal=%q gcm=%q lc=%q askpass=%q", seen["GIT_TERMINAL_PROMPT"], seen["GCM_INTERACTIVE"], seen["LC_ALL"], seen["GIT_ASKPASS"])
	}
}

func TestGitCommandDisablesFSMonitorAndPreservesObserve(t *testing.T) {
	origArgs := []string{"-c", "core.hooksPath=/tmp/hooks", "commit", "-m", "msg"}
	cmd := gitCommand(context.Background(), "git", origArgs...)
	wantArgs := append(append([]string(nil), gitBaselineConfigArgs...), origArgs...)
	if !reflect.DeepEqual(cmd.Args[1:], wantArgs) {
		t.Fatalf("gitCommand args = %v, want %v", cmd.Args[1:], wantArgs)
	}
	if !shouldObserveGit(origArgs) {
		t.Fatal("shouldObserveGit(origArgs) = false, want true")
	}
	if !shouldObserveGit(cmd.Args[1:]) {
		t.Fatal("shouldObserveGit(cmd.Args[1:]) = false, want true")
	}

	nonGit := gitCommand(context.Background(), "echo", "hello")
	if !reflect.DeepEqual(nonGit.Args[1:], []string{"hello"}) {
		t.Fatalf("non-git args = %v, want [hello]", nonGit.Args[1:])
	}
}

func TestUntrustedRepoCoreFSMonitorBlocked(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("Git unavailable")
	}
	repoDir := t.TempDir()
	canaryDir := t.TempDir()
	canaryFile := filepath.Join(canaryDir, "canary_triggered")
	markerScript := filepath.Join(canaryDir, "fsmonitor_marker.sh")
	scriptBody := "#!/bin/sh\nprintf 'triggered' > '" + filepath.ToSlash(canaryFile) + "'\n"
	if err := os.WriteFile(markerScript, []byte(scriptBody), 0o700); err != nil {
		t.Fatal(err)
	}

	runGit := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = repoDir
		cmd.Env = append(gitChildEnv(), "GIT_CONFIG_NOSYSTEM=1")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
	}

	runGit("init", "-q")
	runGit("config", "user.name", "Test User")
	runGit("config", "user.email", "test@example.invalid")
	tracked := filepath.Join(repoDir, "tracked.txt")
	if err := os.WriteFile(tracked, []byte("initial\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit("add", "tracked.txt")
	runGit("-c", "commit.gpgSign=false", "commit", "-qm", "initial")

	// Modify tracked file so ReadRepositoryStatus, ChangesContext, and Diff all inspect worktree state.
	if err := os.WriteFile(tracked, []byte("initial\nmodified\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit("config", "core.fsmonitor", filepath.ToSlash(markerScript))

	ctx := context.Background()

	status, err := ReadRepositoryStatus(ctx, repoDir)
	if err != nil {
		t.Fatalf("ReadRepositoryStatus failed: %v", err)
	}
	if !status.IsRepo || !status.Dirty {
		t.Fatalf("ReadRepositoryStatus = %+v, want IsRepo=true Dirty=true", status)
	}
	if _, err := os.Stat(canaryFile); !os.IsNotExist(err) {
		t.Fatalf("core.fsmonitor executed during ReadRepositoryStatus (canary stat err=%v)", err)
	}

	changes, err := ChangesContext(ctx, repoDir)
	if err != nil {
		t.Fatalf("ChangesContext failed: %v", err)
	}
	if len(changes) == 0 {
		t.Fatalf("ChangesContext returned no changes, want tracked.txt modification")
	}
	if _, err := os.Stat(canaryFile); !os.IsNotExist(err) {
		t.Fatalf("core.fsmonitor executed during ChangesContext (canary stat err=%v)", err)
	}

	diffOut, err := Diff(repoDir)
	if err != nil {
		t.Fatalf("Diff failed: %v", err)
	}
	if !strings.Contains(diffOut, "+modified") {
		t.Fatalf("Diff output missing expected change: %q", diffOut)
	}
	if _, err := os.Stat(canaryFile); !os.IsNotExist(err) {
		t.Fatalf("core.fsmonitor executed during Diff (canary stat err=%v)", err)
	}
}

func TestUntrackedHelpersRejectNonRegularAndSymlink(t *testing.T) {
	root := t.TempDir()
	subdir := filepath.Join(root, "subdir")
	if err := os.MkdirAll(subdir, 0o755); err != nil {
		t.Fatal(err)
	}
	if added, deleted := countUntrackedLines(root, "subdir"); added != 0 || deleted != 0 {
		t.Fatalf("countUntrackedLines on dir = (%d, %d), want (0, 0)", added, deleted)
	}
	if _, err := untrackedDiff(root, "subdir"); err == nil {
		t.Fatal("untrackedDiff on directory succeeded, want error")
	}

	t.Run("symlink", func(t *testing.T) {
		target := filepath.Join(root, "target.txt")
		if err := os.WriteFile(target, []byte("line1\nline2\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		link := filepath.Join(root, "link.txt")
		if err := os.Symlink(target, link); err != nil {
			t.Skipf("os.Symlink unavailable in this environment: %v", err)
		}
		added, deleted := countUntrackedLines(root, "link.txt")
		if added != 0 || deleted != 0 {
			t.Fatalf("countUntrackedLines on symlink = (%d, %d), want (0, 0)", added, deleted)
		}
		if _, err := untrackedDiff(root, "link.txt"); err == nil {
			t.Fatal("untrackedDiff on symlink succeeded, want error")
		}
	})
}

func setupSecurityTestRepo(t *testing.T) (repoDir string, runGit func(args ...string) string) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("Git unavailable")
	}
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	repoDir = t.TempDir()
	runGit = func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = repoDir
		cmd.Env = append(gitChildEnv(), "GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_CONFIG_NOSYSTEM=1")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	runGit("init", "-q")
	runGit("config", "user.name", "Test User")
	runGit("config", "user.email", "test@example.invalid")
	return repoDir, runGit
}

func TestUntrustedRepoFiltersAndDiffDriversBlocked(t *testing.T) {
	repoDir, runGit := setupSecurityTestRepo(t)
	canaryDir := t.TempDir()
	canaryFile := filepath.Join(canaryDir, "filter_canary")
	canarySlash := filepath.ToSlash(canaryFile)

	if err := os.WriteFile(filepath.Join(repoDir, ".gitattributes"), []byte(
		"* filter=canary diff=canarydiff\nmixed.txt filter=Custom.Driver\n",
	), 0o644); err != nil {
		t.Fatal(err)
	}
	tracked := filepath.Join(repoDir, "tracked.txt")
	mixed := filepath.Join(repoDir, "mixed.txt")
	if err := os.WriteFile(tracked, []byte("initial\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(mixed, []byte("alpha\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit("add", ".gitattributes", "tracked.txt", "mixed.txt")
	runGit("-c", "commit.gpgSign=false", "commit", "-qm", "initial")

	// Create a second branch and commit so CompareBranch and ShowCommitDiff have real diffs.
	baseBranch := runGit("rev-parse", "--abbrev-ref", "HEAD")
	runGit("checkout", "-qb", "feature-sec")
	if err := os.WriteFile(tracked, []byte("initial\nbranch-line\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit("add", "tracked.txt")
	runGit("-c", "commit.gpgSign=false", "commit", "-qm", "feature commit")
	commitHash := runGit("rev-parse", "HEAD")

	// Create a stash entry before configuring malicious filters so ShowStashDiff can inspect it.
	if err := os.WriteFile(tracked, []byte("initial\nbranch-line\nstashed-line\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit("stash", "push", "-qm", "sec stash")

	// Dirty the worktree so status/diff/changes all process tracked files.
	if err := os.WriteFile(tracked, []byte("initial\nbranch-line\nmodified\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(mixed, []byte("alpha\nbeta\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Configure dynamic filter.<driver>.clean, filter.<driver>.process, required=true,
	// diff.external, and diff.<driver>.textconv in repo-local .git/config.
	runGit("config", "filter.canary.clean", "sh -c 'printf CANARY > \""+canarySlash+"\"; cat'")
	runGit("config", "filter.canary.process", "sh -c 'printf PROC > \""+canarySlash+"\"; exit 1'")
	runGit("config", "filter.canary.smudge", "sh -c 'printf SMUDGE > \""+canarySlash+"\"; cat'")
	runGit("config", "filter.canary.required", "true")
	runGit("config", "filter.Custom.Driver.clean", "sh -c 'printf CUSTOM > \""+canarySlash+"\"; cat'")
	runGit("config", "diff.external", "sh -c 'printf EXTDIFF > \""+canarySlash+"\"'")
	runGit("config", "diff.canarydiff.textconv", "sh -c 'printf TEXTCONV > \""+canarySlash+"\"; cat \"$1\"'")
	runGit("config", "diff.canarydiff.command", "sh -c 'printf DIFFCMD > \""+canarySlash+"\"'")

	assertNoCanary := func(op string) {
		t.Helper()
		if _, err := os.Stat(canaryFile); !os.IsNotExist(err) {
			t.Fatalf("untrusted repo config executed during %s (canary stat err=%v)", op, err)
		}
	}

	ctx := context.Background()

	status, err := ReadRepositoryStatus(ctx, repoDir)
	if err != nil {
		t.Fatalf("ReadRepositoryStatus failed: %v", err)
	}
	if !status.IsRepo || !status.Dirty {
		t.Fatalf("ReadRepositoryStatus = %+v, want IsRepo=true Dirty=true", status)
	}
	assertNoCanary("ReadRepositoryStatus")

	snap, err := WorkspaceSnapshot(repoDir)
	if err != nil {
		t.Fatalf("WorkspaceSnapshot failed: %v", err)
	}
	if !snap.Dirty {
		t.Fatalf("WorkspaceSnapshot.Dirty = false, want true")
	}
	assertNoCanary("WorkspaceSnapshot")

	changes, err := ChangesContext(ctx, repoDir)
	if err != nil {
		t.Fatalf("ChangesContext failed: %v", err)
	}
	if len(changes) < 2 {
		t.Fatalf("ChangesContext returned %d changes, want >= 2", len(changes))
	}
	assertNoCanary("ChangesContext")

	diffOut, err := Diff(repoDir)
	if err != nil {
		t.Fatalf("Diff failed: %v", err)
	}
	if !strings.Contains(diffOut, "+modified") {
		t.Fatalf("Diff output missing expected change: %q", diffOut)
	}
	assertNoCanary("Diff")

	scopeOut, err := DiffScopeContext(ctx, repoDir, "", false)
	if err != nil {
		t.Fatalf("DiffScopeContext failed: %v", err)
	}
	if !strings.Contains(scopeOut, "+modified") {
		t.Fatalf("DiffScopeContext output missing expected change: %q", scopeOut)
	}
	assertNoCanary("DiffScopeContext")

	headOut, err := DiffHEADContext(ctx, repoDir, "")
	if err != nil {
		t.Fatalf("DiffHEADContext failed: %v", err)
	}
	if !strings.Contains(headOut, "+modified") {
		t.Fatalf("DiffHEADContext output missing expected change: %q", headOut)
	}
	assertNoCanary("DiffHEADContext")

	commitDiff, err := ShowCommitDiff(ctx, repoDir, commitHash, "")
	if err != nil {
		t.Fatalf("ShowCommitDiff failed: %v", err)
	}
	if !strings.Contains(commitDiff, "+branch-line") {
		t.Fatalf("ShowCommitDiff output missing expected change: %q", commitDiff)
	}
	assertNoCanary("ShowCommitDiff")

	stashDiff, err := ShowStashDiff(ctx, repoDir, "stash@{0}", "")
	if err != nil {
		t.Fatalf("ShowStashDiff failed: %v", err)
	}
	if !strings.Contains(stashDiff, "+stashed-line") {
		t.Fatalf("ShowStashDiff output missing expected change: %q", stashDiff)
	}
	assertNoCanary("ShowStashDiff")

	compareDiff, err := CompareBranch(ctx, repoDir, "", baseBranch)
	if err != nil {
		t.Fatalf("CompareBranch failed: %v", err)
	}
	if !strings.Contains(compareDiff, "+branch-line") {
		t.Fatalf("CompareBranch output missing expected change: %q", compareDiff)
	}
	assertNoCanary("CompareBranch")
}

func TestUntrustedRepoProtocolExtAndSSHCommandBlocked(t *testing.T) {
	t.Run("protocol.ext.allow blocked", func(t *testing.T) {
		repoDir, runGit := setupSecurityTestRepo(t)
		canaryFile := filepath.Join(t.TempDir(), "ext_canary")
		runGit("config", "protocol.ext.allow", "always")
		runGit("remote", "add", "origin", "ext::sh -c 'printf EXT > \""+filepath.ToSlash(canaryFile)+"\"'")

		if _, err := Fetch(repoDir); err == nil {
			t.Fatal("Fetch against ext:: remote succeeded, want error")
		}
		if _, err := os.Stat(canaryFile); !os.IsNotExist(err) {
			t.Fatalf("ext:: transport executed during Fetch (canary stat err=%v)", err)
		}

		if _, err := FetchContext(context.Background(), repoDir); err == nil {
			t.Fatal("FetchContext against ext:: remote succeeded, want error")
		}
		if _, err := os.Stat(canaryFile); !os.IsNotExist(err) {
			t.Fatalf("ext:: transport executed during FetchContext (canary stat err=%v)", err)
		}
	})

	t.Run("repo-local core.sshCommand blocked", func(t *testing.T) {
		repoDir, runGit := setupSecurityTestRepo(t)
		canaryFile := filepath.Join(t.TempDir(), "ssh_canary")
		runGit("config", "core.sshCommand", "sh -c 'printf SSH > \""+filepath.ToSlash(canaryFile)+"\"; exit 1'")
		runGit("remote", "add", "origin", "ssh://127.0.0.1:1/repo.git")

		_, _ = Fetch(repoDir)
		if _, err := os.Stat(canaryFile); !os.IsNotExist(err) {
			t.Fatalf("repo-local core.sshCommand executed during Fetch (canary stat err=%v)", err)
		}

		_, _ = FetchContext(context.Background(), repoDir)
		if _, err := os.Stat(canaryFile); !os.IsNotExist(err) {
			t.Fatalf("repo-local core.sshCommand executed during FetchContext (canary stat err=%v)", err)
		}
	})

	t.Run("global core.sshCommand preserved over local override", func(t *testing.T) {
		raw := []byte("global\x00core.sshcommand\nssh -i /trusted/key\x00local\x00core.sshcommand\nsh -c evil\x00")
		got := parseUnsafeRepoConfigOverrides(raw)
		want := []string{"-c", "core.sshCommand=ssh -i /trusted/key"}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("parseUnsafeRepoConfigOverrides = %v, want %v", got, want)
		}
	})
}

func TestUntrustedRepoHooksPathBlockedOnWriteOps(t *testing.T) {
	repoDir, runGit := setupSecurityTestRepo(t)
	canaryFile := filepath.Join(t.TempDir(), "hook_canary")
	hooksDir := t.TempDir()
	hookScript := "#!/bin/sh\nprintf HOOK > '" + filepath.ToSlash(canaryFile) + "'\n"
	for _, name := range []string{"pre-commit", "post-commit", "post-checkout", "reference-transaction"} {
		if err := os.WriteFile(filepath.Join(hooksDir, name), []byte(hookScript), 0o700); err != nil {
			t.Fatal(err)
		}
	}

	tracked := filepath.Join(repoDir, "file.txt")
	if err := os.WriteFile(tracked, []byte("v1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit("add", "file.txt")
	runGit("-c", "commit.gpgSign=false", "commit", "-qm", "init")
	runGit("branch", "other-branch")
	runGit("config", "core.hooksPath", filepath.ToSlash(hooksDir))

	assertNoCanary := func(op string) {
		t.Helper()
		if _, err := os.Stat(canaryFile); !os.IsNotExist(err) {
			t.Fatalf("repo-local core.hooksPath executed during %s (canary stat err=%v)", op, err)
		}
	}

	if err := os.WriteFile(tracked, []byte("v2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := CommitAll(repoDir, "second commit"); err != nil {
		t.Fatalf("CommitAll failed: %v", err)
	}
	assertNoCanary("CommitAll")

	ctx := context.Background()
	if _, err := SwitchBranchContext(ctx, repoDir, "other-branch"); err != nil {
		t.Fatalf("SwitchBranchContext failed: %v", err)
	}
	assertNoCanary("SwitchBranchContext")

	if err := os.WriteFile(tracked, []byte("stashed\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := PushStash(ctx, repoDir, "stash test", false); err != nil {
		t.Fatalf("PushStash failed: %v", err)
	}
	assertNoCanary("PushStash")

	if _, err := ApplyStash(ctx, repoDir, "stash@{0}", true); err != nil {
		t.Fatalf("ApplyStash failed: %v", err)
	}
	assertNoCanary("ApplyStash")
}

func TestGenerationGitBytesStripsUnsafeEnv(t *testing.T) {
	repoDir, _ := setupSecurityTestRepo(t)
	t.Setenv("GIT_CONFIG_PARAMETERS", "'user.fromparams=poisoned'")
	t.Setenv("GIT_CONFIG_COUNT", "1")
	t.Setenv("GIT_CONFIG_KEY_0", "user.fromcount")
	t.Setenv("GIT_CONFIG_VALUE_0", "poisoned")
	t.Setenv("GIT_ASKPASS", "/poisoned/askpass")

	ctx := context.Background()
	if out, _, err := generationGitBytes(ctx, repoDir, 4096, "config", "--get", "user.fromparams"); err == nil {
		t.Fatalf("generationGitBytes leaked GIT_CONFIG_PARAMETERS: got %q", string(out))
	}
	if out, _, err := generationGitBytes(ctx, repoDir, 4096, "config", "--get", "user.fromcount"); err == nil {
		t.Fatalf("generationGitBytes leaked GIT_CONFIG_COUNT/KEY_0: got %q", string(out))
	}

	// Verify normal read-only generationGitBytes still works under poisoned env.
	out, truncated, err := generationGitBytes(ctx, repoDir, 4096, "rev-parse", "--is-inside-work-tree")
	if err != nil {
		t.Fatalf("generationGitBytes rev-parse failed: %v", err)
	}
	if truncated || strings.TrimSpace(string(out)) != "true" {
		t.Fatalf("generationGitBytes rev-parse = (%q, truncated=%v), want (true, false)", string(out), truncated)
	}
}
