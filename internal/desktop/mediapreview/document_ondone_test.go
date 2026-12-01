package mediapreview

import (
	"sync/atomic"
	"testing"
)

func TestDocumentOnDoneFiresOnceOnCloseAndImmediatelyAfterClose(t *testing.T) {
	d := &Document{done: make(chan struct{})}
	var count atomic.Int32
	d.OnDone(func() { count.Add(1) })
	if count.Load() != 0 {
		t.Fatal("OnDone fired before Close")
	}
	d.Close()
	d.Close()
	if got := count.Load(); got != 1 {
		t.Fatalf("OnDone count after double Close = %d, want 1", got)
	}
	var late atomic.Int32
	d.OnDone(func() { late.Add(1) })
	if got := late.Load(); got != 1 {
		t.Fatalf("late OnDone count = %d, want 1", got)
	}
}
