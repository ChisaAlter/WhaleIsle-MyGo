package main

import (
	"context"
	"errors"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"whaleisle/internal/desktop/previewprocess"
	desktopwebview "whaleisle/internal/desktop/webview"
	"whaleisle/internal/harness"
	"whaleisle/internal/harness/installctrl"
	"whaleisle/internal/recovery"
	"whaleisle/internal/ui/browserpreview"
	"whaleisle/internal/ui/frame"
)

func TestFinalizeQuitClosesOpenUIWorkbenchAndDisposesWorkspaceSessionsOnMain(t *testing.T) {
	t.Setenv("WHALEISLE_USER_DATA", t.TempDir())
	t.Cleanup(func() {
		previewprocess.DefaultOpenUIWorkbench.SetLifecycleContext(nil)
		previewprocess.DefaultOpenUIWorkbench.Reset()
	})

	var s mainState
	previewprocess.DefaultOpenUIWorkbench.SetLifecycleContext(s.lifecycleContext)

	// Spy on runOnMain to verify UI-thread disposal runs without holding s.mu.
	prevRunOnMain := runOnMain
	var mainCalls atomic.Int32
	runOnMain = func(fn func()) {
		if !s.mu.TryLock() {
			t.Error("runOnMain called while holding mainState.mu")
		} else {
			s.mu.Unlock()
		}
		mainCalls.Add(1)
		fn()
	}
	t.Cleanup(func() { runOnMain = prevRunOnMain })

	// Open a compatibility workbench tied to the app lifecycle context.
	previewprocess.DefaultOpenUIWorkbench.Open(previewprocess.OpenUIWorkbenchRequest{
		InstanceID: "openui-live",
		Capture: func() (func(context.Context, string) error, func() bool, error) {
			return nil, func() bool { return true }, nil
		},
	})
	if previewprocess.DefaultOpenUIWorkbench.For("openui-live") == nil {
		t.Fatal("expected live OpenUI workbench block before finalizeQuit")
	}

	// Set up browserController and multiple workspace sessions without firing win.OnClosed.
	b1 := browserpreview.NewController(nil)
	t1 := &browserpreview.Tab{ID: 1, Draft: "https://example.com/one", Host: &desktopwebview.Host{}}
	b1.Tabs = []*browserpreview.Tab{t1}
	s.browserController = b1

	p1 := &frame.WorkspacePanes{
		Root: &frame.WorkspacePane{ID: "p1", Kind: "browser"},
	}
	p2 := &frame.WorkspacePanes{
		Root: &frame.WorkspacePane{ID: "p2", Kind: "browser"},
	}
	s.workspaceSessions.BySession = map[string]*workspaceSessionLayout{
		"session-1": {Panes: p1},
		"session-2": {Panes: p2},
	}
	s.layout.Workspace = p1

	s.finalizeQuit(nil)

	if previewprocess.DefaultOpenUIWorkbench.For("openui-live") != nil {
		t.Fatal("finalizeQuit did not clear DefaultOpenUIWorkbench")
	}
	if mainCalls.Load() != 2 {
		t.Fatalf("expected runOnMain to run browserController.Close and disposeWorkspaceSessions (2 calls), got %d", mainCalls.Load())
	}
	if len(b1.Tabs) != 0 || t1.Host != nil {
		t.Fatalf("finalizeQuit did not close browserController: tabs=%d host=%v", len(b1.Tabs), t1.Host)
	}
	s.mu.Lock()
	finished := s.quitCleanupFinished
	s.mu.Unlock()
	if !finished {
		t.Fatal("finalizeQuit did not mark quitCleanupFinished")
	}

	// Post-quit Open against DefaultOpenUIWorkbench with s.lifecycleContext must not spawn.
	previewprocess.DefaultOpenUIWorkbench.Open(previewprocess.OpenUIWorkbenchRequest{
		InstanceID: "openui-after-quit",
		Capture: func() (func(context.Context, string) error, func() bool, error) {
			return nil, func() bool { return true }, nil
		},
	})
	if b := previewprocess.DefaultOpenUIWorkbench.For("openui-after-quit"); b == nil || b.Status().Open {
		t.Fatalf("expected post-quit OpenUIWorkbench.Open to stay closed, got %+v", b)
	}
}

