package terminal

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	myterm "github.com/egoist/mygo/plugins/terminal"
)

func TestWorkspaceSessionsKeepSeparateAndCloseExplicitly(t *testing.T) {
	count := 0
	s := Sessions{open: func(root string, dark bool) *Panel { count++; return &Panel{cwd: root} }}
	a := s.Get("/test/a", false)
	b := s.Get("/test/b", false)
	if a == b || s.Get("/test/a", true) != a || count != 2 {
		t.Fatal("workspace switch replaced or shared a session")
	}
	s.CloseWorkspace("/test/a")
	if s.Get("/test/b", false) != b {
		t.Fatal("closing a closed b")
	}
	if s.Get("/test/a", false) == a || count != 3 {
		t.Fatal("closed workspace did not reopen")
	}
	s.Close()
	if len(s.panels) != 0 {
		t.Fatal("close leaked sessions")
	}
}

func TestSessionsCloseWaitClosesMultiplePanesConcurrentlyWithinSharedDeadline(t *testing.T) {
	orig := closeTerminalWait
	t.Cleanup(func() { closeTerminalWait = orig })

	const totalPanes = 6
	const perPaneDelay = 120 * time.Millisecond

	var (
		active        atomic.Int32
		maxConcurrent atomic.Int32
		closedCount   atomic.Int32
		mu            sync.Mutex
		deadlines     []time.Time
	)
	closeTerminalWait = func(ctx context.Context, term *myterm.Terminal) error {
		cur := active.Add(1)
		for {
			prev := maxConcurrent.Load()
			if cur <= prev || maxConcurrent.CompareAndSwap(prev, cur) {
				break
			}
		}
		defer active.Add(-1)
		if d, ok := ctx.Deadline(); ok {
			mu.Lock()
			deadlines = append(deadlines, d)
			mu.Unlock()
		}
		select {
		case <-time.After(perPaneDelay):
		case <-ctx.Done():
			return ctx.Err()
		}
		closedCount.Add(1)
		return nil
	}

	makePanel := func(cwd string, panes int) *Panel {
		p := &Panel{cwd: cwd}
		for i := range panes {
			p.panes = append(p.panes, &terminalPane{
				id:   uint64(i + 1),
				term: &myterm.Terminal{},
			})
		}
		p.Term = p.panes[0].term
		return p
	}

	s := Sessions{
		panels: map[string]*Panel{
			"/ws/a": makePanel("/ws/a", 3),
			"/ws/b": makePanel("/ws/b", 3),
		},
	}

	// Sequential close would take 6 * 120ms = 720ms; shared budget is 500ms.
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	start := time.Now()
	s.CloseWait(ctx)
	elapsed := time.Since(start)

	if closedCount.Load() != totalPanes {
		t.Fatalf("closed %d panes, want %d", closedCount.Load(), totalPanes)
	}
	if maxConcurrent.Load() < 2 {
		t.Fatalf("expected concurrent pane teardown, maxConcurrent=%d", maxConcurrent.Load())
	}
	if elapsed >= 450*time.Millisecond {
		t.Fatalf("CloseWait took %v for %d panes; appears sequential instead of concurrent", elapsed, totalPanes)
	}
	if len(s.panels) != 0 {
		t.Fatalf("Sessions.CloseWait left %d panels attached", len(s.panels))
	}
	if len(deadlines) != totalPanes {
		t.Fatalf("expected %d shared deadlines, got %d", totalPanes, len(deadlines))
	}
	for i := 1; i < len(deadlines); i++ {
		if !deadlines[i].Equal(deadlines[0]) {
			t.Fatalf("pane %d received different deadline %v != %v", i, deadlines[i], deadlines[0])
		}
	}
}

func TestPanelCloseWaitDetachesAndIsIdempotent(t *testing.T) {
	orig := closeTerminalWait
	t.Cleanup(func() { closeTerminalWait = orig })

	var calls atomic.Int32
	closeTerminalWait = func(ctx context.Context, term *myterm.Terminal) error {
		calls.Add(1)
		return nil
	}

	p := &Panel{
		cwd: "/ws/single",
		panes: []*terminalPane{
			{id: 1, term: &myterm.Terminal{}},
			{id: 2, term: &myterm.Terminal{}},
		},
	}
	p.Term = p.panes[0].term

	p.CloseWait(context.Background())
	if calls.Load() != 2 {
		t.Fatalf("CloseWait calls = %d, want 2", calls.Load())
	}
	if len(p.panes) != 0 || p.Term != nil {
		t.Fatalf("Panel.CloseWait did not detach panes/Term")
	}
	// Second CloseWait must be an idempotent no-op.
	p.CloseWait(context.Background())
	if calls.Load() != 2 {
		t.Fatalf("repeated CloseWait calls = %d, want 2", calls.Load())
	}
}

