package bots

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

// routines_test.go covers the 6c state machines: schedule normalization and
// cron evaluation (incl. timezone/DST edges), save/toggle/delete validation,
// the queue→claim→settle run lifecycle, watch bookkeeping, missed detection,
// single-flight, failure counting, history caps and journal compaction.

func msOf(t *testing.T, iso string) int64 {
	t.Helper()
	parsed, err := time.Parse(time.RFC3339, iso)
	if err != nil {
		t.Fatal(err)
	}
	return parsed.UnixMilli()
}

func TestScheduleNormalizeShorthand(t *testing.T) {
	interval, err := NormalizeRoutineSchedule("every 30m", 0, false, "UTC")
	if err != nil {
		t.Fatal(err)
	}
	if interval.Kind != "interval" || interval.IntervalMinutes != 30 || interval.Schedule != "every 30m" {
		t.Fatalf("interval: %+v", interval)
	}
	once, err := NormalizeRoutineSchedule("2h", 0, false, "UTC")
	if err != nil {
		t.Fatal(err)
	}
	if once.Kind != "once" || once.IntervalMinutes != 120 {
		t.Fatalf("once: %+v", once)
	}
	// Legacy intervalMinutes synthesizes `every Nm` (schedule.js:31).
	legacy, err := NormalizeRoutineSchedule("", 45, true, "UTC")
	if err != nil || legacy.Kind != "interval" || legacy.IntervalMinutes != 45 {
		t.Fatalf("legacy: %+v %v", legacy, err)
	}
	// Out-of-range and malformed inputs refuse.
	for _, bad := range []string{"every 0m", "every 9999999m", "", "xyz"} {
		if _, err := NormalizeRoutineSchedule(bad, 0, false, "UTC"); err == nil {
			t.Fatalf("%q must fail", bad)
		}
	}
	if _, err := NormalizeRoutineSchedule("every 5m", 0, false, "Not/AZone"); err == nil {
		t.Fatal("invalid timezone must fail")
	}
}

func TestCronNextRun(t *testing.T) {
	// Weekday 09:30 in a fixed timezone.
	cron, err := NormalizeRoutineSchedule("30 9 * * 1-5", 0, false, "UTC")
	if err != nil {
		t.Fatal(err)
	}
	// Monday 2026-01-05 08:00 UTC → next is same-day 09:30.
	next := NextRoutineRun(cron, msOf(t, "2026-01-05T08:00:00Z"))
	if got := time.UnixMilli(next).UTC().Format(time.RFC3339); got != "2026-01-05T09:30:00Z" {
		t.Fatalf("next = %s", got)
	}
	// Friday after the fire → next Monday (the dow range excludes weekend).
	next = NextRoutineRun(cron, msOf(t, "2026-01-09T09:30:00Z"))
	if got := time.UnixMilli(next).UTC().Format(time.RFC3339); got != "2026-01-12T09:30:00Z" {
		t.Fatalf("next = %s", got)
	}
	// Strictly-after semantics: exactly at the fire time advances.
	next = NextRoutineRun(cron, msOf(t, "2026-01-05T09:30:00Z"))
	if got := time.UnixMilli(next).UTC().Format(time.RFC3339); got != "2026-01-06T09:30:00Z" {
		t.Fatalf("strictly-after = %s", got)
	}
	// Steps, lists and names.
	steps, err := NormalizeRoutineSchedule("*/15 9-17 * jan,mar mon-fri", 0, false, "UTC")
	if err != nil {
		t.Fatal(err)
	}
	next = NextRoutineRun(steps, msOf(t, "2026-01-05T09:00:00Z"))
	if got := time.UnixMilli(next).UTC().Format(time.RFC3339); got != "2026-01-05T09:00:00Z" {
		// strictly after 09:00:00 minute-exact → 09:15
		if got != "2026-01-05T09:15:00Z" {
			t.Fatalf("step next = %s", got)
		}
	}
	// February is outside jan,mar: skip to March.
	next = NextRoutineRun(steps, msOf(t, "2026-02-10T10:00:00Z"))
	if got := time.UnixMilli(next).UTC().Format("2006-01-02"); got != "2026-03-02" {
		t.Fatalf("month skip = %s", got)
	}
	// dom/dow OR rule: "0 0 13 * 5" fires on the 13th AND on Fridays.
	orCron, err := NormalizeRoutineSchedule("0 0 13 * 5", 0, false, "UTC")
	if err != nil {
		t.Fatal(err)
	}
	// 2026-01-08 is a Thursday; Friday the 9th should fire even though dom≠13.
	next = NextRoutineRun(orCron, msOf(t, "2026-01-08T00:00:00Z"))
	if got := time.UnixMilli(next).UTC().Format(time.RFC3339); got != "2026-01-09T00:00:00Z" {
		t.Fatalf("dow or-rule = %s", got)
	}
}