func TestFinalizeQuitDrainsAndClosesResumeCheckpointBeforeReleasingProfile(t *testing.T) {
	t.Setenv("WHALEISLE_USER_DATA", t.TempDir())
	s, q, tab, _ := checkpointFixture(t)
	q.stage(captureCheckpoint(t, s), nil, time.Now().Add(time.Hour))

	held, release, blockerDone := make(chan struct{}), make(chan struct{}), make(chan error, 1)
	go func() {
		blockerDone <- s.resumeStore.Update(func(state *recovery.State) {
			close(held)
			<-release
		})
	}()
	<-held

	go writeCheckpointNow(q)
	deadline := time.Now().Add(3 * time.Second)
	for {
		q.mu.Lock()
		running := q.running != nil
		q.mu.Unlock()
		if running {
			break
		}
		if time.Now().After(deadline) {
			close(release)
			t.Fatal("checkpoint worker did not enter Store.Update")
		}
		time.Sleep(time.Millisecond)
	}

	s.composerDrafts["owned-session"].Text, tab.Draft = "draft during confirmation", "file during confirmation"
	q.stage(captureCheckpoint(t, s), nil, time.Now().Add(2*time.Hour))

	var releaseCalled atomic.Bool
	var releaseErr atomic.Value
	s.releaseProfile = func() {
		q.mu.Lock()
		drained := q.closed && q.running == nil && q.pending == nil
		q.mu.Unlock()
		if !drained {
			releaseErr.Store("resume checkpoint was not closed and drained before releaseProfile")
		} else if composerText, fileText := savedCheckpointDrafts(t, s.resumeStore.Snapshot()); composerText != "draft during confirmation" || fileText != "file during confirmation" {
			releaseErr.Store("pending resume snapshot was not persisted before releaseProfile")
		}
		releaseCalled.Store(true)
	}

	done := make(chan struct{})
	go func() {
		s.finalizeQuit(nil)
		close(done)
	}()

	select {
	case <-done:
		close(release)
		t.Fatal("finalizeQuit completed before in-flight resume checkpoint write finished")
	case <-time.After(40 * time.Millisecond):
	}
	if releaseCalled.Load() {
		close(release)
		t.Fatal("releaseProfile ran before resume checkpoint finished draining")
	}

	close(release)
	if err := <-blockerDone; err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("finalizeQuit did not complete after resume checkpoint write released")
	}

	if !releaseCalled.Load() {
		t.Fatal("finalizeQuit did not invoke releaseProfile")
	}
	if msg, ok := releaseErr.Load().(string); ok && msg != "" {
		t.Fatal(msg)
	}
	s.mu.Lock()
	finished := s.quitCleanupFinished
	s.mu.Unlock()
	if !finished {
		t.Fatal("finalizeQuit did not mark quitCleanupFinished")
	}
}

func TestFinalizeQuitDoesNotBlockWhenResumeCheckpointFlushFails(t *testing.T) {
	t.Setenv("WHALEISLE_USER_DATA", t.TempDir())
	s, q, _, dir := checkpointFixture(t)

	blocker := filepath.Join(dir, recovery.FileName)
	if err := os.Mkdir(blocker, 0700); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(blocker) })

	q.stage(captureCheckpoint(t, s), nil, time.Now().Add(time.Hour))

	var releaseCalled atomic.Bool
	s.releaseProfile = func() {
		releaseCalled.Store(true)
	}

	s.finalizeQuit(nil)

	if !releaseCalled.Load() {
		t.Fatal("finalizeQuit blocked releaseProfile when resume checkpoint flush failed")
	}
	q.mu.Lock()
	drained := q.closed && q.running == nil && q.pending == nil
	q.mu.Unlock()
	if !drained {
		t.Fatal("resume checkpoint was not left closed and drained after failed flush")
	}
	s.mu.Lock()
	finished := s.quitCleanupFinished
	s.mu.Unlock()
	if !finished {
		t.Fatal("finalizeQuit did not mark quitCleanupFinished after failed resume checkpoint flush")
	}
}

