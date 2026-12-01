package chat

import (
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"whaleisle/internal/store/session"
	"whaleisle/internal/store/settings"
	"whaleisle/internal/ui/i18n"
)

func setRunningStatusTestLocale(t *testing.T, locale string) {
	t.Helper()
	previous := i18n.Locale()
	i18n.SetLocale(locale)
	t.Cleanup(func() { i18n.SetLocale(previous) })
}

func TestDeriveRunningTurnStatusRequiresSelectedRunningItem(t *testing.T) {
	messages := []session.Message{{ID: "u", Role: "user", Kind: session.MessageKindText, EventTime: 1000}}
	running := deriveRunningTurnStatus(session.ViewState{
		SelectedID: "s",
		Items:      []session.Item{{SessionID: "s", Running: true}},
		Messages:   messages,
	}, "")
	if !running.Show || running.StartMS != 1000 || running.Paused {
		t.Fatalf("running status = %+v", running)
	}
	stopped := deriveRunningTurnStatus(session.ViewState{
		SelectedID: "s",
		Items:      []session.Item{{SessionID: "s", Running: false}},
		Messages:   messages,
	}, "")
	if stopped.Show || stopped.StartMS != 0 {
		t.Fatalf("stopped session still has a tail status: %+v", stopped)
	}
	other := deriveRunningTurnStatus(session.ViewState{
		SelectedID: "s",
		Items:      []session.Item{{SessionID: "other", Running: true}},
		Messages:   messages,
	}, "")
	if other.Show {
		t.Fatalf("another session's running item selected the tail status: %+v", other)
	}
}

func TestDeriveRunningTurnStatusStartComesFromOpenTurn(t *testing.T) {
	snap := session.ViewState{
		SelectedID: "s",
		Items:      []session.Item{{SessionID: "s", Running: true}},
		Messages: []session.Message{
			{ID: "old-user", Role: "user", Kind: session.MessageKindText, EventTime: 1_000},
			{ID: "old-end", Role: "status", Kind: session.MessageKindText, EventType: "turn/end", EventTime: 2_000},
			{ID: "assistant-first", Role: "assistant", Kind: session.MessageKindText, EventTime: 11_000},
			{ID: "current-user", Role: "user", Kind: session.MessageKindText, EventTime: 10_000},
		},
	}
	status := deriveRunningTurnStatus(snap, "")
	if !status.Show || status.StartMS != 10_000 {
		t.Fatalf("open-turn start = %+v, want the later user message at 10000", status)
	}

	snap.Messages[3].EventTime = 0
	status = deriveRunningTurnStatus(snap, "")
	if status.StartMS != 11_000 {
		t.Fatalf("without a user event time start = %v, want first later positive event time 11000", status.StartMS)
	}

	snap.Messages[1] = session.Message{ID: "new-end", Role: "status", Kind: session.MessageKindText, EventType: "turn/end", EventTime: 12_000}
	snap.Messages[2].EventTime = 0
	snap.Messages[3].EventTime = 0
	status = deriveRunningTurnStatus(snap, "")
	if status.StartMS != 0 {
		t.Fatalf("a closed loaded turn invented a start time: %+v", status)
	}
}

func TestRunningTurnClockDurationClampAndPauseExclusion(t *testing.T) {
	setRunningStatusTestLocale(t, i18n.LocaleEN)
	start := time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC)
	status := runningTurnStatus{Show: true, StartMS: float64(start.UnixMilli())}
	clock := runningTurnClock{}
	scope := "host:s"

	beforeStart := start.Add(-2500 * time.Millisecond)
	clock.observe(status, scope, beforeStart)
	if got := runningTurnStatusLabel(status, clock.elapsed(beforeStart)); got != "Deep diving for 1s ···" {
		t.Fatalf("future start produced %q, want the non-negative one-second floor", got)
	}

	pauseAt := start.Add(5 * time.Second)
	paused := status
	paused.Paused = true
	clock.observe(paused, scope, pauseAt)
	if got := runningTurnStatusLabel(status, clock.elapsed(pauseAt)); got != "Deep diving for 5s ···" {
		t.Fatalf("pause boundary label = %q, want 5s", got)
	}
	later := pauseAt.Add(6 * time.Second)
	clock.observe(paused, scope, later)
	if got := runningTurnStatusLabel(status, clock.elapsed(later)); got != "Deep diving for 5s ···" {
		t.Fatalf("paused clock advanced to %q", got)
	}

	clock.observe(status, scope, later)
	if got := runningTurnStatusLabel(status, clock.elapsed(later)); got != "Deep diving for 5s ···" {
		t.Fatalf("reconnect jumped ahead to %q", got)
	}
	resumed := later.Add(1100 * time.Millisecond)
	clock.observe(status, scope, resumed)
	if got := runningTurnStatusLabel(status, clock.elapsed(resumed)); got != "Deep diving for 6s ···" {
		t.Fatalf("resumed clock = %q, want 6s", got)
	}
}

func TestFormatDurationIncludesHours(t *testing.T) {
	setRunningStatusTestLocale(t, i18n.LocaleEN)
	if got := formatDuration(2 * time.Hour); got != "2h" {
		t.Fatalf("whole hours = %q", got)
	}
	if got := formatDuration(time.Hour + 5*time.Minute + 30*time.Second); got != "1h 5m" {
		t.Fatalf("hours with minutes = %q", got)
	}
}

func runningStatusViewFixture(t *testing.T, locale string, running bool, messages []session.Message) (*ui.Tester, *Model, time.Time) {
	t.Helper()
	setRunningStatusTestLocale(t, locale)
	now := time.Date(2030, 4, 5, 6, 7, 8, 0, time.UTC)
	m := &Model{
		Preferences: settings.ChatPreferences{TranscriptView: "verbose"},
		Snapshot: session.ViewState{
			SelectedID:  "s",
			ClientReady: true,
			Items:       []session.Item{{SessionID: "s", Running: running}},
			Messages:    messages,
		},
	}
	tt := ui.NewTester(func(c *ui.Context) { View(c, *m) }, 720, 320)
	tt.SetTime(now)
	return tt, m, now
}

