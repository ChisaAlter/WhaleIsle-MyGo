package git

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestStagingCommitWorkflow(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git unavailable")
	}
	root := t.TempDir()
	run := func(args ...string) string {
		c := exec.Command("git", args...)
		c.Dir = root
		out, err := c.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %s %v", args, out, err)
		}
		return string(out)
	}
	run("init")
	run("config", "user.name", "Temporary Test")
	run("config", "user.email", "temporary@example.invalid")
	run("config", "commit.gpgsign", "false")
	write := func(p, s string) {
		if err := os.WriteFile(filepath.Join(root, p), []byte(s), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("a.txt", "one\n")
	write("b.txt", "untouched\n")
	changes, err := Changes(root)
	if err != nil || len(changes) != 2 {
		t.Fatalf("changes %v %v", changes, err)
	}
	if diff, err := DiffScope(root, "a.txt", false); err != nil || !strings.Contains(diff, "+one") {
		t.Fatalf("untracked diff %q %v", diff, err)
	}
	if _, err := StagePaths(root, "a.txt"); err != nil {
		t.Fatal(err)
	}
	_, token, err := IndexReview(root)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := CommitReviewed(root, "initial", token); err != nil {
		t.Fatal(err)
	}
	if got := run("show", "--format=", "--name-only", "HEAD"); strings.Contains(got, "b.txt") || !strings.Contains(got, "a.txt") {
		t.Fatalf("wrong commit scope: %s", got)
	}
	write("a.txt", "two\n")
	if _, err := StagePaths(root, "a.txt"); err != nil {
		t.Fatal(err)
	}
	_, token, err = IndexReview(root)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = StagePaths(root, "b.txt"); err != nil {
		t.Fatal(err)
	}
	if _, err = CommitReviewed(root, "must fail", token); err == nil {
		t.Fatal("changed staged scope accepted")
	}
	if _, err = UnstagePaths(root, "b.txt"); err != nil {
		t.Fatal(err)
	}
	if _, err = CommitStaged(root, "second"); err != nil {
		t.Fatal(err)
	}
	if _, err = CommitStaged(root, "empty must fail"); err == nil {
		t.Fatal("empty commit succeeded")
	}
	if _, err = StagePaths(root, "../outside"); err == nil {
		t.Fatal("outside path accepted")
	}
}

func TestAsyncPreparationWorkflowsRecordFailureDetails(t *testing.T) {
	nonRepo := t.TempDir()

	t.Run("StartPRGeneration", func(t *testing.T) {
		p := NewProgress(nonRepo, "Generating", nil)
		done := make(chan error, 1)
		task := StartPRGeneration(5*time.Second, nonRepo, p, PRGenerationPhases{Done: "Done", Failed: "Failed"}, func(_ GeneratedPRContent, err error) {
			done <- err
		})
		defer task.Cancel()
		select {
		case err := <-done:
			if err == nil {
				t.Fatal("expected StartPRGeneration failure on non-repo")
			}
			s := p.Snapshot()
			if !s.Done || !s.Failed || s.Phase != "Failed" {
				t.Fatalf("unexpected progress state: %+v", s)
			}
			if !strings.Contains(s.Details, strings.TrimSpace(err.Error())) {
				t.Fatalf("Details %q does not contain error %q", s.Details, err.Error())
			}
		case <-time.After(10 * time.Second):
			t.Fatal("StartPRGeneration timed out")
		}
	})

	t.Run("StartRemotePreparation", func(t *testing.T) {
		p := NewProgress(nonRepo, "Preparing", nil)
		done := make(chan RemotePreparationOutput, 1)
		task := StartRemotePreparation(5*time.Second, p, RemotePreparationInput{
			Root:        nonRepo,
			Mode:        "push",
			DonePhase:   "Done",
			FailedPhase: "Failed",
		}, func(out RemotePreparationOutput) {
			done <- out
		})
		defer task.Cancel()
		select {
		case out := <-done:
			if out.Err == nil {
				t.Fatal("expected StartRemotePreparation failure on non-repo")
			}
			s := p.Snapshot()
			if !s.Done || !s.Failed || s.Phase != "Failed" {
				t.Fatalf("unexpected progress state: %+v", s)
			}
			if !strings.Contains(s.Details, strings.TrimSpace(out.Err.Error())) {
				t.Fatalf("Details %q does not contain error %q", s.Details, out.Err.Error())
			}
		case <-time.After(10 * time.Second):
			t.Fatal("StartRemotePreparation timed out")
		}
	})

	t.Run("StartCommitPreparation", func(t *testing.T) {
		p := NewProgress(nonRepo, "Preparing", nil)
		done := make(chan CommitPreparationOutput, 1)
		task := StartCommitPreparation(5*time.Second, p, CommitPreparationInput{
			Root:        nonRepo,
			Paths:       []string{"a.txt"},
			DonePhase:   "Done",
			FailedPhase: "Failed",
		}, func(out CommitPreparationOutput) {
			done <- out
		})
		defer task.Cancel()
		select {
		case out := <-done:
			if out.Err == nil {
				t.Fatal("expected StartCommitPreparation failure on non-repo")
			}
			s := p.Snapshot()
			if !s.Done || !s.Failed || s.Phase != "Failed" {
				t.Fatalf("unexpected progress state: %+v", s)
			}
			if !strings.Contains(s.Details, strings.TrimSpace(out.Err.Error())) {
				t.Fatalf("Details %q does not contain error %q", s.Details, out.Err.Error())
			}
		case <-time.After(10 * time.Second):
			t.Fatal("StartCommitPreparation timed out")
		}
	})

	t.Run("StartProgressOperationMergesAndDeduplicates", func(t *testing.T) {
		p := NewProgress(nonRepo, "Pushing", nil)
		done := make(chan ProgressOperationOutcome, 1)
		StartProgressOperation(5*time.Second, p, ProgressOperationPhases{Done: "Done", Failed: "Failed"}, func(ctx context.Context) ProgressOperationOutcome {
			p.SetDetails("remote: pre-receive hook declined")
			return ProgressOperationOutcome{
				Text: "remote: pre-receive hook declined",
				Err:  errors.New("push rejected by remote"),
			}
		}, func(out ProgressOperationOutcome) {
			done <- out
		})
		select {
		case <-done:
			s := p.Snapshot()
			if !s.Done || !s.Failed || s.Phase != "Failed" {
				t.Fatalf("unexpected progress state: %+v", s)
			}
			want := "remote: pre-receive hook declined\npush rejected by remote"
			if s.Details != want {
				t.Fatalf("Details = %q, want %q", s.Details, want)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("StartProgressOperation timed out")
		}
	})

	t.Run("StartProgressOperationSuccessRetainsText", func(t *testing.T) {
		p := NewProgress(nonRepo, "Pushing", nil)
		done := make(chan ProgressOperationOutcome, 1)
		StartProgressOperation(5*time.Second, p, ProgressOperationPhases{Done: "Done", Failed: "Failed"}, func(ctx context.Context) ProgressOperationOutcome {
			return ProgressOperationOutcome{Text: "Everything up-to-date"}
		}, func(out ProgressOperationOutcome) {
			done <- out
		})
		select {
		case <-done:
			s := p.Snapshot()
			if !s.Done || s.Failed || s.Details != "Everything up-to-date" {
				t.Fatalf("unexpected success state: %+v", s)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("StartProgressOperation success timed out")
		}
	})
}

func TestPushReviewedContextPropagatesCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := PushReviewedContext(ctx, t.TempDir(), PushPlan{Branch: "main", Remote: "origin", Target: "main"})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("PushReviewedContext err = %v, want context.Canceled", err)
	}
}