func buildFakeQuitDsh(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	src := filepath.Join(dir, "main.go")
	code := `package main

import (
	"fmt"
	"net"
	"net/http"
	"os"
)

func main() {
	var host, port string
	for i, a := range os.Args {
		switch a {
		case "--host":
			if i+1 < len(os.Args) {
				host = os.Args[i+1]
			}
		case "--port":
			if i+1 < len(os.Args) {
				port = os.Args[i+1]
			}
		}
	}
	l, err := net.Listen("tcp", net.JoinHostPort(host, port))
	if err != nil {
		fmt.Println("listen:", err)
		os.Exit(1)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("token") == "secret" {
			http.SetCookie(w, &http.Cookie{Name: "dsh-auth-x", Value: "v1.ok", HttpOnly: true})
			w.Header().Set("Location", "./")
			w.WriteHeader(http.StatusSeeOther)
			return
		}
		w.WriteHeader(http.StatusUnauthorized)
	})
	fmt.Printf("dsh web: http://%s/?token=secret\n", l.Addr())
	_ = http.Serve(l, mux)
}
`
	if err := os.WriteFile(src, []byte(code), 0o600); err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(dir, "fake-dsh")
	if runtime.GOOS == "windows" {
		bin += ".exe"
	}
	cmd := exec.Command("go", "build", "-o", bin, src)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build fake dsh: %v\n%s", err, out)
	}
	return bin
}

