package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"whaleisle/internal/dsh"
	"whaleisle/internal/store/session"
)

func TestStopDSHClosesAccountPlatformOutsideDSHLock(t *testing.T) {
	uiDone := make(chan struct{})
	closed := make(chan struct{})
	s := &mainState{}
	s.dshClient = &dsh.Client{}
	s.dshMux = &dsh.Mux{}
	s.dshMuxReady = true
	s.accountReturn.platform = &accountPlatformLease{
		cancel: func() {
			go func() {
				// Simulate a UI-thread RunOnMain callback acquiring dshMu
				// synchronously during platform lease teardown (e.g. host.Close).
				s.dshMu.Lock()
				_ = s.dshClient
				s.dshMu.Unlock()
				close(uiDone)
			}()
			select {
			case <-uiDone:
			case <-time.After(2 * time.Second):
			}
			close(closed)
		},
	}

	stopDone := make(chan struct{})
	go func() {
		s.stopDSH()
		close(stopDone)
	}()

	select {
	case <-stopDone:
	case <-time.After(3 * time.Second):
		t.Fatal("stopDSH deadlocked with dshMu acquisition inside platform lease teardown")
	}
	select {
	case <-closed:
	default:
		t.Fatal("platform lease teardown did not run")
	}
	select {
	case <-uiDone:
	default:
		t.Fatal("simulated RunOnMain acquiring dshMu did not complete during teardown")
	}

	s.dshMu.Lock()
	s.mu.Lock()
	if s.dshClient != nil || s.dshMux != nil || s.dshMuxReady {
		s.mu.Unlock()
		s.dshMu.Unlock()
		t.Fatalf("expected cleared dsh fields, got client=%v mux=%v ready=%v", s.dshClient, s.dshMux, s.dshMuxReady)
	}
	s.mu.Unlock()
	s.dshMu.Unlock()
}

func TestDSHStateWriteReadConsistencyUnderBothLocks(t *testing.T) {
	s := &mainState{}
	done := make(chan struct{})
	var wg sync.WaitGroup

	// Writer cycling attach -> ready -> stopDSH using strict dshMu -> mu order.
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < 200; i++ {
			client := &dsh.Client{}
			mux := &dsh.Mux{}
			s.dshMu.Lock()
			s.mu.Lock()
			s.dshClient = client
			s.dshMux = nil
			s.dshMuxReady = false
			s.mu.Unlock()
			s.dshMu.Unlock()

			s.dshMu.Lock()
			s.mu.Lock()
			s.dshMux = mux
			s.dshMuxReady = true
			s.mu.Unlock()
			s.dshMu.Unlock()

			s.stopDSH()
		}
		close(done)
	}()

	// Reader under mu only (models project_* controllers).
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			select {
			case <-done:
				return
			default:
				s.mu.Lock()
				c, m, r := s.dshClient, s.dshMux, s.dshMuxReady
				s.mu.Unlock()
				if r && (c == nil || m == nil) {
					t.Errorf("inconsistent ready state under mu: client=%v mux=%v", c, m)
					return
				}
				if m != nil && c == nil {
					t.Errorf("inconsistent mux without client under mu")
					return
				}
			}
		}
	}()

	// Reader under dshMu only (models connectionAttemptState.ownsHost).
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			select {
			case <-done:
				return
			default:
				s.dshMu.Lock()
				c, m := s.dshClient, s.dshMux
				s.dshMu.Unlock()
				if m != nil && c == nil {
					t.Errorf("inconsistent mux without client under dshMu")
					return
				}
			}
		}
	}()

	waitCh := make(chan struct{})
	go func() {
		wg.Wait()
		close(waitCh)
	}()
	select {
	case <-waitCh:
	case <-time.After(5 * time.Second):
		t.Fatal("lock consistency stress test timed out")
	}
}

