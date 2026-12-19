package diffsurface

import (
	"testing"

	"github.com/egoist/mygo/ui"

	"whaleisle/internal/desktop/git"
	"whaleisle/internal/ui/i18n"
)

func TestPRReviewModeRendersHeaderChecksAndVirtualizedPatch(t *testing.T) {
	prev := i18n.Locale()
	i18n.SetLocale(i18n.LocaleEN)
	t.Cleanup(func() { i18n.SetLocale(prev) })

	root := t.TempDir()
	w := &Workbench{
		Root:       root,
		Loaded:     true,
		Repository: true,
		Changes:    []git.Change{{Path: "main.go", Worktree: 'M'}},
	}
	patch := "diff --git a/main.go b/main.go\n--- a/main.go\n+++ b/main.go\n@@ -1,2 +1,3 @@\n package main\n+func prReviewOK() {}\n"
	backed := false
	readyClicked := false
	pr := &PRReviewModel{
		Active:         true,
		Number:         42,
		Title:          "Add inline PR review",
		Body:           "Body text",
		State:          "OPEN",
		IsDraft:        true,
		ReviewDecision: "APPROVED",
		Mergeable:      "MERGEABLE",
		HeadRefName:    "feat/pr-review",
		BaseRefName:    "main",
		URL:            "https://github.com/org/repo/pull/42",
		CheckSummary:   "CI pass",
		CheckTone:      PRReviewBadgeSuccess,
		ChecksLoaded:   true,
		Checks: []PRReviewCheckItem{
			{Name: "unit-tests", State: "SUCCESS", Tone: PRReviewBadgeSuccess, Workflow: "CI", Link: "https://github.com/org/repo/actions/runs/1"},
		},
		Patch:            patch,
		OnBackToWorktree: func() { backed = true },
		OnMarkReady:      func() { readyClicked = true },
		OnEditSave:       func(title, body string) {},
		OnOpenExternal:   func() {},
		OnOpenCheckLink:  func(link string) {},
	}

	tt := ui.NewTester(func(c *ui.Context) {
		View(c, Model{
			WorkspaceRoot:    root,
			Workbench:        w,
			CaptionAdmission: func() bool { return true },
			PRReview:         pr,
		})
	}, 960, 720)

	for _, want := range []string{
		"Inline PR review",
		"#42 Add inline PR review",
		"feat/pr-review → main",
		"Draft",
		"Approved",
		"Mergeable",
		"CI pass",
		"Back to worktree diff",
		"Mark ready",
		"Edit PR",
		"CI checks (1)",
		"main.go",
		"func prReviewOK() {}",
	} {
		if !tt.HasText(want) {
			t.Fatalf("missing %q; texts = %q", want, tt.Texts())
		}
	}
	// PR review mode must be read-only: no worktree Stage action on the file header.
	if tt.HasText("Stage") {
		t.Fatalf("read-only PR review showed Stage button; texts = %q", tt.Texts())
	}

	// Expand CI checks list.
	if err := tt.Click("CI checks (1)"); err != nil {
		t.Fatalf("click CI checks: %v", err)
	}
	if !tt.HasText("CI / unit-tests") || !tt.HasText("Details") {
		t.Fatalf("expanded checks missing item or details button; texts = %q", tt.Texts())
	}

	// Trigger Mark ready and Back to worktree callbacks.
	if err := tt.Click("Mark ready"); err != nil {
		t.Fatalf("click Mark ready: %v", err)
	}
	if !readyClicked {
		t.Fatal("Mark ready callback was not invoked")
	}
	if err := tt.Click("Back to worktree diff"); err != nil {
		t.Fatalf("click Back to worktree diff: %v", err)
	}
	if !backed {
		t.Fatal("Back to worktree diff callback was not invoked")
	}
}

func TestRemoteWorkflowOpenPROffersInlineReview(t *testing.T) {
	prev := i18n.Locale()
	i18n.SetLocale(i18n.LocaleEN)
	t.Cleanup(func() { i18n.SetLocale(prev) })

	root := t.TempDir()
	w := &Workbench{
		Root:       root,
		Loaded:     true,
		Repository: true,
		LastStack: &git.StackResult{
			Committed: true,
			Pushed:    true,
			PR: git.PullRequestResult{
				URL:        "https://github.com/org/repo/pull/55",
				Host:       "github.com",
				Repository: "org/repo",
			},
		},
	}
	openedPR := 0
	tt := ui.NewTester(func(c *ui.Context) {
		paintGitFollowups(c, Model{
			WorkspaceRoot: root,
			Workbench:     w,
			OnOpenPRReview: func(number int) {
				openedPR = number
			},
		}, c.Theme().Text, c.Theme().Text)
	}, 600, 120)

	if !tt.HasText("Inline review") || !tt.HasText("View PR") {
		t.Fatalf("missing follow-up buttons; texts = %q", tt.Texts())
	}
	if err := tt.Click("Inline review"); err != nil {
		t.Fatalf("click Inline review: %v", err)
	}
	if openedPR != 55 {
		t.Fatalf("openedPR = %d, want 55", openedPR)
	}
}
