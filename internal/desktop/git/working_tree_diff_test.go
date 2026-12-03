package git

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"
)

func TestWholeUnstagedIncludesUntracked(t *testing.T) {
	root, run, write := selectionRepo(t)
	write("tracked.txt", "base\n")
	run("add", "tracked.txt")
	run("commit", "-m", "base")
	write("tracked.txt", "edit\n")
	write("new.txt", "new content\n")
	before := run("status", "--porcelain")
	diff, err := DiffScope(root, "", false)
	if err != nil || !strings.Contains(diff, "+edit") || !strings.Contains(diff, "+new content") {
		t.Fatalf("missing unstaged contents: %s %v", diff, err)
	}
	if run("status", "--porcelain") != before {
		t.Fatal("read changed index")
	}
	staged, err := DiffScope(root, "", true)
	if err != nil || staged != "" {
		t.Fatalf("unstaged leaked to index: %s %v", staged, err)
	}
}

func TestHEADDiffCombinesIndexAndWorktree(t *testing.T) {
	root, run, write := selectionRepo(t)
	write("tracked.txt", "base\n")
	run("add", "tracked.txt")
	run("commit", "-m", "base")
	write("tracked.txt", "staged intermediate\n")
	run("add", "tracked.txt")
	write("tracked.txt", "final working value\n")
	write("new.txt", "new content\n")
	before := run("diff", "--cached")
	diff, err := DiffHEAD(root, "")
	if err != nil || !strings.Contains(diff, "-base") || !strings.Contains(diff, "+final working value") || !strings.Contains(diff, "+new content") || strings.Contains(diff, "staged intermediate") {
		t.Fatalf("incorrect HEAD aggregate: %s %v", diff, err)
	}
	if run("diff", "--cached") != before {
		t.Fatal("HEAD preview mutated index")
	}
	single, err := DiffHEAD(root, "tracked.txt")
	if err != nil || strings.Contains(single, "new.txt") {
		t.Fatalf("wrong single path: %s %v", single, err)
	}
}

func TestHelperStdoutStderrProcess(t *testing.T) {
	mode := os.Getenv("GO_WANT_STDOUT_STDERR_HELPER")
	if mode == "" {
		return
	}
	fmt.Fprintln(os.Stdout, "diff --git a/main.go b/main.go")
	fmt.Fprintln(os.Stderr, "warning: in the working copy of 'main.go', LF will be replaced by CRLF the next time Git touches it.")
	if mode == "fail" {
		fmt.Fprintln(os.Stderr, "fatal: bad revision")
		os.Exit(1)
	}
	os.Exit(0)
}

func TestStdoutReadExecRunnerExcludesStderrWarnings(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("GO_WANT_STDOUT_STDERR_HELPER", "ok")
	out, err := stdoutReadExecRunner(context.Background(), t.TempDir(), exe, "-test.run=^TestHelperStdoutStderrProcess$")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	got := string(out)
	if !strings.Contains(got, "diff --git a/main.go b/main.go") || strings.Contains(got, "CRLF") || strings.Contains(got, "warning:") {
		t.Fatalf("stdoutReadExecRunner leaked stderr or missed stdout: %q", got)
	}

	t.Setenv("GO_WANT_STDOUT_STDERR_HELPER", "fail")
	_, err = stdoutReadExecRunner(context.Background(), t.TempDir(), exe, "-test.run=^TestHelperStdoutStderrProcess$")
	if err == nil || !strings.Contains(err.Error(), "fatal: bad revision") {
		t.Fatalf("non-zero exit did not preserve stderr context: %v", err)
	}

	root, run, write := selectionRepo(t)
	run("config", "core.autocrlf", "true")
	write("lf_file.txt", "line1\nline2\n")
	diff, err := DiffScope(root, "", false)
	if err != nil || !strings.Contains(diff, "+line1") || strings.Contains(diff, "LF will be replaced by CRLF") {
		t.Fatalf("DiffScope included CRLF warning or missed patch: err=%v diff=%q", err, diff)
	}
}
