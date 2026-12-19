package assistantctl

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"whaleisle/internal/desktop/bots"
)

// routine_scheduler_test.go covers the native routine loop: due-scan ticking,
// watch execution (hash inputs, timeout, unchanged skips) and the lifecycle
// owner contract. The scheduler's clock seam pins 'now' just past each
// routine's nextRunAt to make it due.

func saveSchedRoutine(t *testing.T, backend *bots.Backend, name string, watch *bots.RoutineWatch) bots.Routine {
	t.Helper()
	input := bots.RoutineSaveInput{
		BotID: "bot-a", Name: name, Prompt: "do it",
		Schedule: "every 30m", HasSchedule: true, Timezone: "UTC", Enabled: true,
	}
	if watch != nil {
		input.Watch = watch
		input.HasWatch = true
	}
	routine, err := backend.Service().SaveRoutine(input)
	if err != nil {
		t.Fatal(err)
	}
	return routine
}

// pinDue pins the service clock one millisecond past the routine's current
// nextRunAt — the exact condition the tick scan tests — and returns a plain
// scheduler. The service clock is the single time source for scan/queue/settle.
func pinDue(backend *bots.Backend, routine bots.Routine) *routineScheduler {
	at := time.UnixMilli(routine.NextRunAt + 1)
	backend.Service().SetClockForTest(func() time.Time { return at })
	return &routineScheduler{stop: make(chan struct{}), done: make(chan struct{})}
}

func TestSchedulerTickQueuesDueRoutine(t *testing.T) {
	svc := NewService(HostDeps{})
	t.Cleanup(svc.SuspendAll)
	backend := attachNative(t, svc)
	routine := saveSchedRoutine(t, backend, "due", nil)

	sched := pinDue(backend, routine)
	sched.tick(svc)

	after, _ := backend.Service().RoutineByID(routine.ID)
	if after.LastOutcome != bots.RunQueued {
		t.Fatalf("tick must queue the due routine: %+v", after)
	}
	if after.NextRunAt <= routine.NextRunAt {
		t.Fatalf("nextRunAt must re-arm: %d vs %d", after.NextRunAt, routine.NextRunAt)
	}
	item, _ := backend.Service().Item("bot-a")
	if len(item.Inbox) != 1 || item.Inbox[0].Kind != "routine" {
		t.Fatalf("routine mail: %+v", item.Inbox)
	}
	// Second tick at the same instant: occupied single-flight, no new run.
	sched.tick(svc)
	final, _ := backend.Service().RoutineByID(routine.ID)
	if len(final.RunHistory) != 1 {
		t.Fatalf("single-flight across ticks: %+v", final.RunHistory)
	}
}

func TestSchedulerTickSkipsNotDue(t *testing.T) {
	svc := NewService(HostDeps{})
	t.Cleanup(svc.SuspendAll)
	backend := attachNative(t, svc)
	routine := saveSchedRoutine(t, backend, "future", nil)
	// Real-clock scheduler: nextRunAt is 30 minutes out, nothing is due.
	sched := &routineScheduler{stop: make(chan struct{}), done: make(chan struct{})}
	sched.tick(svc)
	after, _ := backend.Service().RoutineByID(routine.ID)
	if after.LastOutcome != "" {
		t.Fatalf("not-due routine must not run: %+v", after)
	}
}

func TestSchedulerTickWatchUnchangedSkipsMail(t *testing.T) {
	svc := NewService(HostDeps{})
	t.Cleanup(svc.SuspendAll)
	backend := attachNative(t, svc)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("stable content"))
	}))
	t.Cleanup(server.Close)
	routine := saveSchedRoutine(t, backend, "watched", &bots.RoutineWatch{
		Kind: "url", Value: server.URL, TimeoutMs: 5000,
	})

	// First tick: hash unknown → run queued, hash recorded.
	pinDue(backend, routine).tick(svc)
	after, _ := backend.Service().RoutineByID(routine.ID)
	if after.LastOutcome != bots.RunQueued || after.WatchHash == "" {
		t.Fatalf("first watch tick: outcome=%q hash=%q", after.LastOutcome, after.WatchHash)
	}
	// Settle the run to free the single-flight.
	if _, err := backend.Service().ClaimTurn("bot-a", "session-bot-a", 1); err != nil {
		t.Fatal(err)
	}
	if _, err := backend.Service().SettleRuns("session-bot-a", []bots.TurnEndSummary{{
		Turn: 1, ReasonKind: "completed", Time: time.Now().UnixMilli(), Output: "done",
	}}); err != nil {
		t.Fatal(err)
	}
	// Second tick with unchanged content: watch skip, no new mail, no new run.
	settled, _ := backend.Service().RoutineByID(routine.ID)
	itemBefore, _ := backend.Service().Item("bot-a")
	mailBefore := len(itemBefore.Inbox)
	pinDue(backend, settled).tick(svc)
	itemAfter, _ := backend.Service().Item("bot-a")
	if len(itemAfter.Inbox) != mailBefore {
		t.Fatalf("unchanged watch must not queue mail: before %d after %d", mailBefore, len(itemAfter.Inbox))
	}
	final, _ := backend.Service().RoutineByID(routine.ID)
	if len(final.RunHistory) != 1 {
		t.Fatalf("unchanged watch must not start a run: %+v", final.RunHistory)
	}
	if final.LastWatchCheckAt == "" {
		t.Fatal("watch check timestamp must be recorded")
	}
}

