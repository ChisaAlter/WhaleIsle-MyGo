package captain

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Atomic settlement tests: the execution transition and the item outcome are
// one journal transaction — observers never see one without the other, and a
// failed commit leaves both untouched.

func settleFixture(t *testing.T) (*Service, *Execution, Result) {
	t.Helper()
	svc, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	item, err := svc.Apply(Command{Type: CmdCreate, OwnerBotID: "bot-a", Title: ptr("atomic")}, BotPrincipal("bot-a"))
	if err != nil {
		t.Fatal(err)
	}
	x, err := svc.SubmitWork(workSpecIn(t.TempDir()), item.Item.UID, "", "bot-a")
	if err != nil {
		t.Fatal(err)
	}
	claimed, started, err := svc.ClaimWork(x.DispatchID, "ws-1", "", "")
	if err != nil || !started {
		t.Fatalf("claim: %v started=%v", err, started)
	}
	return svc, claimed, item
}

func failedReceipt() *Receipt {
	return &Receipt{Passed: false, ExitCode: 1, Error: "verify failed", VerifyStatus: "failed"}
}

func TestSettleWorkOutcomeAtomicItemWrites(t *testing.T) {
	svc, claimed, item := settleFixture(t)
	settled, err := svc.SettleWorkOutcome(claimed.DispatchID, claimed.AttemptEpoch,
		[]string{WorkRunning, WorkVerifying, WorkQueued}, WorkFailed, failedReceipt(), &ItemOutcome{
			Comment:  "Worker 未能完成执行：verify failed",
			NeedsYou: true,
		})
	if err != nil {
		t.Fatal(err)
	}
	if settled.State != WorkFailed {
		t.Fatalf("state: %s", settled.State)
	}
	// Immediately after the call returns — no waiting, no runner — the item
	// already carries the full outcome: link, comment, needs_you.
	view, err := svc.ShowItem(item.Item.UID, "")
	if err != nil {
		t.Fatal(err)
	}
	if view.Item.Status != StatusNeedsYou {
		t.Fatalf("item status must already be needs_you: %s", view.Item.Status)
	}
	foundLink, foundComment := false, false
	for _, link := range view.Item.Links {
		if link.Kind == LinkDispatch && link.Ref == claimed.DispatchID {
			foundLink = true
		}
	}
	for _, ev := range view.Events {
		if ev.Kind == EventCommented {
			if text, ok := ev.Data["text"].(string); ok && strings.Contains(text, "verify failed") {
				foundComment = true
			}
		}
	}
	if !foundLink || !foundComment {
		t.Fatalf("outcome incomplete right after settle: link=%v comment=%v", foundLink, foundComment)
	}
	// Replay sees the same state: execution and item writes committed together.
	reopened, err := Open(svcDir(svc))
	if err != nil {
		t.Fatal(err)
	}
	rx, err := reopened.GetWork(claimed.DispatchID)
	if err != nil || rx.State != WorkFailed {
		t.Fatalf("replayed execution: %v %+v", err, rx)
	}
	rview, err := reopened.ShowItem(item.Item.UID, "")
	if err != nil {
		t.Fatal(err)
	}
	if rview.Item.Status != StatusNeedsYou {
		t.Fatalf("replayed item status: %s", rview.Item.Status)
	}
}