func TestSessionsSealRejectsGetAndRestart(t *testing.T) {
	orig := closeTerminalWait
	t.Cleanup(func() { closeTerminalWait = orig })

	var closed atomic.Int32
	closeTerminalWait = func(ctx context.Context, term *myterm.Terminal) error {
		closed.Add(1)
		return nil
	}

	var opens atomic.Int32
	s := Sessions{
		open: func(root string, dark bool) *Panel {
			opens.Add(1)
			term := &myterm.Terminal{}
			return &Panel{
				cwd:   root,
				Term:  term,
				panes: []*terminalPane{{id: 1, term: term}},
			}
		},
	}

	p := s.Get("/test/ws", false)
	if p == nil || opens.Load() != 1 {
		t.Fatalf("initial Get failed: p=%v opens=%d", p, opens.Load())
	}

	s.Seal()
	if !s.Sealed() {
		t.Fatal("expected Sessions.Sealed() to be true after Seal()")
	}
	if got := s.Get("/test/ws", false); got != nil {
		t.Fatalf("sealed Get(existing) = %v, want nil", got)
	}
	if got := s.Get("/test/new", false); got != nil {
		t.Fatalf("sealed Get(new) = %v, want nil", got)
	}
	if got := s.Restart("/test/ws", false); got != nil {
		t.Fatalf("sealed Restart(existing) = %v, want nil", got)
	}
	if got := s.Restart("/test/new", false); got != nil {
		t.Fatalf("sealed Restart(new) = %v, want nil", got)
	}
	if opens.Load() != 1 {
		t.Fatalf("opens after Seal = %d, want 1", opens.Load())
	}

	detached := s.Detach()
	if detached == nil {
		t.Fatal("expected Detach to return previously attached panels after Seal")
	}
	terms := detached.DetachTerminals()
	if len(terms) != 1 {
		t.Fatalf("DetachTerminals returned %d terminals, want 1", len(terms))
	}
	detached.CloseWait(context.Background())
	if closed.Load() != 1 {
		t.Fatalf("CloseWait closed %d terminals, want 1", closed.Load())
	}
}

func TestSessionsTwoPhaseDetachTerminalsAndCloseWaitRaceFree(t *testing.T) {
	orig := closeTerminalWait
	t.Cleanup(func() { closeTerminalWait = orig })

	var closed atomic.Int32
	closeTerminalWait = func(ctx context.Context, term *myterm.Terminal) error {
		time.Sleep(15 * time.Millisecond)
		closed.Add(1)
		return nil
	}

	p := &Panel{
		cwd: "/ws/race",
		panes: []*terminalPane{
			{id: 1, term: &myterm.Terminal{}},
			{id: 2, term: &myterm.Terminal{}},
		},
	}
	p.Term = p.panes[0].term

	s := Sessions{panels: map[string]*Panel{"/ws/race": p}}
	detached := s.Detach()
	if detached == nil {
		t.Fatal("expected detached sessions")
	}
	// Phase 1 on UI thread: detach panel fields before background CloseWait.
	terms := detached.DetachTerminals()
	if len(terms) != 2 {
		t.Fatalf("DetachTerminals = %d, want 2", len(terms))
	}
	if len(p.panes) != 0 || p.Term != nil {
		t.Fatal("DetachTerminals did not clear panel fields")
	}

	// Phase 2 on background goroutine while UI thread concurrently reads Panel.
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		detached.CloseWait(context.Background())
	}()

	for range 200 {
		_ = p.Workspace()
		_ = p.RunningCount()
		_ = p.CanFind()
		p.FlushResize()
		p.ClearFocus()
	}
	wg.Wait()

	if closed.Load() != 2 {
		t.Fatalf("CloseWait closed %d terminals, want 2", closed.Load())
	}
}