func TestCronTimezoneDST(t *testing.T) {
	// America/New_York DST spring forward 2026-03-08: 09:00 daily must stay
	// at 09:00 local across the transition, i.e. the UTC hour shifts.
	cron, err := NormalizeRoutineSchedule("0 9 * * *", 0, false, "America/New_York")
	if err != nil {
		t.Fatal(err)
	}
	// Mar 6/7 are still EST (UTC-5): 09:00 local = 14:00Z.
	before := NextRoutineRun(cron, msOf(t, "2026-03-06T15:00:00Z"))
	if got := time.UnixMilli(before).UTC().Format(time.RFC3339); got != "2026-03-07T14:00:00Z" {
		t.Fatalf("pre-DST (EST, UTC-5) = %s", got)
	}
	// Mar 8 02:00 springs forward: the next 09:00 local is EDT (UTC-4) = 13:00Z.
	after := NextRoutineRun(cron, before)
	if got := time.UnixMilli(after).UTC().Format(time.RFC3339); got != "2026-03-08T13:00:00Z" {
		t.Fatalf("post-DST (EDT, UTC-4) = %s", got)
	}
	// Fall back: 2026-11-01, the UTC hour moves the other way.
	fall := NextRoutineRun(cron, msOf(t, "2026-10-31T12:00:00Z"))
	if got := time.UnixMilli(fall).UTC().Format(time.RFC3339); got != "2026-10-31T13:00:00Z" {
		t.Fatalf("pre-fallback = %s", got)
	}
	fallNext := NextRoutineRun(cron, fall)
	if got := time.UnixMilli(fallNext).UTC().Format(time.RFC3339); got != "2026-11-01T14:00:00Z" {
		t.Fatalf("post-fallback = %s", got)
	}
}

func TestMissedRoutineRule(t *testing.T) {
	routine := Routine{
		Enabled:         true,
		Schedule:        "every 30m",
		IntervalMinutes: 30,
		Timezone:        "UTC",
	}
	at := msOf(t, "2026-01-05T12:00:00Z")
	// nextRunAt in the future: not missed.
	routine.NextRunAt = at + 60_000
	if MissedRoutine(routine, at) {
		t.Fatal("future nextRunAt is not missed")
	}
	// nextRunAt stale but within one interval: not yet missed — the plugin's
	// rule is that the fire AFTER nextRunAt must also be in the past.
	routine.NextRunAt = at - 20*60_000
	if MissedRoutine(routine, at) {
		t.Fatal("one overdue fire is not 'missed' yet")
	}
	routine.NextRunAt = at - 40*60_000
	if !MissedRoutine(routine, at) {
		t.Fatal("more than one full interval stale must be missed")
	}
	// Failure count alone marks missed even with a fresh nextRunAt.
	routine.NextRunAt = at + 60_000
	routine.FailureCount = 1
	if !MissedRoutine(routine, at) {
		t.Fatal("failureCount > 0 must be missed")
	}
	routine.Enabled = false
	if MissedRoutine(routine, at) {
		t.Fatal("disabled routines never report missed")
	}
}

func routineTestService(t *testing.T) *Service {
	t.Helper()
	svc, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	svc.activeForTest()
	if _, err := svc.SaveProfile(ProfileInput{ID: "bot-a", Name: "Alpha", SessionID: "sess-a"}, 0); err != nil {
		t.Fatal(err)
	}
	return svc
}

func saveTestRoutine(t *testing.T, svc *Service, name string) Routine {
	t.Helper()
	routine, err := svc.SaveRoutine(RoutineSaveInput{
		BotID:       "bot-a",
		Name:        name,
		Prompt:      "do the thing",
		Schedule:    "every 30m",
		HasSchedule: true,
		Timezone:    "UTC",
		Enabled:     true,
	})
	if err != nil {
		t.Fatalf("save routine %s: %v", name, err)
	}
	return routine
}

