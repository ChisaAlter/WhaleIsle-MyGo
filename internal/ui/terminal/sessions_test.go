package terminal

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	myterm "github.com/egoist/mygo/plugins/terminal"

	"whaleisle/internal/desktop/terminalruntime"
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

func assertSnapshotEquals(t *testing.T, p *Panel, want []*myterm.Terminal) {
	t.Helper()
	snap := p.liveTerms.Load()
	if snap == nil {
		t.Fatalf("expected non-nil liveTerms snapshot, got nil")
	}
	got := *snap
	if len(got) != len(want) {
		t.Fatalf("liveTerms len = %d, want %d", len(got), len(want))
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("liveTerms[%d] = %p, want %p", i, got[i], want[i])
		}
	}
}

func TestPanelLiveTermsSnapshotLifecycleAndFallback(t *testing.T) {
	t.Run("failed Open publishes non-nil empty snapshot", func(t *testing.T) {
		p := Open("", false)
		assertSnapshotEquals(t, p, nil)
		if p.RunningCount() != 0 {
			t.Fatalf("RunningCount() = %d, want 0", p.RunningCount())
		}
	})

	t.Run("lifecycle mutations publish immutable snapshots matching panes", func(t *testing.T) {
		dir := t.TempDir()
		var created []*myterm.Terminal
		stubNativeTerminalOpen(t, func(opts myterm.Options) (*myterm.Terminal, error) {
			term := &myterm.Terminal{}
			created = append(created, term)
			return term, nil
		})

		p := OpenWithShell(dir, false, terminalruntime.ShellOption{})
		if len(created) != 1 {
			t.Fatalf("created %d terminals, want 1", len(created))
		}
		assertSnapshotEquals(t, p, []*myterm.Terminal{created[0]})

		// Capture snapshot before further mutations to verify immutability.
		firstSnap := p.liveTerms.Load()

		// New tab (new group).
		if err := p.createPaneWithShell(false, false, false, terminalruntime.ShellOption{}); err != nil {
			t.Fatalf("createPaneWithShell(new) failed: %v", err)
		}
		assertSnapshotEquals(t, p, []*myterm.Terminal{created[0], created[1]})
		if len(*firstSnap) != 1 || (*firstSnap)[0] != created[0] {
			t.Fatalf("previous snapshot was mutated: len=%d", len(*firstSnap))
		}

		// Split pane in active group.
		if err := p.createPaneWithShell(false, true, false, terminalruntime.ShellOption{}); err != nil {
			t.Fatalf("createPaneWithShell(split) failed: %v", err)
		}
		assertSnapshotEquals(t, p, []*myterm.Terminal{created[0], created[1], created[2]})

		// Restart replaces the active (3rd) pane's terminal handle.
		p.Restart(false)
		assertSnapshotEquals(t, p, []*myterm.Terminal{created[0], created[1], created[3]})

		// Close the 2nd pane.
		secondID := p.panes[1].id
		p.closePane(secondID)
		assertSnapshotEquals(t, p, []*myterm.Terminal{created[0], created[3]})

		// Detach clears panes/Term and publishes an empty non-nil snapshot.
		detached := p.detachTerminals()
		if len(detached) != 2 {
			t.Fatalf("detachTerminals returned %d terminals, want 2", len(detached))
		}
		assertSnapshotEquals(t, p, nil)

		// Restart on an empty panel creates a fresh pane and publishes its handle.
		p.Restart(false)
		assertSnapshotEquals(t, p, []*myterm.Terminal{created[4]})
	})

	t.Run("direct struct literal Panel falls back safely when liveTerms is nil", func(t *testing.T) {
		pTerm := &Panel{Term: &myterm.Terminal{}}
		if pTerm.liveTerms.Load() != nil {
			t.Fatal("expected nil liveTerms on direct struct literal")
		}
		if got := pTerm.RunningCount(); got != 0 {
			t.Fatalf("RunningCount() = %d, want 0", got)
		}

		pPanes := &Panel{
			panes: []*terminalPane{
				{id: 1, term: &myterm.Terminal{}},
				nil,
			},
		}
		if pPanes.liveTerms.Load() != nil {
			t.Fatal("expected nil liveTerms on direct struct literal")
		}
		if got := pPanes.RunningCount(); got != 0 {
			t.Fatalf("RunningCount() = %d, want 0", got)
		}
	})
}

func TestSessionsRunningCountConcurrentWithPanelMutationsRaceFree(t *testing.T) {
	dir := t.TempDir()
	stubNativeTerminalOpen(t, func(opts myterm.Options) (*myterm.Terminal, error) {
		return &myterm.Terminal{}, nil
	})

	var mu sync.Mutex
	var s Sessions

	mu.Lock()
	p := s.Get(dir, false)
	mu.Unlock()
	if p == nil {
		t.Fatal("expected panel from Sessions.Get")
	}

	stop := make(chan struct{})
	var wg sync.WaitGroup
	for range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-stop:
					return
				default:
					mu.Lock()
					_ = s.RunningCount()
					mu.Unlock()
					_ = p.RunningCount()
				}
			}
		}()
	}

	// Simulate UI-thread panel mutations without holding mainState.mu.
	for i := range 150 {
		_ = p.createPaneWithShell(false, false, false, terminalruntime.ShellOption{})
		_ = p.createPaneWithShell(false, true, false, terminalruntime.ShellOption{})
		p.Restart(false)
		if len(p.panes) > 0 {
			p.closePane(p.panes[len(p.panes)-1].id)
		}
		if i%15 == 0 {
			_ = p.detachTerminals()
			p.Restart(false)
		}
	}

	close(stop)
	wg.Wait()
}
