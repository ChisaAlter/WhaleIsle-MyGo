package terminal

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/plugins/terminal/internal/vt"
	"github.com/egoist/mygo/ui"
)

// allocateAllViewHandles renders term in a headless tester and drives keyboard,
// mouse-tracking, and pointer-selection interactions so that v.keys, v.mouse,
// and v.gesture are all allocated.
func allocateAllViewHandles(t *testing.T, term *Terminal) (*ui.Tester, *view, *vt.KeyEncoder, *vt.MouseEncoder, *vt.Gesture) {
	t.Helper()
	term.Feed([]byte("hello world selection line\r\n\x1b[?1000h"))
	tt := ui.NewTester(func(c *ui.Context) { View(c, term).Fill().AutoFocus() }, 400, 200)
	tt.Frame()

	// 1. Keyboard input allocates v.keys.
	tt.Type("a")
	// 2. Mouse tracking scroll allocates v.mouse.
	tt.Scroll(40, 20, 0, -40)
	// 3. Disable mouse tracking and drag-select to allocate and bind v.gesture.
	term.Feed([]byte("\x1b[?1000l"))
	tt.Frame()
	tt.Press(16, 12)
	tt.Move(120, 12)
	tt.Release(120, 12)

	term.mu.Lock()
	v := term.v
	var keys *vt.KeyEncoder
	var mouse *vt.MouseEncoder
	var gesture *vt.Gesture
	if v != nil {
		keys, mouse, gesture = v.keys, v.mouse, v.gesture
	}
	term.mu.Unlock()

	if v == nil {
		t.Fatal("expected terminal view to be initialized")
	}
	if keys == nil {
		t.Fatal("expected v.keys to be allocated after keyboard input")
	}
	if mouse == nil {
		t.Fatal("expected v.mouse to be allocated after mouse tracking scroll")
	}
	if gesture == nil {
		t.Fatal("expected v.gesture to be allocated after pointer selection")
	}
	return tt, v, keys, mouse, gesture
}

func assertViewHandlesReleased(t *testing.T, term *Terminal, v *view, keys *vt.KeyEncoder, mouse *vt.MouseEncoder, gesture *vt.Gesture) {
	t.Helper()
	term.mu.Lock()
	defer term.mu.Unlock()

	if term.term != nil {
		t.Fatal("expected term.term to be nil after close")
	}
	if term.rs != nil {
		t.Fatal("expected term.rs to be nil after close")
	}
	if v.keys != nil {
		t.Fatal("expected v.keys to be nil after close without rendering another frame")
	}
	if v.mouse != nil {
		t.Fatal("expected v.mouse to be nil after close without rendering another frame")
	}
	if v.gesture != nil {
		t.Fatal("expected v.gesture to be nil after close without rendering another frame")
	}
	if *keys != (vt.KeyEncoder{}) {
		t.Fatal("expected v.keys native handles to be freed and zeroed")
	}
	if *mouse != (vt.MouseEncoder{}) {
		t.Fatal("expected v.mouse native handles to be freed and zeroed")
	}
	if *gesture != (vt.Gesture{}) {
		t.Fatal("expected v.gesture native handles to be freed and zeroed")
	}
}

func TestCloseReleasesViewNativeHandlesWithoutNextFrame(t *testing.T) {
	loadLib(t)
	term, err := New(Options{Conn: newPipe()})
	if err != nil {
		t.Fatal(err)
	}
	tt, v, keys, mouse, gesture := allocateAllViewHandles(t, term)

	// Close directly without rendering any subsequent frame.
	if err := term.Close(); err != nil {
		t.Fatalf("Close() error = %v", err)
	}
	assertViewHandlesReleased(t, term, v, keys, mouse, gesture)

	// Repeated Close() and post-close View()/input must not panic, double-free,
	// or re-allocate any native handles.
	if err := term.Close(); err != nil {
		t.Fatalf("second Close() error = %v", err)
	}
	tt.Frame()
	tt.Type("b")
	tt.Scroll(40, 20, 0, -40)
	tt.Press(16, 12)
	tt.Move(80, 12)
	tt.Release(80, 12)
	assertViewHandlesReleased(t, term, v, keys, mouse, gesture)
}

func TestCloseWaitReleasesViewNativeHandlesWithoutNextFrame(t *testing.T) {
	loadLib(t)
	term, err := New(Options{Conn: newPipe()})
	if err != nil {
		t.Fatal(err)
	}
	_, v, keys, mouse, gesture := allocateAllViewHandles(t, term)

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := term.CloseWait(ctx); err != nil {
		t.Fatalf("CloseWait() error = %v", err)
	}
	assertViewHandlesReleased(t, term, v, keys, mouse, gesture)

	// Calling CloseWait again must be idempotent.
	if err := term.CloseWait(ctx); err != nil {
		t.Fatalf("second CloseWait() error = %v", err)
	}
}

func TestConcurrentViewAndCloseNoRace(t *testing.T) {
	loadLib(t)
	for range 12 {
		term, err := New(Options{Conn: newPipe()})
		if err != nil {
			t.Fatal(err)
		}
		term.Feed([]byte("concurrent close test\r\n"))
		tt := ui.NewTester(func(c *ui.Context) { View(c, term).Fill().AutoFocus() }, 320, 160)

		var wg sync.WaitGroup
		start := make(chan struct{})
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			_ = term.Close()
		}()

		close(start)
		for range 8 {
			tt.Frame()
			tt.Type("x")
			tt.Press(16, 12)
			tt.Release(16, 12)
		}
		wg.Wait()

		term.mu.Lock()
		v := term.v
		var hasHandles bool
		if v != nil {
			hasHandles = v.keys != nil || v.mouse != nil || v.gesture != nil
		}
		term.mu.Unlock()
		if hasHandles {
			t.Fatal("expected all view native handles to be released after concurrent Close")
		}
	}
}