func TestRunningTurnTailHiddenWhenSelectedSessionIsNotRunning(t *testing.T) {
	now := time.Date(2030, 4, 5, 6, 7, 8, 0, time.UTC)
	messages := []session.Message{{ID: "u", Role: "user", Kind: session.MessageKindText, Seq: 1, Body: "hello", EventTime: float64(now.Add(-4 * time.Second).UnixMilli())}}
	tt, _, _ := runningStatusViewFixture(t, i18n.LocaleEN, false, messages)
	if tt.HasText("Deep diving") {
		t.Fatalf("stopped session painted a running tail: %v", tt.Texts())
	}
}

func TestRunningTurnTailWithoutKnownStartOmitsDuration(t *testing.T) {
	messages := []session.Message{{ID: "u", Role: "user", Kind: session.MessageKindText, Seq: 1, Body: "hello"}}
	for _, tc := range []struct {
		locale string
		want   string
		forbid string
	}{
		{i18n.LocaleZH, "深度求索中", "深度求索中，用时"},
		{i18n.LocaleEN, "Deep diving", "Deep diving for"},
	} {
		t.Run(tc.locale, func(t *testing.T) {
			tt, _, _ := runningStatusViewFixture(t, tc.locale, true, messages)
			if _, ok := tt.Find(tc.want); !ok {
				t.Fatalf("tail status %q missing: %v", tc.want, tt.Texts())
			}
			if tt.HasText(tc.forbid) {
				t.Fatalf("unknown start invented a duration: %v", tt.Texts())
			}
		})
	}
}

func TestRunningTurnTailPaintsLiveDurationAtFixedNow(t *testing.T) {
	for _, tc := range []struct {
		locale string
		want   string
	}{
		{i18n.LocaleZH, "深度求索中，用时 4 秒 ···"},
		{i18n.LocaleEN, "Deep diving for 4s ···"},
	} {
		t.Run(tc.locale, func(t *testing.T) {
			now := time.Date(2030, 4, 5, 6, 7, 8, 0, time.UTC)
			messages := []session.Message{{ID: "u", Role: "user", Kind: session.MessageKindText, Seq: 1, Body: "hello", EventTime: float64(now.Add(-4 * time.Second).UnixMilli())}}
			tt, _, _ := runningStatusViewFixture(t, tc.locale, true, messages)
			if _, ok := tt.Find(tc.want); !ok {
				t.Fatalf("tail duration %q missing: %v", tc.want, tt.Texts())
			}
		})
	}
}

func TestRunningTurnTailDurationFreezesWhileDisconnected(t *testing.T) {
	now := time.Date(2030, 4, 5, 6, 7, 8, 0, time.UTC)
	messages := []session.Message{{ID: "u", Role: "user", Kind: session.MessageKindText, Seq: 1, Body: "hello", EventTime: float64(now.Add(-4 * time.Second).UnixMilli())}}
	tt, m, initialNow := runningStatusViewFixture(t, i18n.LocaleEN, true, messages)
	pauseAt := initialNow.Add(time.Second)
	m.ConnectionBanner = "connection offline"
	tt.SetTime(pauseAt)
	if _, ok := tt.Find("Deep diving for 5s ···"); !ok {
		t.Fatalf("pause boundary duration missing: %v", tt.Texts())
	}
	tt.SetTime(pauseAt.Add(6 * time.Second))
	if _, ok := tt.Find("Deep diving for 5s ···"); !ok || tt.HasText("Deep diving for 11s") {
		t.Fatalf("disconnected duration was not frozen: %v", tt.Texts())
	}
}

func TestTranscriptRunningStatusTailRowCountAndKey(t *testing.T) {
	if transcriptRunningStatusRows(runningTurnStatus{}) != 0 || transcriptRunningStatusRows(runningTurnStatus{Show: true}) != 1 {
		t.Fatal("running tail row count is not exactly conditional on Show")
	}
	m := Model{Snapshot: session.ViewState{PlanHistoryBinding: "host", SelectedID: "s"}}
	keys := []transcriptMessageKey{{Scope: "host", Session: "s", ID: "m", Seq: 1}}
	list := &ui.ListState{}
	prepareTranscriptListWithTail(m, keys, list, true)
	row := transcriptHistoryRows(m) + len(keys)
	key, ok := list.Key(row).(transcriptRunningStatusKey)
	if !ok || key.Scope != "host" || key.Session != "s" {
		t.Fatalf("running tail key = %#v (%v)", list.Key(row), ok)
	}
	prepareTranscriptListWithTail(m, keys, list, false)
	if got := list.Key(row); got != row {
		t.Fatalf("hidden tail retained a stable row key: %#v", got)
	}
}

func TestTranscriptRunningProcessGroupKeepsShimmerLabel(t *testing.T) {
	setRunningStatusTestLocale(t, i18n.LocaleEN)
	expanded := map[string]bool{}
	m := Model{ThinkingExpanded: &expanded}
	control := transcriptControl{key: "transcript-group:test:running", label: i18n.T(i18n.KeyChatProcessAnalyzing), running: true}
	tt := ui.NewTester(func(c *ui.Context) {
		transcriptGroupView(c, control, m, ui.RGB(90, 90, 90), ui.RGB(20, 20, 20), 0)
	}, 420, 120)
	if _, ok := tt.Find(control.label); !ok {
		t.Fatalf("running process-group label missing: %v", tt.Texts())
	}
}
