package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"whaleisle/internal/store/session"
	"whaleisle/internal/ui/i18n"
	"whaleisle/internal/workflowrun"
)

func TestWaitNativeProofHelperProcess(t *testing.T) {
	mode := os.Getenv("RICH_HISTORY_HELPER_MODE")
	if mode == "" {
		return
	}
	switch mode {
	case "crash-early":
		os.Exit(2)
	case "atomic-proof-then-hang":
		proofPath := os.Getenv("RICH_HISTORY_HELPER_PROOF")
		tmp := proofPath + ".tmp"
		if err := os.WriteFile(tmp, []byte(`{"historyReady":true}`), 0600); err != nil {
			os.Exit(3)
		}
		if err := os.Rename(tmp, proofPath); err != nil {
			os.Exit(4)
		}
		time.Sleep(30 * time.Second)
		os.Exit(0)
	}
}

func helperCmd(t *testing.T, mode, proofPath string) *exec.Cmd {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(exe, "-test.run=^TestWaitNativeProofHelperProcess$")
	cmd.Env = append(os.Environ(),
		"RICH_HISTORY_HELPER_MODE="+mode,
		"RICH_HISTORY_HELPER_PROOF="+proofPath,
	)
	return cmd
}

func TestWaitNativeProofExitsPromptlyOnEarlyChildExit(t *testing.T) {
	proofPath := filepath.Join(t.TempDir(), "native-crash.json")
	cmd := helperCmd(t, "crash-early", proofPath)
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out

	start := time.Now()
	ready, err := waitNativeProof(cmd, proofPath, 30*time.Second, 20*time.Millisecond)
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("waitNativeProof error: %v", err)
	}
	if ready {
		t.Fatal("expected proofReady=false on early child exit")
	}
	if elapsed > 5*time.Second {
		t.Fatalf("early child exit waited %v instead of failing promptly", elapsed)
	}
}

func TestWaitNativeProofDetectsAtomicProofAndKillsLingeringChild(t *testing.T) {
	proofPath := filepath.Join(t.TempDir(), "native-hang.json")
	cmd := helperCmd(t, "atomic-proof-then-hang", proofPath)
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out

	start := time.Now()
	ready, err := waitNativeProof(cmd, proofPath, 30*time.Second, 20*time.Millisecond)
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("waitNativeProof error: %v", err)
	}
	if !ready {
		t.Fatal("expected proofReady=true after atomic proof publish")
	}
	if elapsed > 5*time.Second {
		t.Fatalf("lingering child was not stopped promptly after proof ready: %v", elapsed)
	}
}

func TestValidateNativeProofContract(t *testing.T) {
	dir := t.TempDir()
	outBase := filepath.Join(dir, "native-text")
	validJSON := `{"historyReady":true,"livePendingInteractions":0,"messageCount":4,"nativeQuestionOrApprovalResponseInvoked":false}`

	if err := os.WriteFile(outBase+".json", []byte(validJSON), 0600); err != nil {
		t.Fatal(err)
	}
	// Missing PNG must fail.
	if _, err := validateNativeProof("text", outBase); err == nil {
		t.Fatal("expected error when PNG capture is missing")
	}
	if err := os.WriteFile(outBase+".png", []byte("png-bytes"), 0600); err != nil {
		t.Fatal(err)
	}
	count, err := validateNativeProof("text", outBase)
	if err != nil || count != 4 {
		t.Fatalf("valid proof failed: count=%d err=%v", count, err)
	}

	// Contract violations must fail.
	for name, bad := range map[string]string{
		"not-ready":        `{"historyReady":false,"livePendingInteractions":0,"messageCount":4,"nativeQuestionOrApprovalResponseInvoked":false}`,
		"live-pending":     `{"historyReady":true,"livePendingInteractions":1,"messageCount":4,"nativeQuestionOrApprovalResponseInvoked":false}`,
		"response-invoked": `{"historyReady":true,"livePendingInteractions":0,"messageCount":4,"nativeQuestionOrApprovalResponseInvoked":true}`,
		"corrupt-json":     `{"historyReady":`,
	} {
		t.Run(name, func(t *testing.T) {
			if err := os.WriteFile(outBase+".json", []byte(bad), 0600); err != nil {
				t.Fatal(err)
			}
			if _, err := validateNativeProof("text", outBase); err == nil {
				t.Fatalf("case %s unexpectedly passed validation", name)
			}
		})
	}
}

