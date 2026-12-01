package session

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestNativeCommandRunnerLoadSelectAndCancel(t *testing.T) {
	owner := NativeCommandOwner{SessionID: "s1", HostGeneration: 2}
	runner := NewNativeCommandRunner(owner, "model")
	changed := make(chan struct{}, 4)
	notify := func() { changed <- struct{}{} }

	runner.StartLoad(func(_ context.Context, got NativeCommandOwner, name string) ([]NativeCommandOption, error) {
		if got != owner || name != "model" {
			t.Errorf("unexpected owner/name: %+v %q", got, name)
		}
		return []NativeCommandOption{{ID: "m1", Label: "Alpha"}}, nil
	}, notify)

	select {
	case <-changed:
	case <-time.After(3 * time.Second):
		t.Fatal("load did not notify")
	}
	rec, ok := runner.TakeReceipt()
	if !ok || !rec.Loaded || rec.Err != nil || len(rec.Rows) != 1 || rec.Rows[0].ID != "m1" {
		t.Fatalf("unexpected load receipt: ok=%v %+v", ok, rec)
	}
	if _, again := runner.TakeReceipt(); again {
		t.Fatal("consumed receipt stayed pending")
	}

	started := make(chan context.Context, 1)
	runner.StartSelectModel(&ModelSelection{Provider: "p", Model: "Alpha"}, func(ctx context.Context, _ NativeCommandOwner, sel ModelSelection) error {
		started <- ctx
		<-ctx.Done()
		return ctx.Err()
	}, notify)

	select {
	case ctx := <-started:
		runner.Close()
		select {
		case <-ctx.Done():
		case <-time.After(3 * time.Second):
			t.Fatal("Close did not cancel in-flight selection")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("selection did not start")
	}

	select {
	case <-changed:
	case <-time.After(3 * time.Second):
		t.Fatal("cancelled selection did not notify")
	}
	rec, ok = runner.TakeReceipt()
	if !ok || !rec.Done || !errors.Is(rec.Err, context.Canceled) {
		t.Fatalf("unexpected cancelled receipt: ok=%v %+v", ok, rec)
	}
}
