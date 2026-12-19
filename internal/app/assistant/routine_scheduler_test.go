package assistantctl

import (
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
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