func TestWaitPollingErrorAndTimeout(t *testing.T) {
	t.Run("succeeds after retry", func(t *testing.T) {
		attempts := 0
		err := wait(context.Background(), func() (bool, error) {
			attempts++
			return attempts >= 2, nil
		})
		if err != nil {
			t.Fatalf("wait returned unexpected error: %v", err)
		}
		if attempts != 2 {
			t.Fatalf("attempts = %d, want 2", attempts)
		}
	})

	t.Run("propagates callback error", func(t *testing.T) {
		wantErr := errors.New("boom")
		err := wait(context.Background(), func() (bool, error) {
			return false, wantErr
		})
		if !errors.Is(err, wantErr) {
			t.Fatalf("wait error = %v, want %v", err, wantErr)
		}
	})

	t.Run("returns context deadline exceeded", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 25*time.Millisecond)
		defer cancel()
		err := wait(ctx, func() (bool, error) {
			return false, nil
		})
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("wait timeout error = %v, want %v", err, context.DeadlineExceeded)
		}
	})
}

func TestRunReuseDirectoryBoundaryValidation(t *testing.T) {
	base := t.TempDir()
	outside := t.TempDir()
	stage := t.TempDir()
	cases := []struct {
		name  string
		reuse string
	}{
		{name: "relative path", reuse: "rich-history-check-rel"},
		{name: "outside base", reuse: filepath.Join(outside, "rich-history-check-outside")},
		{name: "parent traversal", reuse: filepath.Join(base, "..", "rich-history-check-escape")},
		{name: "wrong prefix", reuse: filepath.Join(base, "other-prefix-123")},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var r report
			err := run(stage, base, "", tc.reuse, &r)
			if err == nil || !strings.Contains(err.Error(), "reuse requires an existing owned rich-history run under root") {
				t.Fatalf("run(reuse=%q) = %v, want reuse boundary error", tc.reuse, err)
			}
			if r.ReusedSavedState {
				t.Fatal("ReusedSavedState must remain false on rejected reuse directory")
			}
		})
	}
}

