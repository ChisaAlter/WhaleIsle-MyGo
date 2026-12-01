package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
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
