package git

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestGitProgressTraceAndOutput(t *testing.T) {
	root, run, write := selectionRepo(t)
	write("a.txt", "selected\n")
	run("config", "core.hooksPath", ".git/hooks")
	os.WriteFile(filepath.Join(root, ".git", "hooks", "pre-commit"), []byte("#!/bin/sh\necho fixture hook running\n"), 0700)
	p, e := PrepareSelectedCommit(context.Background(), root, []string{"a.txt"}, "")
	if e != nil {
		t.Fatal(e)
	}
	progress := NewProgress(root, "Commit", nil)
	ctx := WithProgress(context.Background(), progress)
	if _, e = CommitSelectedReviewed(ctx, root, "fixture progress", p); e != nil {
		t.Fatal(e)
	}
	s := progress.Snapshot()
	joined := strings.Join(s.Lines, "\n")
	if !strings.Contains(joined, "fixture hook running") || !strings.Contains(joined, "Running pre-commit") || !strings.Contains(joined, "Finished pre-commit") {
		t.Fatalf("missing real hook progress: %s", joined)
	}
}
func TestGitProgressBoundedAndAdvice(t *testing.T) {
	p := NewProgress("fixture", "Start", nil)
	for i := 0; i < 200; i++ {
		p.Line(strings.Repeat("x", 900))
	}
	p.Line("\x1b[31mhint: ignored\x1b[0m")
	s := p.Snapshot()
	if len(s.Lines) > 64 || len(s.Lines) == 0 {
		t.Fatal(len(s.Lines))
	}
	for _, line := range s.Lines {
		if len([]rune(line)) > 500 || strings.Contains(line, "hint:") {
			t.Fatal(line)
		}
	}
	p.Finish("Commit preserved; push failed", true)
	if s = p.Snapshot(); !s.Done || !s.Failed || s.Phase != "Commit preserved; push failed" {
		t.Fatal(s)
	}
}
func TestGitProgressCancellationRetainsFailureOutput(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	p := NewProgress("fixture", "Start", nil)
	cmd := exec.CommandContext(ctx, "git", "--version")
	if _, e := observedCombinedOutput(WithProgress(ctx, p), cmd); e == nil {
		t.Fatal("cancel ignored")
	}
}
func TestGitProgressDismissedCompletionIgnoresLateEvents(t *testing.T) {
	p := NewProgress("fixture", "Preparing", nil)
	p.Finish("Canceled", false)
	p.Phase("Generating")
	p.Line("late output")
	p.Finish("Failed later", true)
	s := p.Snapshot()
	if s.Phase != "Canceled" || s.Failed || len(s.Lines) != 0 {
		t.Fatalf("late task repainted cancellation: %+v", s)
	}
}
func TestGitProgressPreservesUTF8(t *testing.T) {
	p := NewProgress("fixture", "Output", nil)
	w := &progressOutput{progress: p}
	w.Write([]byte("进度 正常\n"))
	w.finish()
	s := p.Snapshot()
	if len(s.Lines) != 1 || s.Lines[0] != "进度 正常" {
		t.Fatal(s.Lines)
	}
}

func TestGitProgressRecordFailureDetails(t *testing.T) {
	// Nil receiver and nil error are no-ops.
	var nilProgress *Progress
	nilProgress.RecordFailureDetails("out", errors.New("boom"))

	notified := 0
	p := NewProgress("fixture", "Running", func() { notified++ })
	p.RecordFailureDetails("ignored output", nil)
	if s := p.Snapshot(); s.Details != "" || notified != 0 {
		t.Fatalf("nil error should not mutate details or notify: %+v, notified=%d", s, notified)
	}

	// Empty details populated from output and error with ANSI stripped.
	p.RecordFailureDetails("\x1b[31mstderr line\x1b[0m\n", errors.New("\x1b[33mfinal failure\x1b[0m"))
	s := p.Snapshot()
	if s.Details != "stderr line\nfinal failure" {
		t.Fatalf("unexpected details after initial record: %q", s.Details)
	}
	if notified != 1 {
		t.Fatalf("expected 1 notification, got %d", notified)
	}

	// Deduplicated merge preserves existing details without duplicating substrings.
	p.RecordFailureDetails("stderr line", errors.New("final failure"))
	if got := p.Snapshot().Details; got != "stderr line\nfinal failure" {
		t.Fatalf("duplicate substrings were appended: %q", got)
	}
	if notified != 1 {
		t.Fatalf("duplicate record should not notify again, got %d", notified)
	}

	// Appends genuinely new error after existing output without losing prior text.
	p.RecordFailureDetails("stderr line", errors.New("secondary validation failed"))
	if got := p.Snapshot().Details; got != "stderr line\nfinal failure\nsecondary validation failed" {
		t.Fatalf("unexpected merged details: %q", got)
	}

	// Enforces 1 MiB truncation limit while preserving trailing error.
	big := NewProgress("fixture", "Running", nil)
	hugeOutput := strings.Repeat("a", (1<<20)+128)
	big.RecordFailureDetails(hugeOutput, errors.New("tail-marker-error"))
	bigDetails := big.Snapshot().Details
	if !strings.HasPrefix(bigDetails, "[earlier output truncated]\n") {
		t.Fatalf("expected truncation prefix, got prefix %q", bigDetails[:40])
	}
	if !strings.HasSuffix(bigDetails, "tail-marker-error") {
		t.Fatalf("expected trailing error preserved after truncation")
	}
	if len(bigDetails) != len("[earlier output truncated]\n")+(1<<20) {
		t.Fatalf("unexpected truncated length: %d", len(bigDetails))
	}

	// Ignores late errors after Finish (e.g. user-canceled progress).
	canceled := NewProgress("fixture", "Preparing", nil)
	canceled.Finish("Canceled", false)
	canceled.RecordFailureDetails("late output", errors.New("context canceled"))
	cs := canceled.Snapshot()
	if cs.Details != "" || cs.Failed || cs.Phase != "Canceled" {
		t.Fatalf("late RecordFailureDetails polluted finished progress: %+v", cs)
	}
}
