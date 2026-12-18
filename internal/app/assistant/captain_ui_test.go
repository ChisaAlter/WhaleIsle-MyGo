package assistantctl

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"whaleisle/internal/desktop/captain"
)

func captainOwnerTestService(t *testing.T) (*Service, *captain.Service) {
	t.Helper()
	dir := t.TempDir()
	svc := NewService(HostDeps{})
	t.Cleanup(svc.SuspendAll)
	svc.OpenCaptain(dir)
	service := svc.CaptainService()
	if service == nil {
		t.Fatal("captain service not attached")
	}
	return svc, service
}

var captainSeedNonce int

func captainOwnerTestItem(t *testing.T, service *captain.Service, botID string) captain.Item {
	t.Helper()
	captainSeedNonce++
	title := "queued work"
	cmd := captain.Command{Type: captain.CmdCreate, Title: &title, OwnerBotID: botID, RequestID: fmt.Sprintf("seed-%s-%d", botID, captainSeedNonce)}
	res, err := service.Apply(cmd, captain.BotPrincipal(botID))
	if err != nil {
		t.Fatalf("seed item: %v", err)
	}
	if res.Item == nil {
		t.Fatalf("seed result has no item")
	}
	show, err := service.ShowItem(res.Item.UID, "")
	if err != nil {
		t.Fatalf("show seeded item: %v", err)
	}
	return show.Item
}

func captainAwaitWrite(t *testing.T, svc *Service, done <-chan struct{}) {
	t.Helper()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("owner write did not complete")
	}
	deadline := time.Now().Add(2 * time.Second)
	for svc.CaptainWriteState().Busy {
		if time.Now().After(deadline) {
			t.Fatal("write busy flag stuck")
		}
		time.Sleep(2 * time.Millisecond)
	}
}

func TestCaptainOwnerWriteAcceptAndConflict(t *testing.T) {
	svc, service := captainOwnerTestService(t)
	item := captainOwnerTestItem(t, service, "bot-a")

	// Successful owner accept flips the item to done.
	done := make(chan struct{})
	svc.ApplyCaptainOwner(CaptainAcceptCommand(item.UID, item.Revision), func() {
		select {
		case done <- struct{}{}:
		default:
		}
	})
	captainAwaitWrite(t, svc, done)
	if st := svc.CaptainWriteState(); st.Error != "" || st.Conflict {
		t.Fatalf("unexpected write state: %+v", st)
	}
	show, err := service.ShowItem(item.UID, "")
	if err != nil {
		t.Fatal(err)
	}
	if show.Item.Status != captain.StatusDone {
		t.Fatalf("status = %q, want done", show.Item.Status)
	}

	// A stale expected revision surfaces as a conflict, not a hard failure.
	// Seed a second open item: the accepted one is closed, whose immutability
	// check outranks the revision precondition.
	item2 := captainOwnerTestItem(t, service, "bot-a")
	done = make(chan struct{})
	svc.ApplyCaptainOwner(CaptainAcceptCommand(item2.UID, 0), func() {
		select {
		case done <- struct{}{}:
		default:
		}
	})
	captainAwaitWrite(t, svc, done)
	st := svc.CaptainWriteState()
	if !st.Conflict {
		t.Fatalf("expected item_changed conflict, got %+v", st)
	}
	if st.Error == "" {
		t.Fatal("expected classified error text")
	}
}

func TestCaptainOwnerWriteCancelSnoozeReassignComment(t *testing.T) {
	svc, service := captainOwnerTestService(t)
	item := captainOwnerTestItem(t, service, "bot-a")

	run := func(cmd captain.Command) {
		t.Helper()
		done := make(chan struct{})
		svc.ApplyCaptainOwner(cmd, func() {
			select {
			case done <- struct{}{}:
			default:
			}
		})
		captainAwaitWrite(t, svc, done)
		if st := svc.CaptainWriteState(); st.Error != "" {
			t.Fatalf("write %s failed: %s", cmd.Type, st.Error)
		}
	}

	// Comment lands as an owner comment event.
	run(CaptainCommentCommand(item.UID, item.Revision, "looks close"))
	show, _ := service.ShowItem(item.UID, "")
	rev := show.Item.Revision

	// Snooze puts the item into the snoozed set until the deadline.
	until := time.Now().Add(24 * time.Hour).UnixMilli()
	run(CaptainSnoozeCommand(item.UID, rev, until))
	show, _ = service.ShowItem(item.UID, "")
	if show.Item.SnoozedUntil != until {
		t.Fatalf("snoozedUntil = %v", show.Item.SnoozedUntil)
	}
	rev = show.Item.Revision

	// Reassign hands the item to another bot.
	run(CaptainReassignCommand(item.UID, rev, "bot-b"))
	show, _ = service.ShowItem(item.UID, "")
	if show.Item.OwnerBotID != "bot-b" {
		t.Fatalf("owner = %q, want bot-b", show.Item.OwnerBotID)
	}
	rev = show.Item.Revision

	// Cancel requires the reason and closes the item.
	run(CaptainCancelCommand(item.UID, rev, "no longer needed"))
	show, _ = service.ShowItem(item.UID, "")
	if show.Item.Status != captain.StatusCanceled {
		t.Fatalf("status = %q, want canceled", show.Item.Status)
	}
	if !strings.Contains(show.Item.CloseNote, "no longer needed") {
		t.Fatalf("cancel reason missing: %q", show.Item.CloseNote)
	}
}

func TestCaptainOwnerWriteBusyDropsConcurrent(t *testing.T) {
	svc, service := captainOwnerTestService(t)
	item := captainOwnerTestItem(t, service, "bot-a")
	// Occupy the busy flag with a first write and fire a second one while it
	// may still be in flight; the contract is only that the state converges
	// without a stuck busy flag or a corrupted service.
	svc.ApplyCaptainOwner(CaptainCommentCommand(item.UID, item.Revision, "first"), nil)
	svc.ApplyCaptainOwner(CaptainCommentCommand(item.UID, item.Revision, "second"), nil)
	deadline := time.Now().Add(2 * time.Second)
	for svc.CaptainWriteState().Busy {
		if time.Now().After(deadline) {
			t.Fatal("busy flag stuck after concurrent writes")
		}
		time.Sleep(2 * time.Millisecond)
	}
}
