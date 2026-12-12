package harness

import (
	"context"
	"net/http"
	"os/exec"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func observeTerminateChild(t *testing.T) (counts func(pid int) int, concurrentHit *atomic.Bool) {
	t.Helper()
	orig := terminateChild
	var mu sync.Mutex
	calls := make(map[int]int)
	active := make(map[int]int)
	var conc atomic.Bool
	terminateChild = func(cmd *exec.Cmd, job *childJob, force bool) error {
		pid := 0
		if cmd != nil && cmd.Process != nil {
			pid = cmd.Process.Pid
		}
		mu.Lock()
		calls[pid]++
		active[pid]++
		if active[pid] > 1 {
			conc.Store(true)
		}
		mu.Unlock()
		defer func() {
			mu.Lock()
			active[pid]--
			mu.Unlock()
		}()
		return orig(cmd, job, force)
	}
	t.Cleanup(func() { terminateChild = orig })
	return func(pid int) int {
		mu.Lock()
		defer mu.Unlock()
		return calls[pid]
	}, &conc
}

func TestStopChildSkipsTerminateWhenAlreadyExited(t *testing.T) {
	counts, _ := observeTerminateChild(t)

	exited := make(chan struct{})
	close(exited)
	dummy := &exec.Cmd{}

	if !stopChild(dummy, nil, exited) {
		t.Fatal("stopChild returned false for already-exited child")
	}
	if !stopChildWithMode(dummy, nil, exited, true) {
		t.Fatal("stopChildWithMode(force) returned false for already-exited child")
	}
	if got := counts(0); got != 0 {
		t.Fatalf("terminateChild called %d times for already-exited child, want 0", got)
	}
}

func TestClaimChildIsAtomic(t *testing.T) {
	s := New(Options{})
	cmd := &exec.Cmd{}
	exited := make(chan struct{})
	s.mu.Lock()
	s.gen = 3
	s.cmd = cmd
	s.exited = exited
	s.mu.Unlock()

	if _, _, _, ok := s.claimChild(2, cmd); ok {
		t.Fatal("claimChild succeeded for stale generation")
	}
	if _, _, _, ok := s.claimChild(3, &exec.Cmd{}); ok {
		t.Fatal("claimChild succeeded for mismatched cmd")
	}
	claimedCmd, _, claimedExited, ok := s.claimChild(3, cmd)
	if !ok || claimedCmd != cmd || claimedExited != exited {
		t.Fatalf("claimChild failed for current owner: ok=%v cmd=%p exited=%v", ok, claimedCmd, claimedExited)
	}
	s.mu.Lock()
	if s.cmd != nil || s.job != nil || s.exited != nil || s.stoppingChildren != 1 {
		s.mu.Unlock()
		t.Fatalf("unexpected supervisor state after claim: cmd=%v job=%v exited=%v stoppingChildren=%d", s.cmd, s.job, s.exited, s.stoppingChildren)
	}
	s.mu.Unlock()

	if _, _, _, ok := s.claimChild(3, cmd); ok {
		t.Fatal("second claimChild succeeded after ownership was already transferred")
	}
}

func TestAuthHandshakeCancelByStopDoesNotDoubleTerminate(t *testing.T) {
	counts, conc := observeTerminateChild(t)

	handshakeEntered := make(chan struct{})
	releaseStale := make(chan struct{})
	staleReturned := make(chan struct{})
	var once sync.Once

	s := supervisorFor(t, "serve", Options{})
	s.client = &http.Client{
		Timeout: 10 * time.Second,
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			once.Do(func() { close(handshakeEntered) })
			<-r.Context().Done()
			<-releaseStale
			defer close(staleReturned)
			return nil, r.Context().Err()
		}),
	}
	t.Cleanup(func() { s.Stop() })

	s.Start()
	select {
	case <-handshakeEntered:
	case <-time.After(10 * time.Second):
		t.Fatal("timed out waiting for auth handshake to start")
	}

	s.mu.Lock()
	if s.cmd == nil || s.cmd.Process == nil {
		s.mu.Unlock()
		t.Fatal("expected running child during auth handshake")
	}
	firstPID := s.cmd.Process.Pid
	s.mu.Unlock()

	s.Stop()
	if got := counts(firstPID); got != 1 {
		t.Fatalf("terminateChild count after Stop = %d, want 1", got)
	}

	close(releaseStale)
	select {
	case <-staleReturned:
	case <-time.After(5 * time.Second):
		t.Fatal("stale auth handshake did not return")
	}
	// Allow the stale run goroutine to execute past claimChild and exit.
	time.Sleep(50 * time.Millisecond)

	if got := counts(firstPID); got != 1 {
		t.Fatalf("stale run goroutine called terminateChild again: count=%d, want 1", got)
	}
	if conc.Load() {
		t.Fatal("detected concurrent terminateChild calls for the same PID")
	}
	if st := s.Status(); st.State != Stopped {
		t.Fatalf("status = %+v, want Stopped", st)
	}
	s.mu.Lock()
	stopping := s.stoppingChildren
	s.mu.Unlock()
	if stopping != 0 {
		t.Fatalf("stoppingChildren = %d, want 0", stopping)
	}
}