func TestSettleWorkOutcomeFailedCommitLeavesBothUnchanged(t *testing.T) {
	svc, claimed, item := settleFixture(t)
	// Externally modify the journal so the commit-time disk verification
	// fails: the write must be refused BEFORE anything is published.
	journalPath := filepath.Join(svcDir(svc), "assistant", "captain-items.ndjson")
	f, err := os.OpenFile(journalPath, os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString("{\"type\":\"noop\"}\n"); err != nil {
		t.Fatal(err)
	}
	f.Close()

	_, err = svc.SettleWorkOutcome(claimed.DispatchID, claimed.AttemptEpoch,
		[]string{WorkRunning, WorkVerifying, WorkQueued}, WorkFailed, failedReceipt(), &ItemOutcome{
			Comment:  "Worker 未能完成执行：verify failed",
			NeedsYou: true,
		})
	if err == nil {
		t.Fatal("settle against a modified journal must fail")
	}
	// Both sides unchanged: the execution is still running, the item still
	// untouched — no torn state is ever visible.
	x, gerr := svc.GetWork(claimed.DispatchID)
	if gerr != nil {
		t.Fatal(gerr)
	}
	if x.State != WorkRunning {
		t.Fatalf("execution must still be running after failed commit: %s", x.State)
	}
	if x.Receipt != nil {
		t.Fatal("receipt must not be published after failed commit")
	}
	view, verr := svc.ShowItem(item.Item.UID, "")
	if verr != nil {
		t.Fatal(verr)
	}
	if view.Item.Status != StatusPlanned {
		t.Fatalf("item must be unchanged after failed commit: %s", view.Item.Status)
	}
	if len(view.Item.Links) != 0 {
		t.Fatalf("item links must be empty after failed commit: %+v", view.Item.Links)
	}
	for _, ev := range view.Events {
		if ev.Kind == EventCommented {
			t.Fatal("outcome comment must not be published after failed commit")
		}
	}
}

func TestSettleWorkOutcomeMissingItemStillSettles(t *testing.T) {
	svc, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	// Submit against a real item, then drop the item from the in-memory index
	// (white-box: the journal schema never forgets items, but a legacy or
	// foreign row can still reference one). The settle must still commit the
	// execution evidence.
	item, cerr := svc.Apply(Command{Type: CmdCreate, OwnerBotID: "bot-a", Title: ptr("gone")}, BotPrincipal("bot-a"))
	if cerr != nil {
		t.Fatal(cerr)
	}
	x, err := svc.SubmitWork(workSpecIn(t.TempDir()), item.Item.UID, "", "bot-a")
	if err != nil {
		t.Fatal(err)
	}
	svc.mu.Lock()
	delete(svc.items, item.Item.UID)
	svc.mu.Unlock()
	claimed, started, err := svc.ClaimWork(x.DispatchID, "ws-1", "", "")
	if err != nil || !started {
		t.Fatalf("claim: %v", err)
	}
	settled, err := svc.SettleWorkOutcome(claimed.DispatchID, claimed.AttemptEpoch,
		[]string{WorkRunning, WorkVerifying, WorkQueued}, WorkFailed, failedReceipt(), &ItemOutcome{
			Comment:  "Worker 未能完成执行",
			NeedsYou: true,
		})
	if err != nil {
		t.Fatal(err)
	}
	if settled.State != WorkFailed {
		t.Fatalf("execution must settle even without an item: %s", settled.State)
	}
}

func TestSettleWorkOutcomeStaleIsNoOp(t *testing.T) {
	svc, claimed, item := settleFixture(t)
	// Settle once for real.
	if _, err := svc.SettleWorkOutcome(claimed.DispatchID, claimed.AttemptEpoch,
		[]string{WorkRunning, WorkVerifying, WorkQueued}, WorkFailed, failedReceipt(), &ItemOutcome{
			Comment: "first", NeedsYou: true,
		}); err != nil {
		t.Fatal(err)
	}
	// A late duplicate with the old epoch/expected is a no-op and must not
	// double-write the item outcome.
	late, err := svc.SettleWorkOutcome(claimed.DispatchID, claimed.AttemptEpoch,
		[]string{WorkRunning, WorkVerifying, WorkQueued}, WorkFailed, failedReceipt(), &ItemOutcome{
			Comment: "duplicate", NeedsYou: true,
		})
	if err != nil {
		t.Fatal(err)
	}
	if late.State != WorkFailed {
		t.Fatalf("state: %s", late.State)
	}
	view, err := svc.ShowItem(item.Item.UID, "")
	if err != nil {
		t.Fatal(err)
	}
	comments := 0
	for _, ev := range view.Events {
		if ev.Kind == EventCommented {
			comments++
		}
	}
	if comments != 1 {
		t.Fatalf("stale settle must not duplicate the outcome comment: %d", comments)
	}
}

// svcDir recovers the userData root a service was opened with, for reopen
// tests. The journal path is <userData>/assistant/captain-items.ndjson.
func svcDir(svc *Service) string {
	return filepath.Dir(filepath.Dir(svc.path))
}
