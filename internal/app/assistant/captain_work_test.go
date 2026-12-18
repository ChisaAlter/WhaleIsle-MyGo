package assistantctl

import (
	"strings"
	"testing"

	"whaleisle/internal/desktop/captain"
)

func TestCaptainWorkInterruptsActiveOnOpen(t *testing.T) {
	dir := t.TempDir()
	// Seed a journal with one running and one queued execution.
	seed, err := captain.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	x, err := seed.SubmitWork(captain.Spec{Title: "t", Prompt: "p", Cwd: "/tmp/r"}, "", "", "bot-a")
	if err != nil {
		t.Fatal(err)
	}
	if _, started, _ := seed.ClaimWork(x.DispatchID, "", "", ""); !started {
		t.Fatal("claim failed")
	}
	queued, err := seed.SubmitWork(captain.Spec{Title: "t2", Prompt: "p", Cwd: "/tmp/r"}, "", "", "bot-a")
	if err != nil {
		t.Fatal(err)
	}

	svc := NewService(HostDeps{})
	t.Cleanup(svc.SuspendAll)
	svc.OpenCaptain(dir)
	service := svc.CaptainService()
	if service == nil {
		t.Fatal("captain service not attached")
	}
	running, err := service.GetWork(x.DispatchID)
	if err != nil {
		t.Fatal(err)
	}
	if running.State != captain.WorkInterrupted {
		t.Fatalf("restart must interrupt running rows: %s", running.State)
	}
	if running.Receipt == nil || !strings.Contains(running.Receipt.Error, "not resent") {
		t.Fatalf("interrupted receipt: %+v", running.Receipt)
	}
	still, err := service.GetWork(queued.DispatchID)
	if err != nil {
		t.Fatal(err)
	}
	if still.State != captain.WorkQueued {
		t.Fatalf("queued rows stay queued: %s", still.State)
	}
}

func TestCaptainWorkInterruptedItemGetsComment(t *testing.T) {
	dir := t.TempDir()
	seed, err := captain.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	item, err := seed.Apply(captain.Command{
		Type: captain.CmdCreate, OwnerBotID: "bot-a", Title: strptr("tracked"),
	}, captain.BotPrincipal("bot-a"))
	if err != nil {
		t.Fatal(err)
	}
	x, err := seed.SubmitWork(captain.Spec{Title: "t", Prompt: "p", Cwd: "/tmp/r"}, item.Item.UID, "", "bot-a")
	if err != nil {
		t.Fatal(err)
	}
	if _, started, _ := seed.ClaimWork(x.DispatchID, "", "", ""); !started {
		t.Fatal("claim failed")
	}

	svc := NewService(HostDeps{})
	t.Cleanup(svc.SuspendAll)
	svc.OpenCaptain(dir)
	view, err := svc.CaptainService().ShowItem(item.Item.UID, "")
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, ev := range view.Events {
		if ev.Kind == captain.EventCommented {
			if text, ok := ev.Data["text"].(string); ok && strings.Contains(text, "执行中断") {
				found = true
			}
		}
	}
	if !found {
		t.Fatalf("interruption comment missing: %+v", view.Events)
	}
}

func TestCaptainWorkRunnerBindWithoutClient(t *testing.T) {
	svc := NewService(HostDeps{})
	t.Cleanup(svc.SuspendAll)
	// Binding nil must be a safe no-op, mirroring the proactive lifecycle.
	svc.BindCaptainWorkRunner(t.Context(), nil)
	if svc.CaptainWorkError() != "" {
		t.Fatalf("nil bind must not fault: %q", svc.CaptainWorkError())
	}
}

func strptr(s string) *string { return &s }
