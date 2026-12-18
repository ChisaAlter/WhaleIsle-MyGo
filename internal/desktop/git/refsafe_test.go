package git

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func initRefSafetyRepo(t *testing.T) string {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("Git unavailable")
	}
	root := t.TempDir()
	run := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = root
		cmd.Env = append(gitChildEnv(), "GIT_CONFIG_NOSYSTEM=1")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	run("init", "-q", "-b", "main")
	run("config", "user.name", "Test User")
	run("config", "user.email", "test@example.invalid")
	if err := os.WriteFile(filepath.Join(root, "a.txt"), []byte("one\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run("add", "a.txt")
	run("-c", "commit.gpgSign=false", "commit", "-qm", "initial")
	return root
}

func TestSafeRefArgAndRevisionRange(t *testing.T) {
	invalidRefs := []string{"", " feature/x", "feature/x ", "--format=format:INJECTED", "-n1", "a\x00b", "a\rb", "a\nb", "a\tb"}
	for _, value := range invalidRefs {
		if got, ok := safeRefArg(value); ok {
			t.Fatalf("safeRefArg(%q) = %q, true; want rejection", value, got)
		}
	}
	for _, value := range []string{"feature/x", "origin/main", "HEAD", "v1.2"} {
		if got, ok := safeRefArg(value); !ok || got != value {
			t.Fatalf("safeRefArg(%q) = %q, %v; want unchanged true", value, got, ok)
		}
	}
	validRanges := []string{"origin/main..HEAD", "origin/main...HEAD", "HEAD~1..HEAD", "HEAD^1...origin/main", "feature/x", "release/1.2..HEAD", "HEAD^..origin/main"}
	for _, value := range validRanges {
		if got, ok := safeRevisionRange(value); !ok || got != value {
			t.Fatalf("safeRevisionRange(%q) = %q, %v; want unchanged true", value, got, ok)
		}
	}
	invalidRanges := []string{"--all..HEAD", "origin/main..--all", "..HEAD", "origin/main..", "HEAD..", "origin/main....HEAD", "HEAD~..origin/main", "HEAD~x..origin/main", "HEAD^1x..origin/main"}
	for _, value := range invalidRanges {
		if got, ok := safeRevisionRange(value); ok {
			t.Fatalf("safeRevisionRange(%q) = %q, true; want rejection", value, got)
		}
	}
}

func TestRefArgumentsRejectOptionInjectionInRealRepo(t *testing.T) {
	root := initRefSafetyRepo(t)
	ctx := context.Background()

	for _, ref := range []string{"--format=format:INJECTED", "--all..HEAD", "origin/main..--all", "-n1"} {
		if _, err := CompareBranch(ctx, root, "", ref); err == nil {
			t.Fatalf("CompareBranch accepted injected ref %q", ref)
		}
		if _, err := ShowCommitDiff(ctx, root, ref, ""); err == nil {
			t.Fatalf("ShowCommitDiff accepted injected ref %q", ref)
		}
		if _, err := ShowStashDiff(ctx, root, ref, ""); err == nil {
			t.Fatalf("ShowStashDiff accepted injected ref %q", ref)
		}
	}
}

func TestPushRemoteConfiguredAsOptionIsRejected(t *testing.T) {
	root := initRefSafetyRepo(t)
	run := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = root
		cmd.Env = append(gitChildEnv(), "GIT_CONFIG_NOSYSTEM=1")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
	}
	run("config", "remote.--probe-option.url", "https://example.invalid/repo.git")
	run("config", "branch.main.remote", "--probe-option")
	run("config", "branch.main.merge", "refs/heads/main")

	if _, err := PreparePush(root); err == nil {
		t.Fatal("PreparePush accepted a remote name beginning with '-'")
	}
}

func TestEndOfOptionsCommandsAcceptValidRefsInRealRepo(t *testing.T) {
	root := initRefSafetyRepo(t)
	run := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = root
		cmd.Env = append(gitChildEnv(), "GIT_CONFIG_NOSYSTEM=1")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
	}
	run("branch", "feature/x")
	if _, err := SwitchBranch(root, "feature/x"); err != nil {
		t.Fatalf("SwitchBranch(feature/x): %v", err)
	}
	if current, err := selectedText(context.Background(), root, "", "branch", "--show-current"); err != nil || current != "feature/x" {
		t.Fatalf("current branch = %q, %v; want feature/x", current, err)
	}
	if _, err := SwitchBranch(root, "main"); err != nil {
		t.Fatalf("SwitchBranch(main): %v", err)
	}
	head, err := selectedText(context.Background(), root, "", "rev-parse", "--verify", "--end-of-options", "HEAD")
	if err != nil || len(head) < 40 {
		t.Fatalf("rev-parse with --end-of-options = %q, %v", head, err)
	}
	if diff, err := CompareBranch(context.Background(), root, "", "feature/x"); err != nil {
		t.Fatalf("CompareBranch(feature/x): %v\n%s", err, diff)
	}
}
