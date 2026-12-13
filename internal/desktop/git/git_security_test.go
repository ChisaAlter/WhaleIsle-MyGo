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
	if seen["GIT_TERMINAL_PROMPT"] != "0" || seen["GCM_INTERACTIVE"] != "never" || seen["LC_ALL"] != "C" {
		t.Fatalf("unexpected forced env values: terminal=%q gcm=%q lc=%q", seen["GIT_TERMINAL_PROMPT"], seen["GCM_INTERACTIVE"], seen["LC_ALL"])
	}
}

func TestGitCommandDisablesFSMonitorAndPreservesObserve(t *testing.T) {
	origArgs := []string{"-c", "core.hooksPath=/tmp/hooks", "commit", "-m", "msg"}
	cmd := gitCommand(context.Background(), "git", origArgs...)
	wantArgs := []string{"-c", "core.fsmonitor=false", "-c", "core.hooksPath=/tmp/hooks", "commit", "-m", "msg"}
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