func TestAuthHandshakeCancelByCancelRecoveryDoesNotDoubleTerminate(t *testing.T) {
	counts, conc := observeTerminateChild(t)

	handshakeEntered := make(chan struct{})
	releaseStale := make(chan struct{})
	staleReturned := make(chan struct{})
	var once sync.Once

	s := supervisorFor(t, "serve", Options{AutoRestart: true, MaxAttempts: 2, BaseDelay: time.Hour})
	s.client = &http.Client{
		Timeout: 10 * time.Second,
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			once.Do(func() { close(handshakeEntered) })
			<-r.Context().Done()
			<-releaseStale
			defer close(staleReturned)
			return nil, r.Context().Err()
		}),
	}
	t.Cleanup(func() { s.Stop() })

	s.Start()
	select {
	case <-handshakeEntered:
	case <-time.After(10 * time.Second):
		t.Fatal("timed out waiting for auth handshake to start")
	}

	s.mu.Lock()
	if s.cmd == nil || s.cmd.Process == nil {
		s.mu.Unlock()
		t.Fatal("expected running child during auth handshake")
	}
	firstPID := s.cmd.Process.Pid
	s.recoveryActive = true
	s.mu.Unlock()

	cancelSt := s.CancelRecovery()
	if cancelSt.State != Failed || !cancelSt.RecoveryCancelled {
		t.Fatalf("CancelRecovery status = %+v, want Failed+RecoveryCancelled", cancelSt)
	}
	if got := counts(firstPID); got != 1 {
		t.Fatalf("terminateChild count after CancelRecovery = %d, want 1", got)
	}

	close(releaseStale)
	select {
	case <-staleReturned:
	case <-time.After(5 * time.Second):
		t.Fatal("stale auth handshake did not return")
	}
	time.Sleep(50 * time.Millisecond)

	if got := counts(firstPID); got != 1 {
		t.Fatalf("stale run goroutine called terminateChild again: count=%d, want 1", got)
	}
	if conc.Load() {
		t.Fatal("detected concurrent terminateChild calls for the same PID")
	}
	if got := s.Status(); got != cancelSt {
		t.Fatalf("stale run overwrote CancelRecovery status: got %+v, want %+v", got, cancelSt)
	}
	s.mu.Lock()
	stopping := s.stoppingChildren
	s.mu.Unlock()
	if stopping != 0 {
		t.Fatalf("stoppingChildren = %d, want 0", stopping)
	}
}

func TestRestartDuringAuthHandshakeDoesNotKillNewHost(t *testing.T) {
	counts, conc := observeTerminateChild(t)

	handshakeEntered := make(chan struct{})
	releaseStale := make(chan struct{})
	staleReturned := make(chan struct{})
	var attempts atomic.Int32

	s := supervisorFor(t, "serve", Options{})
	s.client = &http.Client{
		Timeout: 10 * time.Second,
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			if attempts.Add(1) == 1 {
				close(handshakeEntered)
				<-r.Context().Done()
				<-releaseStale
				defer close(staleReturned)
				return nil, r.Context().Err()
			}
			return http.DefaultTransport.RoundTrip(r)
		}),
	}
	t.Cleanup(func() { s.Stop() })

	s.Start()
	select {
	case <-handshakeEntered:
	case <-time.After(10 * time.Second):
		t.Fatal("timed out waiting for first auth handshake")
	}

	s.mu.Lock()
	firstPID := s.cmd.Process.Pid
	s.mu.Unlock()

	s.Restart()
	readySt := waitFor(t, s, Ready)

	s.mu.Lock()
	if s.cmd == nil || s.cmd.Process == nil {
		s.mu.Unlock()
		t.Fatal("expected new Host process to be running after Restart")
	}
	secondPID := s.cmd.Process.Pid
	s.mu.Unlock()
	if secondPID == firstPID {
		t.Fatalf("expected distinct PID after Restart, both were %d", firstPID)
	}

	// Unblock stale gen-1 run goroutine while gen-2 is Ready.
	close(releaseStale)
	select {
	case <-staleReturned:
	case <-time.After(5 * time.Second):
		t.Fatal("stale auth handshake did not return")
	}
	time.Sleep(100 * time.Millisecond)

	if got := counts(firstPID); got != 1 {
		t.Fatalf("first Host terminateChild count = %d, want 1", got)
	}
	if got := counts(secondPID); got != 0 {
		t.Fatalf("new Host was terminated by stale run goroutine: count=%d", got)
	}
	if conc.Load() {
		t.Fatal("detected concurrent terminateChild calls for the same PID")
	}
	if st := s.Status(); st.State != Ready || st.Generation != readySt.Generation {
		t.Fatalf("new Host state disrupted: got %+v, want Ready gen %d", st, readySt.Generation)
	}
	resp, err := http.Get(readySt.Endpoint.Origin)
	if err != nil {
		t.Fatalf("new Host stopped responding after stale run exited: %v", err)
	}
	_ = resp.Body.Close()
}