func startSupervisedHostForQuitTest(t *testing.T, s *mainState, onChange func(harness.Status)) (*harness.Supervisor, *installctrl.Server, string, string) {
	t.Helper()
	t.Setenv("WHALEISLE_ISOLATED", "1")
	t.Setenv("WHALEISLE_USER_DATA", t.TempDir())

	bin := buildFakeQuitDsh(t)
	recordPath := filepath.Join(t.TempDir(), "host-process.json")
	installSrv := harness.NewInstallServer(harness.InstallServerOptions{})
	sup := harness.New(harness.Options{
		Install:    installSrv,
		RecordPath: recordPath,
		Launch: harness.LaunchOptions{
			DshBin: bin,
			Host:   "127.0.0.1",
			Port:   47950,
			Home:   t.TempDir(),
		},
		ReadyTimeout: 15 * time.Second,
		OnChange:     onChange,
	})
	t.Cleanup(func() { sup.Stop() })

	s.mu.Lock()
	s.sup = sup
	s.mu.Unlock()

	sup.Start()
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		if st := sup.Status(); st.State == harness.Ready {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if st := sup.Status(); st.State != harness.Ready {
		t.Fatalf("supervisor did not reach Ready: %+v", st)
	}
	installURL := installSrv.URL()
	if installURL == "" {
		t.Fatal("expected installctrl.Server to be listening while Host is Ready")
	}
	if _, err := os.Stat(recordPath); err != nil {
		t.Fatalf("expected HostRecord file %s to exist while Host is Ready: %v", recordPath, err)
	}
	return sup, installSrv, recordPath, installURL
}

func assertHostCleanedUp(t *testing.T, sup *harness.Supervisor, installSrv *installctrl.Server, recordPath, prevInstallURL string) {
	t.Helper()
	if st := sup.Status(); st.State != harness.Stopped {
		t.Fatalf("supervisor state = %v, want Stopped", st.State)
	}
	if got := installSrv.URL(); got != "" {
		t.Fatalf("installctrl.Server URL = %q, want empty after Stop", got)
	}
	client := &http.Client{Timeout: 500 * time.Millisecond}
	if resp, err := client.Get(prevInstallURL); err == nil {
		_ = resp.Body.Close()
		t.Fatalf("installctrl.Server still accepted requests at %s after shutdown", prevInstallURL)
	}
	if _, err := os.Stat(recordPath); !os.IsNotExist(err) {
		t.Fatalf("HostRecord %s still exists after shutdown: %v", recordPath, err)
	}
}

func TestFinalizeQuitThenAppOnQuitHostHookIsIdempotent(t *testing.T) {
	var s mainState
	var lockHeldDuringOnChange atomic.Bool
	sup, installSrv, recordPath, installURL := startSupervisedHostForQuitTest(t, &s, func(st harness.Status) {
		if st.State == harness.Stopped {
			if !s.mu.TryLock() {
				lockHeldDuringOnChange.Store(true)
			} else {
				s.mu.Unlock()
			}
		}
	})

	var onQuitCallbacks []func()
	registerHostShutdownHook(func(fn func()) func() {
		onQuitCallbacks = append(onQuitCallbacks, fn)
		return func() {}
	}, &s)
	if len(onQuitCallbacks) != 1 {
		t.Fatalf("registered onQuit callbacks = %d, want 1", len(onQuitCallbacks))
	}

	s.finalizeQuit(sup)
	assertHostCleanedUp(t, sup, installSrv, recordPath, installURL)

	// Invoking the registered OnQuit hook after finalizeQuit must be fast,
	// idempotent, lock-free, and deadlock-free.
	done := make(chan struct{})
	go func() {
		onQuitCallbacks[0]()
		onQuitCallbacks[0]()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("OnQuit Host shutdown hook blocked or deadlocked after finalizeQuit")
	}
	if lockHeldDuringOnChange.Load() {
		t.Fatal("mainState.mu was held while Supervisor.Stop notified listeners")
	}
	assertHostCleanedUp(t, sup, installSrv, recordPath, installURL)
}

func TestAppOnQuitHostHookStopsHostWhenFinalizeQuitBypassed(t *testing.T) {
	var s mainState
	var prepCancelled, lifecycleCancelled atomic.Bool
	s.launcherStartCancel = func() { prepCancelled.Store(true) }
	s.lifecycleCancel = func() { lifecycleCancelled.Store(true) }

	sup, installSrv, recordPath, installURL := startSupervisedHostForQuitTest(t, &s, nil)

	var onQuit func()
	registerHostShutdownHook(func(fn func()) func() {
		onQuit = fn
		return func() {}
	}, &s)
	if onQuit == nil {
		t.Fatal("registerHostShutdownHook did not register a callback")
	}

	// Bypass finalizeQuit completely (simulating macOS Dock quit / Cmd+Q / logout).
	onQuit()

	assertHostCleanedUp(t, sup, installSrv, recordPath, installURL)
	if !prepCancelled.Load() || !lifecycleCancelled.Load() {
		t.Fatalf("expected preparation and lifecycle cancels to run: prep=%v lifecycle=%v", prepCancelled.Load(), lifecycleCancelled.Load())
	}
	s.mu.Lock()
	quitting := s.quitting
	s.mu.Unlock()
	if !quitting {
		t.Fatal("stopSupervisorOnQuit did not mark mainState.quitting")
	}
}

func TestRunAppWithHostCleanupStopsHostOnErrorAndNormalReturn(t *testing.T) {
	t.Run("error return", func(t *testing.T) {
		var s mainState
		sup, installSrv, recordPath, installURL := startSupervisedHostForQuitTest(t, &s, nil)
		wantErr := errors.New("simulated event loop fatal error")

		gotErr := runAppWithHostCleanup(func() error { return wantErr }, &s)
		if !errors.Is(gotErr, wantErr) {
			t.Fatalf("runAppWithHostCleanup err = %v, want %v", gotErr, wantErr)
		}
		assertHostCleanedUp(t, sup, installSrv, recordPath, installURL)
	})

	t.Run("normal return", func(t *testing.T) {
		var s mainState
		sup, installSrv, recordPath, installURL := startSupervisedHostForQuitTest(t, &s, nil)

		if err := runAppWithHostCleanup(func() error { return nil }, &s); err != nil {
			t.Fatalf("runAppWithHostCleanup err = %v, want nil", err)
		}
		assertHostCleanedUp(t, sup, installSrv, recordPath, installURL)
	})
}

func TestStopSupervisorOnQuitPreventsDelayedLaunchRace(t *testing.T) {
	var s mainState
	var started atomic.Bool
	var wg sync.WaitGroup

	s.stopSupervisorOnQuit()

	wg.Add(1)
	go func() {
		defer wg.Done()
		s.mu.Lock()
		if s.quitting || s.launcherImportBusy {
			s.mu.Unlock()
			return
		}
		started.Store(true)
		s.mu.Unlock()
	}()
	wg.Wait()

	if started.Load() {
		t.Fatal("delayed launch callback proceeded after stopSupervisorOnQuit marked quitting")
	}
}
