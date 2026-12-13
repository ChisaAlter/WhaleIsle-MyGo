package workspacefs

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestGitIgnoreChildEnvStripsConfigInjectionVars(t *testing.T) {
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
	t.Setenv("GIT_OPTIONAL_LOCKS", "1")
	t.Setenv("GIT_TERMINAL_PROMPT", "1")
	t.Setenv("LC_ALL", "en_US.UTF-8")

	env := gitIgnoreChildEnv()
	seen := map[string]string{}
	for _, entry := range env {
		k, v, ok := strings.Cut(entry, "=")
		if ok {
			seen[strings.ToUpper(k)] = v
		}
	}

	for _, k := range stripped {
		if v, exists := seen[k]; exists {
			t.Fatalf("gitIgnoreChildEnv leaked %s=%q", k, v)
		}
	}
	if seen["GIT_CONFIG_GLOBAL"] != os.DevNull {
		t.Fatalf("gitIgnoreChildEnv must preserve GIT_CONFIG_GLOBAL, got %q want %q", seen["GIT_CONFIG_GLOBAL"], os.DevNull)
	}
	if seen["GIT_OPTIONAL_LOCKS"] != "0" || seen["GIT_TERMINAL_PROMPT"] != "0" || seen["LC_ALL"] != "C" {
		t.Fatalf("unexpected forced env values: locks=%q terminal=%q lc=%q", seen["GIT_OPTIONAL_LOCKS"], seen["GIT_TERMINAL_PROMPT"], seen["LC_ALL"])
	}
}

func TestListWorkspaceDirBlocksCoreFSMonitor(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("Git unavailable")
	}
	repoDir := t.TempDir()
	canaryDir := t.TempDir()
	canaryFile := filepath.Join(canaryDir, "canary_workspacefs")
	markerScript := filepath.Join(canaryDir, "fsmonitor_marker.sh")
	scriptBody := "#!/bin/sh\nprintf 'triggered' > '" + filepath.ToSlash(canaryFile) + "'\n"
	if err := os.WriteFile(markerScript, []byte(scriptBody), 0o700); err != nil {
		t.Fatal(err)
	}

	runGit := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = repoDir
		cmd.Env = append(gitIgnoreChildEnv(), "GIT_CONFIG_NOSYSTEM=1")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
	}

	runGit("init", "-q")
	runGit("config", "core.fsmonitor", filepath.ToSlash(markerScript))

	if err := os.WriteFile(filepath.Join(repoDir, ".gitignore"), []byte("ignored.log\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repoDir, "visible.txt"), []byte("ok\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repoDir, "ignored.log"), []byte("skip\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	entries, err := ListWorkspaceDir(context.Background(), repoDir, "")
	if err != nil {
		t.Fatalf("ListWorkspaceDir failed: %v", err)
	}
	if _, err := os.Stat(canaryFile); !os.IsNotExist(err) {
		t.Fatalf("core.fsmonitor executed during ListWorkspaceDir (canary stat err=%v)", err)
	}

	foundVisible := false
	for _, entry := range entries {
		if entry.Name == "ignored.log" {
			t.Fatalf("ListWorkspaceDir returned gitignored entry %q", entry.Name)
		}
		if entry.Name == "visible.txt" {
			foundVisible = true
		}
	}
	if !foundVisible {
		t.Fatalf("ListWorkspaceDir did not return visible.txt: %+v", entries)
	}
}