func TestCheckStateBranches(t *testing.T) {
	t.Run("rejects PromptBusy", func(t *testing.T) {
		err := checkState("text", session.ViewState{PromptBusy: true})
		if err == nil || !strings.Contains(err.Error(), "unexpectedly running") {
			t.Fatalf("PromptBusy error = %v", err)
		}
	})

	t.Run("text pass and missing reasoning", func(t *testing.T) {
		okState := session.ViewState{
			Messages: []session.Message{
				{Kind: session.MessageKindThinking, Body: "**Owned saved reasoning**"},
				{Kind: session.MessageKindText, Body: "```go\nfmt.Println(\"owned code\")\n```"},
			},
		}
		if err := checkState("text", okState); err != nil {
			t.Fatalf("valid text state failed: %v", err)
		}
		badState := session.ViewState{
			Messages: []session.Message{
				{Kind: session.MessageKindText, Body: "fmt.Println(\"owned code\")"},
			},
		}
		if err := checkState("text", badState); err == nil {
			t.Fatal("expected error for text state missing reasoning")
		}
	})

	t.Run("media pass and missing image/deliverable", func(t *testing.T) {
		deliverableRaw := json.RawMessage(`{"type":"deliverables/presented","seq":1,"data":{"turn":1,"callId":"owned-present","files":[{"path":"owned-delivery.md","description":"Owned saved deliverable"}]}}`)
		turnEndRaw := json.RawMessage(`{"type":"turn/end","seq":2,"data":{"turn":1,"reason":{"kind":"completed"}}}`)
		okState := session.ViewState{
			Messages: []session.Message{
				{Kind: session.MessageKindText, Body: "![img](attachment:att-1)"},
				{Kind: session.MessageKindTool, EventType: "deliverables/presented", Raw: deliverableRaw},
				{Kind: session.MessageKindTool, EventType: "turn/end", Raw: turnEndRaw},
			},
		}
		if err := checkState("media", okState); err != nil {
			t.Fatalf("valid media state failed: %v", err)
		}
		noDeliverable := session.ViewState{
			Messages: []session.Message{{Kind: session.MessageKindText, Body: "![img](attachment:att-1)"}},
		}
		if err := checkState("media", noDeliverable); err == nil {
			t.Fatal("expected error when deliverable is missing")
		}
		noImage := session.ViewState{
			Messages: []session.Message{
				{Kind: session.MessageKindTool, EventType: "deliverables/presented", Raw: deliverableRaw},
				{Kind: session.MessageKindTool, EventType: "turn/end", Raw: turnEndRaw},
			},
		}
		if err := checkState("media", noImage); err == nil {
			t.Fatal("expected error when image ref is missing")
		}
	})

	t.Run("workflow pass and failure branches", func(t *testing.T) {
		review := "Review"
		empty := ""
		validRun := workflowrun.Run{
			ID:     "owned-workflow",
			Status: "failed",
			Phases: []workflowrun.Phase{
				{
					Name: &review,
					Members: []workflowrun.Member{
						{Label: "m1", Status: "completed", ChildID: "absent-child-1"},
					},
				},
				{
					Name: &empty,
					Members: []workflowrun.Member{
						{Label: "m2", Status: "failed", ChildID: "absent-child-2"},
					},
				},
			},
		}
		if err := checkState("workflow", session.ViewState{SelectedID: "parent", WorkflowRuns: []workflowrun.Run{validRun}}); err != nil {
			t.Fatalf("valid workflow state failed: %v", err)
		}
		if err := checkState("workflow", session.ViewState{}); err == nil {
			t.Fatal("expected error when workflow run is missing")
		}
		wrongPhase := validRun
		wrongPhase.Phases = []workflowrun.Phase{
			{Name: &empty, Members: []workflowrun.Member{{Status: "completed"}}},
			{Name: &empty, Members: []workflowrun.Member{{Status: "failed"}}},
		}
		if err := checkState("workflow", session.ViewState{WorkflowRuns: []workflowrun.Run{wrongPhase}}); err == nil {
			t.Fatal("expected error when workflow phase names mismatch")
		}
	})

	t.Run("question-continued and question-settled", func(t *testing.T) {
		contOK := session.ViewState{
			QuestionProjection: session.QuestionProjectionState{
				Questions: json.RawMessage(`{"active":[{"state":"continued"}],"settled":[]}`),
			},
		}
		if err := checkState("question-continued", contOK); err != nil {
			t.Fatalf("valid question-continued failed: %v", err)
		}
		contBad := session.ViewState{
			QuestionProjection: session.QuestionProjectionState{
				Questions: json.RawMessage(`{"active":[{"state":"pending"}],"settled":[]}`),
			},
		}
		if err := checkState("question-continued", contBad); err == nil {
			t.Fatal("expected error for non-continued active question")
		}

		settledOK := session.ViewState{
			QuestionProjection: session.QuestionProjectionState{
				Questions: json.RawMessage(`{"active":[],"settled":[{"callId":"c1"}]}`),
			},
			Messages: []session.Message{
				{Kind: session.MessageKindQuestionReply, Body: `{"answers":[{"custom":"owned answer"}]}`},
			},
		}
		if err := checkState("question-settled", settledOK); err != nil {
			t.Fatalf("valid question-settled failed: %v", err)
		}
		settledMissingReply := session.ViewState{
			QuestionProjection: settledOK.QuestionProjection,
		}
		if err := checkState("question-settled", settledMissingReply); err == nil {
			t.Fatal("expected error when settled question reply message is missing")
		}
		badJSON := session.ViewState{
			QuestionProjection: session.QuestionProjectionState{Questions: json.RawMessage(`{bad`)},
		}
		if err := checkState("question-settled", badJSON); err == nil {
			t.Fatal("expected JSON unmarshal error for corrupt question projection")
		}
	})
}

func TestReadOnlyControls(t *testing.T) {
	oldLocale := i18n.Locale()
	i18n.SetLocale(i18n.LocaleEN)
	t.Cleanup(func() { i18n.SetLocale(oldLocale) })

	replyBody := `{"questions":[{"id":"choice","question":"Owned saved decision","header":"Synthetic question","options":[{"label":"Yes"},{"label":"No"}]}],"answers":[{"id":"choice","selected":["Yes"],"custom":"owned answer"}]}`
	v := session.ViewState{
		SelectedID: "rich-history-fixture-text",
		Messages: []session.Message{
			{
				ID:   "msg-think-1",
				Kind: session.MessageKindThinking,
				Body: "**Owned saved reasoning** with a short explanation.",
			},
			{
				ID:   "msg-text-1",
				Kind: session.MessageKindText,
				Role: "assistant",
				Body: "```go\nfmt.Println(\"owned code\")\n```",
			},
			{
				ID:   "msg-reply-1",
				Kind: session.MessageKindQuestionReply,
				Body: replyBody,
			},
		},
	}
	if err := readOnlyControls("text", v); err != nil {
		t.Fatalf("readOnlyControls failed: %v", err)
	}
}