func TestRemoteSessionFilesConcurrentWithStopDSHAndAttach(t *testing.T) {
	s := &mainState{}
	sessions := session.New()
	setDeliverableFixtureField(t, sessions, "selectedID", "session-concurrent")

	done := make(chan struct{})
	var wg sync.WaitGroup

	// Writer cycling attach (dshMu -> mu + remoteWorkspaceLease) -> stopDSH.
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < 200; i++ {
			client := dsh.NewGenerationClient(dsh.Endpoint{Origin: "http://127.0.0.1:1"})
			s.dshMu.Lock()
			s.mu.Lock()
			s.dshClient = client
			s.remoteWorkspaceLease.Add(1)
			s.mu.Unlock()
			s.dshMu.Unlock()

			s.stopDSH()
		}
		close(done)
	}()

	// Concurrent UI-thread-like readers calling remoteSessionFiles without dshMu.
	for r := 0; r < 2; r++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-done:
					return
				default:
					files := s.remoteSessionFiles(nil, sessions)
					if files == nil {
						t.Errorf("remoteSessionFiles returned nil")
						return
					}
					_ = files.Snapshot()
				}
			}
		}()
	}

	waitCh := make(chan struct{})
	go func() {
		wg.Wait()
		close(waitCh)
	}()
	select {
	case <-waitCh:
	case <-time.After(10 * time.Second):
		t.Fatal("remoteSessionFiles concurrent stress test timed out")
	}

	s.mu.Lock()
	client := s.dshClient
	files := s.remoteFiles
	s.mu.Unlock()
	if client != nil {
		t.Fatalf("expected nil dshClient after final stopDSH, got %v", client)
	}
	if files != nil && files.Snapshot().Value.SessionID != "" {
		t.Fatalf("expected unbound remoteFiles after final stopDSH, got session %q", files.Snapshot().Value.SessionID)
	}
}

func TestRemoteSessionFilesPreemptedBeforeStopDSHRejectsStaleClient(t *testing.T) {
	var oldHits, newHits atomic.Int32
	newServer := func(counter *atomic.Int32) *httptest.Server {
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			counter.Add(1)
			switch r.URL.Path {
			case "/api/dsh-remote/status":
				_ = json.NewEncoder(w).Encode(map[string]any{"sessionBound": true, "sessionMode": "remote"})
			case "/api/dsh-remote/ls":
				_ = json.NewEncoder(w).Encode(map[string]any{"bound": true, "path": "/work", "items": []any{}})
			default:
				http.NotFound(w, r)
			}
		}))
	}
	oldSrv := newServer(&oldHits)
	defer oldSrv.Close()
	newSrv := newServer(&newHits)
	defer newSrv.Close()

	s := &mainState{}
	sessions := session.New()
	setDeliverableFixtureField(t, sessions, "selectedID", "session-1")

	oldClient := dsh.NewGenerationClient(dsh.Endpoint{Origin: oldSrv.URL})
	s.dshMu.Lock()
	s.mu.Lock()
	s.dshClient = oldClient
	s.remoteWorkspaceLease.Add(1)
	s.mu.Unlock()
	s.dshMu.Unlock()

	// Initial render binds oldClient cleanly.
	files := s.remoteSessionFiles(nil, sessions)
	if got := files.Snapshot().Value.SessionID; got != "session-1" {
		t.Fatalf("expected initial binding to session-1, got %q", got)
	}

	// Simulate a render frame reading (remoteFiles, dshClient, lease) under s.mu
	// and getting preempted before calling BindEpoch.
	s.mu.Lock()
	staleFiles, staleClient, staleEpoch := s.remoteFiles, s.dshClient, s.remoteWorkspaceLease.Load()
	s.mu.Unlock()

	// Harness stops while the UI frame is preempted.
	s.stopDSH()

	// Preempted UI frame resumes and attempts to bind the stale client.
	staleFiles.BindEpoch(staleClient, sessions.SelectedSessionID(), staleEpoch, nil)

	if got := staleFiles.Snapshot().Value.SessionID; got != "" {
		t.Fatalf("expected remoteFiles to remain unbound after stale BindEpoch, got session %q", got)
	}
	staleFiles.Browse("")
	if oldHits.Load() != 0 {
		t.Fatalf("expected no requests to closed old client, got %d", oldHits.Load())
	}

	// Reconnecting with a new Host generation must bind and serve requests cleanly.
	newClient := dsh.NewGenerationClient(dsh.Endpoint{Origin: newSrv.URL})
	s.dshMu.Lock()
	s.mu.Lock()
	s.dshClient = newClient
	s.remoteWorkspaceLease.Add(1)
	s.mu.Unlock()
	s.dshMu.Unlock()
	defer s.stopDSH()

	files = s.remoteSessionFiles(nil, sessions)
	if got := files.Snapshot().Value.SessionID; got != "session-1" {
		t.Fatalf("expected rebind to session-1 on new generation, got %q", got)
	}
	files.Browse("")
	deadline := time.Now().Add(time.Second)
	for files.Snapshot().Value.Busy && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if files.Snapshot().Value.Busy {
		t.Fatal("browse request on new client did not settle")
	}
	if newHits.Load() == 0 {
		t.Fatal("expected browse request to hit new client")
	}
	if oldHits.Load() != 0 {
		t.Fatalf("expected zero requests to old client after reconnect, got %d", oldHits.Load())
	}
}