func TestRunCommandWatchTimeout(t *testing.T) {
	start := time.Now()
	var cmd string
	if runtime.GOOS == "windows" {
		cmd = "ping -n 10 127.0.0.1 >nul"
	} else {
		cmd = "sleep 10"
	}
	_, err := runCommandWatch(cmd, "", 300*time.Millisecond)
	if err == nil || !strings.Contains(err.Error(), "timed out") {
		t.Fatalf("timeout err = %v", err)
	}
	if time.Since(start) > 3*time.Second {
		t.Fatalf("kill did not happen promptly: %v", time.Since(start))
	}
}

func TestRunCommandWatchOutput(t *testing.T) {
	var cmd string
	if runtime.GOOS == "windows" {
		cmd = "echo watched-output"
	} else {
		cmd = "printf watched-output"
	}
	content, err := runCommandWatch(cmd, "", 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(content, "watched-output") {
		t.Fatalf("output: %q", content)
	}
}

func TestFetchURLWatchHashInputs(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("watched body"))
	}))
	t.Cleanup(server.Close)
	content, err := fetchURLWatch(server.URL, 2*time.Second)
	if err != nil || content != "watched body" {
		t.Fatalf("fetch: %q %v", content, err)
	}
	// Non-2xx is a watch failure, not 'unchanged'.
	bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	t.Cleanup(bad.Close)
	if _, err := fetchURLWatch(bad.URL, 2*time.Second); err == nil {
		t.Fatal("500 must fail the check")
	}
}

func TestSchedulerLifecycleOwner(t *testing.T) {
	svc := NewService(HostDeps{})
	t.Cleanup(svc.SuspendAll)
	svc.startRoutineScheduler()
	svc.mu.Lock()
	running := svc.routineSchedulerRunning
	svc.mu.Unlock()
	if !running {
		t.Fatal("scheduler must be running")
	}
	// Double-start is a no-op (same instance).
	svc.mu.Lock()
	first := svc.routineScheduler
	svc.mu.Unlock()
	svc.startRoutineScheduler()
	svc.mu.Lock()
	same := svc.routineScheduler == first
	svc.mu.Unlock()
	if !same {
		t.Fatal("double start must not replace the loop")
	}
	svc.StopRoutineScheduler()
	svc.mu.Lock()
	stopped := !svc.routineSchedulerRunning
	svc.mu.Unlock()
	if !stopped {
		t.Fatal("stop must clear the running flag")
	}
}

type staticWatchResolver struct {
	ips []netip.Addr
}

func (r staticWatchResolver) LookupNetIP(ctx context.Context, network, host string) ([]netip.Addr, error) {
	return r.ips, nil
}

func TestSchedulerTickBlocksSSRFRedirectToLoopbackService(t *testing.T) {
	svc := NewService(HostDeps{})
	t.Cleanup(svc.SuspendAll)
	backend := attachNative(t, svc)

	var internalHits atomic.Int32
	internalSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		internalHits.Add(1)
		_, _ = w.Write([]byte("CANARY_INTERNAL_WATCH_918"))
	}))
	t.Cleanup(internalSrv.Close)

	redirectSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, internalSrv.URL+"/internal-canary", http.StatusFound)
	}))
	t.Cleanup(redirectSrv.Close)

	routine := saveSchedRoutine(t, backend, "ssrf-redirect-watch", &bots.RoutineWatch{
		Kind: "url", Value: redirectSrv.URL + "/watch", TimeoutMs: 5000,
	})
	pinDue(backend, routine).tick(svc)

	after, ok := backend.Service().RoutineByID(routine.ID)
	if !ok {
		t.Fatal("routine missing after tick")
	}
	if after.LastError == "" {
		t.Fatalf("expected watch redirect error in LastError, got empty (routine=%+v)", after)
	}
	if internalHits.Load() != 0 {
		t.Fatalf("internal loopback service must not be contacted, hits=%d", internalHits.Load())
	}
	item, ok := backend.Service().Item("bot-a")
	if !ok || len(item.Inbox) != 1 {
		t.Fatalf("expected queued mail after failed watch, inbox=%+v", item.Inbox)
	}
	if strings.Contains(item.Inbox[0].WatchContent, "CANARY_INTERNAL_WATCH_918") {
		t.Fatalf("WatchContent leaked internal response: %q", item.Inbox[0].WatchContent)
	}
}