func TestReadyTimeoutRaceWithStopAndCancelRecovery(t *testing.T) {
	counts, conc := observeTerminateChild(t)

	for _, mode := range []string{"stop", "cancel_recovery"} {
		t.Run(mode, func(t *testing.T) {
			for i := 0; i < 8; i++ {
				s := supervisorFor(t, "hold", Options{
					ReadyTimeout: 25 * time.Millisecond,
					AutoRestart:  mode == "cancel_recovery",
					MaxAttempts:  1,
					BaseDelay:    time.Hour,
				})
				s.Start()

				// Wait until the child is spawned or timeout already transitioned to Failed.
				deadline := time.Now().Add(5 * time.Second)
				pid := 0
				for time.Now().Before(deadline) {
					s.mu.Lock()
					if s.cmd != nil && s.cmd.Process != nil {
						pid = s.cmd.Process.Pid
						if mode == "cancel_recovery" {
							s.recoveryActive = true
						}
						s.mu.Unlock()
						break
					}
					st := s.status.State
					s.mu.Unlock()
					if st == Failed {
						break
					}
					time.Sleep(2 * time.Millisecond)
				}

				// Stagger across the 25ms ReadyTimeout window to hit both sides of the race.
				time.Sleep(time.Duration((i%5)*6) * time.Millisecond)
				if mode == "stop" {
					s.Stop()
				} else {
					_ = s.CancelRecovery()
				}

				// Wait for any concurrent ready-timeout stop to settle.
				settleDeadline := time.Now().Add(5 * time.Second)
				for time.Now().Before(settleDeadline) {
					s.mu.Lock()
					stopping := s.stoppingChildren
					cmdNil := s.cmd == nil
					s.mu.Unlock()
					if stopping == 0 && cmdNil {
						break
					}
					time.Sleep(5 * time.Millisecond)
				}
				s.Stop()

				if pid > 0 {
					if got := counts(pid); got > 1 {
						t.Fatalf("iter %d: PID %d terminated %d times, want <= 1", i, pid, got)
					}
				}
				s.mu.Lock()
				stopping := s.stoppingChildren
				s.mu.Unlock()
				if stopping != 0 {
					t.Fatalf("iter %d: stoppingChildren = %d, want 0", i, stopping)
				}
			}
		})
	}
	if conc.Load() {
		t.Fatal("detected concurrent terminateChild calls for the same PID")
	}
}

func TestReadyTimeoutTracksStoppingChildrenAndCleansUp(t *testing.T) {
	s := supervisorFor(t, "hold", Options{
		ReadyTimeout: 30 * time.Millisecond,
	})
	t.Cleanup(func() { s.Stop() })

	s.Start()
	st := waitFor(t, s, Failed)
	if st.Err == nil || st.Err == context.Canceled {
		t.Fatalf("unexpected ready-timeout error: %v", st.Err)
	}
	s.mu.Lock()
	cmdNil := s.cmd == nil
	jobNil := s.job == nil
	exitedNil := s.exited == nil
	stopping := s.stoppingChildren
	s.mu.Unlock()
	if !cmdNil || !jobNil || !exitedNil || stopping != 0 {
		t.Fatalf("resources not cleaned up after ready timeout: cmdNil=%v jobNil=%v exitedNil=%v stopping=%d", cmdNil, jobNil, exitedNil, stopping)
	}
}
