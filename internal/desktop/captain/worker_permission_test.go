package captain

import (
	"strings"
	"testing"
)

// The worker session's access mode is narrowed to workspace-write on the
// create path only, journaled on the execution, never re-applied (or
// re-recorded) on recovery, and never fatal to the execution.

func permissionPresetOf(t *testing.T, svc *Service, dispatchID string) (string, string) {
	t.Helper()
	x, err := svc.GetWork(dispatchID)
	if err != nil {
		t.Fatal(err)
	}
	return x.PermissionPreset, x.PermissionNote
}

func TestWorkerPermissionAppliedBeforePrompt(t *testing.T) {
	fx := newRunnerFixture(t)
	fx.fake.streamEvents = turnEvents("x", "done")

	x, err := fx.svc.SubmitWork(workSpecIn(fx.repo), "", "", "bot-a")
	if err != nil {
		t.Fatal(err)
	}
	fx.waitState(t, x.DispatchID, WorkSucceeded)

	preset, note := permissionPresetOf(t, fx.svc, x.DispatchID)
	if preset != "workspace-write" || note != "" {
		t.Fatalf("journaled preset: %q note %q", preset, note)
	}

	// Exactly one permission command, ordered after the rename and before
	// the prompt.
	seq := fx.fake.rpcSequence()
	var renameAt, permAt, promptAt, permCount int
	for i, entry := range seq {
		switch {
		case entry == "session/rename" && renameAt == 0:
			renameAt = i + 1
		case entry == "cmd:/permission workspace-write":
			permAt = i + 1
			permCount++
		case entry == "session/prompt" && promptAt == 0:
			promptAt = i + 1
		}
	}
	if permCount != 1 {
		t.Fatalf("permission commands: %d in %v", permCount, seq)
	}
	if !(renameAt < permAt && permAt < promptAt) {
		t.Fatalf("permission must land between rename and prompt: %v", seq)
	}
}

func TestWorkerPermissionRecoveryNeverReapplies(t *testing.T) {
	fake := newFakeWorkerHost(t)
	fake.snapshotEvents = turnEvents("wd-1/turn/1", "finished earlier")
	fake.projectionsMissing = false
	host := WorkerHost{Client: fake.client()}
	recorded := 0
	outcome, err := host.Run(t.Context(), WorkerTurn{
		SessionID: "ws-x", RequestID: "wd-1/turn/1", Cwd: t.TempDir(), Title: "t", Prompt: "p",
		RecordPreset: func(string, string) { recorded++ },
	})
	if err != nil {
		t.Fatal(err)
	}
	if !outcome.Succeeded {
		t.Fatalf("outcome: %+v", outcome)
	}
	if recorded != 0 {
		t.Fatal("recovery must never record a preset")
	}
	for _, entry := range fake.rpcSequence() {
		if strings.HasPrefix(entry, "cmd:/permission") || entry == "permissionPresets/catalog" {
			t.Fatalf("recovery must not touch permissions: %v", fake.rpcSequence())
		}
	}
}

func TestWorkerPermissionCatalogMissingKeepsDefault(t *testing.T) {
	fx := newRunnerFixture(t)
	fx.fake.streamEvents = turnEvents("x", "done")
	fx.fake.catalogOptions = []map[string]any{{"value": "full-access", "name": "Full"}}

	x, err := fx.svc.SubmitWork(workSpecIn(fx.repo), "", "", "bot-a")
	if err != nil {
		t.Fatal(err)
	}
	settled := fx.waitState(t, x.DispatchID, WorkSucceeded)
	if settled.Receipt == nil || !settled.Receipt.Passed {
		t.Fatalf("execution must still pass with the default preset: %+v", settled.Receipt)
	}
	preset, note := permissionPresetOf(t, fx.svc, x.DispatchID)
	if preset != "default" || !strings.Contains(note, "no workspace-write") {
		t.Fatalf("preset: %q note %q", preset, note)
	}
	// full-access is never picked even when it is the only offer.
	for _, entry := range fx.fake.rpcSequence() {
		if strings.HasPrefix(entry, "cmd:/permission") {
			t.Fatalf("no permission command may run without workspace-write: %v", fx.fake.rpcSequence())
		}
	}
}

func TestWorkerPermissionCommandFailureKeepsDefault(t *testing.T) {
	fx := newRunnerFixture(t)
	fx.fake.streamEvents = turnEvents("x", "done")
	fx.fake.permissionFail = true

	x, err := fx.svc.SubmitWork(workSpecIn(fx.repo), "", "", "bot-a")
	if err != nil {
		t.Fatal(err)
	}
	settled := fx.waitState(t, x.DispatchID, WorkSucceeded)
	if settled.Receipt == nil || !settled.Receipt.Passed {
		t.Fatalf("a failed permission command must not fail the execution: %+v", settled.Receipt)
	}
	preset, note := permissionPresetOf(t, fx.svc, x.DispatchID)
	if preset != "default" || !strings.Contains(note, "command failed") {
		t.Fatalf("preset: %q note %q", preset, note)
	}
}

func TestWorkerPermissionAppliedForSSHCarrier(t *testing.T) {
	fx := newSSHFixture(t)
	fx.fake.streamEvents = turnEvents("x", "done")

	x, err := fx.svc.SubmitWork(fx.sshSpec(), "", "", "bot-a")
	if err != nil {
		t.Fatal(err)
	}
	fx.waitState(t, x.DispatchID, WorkSucceeded)
	preset, _ := permissionPresetOf(t, fx.svc, x.DispatchID)
	if preset != "workspace-write" {
		t.Fatalf("ssh worker preset: %q", preset)
	}
}