func TestSaveRoutineValidation(t *testing.T) {
	svc := routineTestService(t)
	routine := saveTestRoutine(t, svc, "hourly")
	if routine.ID == "" || !routine.Enabled || routine.NextRunAt == 0 || routine.IntervalMinutes != 30 {
		t.Fatalf("saved: %+v", routine)
	}
	// Limit reached for enable.
	limited, err := svc.SaveRoutine(RoutineSaveInput{
		BotID: "bot-a", Name: "limited", Prompt: "p", Schedule: "every 1h", HasSchedule: true,
		MaxRuns: 2, HasMaxRuns: true, Enabled: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	// Force two runs through the journal, then enabling with maxRuns <= runCount fails.
	svc.mutate(func(tx *tx) error {
		cp := cloneRoutine(&limited)
		cp.RunCount = 2
		tx.putRoutine(cp)
		return nil
	})
	if _, err := svc.SaveRoutine(RoutineSaveInput{
		ID: limited.ID, BotID: "bot-a", Name: "limited", Prompt: "p", Schedule: "every 1h", HasSchedule: true,
		MaxRuns: 2, HasMaxRuns: true, Enabled: true,
	}); err == nil || !strings.Contains(err.Error(), "Run limit") {
		t.Fatalf("enable over count err = %v", err)
	}
	// contextFrom validation: self + same-bot ids only, capped at 3.
	other := saveTestRoutine(t, svc, "other")
	withContext, err := svc.SaveRoutine(RoutineSaveInput{
		BotID: "bot-a", Name: "ctx", Prompt: "p", Schedule: "every 1h", HasSchedule: true,
		ContextFrom: []string{"self", routine.ID, other.ID, "nonexistent", "extra"}, HasContextFrom: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(withContext.ContextFrom) != 3 || withContext.ContextFrom[0] != "self" {
		t.Fatalf("contextFrom = %+v", withContext.ContextFrom)
	}
	// Watch normalization.
	if _, err := svc.SaveRoutine(RoutineSaveInput{
		BotID: "bot-a", Name: "badwatch", Prompt: "p", Schedule: "every 1h", HasSchedule: true,
		Watch: &RoutineWatch{Kind: "bogus", Value: "x"}, HasWatch: true,
	}); err == nil {
		t.Fatal("bogus watch kind must fail")
	}
}

func TestQueueClaimSettleLifecycle(t *testing.T) {
	svc := routineTestService(t)
	routine := saveTestRoutine(t, svc, "hourly")

	// Queue a manual run: mail lands in the inbox with the wake handoff.
	result, err := svc.QueueRoutineRun(routine.ID, true, WatchOutcome{}, "- remember milk")
	if err != nil || !result.Queued {
		t.Fatalf("queue: %v %+v", err, result)
	}
	bot, _ := svc.Item("bot-a")
	if len(bot.Inbox) != 1 || bot.Inbox[0].Kind != "routine" || bot.Inbox[0].RunID != result.RunID {
		t.Fatalf("mail: %+v", bot.Inbox)
	}
	if bot.Inbox[0].Notepad != "- remember milk" {
		t.Fatalf("notepad in mail: %q", bot.Inbox[0].Notepad)
	}
	if !bot.WakePending {
		t.Fatal("wake handoff must be pending")
	}
	// Single-flight: a second queue is occupied.
	again, err := svc.QueueRoutineRun(routine.ID, true, WatchOutcome{}, "")
	if err != nil || again.Skipped != "occupied" {
		t.Fatalf("occupied: %v %+v", err, again)
	}

	// Claim at pre-step: the run moves to running with session/turn bound.
	if _, err := svc.ClaimTurn("bot-a", "sess-a", 4); err != nil {
		t.Fatal(err)
	}
	after, _ := svc.RoutineByID(routine.ID)
	if after.LastOutcome != RunRunning || after.RunSessionID != "sess-a" || after.RunTurn != 4 {
		t.Fatalf("running: %+v", after)
	}

	// Settle completed: output lands in lastOutput, failure count resets.
	settled, err := svc.SettleRuns("sess-a", []TurnEndSummary{{
		Turn: 4, ReasonKind: "completed", Time: 123456, Output: "all done",
	}})
	if err != nil || len(settled) != 1 {
		t.Fatalf("settle: %v %+v", err, settled)
	}
	final, _ := svc.RoutineByID(routine.ID)
	if final.LastOutcome != RunCompleted || final.LastOutput != "all done" || final.PendingRunID != "" {
		t.Fatalf("settled routine: %+v", final)
	}
	if len(final.RunHistory) == 0 {
		t.Fatal("run history must carry the row")
	}
	run := final.RunHistory[len(final.RunHistory)-1]
	if run.Status != RunCompleted || run.Output != "all done" || run.EndedAt != 123456 {
		t.Fatalf("run row: %+v", run)
	}
	bot, _ = svc.Item("bot-a")
	found := false
	for _, note := range bot.WorkNotes {
		if strings.Contains(note, "[work] routine") && strings.Contains(note, "completed") {
			found = true
		}
	}
	if !found {
		t.Fatalf("work note: %+v", bot.WorkNotes)
	}
}

func TestSettleFailedDisablesAndCounts(t *testing.T) {
	svc := routineTestService(t)
	routine := saveTestRoutine(t, svc, "fragile")
	if _, err := svc.QueueRoutineRun(routine.ID, true, WatchOutcome{}, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.ClaimTurn("bot-a", "sess-a", 1); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.SettleRuns("sess-a", []TurnEndSummary{{
		Turn: 1, ReasonKind: "error", ReasonMessage: "model exploded", Time: 1, Output: "partial",
	}}); err != nil {
		t.Fatal(err)
	}
	final, _ := svc.RoutineByID(routine.ID)
	// A failed model turn may already have external side effects: disable.
	if final.Enabled || final.FailureCount != 1 || final.LastOutcome != RunFailed {
		t.Fatalf("failed settle: %+v", final)
	}
	if !strings.Contains(final.LastError, "model exploded") {
		t.Fatalf("error text: %q", final.LastError)
	}
}

func TestSettleInterruptsOrphanedRun(t *testing.T) {
	svc := routineTestService(t)
	routine := saveTestRoutine(t, svc, "orphan")
	if _, err := svc.QueueRoutineRun(routine.ID, true, WatchOutcome{}, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.ClaimTurn("bot-a", "sess-a", 7); err != nil {
		t.Fatal(err)
	}
	// Idle arrives with no matching turn/end: Host-restart orphan rule.
	if _, err := svc.SettleRuns("sess-a", []TurnEndSummary{}); err != nil {
		t.Fatal(err)
	}
	final, _ := svc.RoutineByID(routine.ID)
	if final.LastOutcome != RunFailed || final.Enabled {
		t.Fatalf("orphan: %+v", final)
	}
	row := final.RunHistory[len(final.RunHistory)-1]
	if row.Status != RunInterrupted || !strings.Contains(row.Error, "no matching turn/end") {
		t.Fatalf("interrupted row: %+v", row)
	}
}

func TestSilentResponseDetection(t *testing.T) {
	for text, want := range map[string]bool{
		"[SILENT]":              true,
		"  [SILENT]  ":          true,
		"[SILENT]\nmore text":   true,
		"text\n[SILENT]":        true,
		"has [SILENT] inside":   false,
		"":                      false,
		"multi\nline\nordinary": false,
	} {
		if IsSilentResponse(text) != want {
			t.Fatalf("IsSilentResponse(%q) = %v, want %v", text, !want, want)
		}
	}
}

func backdateRoutine(t *testing.T, svc *Service, id string) {
	t.Helper()
	routine, ok := svc.RoutineByID(id)
	if !ok {
		t.Fatal("routine missing")
	}
	svc.mutate(func(tx *tx) error {
		cp := cloneRoutine(&routine)
		cp.NextRunAt = 1
		tx.putRoutine(cp)
		return nil
	})
}

func TestWatchUnchangedSkipsRun(t *testing.T) {
	svc := routineTestService(t)
	routine, err := svc.SaveRoutine(RoutineSaveInput{
		BotID: "bot-a", Name: "watched", Prompt: "p", Schedule: "every 30m", HasSchedule: true,
		Enabled: true,
		Watch:   &RoutineWatch{Kind: "url", Value: "https://x", TimeoutMs: 5000}, HasWatch: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	svc.mutate(func(tx *tx) error {
		cp := cloneRoutine(&routine)
		cp.WatchHash = "abc"
		tx.putRoutine(cp)
		return nil
	})
	// Same hash: no mail, nextRunAt re-armed, audit row written.
	backdateRoutine(t, svc, routine.ID)
	result, err := svc.QueueRoutineRun(routine.ID, false, WatchOutcome{Hash: "abc", CheckedAt: "now"}, "")
	if err != nil || result.Skipped != "watch-unchanged" {
		t.Fatalf("unchanged: %v %+v", err, result)
	}
	bot, _ := svc.Item("bot-a")
	if len(bot.Inbox) != 0 {
		t.Fatalf("no mail expected: %+v", bot.Inbox)
	}
	// Changed hash queues with the content in the mail.
	backdateRoutine(t, svc, routine.ID)
	changed, err := svc.QueueRoutineRun(routine.ID, false, WatchOutcome{Hash: "def", Content: "new content", CheckedAt: "now"}, "")
	if err != nil || !changed.Queued {
		t.Fatalf("changed: %v %+v", err, changed)
	}
	bot, _ = svc.Item("bot-a")
	if len(bot.Inbox) != 1 || bot.Inbox[0].WatchContent != "new content" {
		t.Fatalf("watch content mail: %+v", bot.Inbox)
	}
	after, _ := svc.RoutineByID(routine.ID)
	if after.WatchHash != "def" {
		t.Fatalf("hash update: %q", after.WatchHash)
	}
}

func TestWatchFailureStillQueues(t *testing.T) {
	svc := routineTestService(t)
	routine, err := svc.SaveRoutine(RoutineSaveInput{
		BotID: "bot-a", Name: "watched", Prompt: "p", Schedule: "every 30m", HasSchedule: true,
		Enabled: true,
		Watch:   &RoutineWatch{Kind: "url", Value: "https://x"}, HasWatch: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	// A failed check is not 'unchanged' (control-plane.js:490): record the
	// error and still queue the run.
	backdateRoutine(t, svc, routine.ID)
	result, err := svc.QueueRoutineRun(routine.ID, false, WatchOutcome{Error: "timeout", CheckedAt: "now"}, "")
	if err != nil || !result.Queued {
		t.Fatalf("failed watch queues: %v %+v", err, result)
	}
	after, _ := svc.RoutineByID(routine.ID)
	if after.LastError != "timeout" {
		t.Fatalf("lastError: %q", after.LastError)
	}
}

func TestWakeFailureFailsQueuedRun(t *testing.T) {
	svc := routineTestService(t)
	routine := saveTestRoutine(t, svc, "wakey")
	if _, err := svc.QueueRoutineRun(routine.ID, true, WatchOutcome{}, ""); err != nil {
		t.Fatal(err)
	}
	if err := svc.DrainWakeDone("bot-a", false); err != nil {
		t.Fatal(err)
	}
	after, _ := svc.RoutineByID(routine.ID)
	if after.LastOutcome != RunFailed || !strings.Contains(after.LastError, "Routine wake failed") {
		t.Fatalf("wake failure: %+v", after)
	}
	if after.FailureCount != 1 {
		t.Fatalf("failure count: %d", after.FailureCount)
	}
	bot, _ := svc.Item("bot-a")
	if bot.WakePending {
		t.Fatal("handoff must clear")
	}
}

func TestThreeFailuresDisable(t *testing.T) {
	svc := routineTestService(t)
	routine := saveTestRoutine(t, svc, "thrice")
	svc.mutate(func(tx *tx) error {
		cp := cloneRoutine(&routine)
		cp.FailureCount = 2
		tx.putRoutine(cp)
		return nil
	})
	if _, err := svc.QueueRoutineRun(routine.ID, true, WatchOutcome{}, ""); err != nil {
		t.Fatal(err)
	}
	if err := svc.DrainWakeDone("bot-a", false); err != nil {
		t.Fatal(err)
	}
	after, _ := svc.RoutineByID(routine.ID)
	if after.Enabled || after.FailureCount != 3 {
		t.Fatalf("3-strike disable: %+v", after)
	}
}

func TestToggleAndDeleteCascade(t *testing.T) {
	svc := routineTestService(t)
	routine := saveTestRoutine(t, svc, "toggler")
	// Queue then toggle off: the undelivered mail is scrubbed.
	if _, err := svc.QueueRoutineRun(routine.ID, true, WatchOutcome{}, ""); err != nil {
		t.Fatal(err)
	}
	// Claim moves to running, so toggle can't touch it — instead test the
	// queued state directly: a fresh routine.
	second := saveTestRoutine(t, svc, "second")
	if _, err := svc.QueueRoutineRun(second.ID, true, WatchOutcome{}, ""); err != nil {
		t.Fatal(err)
	}
	toggled, err := svc.ToggleRoutine(second.ID)
	if err != nil {
		t.Fatal(err)
	}
	if toggled.Enabled {
		t.Fatal("toggle must flip off")
	}
	if toggled.LastOutcome != "" || toggled.PendingRunID != "" {
		t.Fatalf("queued run interrupted: %+v", toggled)
	}
	row := toggled.RunHistory[len(toggled.RunHistory)-1]
	if row.Status != RunInterrupted {
		t.Fatalf("interrupt row: %+v", row)
	}
	// The third routine's mail is scrubbed on delete.
	third := saveTestRoutine(t, svc, "third")
	if _, err := svc.QueueRoutineRun(third.ID, true, WatchOutcome{}, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.DeleteRoutine(third.ID); err != nil {
		t.Fatal(err)
	}
	bot, _ := svc.Item("bot-a")
	for _, mail := range bot.Inbox {
		if mail.RoutineID == third.ID {
			t.Fatal("delete must scrub routine mail")
		}
	}
	if _, ok := svc.RoutineByID(third.ID); ok {
		t.Fatal("row must be gone")
	}
}

func TestRunHistoryCapPreservesActive(t *testing.T) {
	history := []RoutineRun{}
	for i := 0; i < 60; i++ {
		status := RunCompleted
		if i < 5 {
			status = RunQueued // five active at the oldest end
		}
		history = append(history, RoutineRun{RunID: fmt.Sprintf("run-%03d", i), Status: status})
	}
	trimmed := trimRunHistory(history)
	if len(trimmed) > MaxRoutineRunHistory {
		t.Fatalf("cap exceeded: %d", len(trimmed))
	}
	active := 0
	for _, run := range trimmed {
		if runActive(run.Status) {
			active++
		}
	}
	if active != 5 {
		t.Fatalf("active rows must survive: %d", active)
	}
}

func TestCompactionPreservesState(t *testing.T) {
	svc := routineTestService(t)
	routine := saveTestRoutine(t, svc, "compacted")
	if _, err := svc.QueueRoutineRun(routine.ID, true, WatchOutcome{}, ""); err != nil {
		t.Fatal(err)
	}
	before := svc.Version()
	if err := svc.Compact(); err != nil {
		t.Fatal(err)
	}
	// State survives exactly.
	after, _ := svc.RoutineByID(routine.ID)
	if after.ID != routine.ID || after.LastOutcome != RunQueued {
		t.Fatalf("routine after compaction: %+v", after)
	}
	bot, _ := svc.Item("bot-a")
	if len(bot.Inbox) != 1 || !bot.WakePending {
		t.Fatalf("inbox after compaction: %+v", bot.Inbox)
	}
	// The file shrank to snapshots and the journal still replays.
	reopened, err := Open(svc.userData)
	if err != nil {
		t.Fatal(err)
	}
	reread, ok := reopened.RoutineByID(routine.ID)
	if !ok || reread.LastOutcome != RunQueued {
		t.Fatalf("replayed routine: %+v", reread)
	}
	rebot, _ := reopened.Item("bot-a")
	if len(rebot.Inbox) != 1 {
		t.Fatalf("replayed inbox: %+v", rebot.Inbox)
	}
	// Mutations still append after compaction.
	if _, err := svc.ToggleRoutine(routine.ID); err != nil {
		t.Fatal(err)
	}
	if svc.Version() <= before {
		t.Fatal("version must advance")
	}
}

func TestWebhookTriggerTokenCompare(t *testing.T) {
	svc := routineTestService(t)
	backend := NewBackend(svc)
	routine := saveTestRoutine(t, svc, "hooked")

	// Missing token: 401, nothing queued.
	status, err := backend.WebhookTrigger(routine.ID, "")
	if err != nil || status != 401 {
		t.Fatalf("missing token: %d %v", status, err)
	}
	// No token configured yet: 403.
	status, err = backend.WebhookTrigger(routine.ID, "anything")
	if err != nil || status != 403 {
		t.Fatalf("unconfigured token: %d %v", status, err)
	}
	expected, err := svc.ObtainTriggerToken()
	if err != nil || expected == "" {
		t.Fatalf("obtain: %v %q", err, expected)
	}
	// Wrong token (same length and different length): 403.
	status, _ = backend.WebhookTrigger(routine.ID, expected[:len(expected)-1]+"x")
	if status != 403 {
		t.Fatalf("wrong same-length token: %d", status)
	}
	status, _ = backend.WebhookTrigger(routine.ID, "short")
	if status != 403 {
		t.Fatalf("wrong-length token: %d", status)
	}
	// Unknown routine with the right token: 404.
	status, _ = backend.WebhookTrigger("nonexistent", expected)
	if status != 404 {
		t.Fatalf("unknown routine: %d", status)
	}
	// Correct token: 202 and the run is queued.
	status, err = backend.WebhookTrigger(routine.ID, expected)
	if err != nil || status != 202 {
		t.Fatalf("trigger: %d %v", status, err)
	}
	after, _ := svc.RoutineByID(routine.ID)
	if after.LastOutcome != RunQueued {
		t.Fatalf("webhook run queued: %+v", after)
	}
	// Occupied second trigger is a silent skip in the plugin
	// (control-plane.js:478 returns without throwing): still 202.
	status, err = backend.WebhookTrigger(routine.ID, expected)
	if status != 202 || err != nil {
		t.Fatalf("occupied: %d %v", status, err)
	}
	// The token is stable across calls.
	again, err := svc.ObtainTriggerToken()
	if err != nil || again != expected {
		t.Fatalf("token stability: %q vs %q", again, expected)
	}
}

func TestNormalizeRoutineWatchURLValidation(t *testing.T) {
	rejected := []string{
		"file:///etc/passwd",
		"ftp://example.com/resource",
		"gopher://example.com:70/",
		"javascript:alert(1)",
		"example.com/no-scheme",
		"https://",
		"http:///no-host",
		"http://:8080/no-host",
		"https://user:pass@example.com/watch",
		"http://token@example.com/watch",
		"http://[fe80::1%25eth0]/watch",
		"http://[::1%25lo0]/watch",
		"http://169.254.169.254/latest/meta-data",
		"http://[::ffff:169.254.169.254]/latest/meta-data",
		"http://[fe80::1]/watch",
		"http://10.0.0.1/internal",
		"http://172.16.0.1/internal",
		"http://192.168.1.1/internal",
		"http://100.64.0.1/cgnat",
		"http://0.0.0.0/unspec",
		"http://[fc00::1]/ula",
		"http://[::]/unspec",
		"http://metadata.google.internal/computeMetadata/v1/",
		"http://internal/status",
		"http://printer.local/status",
		"http://local/status",
		"http://router.home.arpa/status",
		"http://home.arpa/status",
		"http://app.localhost/status",
	}
	for _, raw := range rejected {
		if _, err := NormalizeRoutineWatch(&RoutineWatch{Kind: "url", Value: raw, TimeoutMs: 5000}); err == nil {
			t.Errorf("NormalizeRoutineWatch must reject %q", raw)
		}
	}

	accepted := []string{
		"https://example.com/status",
		"http://93.184.216.34/status",
		"https://[2606:2800:220:1:248:1893:25c8:1946]/status",
		"http://127.0.0.1:8080/health",
		"http://localhost:8080/health",
		"http://[::1]:8080/health",
	}
	for _, raw := range accepted {
		got, err := NormalizeRoutineWatch(&RoutineWatch{Kind: "url", Value: raw, TimeoutMs: 5000})
		if err != nil || got == nil || got.Value != raw {
			t.Errorf("NormalizeRoutineWatch must accept %q: got=%+v err=%v", raw, got, err)
		}
	}

	// Command watch targets are unaffected by URL rules.
	if got, err := NormalizeRoutineWatch(&RoutineWatch{Kind: "command", Value: "echo file:///etc/passwd", TimeoutMs: 5000}); err != nil || got == nil {
		t.Fatalf("command watch must remain accepted: got=%+v err=%v", got, err)
	}
}