func TestFetchURLWatchSecurityPolicies(t *testing.T) {
	t.Run("rejects unsafe initial URLs", func(t *testing.T) {
		for _, raw := range []string{
			"file:///etc/passwd",
			"https://user:pass@example.com/watch",
			"http://169.254.169.254/latest/meta-data",
			"http://10.0.0.1/admin",
			"http://metadata.google.internal/computeMetadata/v1/",
		} {
			if _, err := fetchURLWatch(raw, 2*time.Second); err == nil {
				t.Errorf("fetchURLWatch must reject %q", raw)
			}
		}
	})

	t.Run("blocks redirects to restricted targets", func(t *testing.T) {
		targets := []string{
			"http://169.254.169.254/latest/meta-data",
			"http://10.0.0.1/secret",
			"http://metadata.google.internal/computeMetadata/v1/",
			"https://user:pass@example.com/secret",
			"file:///etc/passwd",
		}
		for _, target := range targets {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				http.Redirect(w, r, target, http.StatusFound)
			}))
			_, err := fetchURLWatch(srv.URL+"/watch", 2*time.Second)
			srv.Close()
			if err == nil {
				t.Errorf("redirect to %q must be blocked", target)
			}
		}
	})

	t.Run("allows same-origin loopback redirect", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/old" {
				http.Redirect(w, r, "/new", http.StatusFound)
				return
			}
			_, _ = w.Write([]byte("same-origin ok"))
		}))
		t.Cleanup(srv.Close)

		content, err := fetchURLWatch(srv.URL+"/old", 2*time.Second)
		if err != nil || content != "same-origin ok" {
			t.Fatalf("same-origin redirect failed: content=%q err=%v", content, err)
		}
	})

	t.Run("enforces redirect limit", func(t *testing.T) {
		var hops atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			hops.Add(1)
			http.Redirect(w, r, "/loop", http.StatusFound)
		}))
		t.Cleanup(srv.Close)

		if _, err := fetchURLWatch(srv.URL+"/loop", 2*time.Second); err == nil || !strings.Contains(err.Error(), "redirect limit") {
			t.Fatalf("expected redirect limit error, got %v", err)
		}
		if hops.Load() > maxWatchRedirects {
			t.Fatalf("exceeded max redirect hops: %d", hops.Load())
		}
	})

	t.Run("blocks HTTPS downgrade and cross-origin loopback and strips sensitive headers", func(t *testing.T) {
		initialHTTPS, _ := url.Parse("https://example.com/watch")
		downgradeReq, _ := http.NewRequest(http.MethodGet, "http://example.com/watch", nil)
		viaHTTPS := []*http.Request{{URL: initialHTTPS}}
		if err := checkWatchRedirect(initialHTTPS, downgradeReq, viaHTTPS); err == nil {
			t.Fatal("HTTPS to HTTP downgrade must be blocked")
		}

		loopbackReq, _ := http.NewRequest(http.MethodGet, "http://127.0.0.1:8080/internal", nil)
		if err := checkWatchRedirect(initialHTTPS, loopbackReq, viaHTTPS); err == nil {
			t.Fatal("public origin redirect to loopback must be blocked")
		}
		localhostReq, _ := http.NewRequest(http.MethodGet, "https://localhost/internal", nil)
		if err := checkWatchRedirect(initialHTTPS, localhostReq, viaHTTPS); err == nil {
			t.Fatal("public origin redirect to localhost must be blocked")
		}

		crossHostReq, _ := http.NewRequest(http.MethodGet, "https://cdn.example.org/watch", nil)
		crossHostReq.Header.Set("Authorization", "Bearer secret")
		crossHostReq.Header.Set("Proxy-Authorization", "Basic secret")
		crossHostReq.Header.Set("Cookie", "sid=123")
		if err := checkWatchRedirect(initialHTTPS, crossHostReq, viaHTTPS); err != nil {
			t.Fatalf("public HTTPS redirect should be allowed: %v", err)
		}
		if crossHostReq.Header.Get("Authorization") != "" ||
			crossHostReq.Header.Get("Proxy-Authorization") != "" ||
			crossHostReq.Header.Get("Cookie") != "" {
			t.Fatalf("sensitive headers must be stripped on cross-host redirect: %+v", crossHostReq.Header)
		}
	})

	t.Run("blocks DNS resolution to private loopback link-local and mixed dual-stack IPs", func(t *testing.T) {
		cases := []struct {
			name string
			ips  []netip.Addr
		}{
			{
				name: "private IPv4",
				ips:  []netip.Addr{netip.MustParseAddr("10.0.0.5")},
			},
			{
				name: "loopback IPv4",
				ips:  []netip.Addr{netip.MustParseAddr("127.0.0.1")},
			},
			{
				name: "cloud metadata link-local",
				ips:  []netip.Addr{netip.MustParseAddr("169.254.169.254")},
			},
			{
				name: "mixed public and private dual-stack",
				ips: []netip.Addr{
					netip.MustParseAddr("93.184.216.34"),
					netip.MustParseAddr("10.0.0.5"),
				},
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				_, err := fetchURLWatchWithResolver("http://rebind.example.com/watch", 2*time.Second, staticWatchResolver{ips: tc.ips})
				if err == nil || !strings.Contains(err.Error(), "non-public") {
					t.Fatalf("expected non-public dial error for %s, got %v", tc.name, err)
				}
			})
		}
	})
}
