package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"whaleisle/internal/config"
	"whaleisle/internal/dsh"
	"whaleisle/internal/dsh/api"
	"whaleisle/internal/errcopy"
	"whaleisle/internal/recovery"
	"whaleisle/internal/store/session"
	"whaleisle/internal/ui/composer"
	"whaleisle/internal/ui/files"
	"whaleisle/internal/ui/frame"
	"whaleisle/internal/ui/i18n"
)

type checkpointTestClock struct {
	mu     sync.Mutex
	time   time.Time
	timers []*checkpointTestTimer
}

type checkpointTestTimer struct {
	clock          *checkpointTestClock
	at             time.Time
	fn             func()
	stopped, fired bool
}

func (c *checkpointTestClock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.time
}

func (c *checkpointTestClock) after(delay time.Duration, fn func()) resumeCheckpointTimer {
	c.mu.Lock()
	defer c.mu.Unlock()
	timer := &checkpointTestTimer{clock: c, at: c.time.Add(delay), fn: fn}
	c.timers = append(c.timers, timer)
	return timer
}

func (t *checkpointTestTimer) Stop() bool {
	t.clock.mu.Lock()
	defer t.clock.mu.Unlock()
	active := !t.stopped && !t.fired
	t.stopped = true
	return active
}

func (c *checkpointTestClock) advance(delay time.Duration) {
	c.mu.Lock()
	until := c.time.Add(delay)
	for {
		var next *checkpointTestTimer
		for _, timer := range c.timers {
			if !timer.stopped && !timer.fired && !timer.at.After(until) && (next == nil || timer.at.Before(next.at)) {
				next = timer
			}
		}
		if next == nil {
			c.time = until
			c.mu.Unlock()
			return
		}
		c.time, next.fired = next.at, true
		c.mu.Unlock()
		next.fn()
		c.mu.Lock()
	}
}

func checkpointFixture(t *testing.T) (*mainState, *resumeCheckpoint, *files.FileTab, string) {
	t.Helper()
	dir := t.TempDir()
	store, err := recovery.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	tab := &files.FileTab{Path: "owned.txt", Preview: "disk baseline", Draft: "first editor draft", Editing: true}
	s := &mainState{resumeStore: store, layout: frame.DefaultLayout(), terminalSavedBottom: 280,
		composerDrafts: map[string]*composer.DraftState{"owned-session": composer.NewDraftState("first composer draft")},
		fileTabs:       files.Tabs{Workspaces: map[string]*files.WorkspaceTabs{"owned-workspace": {Open: []*files.FileTab{tab}, Active: tab.Path}}}}
	clock := &checkpointTestClock{time: time.Unix(0, 0)}
	q := &resumeCheckpoint{owner: store, now: clock.now, after: clock.after}
	s.resumeCheckpoint = q
	t.Cleanup(q.close)
	return s, q, tab, dir
}

func captureCheckpoint(t *testing.T, s *mainState) recovery.State {
	t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()
	next, err := s.captureResumeOwnedLocked()
	if err != nil {
		t.Fatal(err)
	}
	return next
}

// Exercise the production disk worker deterministically after suppressing only
// its delay. Real Store.Update, atomic file bytes and CAS checks remain active.
func writeCheckpointNow(q *resumeCheckpoint) {
	q.mu.Lock()
	q.stopWriteLocked()
	epoch := q.writeEpoch
	q.mu.Unlock()
	q.write(epoch)
}

func savedCheckpointDrafts(t *testing.T, state recovery.State) (string, string) {
	t.Helper()
	draft, err := composer.RestoreDraftChecked(state.Drafts["owned-session"])
	if err != nil {
		t.Fatal(err)
	}
	var tabs files.Tabs
	if err := json.Unmarshal(state.Files, &tabs); err != nil {
		t.Fatal(err)
	}
	workspace := tabs.Workspaces["owned-workspace"]
	if workspace == nil || len(workspace.Open) != 1 || workspace.Open[0].Preview != "disk baseline" {
		t.Fatal("checkpoint lost the editor baseline or workspace owner")
	}
	return draft.Text, workspace.Open[0].Draft
}

func TestResumeCheckpointDetachedLatestCaptureAndQuestionOwnership(t *testing.T) {
	s, q, tab, dir := checkpointFixture(t)
	next := captureCheckpoint(t, s)
	// The injected clock leaves all delayed callbacks dormant; explicitly drive
	// the real writer after changing the native owner's mutable state.
	now := time.Now().Add(time.Hour)
	q.stage(next, nil, now)
	s.composerDrafts["owned-session"].Text, tab.Draft = "second composer draft", "second editor draft"
	question := json.RawMessage(`{"owner":"isolated-profile","draft":"newer answer"}`)
	if err := s.resumeStore.Update(func(state *recovery.State) { state.QuestionDrafts = question }); err != nil {
		t.Fatal(err)
	}
	writeCheckpointNow(q)
	first := s.resumeStore.Snapshot()
	if composerText, fileText := savedCheckpointDrafts(t, first); composerText != "first composer draft" || fileText != "first editor draft" {
		t.Fatal("disk worker read mutable UI state instead of its detached capture")
	}
	if !bytes.Equal(first.QuestionDrafts, question) {
		t.Fatal("a combined checkpoint replaced the independent question writer")
	}
	q.stage(captureCheckpoint(t, s), nil, now.Add(time.Second))
	s.composerDrafts["owned-session"].Text, tab.Draft = "latest composer draft", "latest editor draft"
	latest := captureCheckpoint(t, s)
	q.stage(latest, nil, now.Add(2*time.Second))
	writeCheckpointNow(q)
	if composerText, fileText := savedCheckpointDrafts(t, s.resumeStore.Snapshot()); composerText != "latest composer draft" || fileText != "latest editor draft" {
		t.Fatal("a coalesced checkpoint wrote an older queued revision")
	}
	before, err := os.ReadFile(filepath.Join(dir, recovery.FileName))
	if err != nil {
		t.Fatal(err)
	}
	q.stage(latest, nil, now.Add(3*time.Second))
	q.mu.Lock()
	unchanged := q.pending == nil
	q.mu.Unlock()
	if !unchanged {
		t.Fatal("an unchanged repaint queued another disk transaction")
	}
	writeCheckpointNow(q)
	after, _ := os.ReadFile(filepath.Join(dir, recovery.FileName))
	if !bytes.Equal(before, after) {
		t.Fatal("an unchanged checkpoint rewrote saved data")
	}
}

func TestResumeCheckpointConflictRetainsLatestAndExplicitRetryUsesFreshUI(t *testing.T) {
	s, q, tab, dir := checkpointFixture(t)
	q.stage(captureCheckpoint(t, s), nil, time.Now().Add(time.Hour))
	writeCheckpointNow(q)
	filename := filepath.Join(dir, recovery.FileName)
	baseline, _ := os.ReadFile(filename)
	other, err := recovery.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := other.Update(func(state *recovery.State) { state.SelectedSession = "other-instance" }); err != nil {
		t.Fatal(err)
	}
	external, _ := os.ReadFile(filename)
	s.composerDrafts["owned-session"].Text, tab.Draft = "blocked draft", "blocked editor"
	q.stage(captureCheckpoint(t, s), nil, time.Now().Add(time.Hour))
	writeCheckpointNow(q)
	q.mu.Lock()
	conflict, pending := q.err, q.pending
	q.mu.Unlock()
	if !errors.Is(conflict, recovery.ErrConflict) || pending == nil {
		t.Fatalf("conflict lost pending recovery: error=%v pending=%v", conflict, pending)
	}
	if after, _ := os.ReadFile(filename); !bytes.Equal(after, external) {
		t.Fatal("checkpoint overwrote another instance's newer file")
	}
	s.composerDrafts["owned-session"].Text, tab.Draft = "retry current draft", "retry current editor"
	q.stage(captureCheckpoint(t, s), nil, time.Now().Add(time.Hour))
	q.mu.Lock()
	blocked := q.writeTimer == nil
	q.mu.Unlock()
	if !blocked {
		t.Fatal("UI changes automatically retried a failed CAS transaction")
	}
	// Simulate the explicit owner resolving the conflict by restoring its own
	// reviewed baseline in this private fixture. The CAS guard stays enabled.
	if err := os.WriteFile(filename, baseline, 0600); err != nil {
		t.Fatal(err)
	}
	q.mu.Lock()
	q.captureAt = time.Now()
	q.mu.Unlock()
	q.retry()
	if !q.due(time.Now(), nil) {
		t.Fatal("Retry did not request a fresh UI-owned capture")
	}
	q.stage(captureCheckpoint(t, s), nil, time.Now().Add(time.Hour))
	writeCheckpointNow(q)
	if composerText, fileText := savedCheckpointDrafts(t, s.resumeStore.Snapshot()); composerText != "retry current draft" || fileText != "retry current editor" {
		t.Fatal("Retry wrote the failed older snapshot instead of current UI state")
	}
}

func TestResumeCheckpointSamePayloadAfterCaptureFailureIsNotLost(t *testing.T) {
	s, q, _, dir := checkpointFixture(t)
	a := captureCheckpoint(t, s)
	q.stage(a, nil, time.Now().Add(time.Hour))
	// Both serialization and size errors take the capture-error path. Use real
	// invalid JSON here instead of allocating a 32-MiB editor on every test run.
	bad := a
	bad.Layout.WorkspacePanes = json.RawMessage(`{invalid pane snapshot`)
	q.stage(bad, nil, time.Now().Add(time.Hour))
	if _, err := os.Stat(filepath.Join(dir, recovery.FileName)); !os.IsNotExist(err) {
		t.Fatal("the unsaved A snapshot unexpectedly reached disk before retry")
	}
	q.retry()
	q.stage(a, nil, time.Now().Add(time.Hour))
	writeCheckpointNow(q)
	if composerText, fileText := savedCheckpointDrafts(t, s.resumeStore.Snapshot()); composerText != "first composer draft" || fileText != "first editor draft" {
		t.Fatal("A -> capture failure -> A was mistaken for a persisted unchanged snapshot")
	}
}

func TestResumeCheckpointCanceledTimerCannotPublishNewerCaptureEarly(t *testing.T) {
	s, q, tab, dir := checkpointFixture(t)
	now := time.Now().Add(time.Hour)
	q.stage(captureCheckpoint(t, s), nil, now)
	q.mu.Lock()
	oldTimerEpoch := q.writeEpoch
	q.mu.Unlock()
	s.composerDrafts["owned-session"].Text, tab.Draft = "new capture", "new editor"
	q.stage(captureCheckpoint(t, s), nil, now.Add(time.Second))
	q.write(oldTimerEpoch) // A callback already dispatched when Stop ran.
	if _, err := os.Stat(filepath.Join(dir, recovery.FileName)); !os.IsNotExist(err) {
		t.Fatal("a canceled older timer bypassed the current capture's quiet period")
	}
	writeCheckpointNow(q)
	if composerText, fileText := savedCheckpointDrafts(t, s.resumeStore.Snapshot()); composerText != "new capture" || fileText != "new editor" {
		t.Fatal("canceling an obsolete timer discarded the newest immutable capture")
	}
}

func TestResumeQuitBarrierPreventsOlderWriteAfterFinalSnapshot(t *testing.T) {
	s, q, tab, _ := checkpointFixture(t)
	q.stage(captureCheckpoint(t, s), nil, time.Now().Add(time.Hour))
	held, release, questionDone := make(chan struct{}), make(chan struct{}), make(chan error, 1)
	go func() {
		questionDone <- s.resumeStore.Update(func(state *recovery.State) {
			close(held)
			<-release
			state.QuestionDrafts = json.RawMessage(`{"draft":"question persisted before final save"}`)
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
			t.Fatal("checkpoint worker did not enter the real Store transaction")
		}
		time.Sleep(time.Millisecond)
	}
	s.composerDrafts["owned-session"].Text, tab.Draft = "final composer draft", "final editor draft"
	finished := make(chan error, 1)
	go func() { finished <- s.saveResume() }()
	select {
	case err := <-finished:
		close(release)
		t.Fatalf("quit did not wait for the active earlier writer: %v", err)
	case <-time.After(40 * time.Millisecond):
	}
	close(release)
	if err := <-questionDone; err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-finished:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("quit barrier deadlocked with the independent question writer")
	}
	saved := s.resumeStore.Snapshot()
	if composerText, fileText := savedCheckpointDrafts(t, saved); composerText != "final composer draft" || fileText != "final editor draft" || !bytes.Contains(saved.QuestionDrafts, []byte("question persisted")) {
		t.Fatal("the old queued checkpoint overwrote the final UI/question snapshot")
	}
	q.mu.Lock()
	quiet := q.pending == nil && q.running == nil && q.writeTimer == nil && q.paused == 0
	q.mu.Unlock()
	if !quiet {
		t.Fatal("final save left an older checkpoint able to write afterwards")
	}
}

func TestResumeDrawerRestoresPresentationWithoutOpeningTerminal(t *testing.T) {
	dir := t.TempDir()
	store, err := recovery.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Update(func(state *recovery.State) { state.Layout = recovery.Layout{Bottom: 310, TerminalOpen: true} }); err != nil {
		t.Fatal(err)
	}
	s := &mainState{layout: frame.DefaultLayout(), terminalSavedBottom: 280}
	s.layout.Bottom = 0
	s.openResume(dir)
	if s.resumeError != "" || !s.terminalVisible || s.layout.Bottom != 310 || !s.terminalResumePending {
		t.Fatalf("drawer presentation not restored: visible=%v height=%v pending=%v err=%s", s.terminalVisible, s.layout.Bottom, s.terminalResumePending, s.resumeError)
	}
	// Even if the gate regresses, this guaranteed-missing owned path cannot
	// start a PTY; the assertion still detects an attempted terminal creation.
	s.ensureTerminal(filepath.Join(t.TempDir(), "not-created"), false)
	if s.terminalPanel != nil || s.terminalSessions.RunningCount() != 0 {
		t.Fatal("restoring drawer geometry attempted to open a shell")
	}
	if next := captureCheckpoint(t, s); !next.Layout.TerminalOpen || next.Layout.Bottom != 310 {
		t.Fatal("restored open drawer lost its persistence fields before explicit Start")
	}
}

func TestResumeCheckpointQuietAndContinuousEditsHaveBoundedWriteLatency(t *testing.T) {
	for _, mode := range []string{"quiet", "continuous"} {
		t.Run(mode, func(t *testing.T) {
			s, q, tab, dir := checkpointFixture(t)
			clock := &checkpointTestClock{time: time.Unix(0, 0)}
			q.now, q.after = clock.now, clock.after
			filename := filepath.Join(dir, recovery.FileName)
			capture := func(index int) {
				s.composerDrafts["owned-session"].Text = fmt.Sprintf("edit-%02d", index)
				tab.Draft = fmt.Sprintf("editor-%02d", index)
				q.stage(captureCheckpoint(t, s), nil, clock.now())
			}
			if mode == "quiet" {
				capture(0)
				clock.advance(599 * time.Millisecond)
				if _, err := os.Stat(filename); !os.IsNotExist(err) {
					t.Fatal("quiet capture wrote before the 600ms delay")
				}
				clock.advance(time.Millisecond)
				if composerText, _ := savedCheckpointDrafts(t, s.resumeStore.Snapshot()); composerText != "edit-00" {
					t.Fatal("quiet capture did not persist after the trailing delay")
				}
				return
			}
			// A new edit arrives every 100ms, so no 600ms quiet period exists.
			for i := 0; i < 49; i++ {
				capture(i)
				clock.advance(100 * time.Millisecond)
			}
			if _, err := os.Stat(filename); !os.IsNotExist(err) {
				t.Fatal("continuous capture wrote before its five-second deadline")
			}
			capture(49)
			clock.advance(100 * time.Millisecond)
			if composerText, fileText := savedCheckpointDrafts(t, s.resumeStore.Snapshot()); composerText != "edit-49" || fileText != "editor-49" {
				t.Fatal("continuous edits postponed recovery indefinitely or wrote an obsolete capture")
			}
			for i := 50; i < 99; i++ {
				capture(i)
				clock.advance(100 * time.Millisecond)
			}
			if composerText, _ := savedCheckpointDrafts(t, s.resumeStore.Snapshot()); composerText != "edit-49" {
				t.Fatal("a new pending batch inherited the previous batch's max-wait clock")
			}
			capture(99)
			clock.advance(100 * time.Millisecond)
			if composerText, fileText := savedCheckpointDrafts(t, s.resumeStore.Snapshot()); composerText != "edit-99" || fileText != "editor-99" {
				t.Fatal("the next continuous batch missed its independent five-second deadline")
			}
		})
	}
}

func TestResumeVisibilityCapturePersistsThrottledLastEditWithoutAnotherPaint(t *testing.T) {
	s, q, tab, _ := checkpointFixture(t)
	clock := &checkpointTestClock{time: time.Unix(0, 0)}
	q.now, q.after = clock.now, clock.after
	repaintRequests := 0
	if !q.due(clock.now(), func() { repaintRequests++ }) {
		t.Fatal("initial UI capture was unexpectedly throttled")
	}
	q.stage(captureCheckpoint(t, s), nil, clock.now())
	clock.advance(10 * time.Millisecond)
	s.composerDrafts["owned-session"].Text, tab.Draft = "last edit before hide", "last file edit before hide"
	if q.due(clock.now(), func() { repaintRequests++ }) {
		t.Fatal("fixture did not reach the throttled last-edit path")
	}
	// This is the exact application OnHide/OnMinimize callback. No mainView,
	// surface paint, UI dispatch or another capture is run after this boundary.
	s.checkpointResumeOnVisibilityChange()
	clock.advance(resumeCheckpointDelay)
	if composerText, fileText := savedCheckpointDrafts(t, s.resumeStore.Snapshot()); composerText != "last edit before hide" || fileText != "last file edit before hide" {
		t.Fatal("hidden surface needed a later paint to capture its last edit")
	}
	if repaintRequests == 0 {
		t.Fatal("fixture failed to model invalidations that can be ignored by a hidden surface")
	}
}

type resumeListTransport struct {
	root string
}

func (f resumeListTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.Method == http.MethodGet && r.URL.Path == "/" {
		return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": []string{"text/html"}}, Body: io.NopCloser(strings.NewReader("<!doctype html><html></html>"))}, nil
	}
	var req struct {
		Method string `json:"method"`
		RPCID  string `json:"rpcId"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)
	var value any = map[string]any{}
	if req.Method == "session/list" {
		value = api.SessionListValue{Items: []api.SessionListValueItemsItem{
			{SessionId: "auto-first", Cwd: &f.root},
			{SessionId: "saved-target", Cwd: &f.root},
		}}
	}
	body, err := json.Marshal(map[string]any{"type": "server-response", "rpcId": req.RPCID, "result": map[string]any{"ok": true, "value": value}})
	if err != nil {
		return nil, err
	}
	return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": []string{"application/json"}}, Body: io.NopCloser(strings.NewReader(string(body)))}, nil
}

func TestRestoreResumeSelectionOverridesRefreshListAutoDefault(t *testing.T) {
	ws := t.TempDir()
	cfg, err := config.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := cfg.Update(func(c *config.Config) { c.Workspace = ws }); err != nil {
		t.Fatal(err)
	}
	store := session.New()
	store.Attach(&dsh.Client{Endpoint: dsh.Endpoint{Origin: "https://resume.fixture.invalid"}, HTTP: &http.Client{Transport: resumeListTransport{root: ws}}}, nil)
	t.Cleanup(store.Detach)
	store.RefreshList(context.Background())
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		snap := store.Snapshot()
		if !snap.ListLoading && len(snap.Items) == 2 && snap.SelectedID == "auto-first" {
			break
		}
		time.Sleep(time.Millisecond)
	}
	if got := store.Snapshot().SelectedID; got != "auto-first" || !store.SelectedIsAutoDefault() {
		t.Fatalf("expected RefreshList auto-default on auto-first, got sel=%q auto=%v", got, store.SelectedIsAutoDefault())
	}

	s := &mainState{cfgStore: cfg, sessions: store, resumePendingSession: "saved-target", resumeWorkspace: ws}
	s.restoreResumeSelection()
	if got := store.Snapshot().SelectedID; got != "saved-target" || store.SelectedIsAutoDefault() {
		t.Fatalf("restoreResumeSelection failed over auto-default: sel=%q auto=%v", got, store.SelectedIsAutoDefault())
	}

	// An explicit user/deeplink selection must still take precedence over resume.
	store.Select("auto-first")
	s.resumePendingSession = "saved-target"
	s.restoreResumeSelection()
	if got := store.Snapshot().SelectedID; got != "auto-first" {
		t.Fatalf("restoreResumeSelection overwrote explicit user selection: sel=%q", got)
	}
}

// The startup page covers the shell, so a capture there writes only what the
// resume file already holds. A failure would land as a bar over the page that is
// already saying why startup stopped, which is the case a person reported.
func TestResumeCheckpointStaysQuietWhileTheStartupPageIsUp(t *testing.T) {
	s, q, _, _ := checkpointFixture(t)
	s.mu.Lock()
	s.coldLoading = true
	blocked, _ := s.resumeCheckpointForOwnerLocked()
	s.coldLoading = false
	live, _ := s.resumeCheckpointForOwnerLocked()
	s.mu.Unlock()
	if blocked != nil {
		t.Fatal("the startup page started a resume capture")
	}
	if live != q {
		t.Fatal("the workbench did not resume capturing once startup finished")
	}
}

// A capture that fails after the workbench is up is written in the conversation's
// status line, and its raw text goes to the exported log. Nothing floating is
// created for it.
func TestResumeCheckpointFailureIsWrittenInTheStatusLine(t *testing.T) {
	locale := i18n.Locale()
	i18n.SetLocale(i18n.LocaleZH)
	t.Cleanup(func() { i18n.SetLocale(locale) })
	s, _, _, _ := checkpointFixture(t)
	s.sessions = session.New()
	raw := errors.New("open C:/data/session.json: The system cannot find the file specified.")
	s.reportResumeCheckpointFailure(raw)
	sentence := errcopy.Under(i18n.T(i18n.KeyCmdResumeStateWasNotSaved), raw)
	if got := s.sessions.Snapshot().LastAction; got != sentence {
		t.Fatalf("status line %q, want %q", got, sentence)
	}
	if !strings.Contains(sentence, i18n.T(i18n.KeyCmdResumeStateWasNotSaved)) {
		t.Fatalf("the status line does not say what was not saved: %q", sentence)
	}
	s.mu.Lock()
	logs := strings.Join(s.bootLogSnapshot(), "\n")
	s.mu.Unlock()
	if !strings.Contains(logs, raw.Error()) {
		t.Fatalf("the exported log lost the raw failure: %q", logs)
	}
}

func TestResumeCheckpointThrottleTimerDoesNotInvalidateUIWhenUnchanged(t *testing.T) {
	s, q, tab, _ := checkpointFixture(t)
	clock := &checkpointTestClock{time: time.Unix(1000, 0)}
	q.now, q.after = clock.now, clock.after

	invalidations := 0
	invalidate := func() { invalidations++ }

	if !q.dueWithCapture(clock.now(), invalidate, s.applyThrottledResumeCheckpoint) {
		t.Fatal("initial capture was unexpectedly throttled")
	}
	q.stage(captureCheckpoint(t, s), nil, clock.now())
	clock.advance(resumeCheckpointDelay)
	// Establish a clean baseline with zero pending writeTimer after initial persist.
	if !q.dueWithCapture(clock.now(), invalidate, s.applyThrottledResumeCheckpoint) {
		t.Fatal("baseline capture after delay was unexpectedly throttled")
	}
	q.stage(captureCheckpoint(t, s), nil, clock.now())
	invalidations = 0

	// Scroll/idle frames arriving within 500ms arm the throttle timer. When no
	// resumable state changed, firing the timer must capture without invalidating UI.
	clock.advance(10 * time.Millisecond)
	if q.dueWithCapture(clock.now(), invalidate, s.applyThrottledResumeCheckpoint) {
		t.Fatal("second capture within throttle interval was not throttled")
	}
	clock.advance(resumeCaptureInterval)
	if invalidations != 0 {
		t.Fatalf("unchanged throttled capture triggered %d UI invalidations, want 0", invalidations)
	}

	// Normal throttled draft edits also stage via background capture without
	// calling UI Invalidate mid-scroll; the debounced write still persists.
	clock.advance(10 * time.Millisecond)
	tab.Draft = "edited-during-throttle"
	if q.dueWithCapture(clock.now(), invalidate, s.applyThrottledResumeCheckpoint) {
		t.Fatal("edit capture within throttle interval was not throttled")
	}
	clock.advance(resumeCaptureInterval)
	if invalidations != 0 {
		t.Fatalf("normal throttled capture triggered %d UI invalidations, want 0", invalidations)
	}
	clock.advance(resumeCheckpointDelay)
	if _, fileText := savedCheckpointDrafts(t, s.resumeStore.Snapshot()); fileText != "edited-during-throttle" {
		t.Fatalf("throttled capture did not persist draft without UI invalidation: got %q", fileText)
	}

	// Capture errors must still invalidate the UI so the status line displays the failure.
	if !q.dueWithCapture(clock.now(), invalidate, s.applyThrottledResumeCheckpoint) {
		t.Fatal("capture after delay unexpectedly throttled")
	}
	q.stage(captureCheckpoint(t, s), nil, clock.now())
	invalidations = 0
	clock.advance(10 * time.Millisecond)
	tab.Draft = strings.Repeat("x", recovery.MaxBytes+1024)
	if q.dueWithCapture(clock.now(), invalidate, s.applyThrottledResumeCheckpoint) {
		t.Fatal("error capture within throttle interval was not throttled")
	}
	clock.advance(resumeCaptureInterval)
	if invalidations != 1 {
		t.Fatalf("capture error triggered %d UI invalidations, want 1", invalidations)
	}
}

func TestResumeCheckpointBusyRetriesWithBackoffAndPersistsLatest(t *testing.T) {
	s, q, tab, dir := checkpointFixture(t)
	clock := &checkpointTestClock{time: time.Unix(2000, 0)}
	q.now, q.after = clock.now, clock.after

	lockPath := filepath.Join(dir, recovery.FileName+".lock")
	releaseLock := holdResumeLockForTest(t, lockPath)

	q.stage(captureCheckpoint(t, s), nil, clock.now())
	clock.advance(resumeCheckpointDelay)

	q.mu.Lock()
	err1, class1, attempts1, timer1 := q.err, q.errClass, q.retryAttempts, q.writeTimer
	q.mu.Unlock()
	if !errors.Is(err1, recovery.ErrBusy) || class1 != resumeCheckpointErrRetryableWrite || attempts1 != 1 || timer1 == nil {
		t.Fatalf("after initial ErrBusy: err=%v class=%d attempts=%d timer=%v", err1, class1, attempts1, timer1)
	}
	if banner := s.resumeCheckpointBanner(); banner != "" {
		t.Fatalf("transient ErrBusy during backoff should stay silent, got banner %q", banner)
	}

	// First backoff is 1s: advancing 999ms must not fire retry #1 yet.
	clock.advance(resumeCheckpointRetryBase - time.Millisecond)
	q.mu.Lock()
	attemptsBefore := q.retryAttempts
	q.mu.Unlock()
	if attemptsBefore != 1 {
		t.Fatalf("retry fired early before 1s backoff: attempts=%d", attemptsBefore)
	}
	clock.advance(time.Millisecond)
	q.mu.Lock()
	attemptsAfter1 := q.retryAttempts
	q.mu.Unlock()
	if attemptsAfter1 != 2 {
		t.Fatalf("retry #1 did not run at 1s backoff: attempts=%d", attemptsAfter1)
	}

	// A newer edit during the 2s backoff must be retained and written once lock clears.
	s.composerDrafts["owned-session"].Text, tab.Draft = "latest during busy", "latest editor during busy"
	q.stage(captureCheckpoint(t, s), nil, clock.now())
	releaseLock()

	// Second backoff is 2s: advancing 1999ms must not fire yet; +1ms persists latest.
	clock.advance(2*resumeCheckpointRetryBase - time.Millisecond)
	if _, statErr := os.Stat(filepath.Join(dir, recovery.FileName)); !os.IsNotExist(statErr) {
		t.Fatal("retry #2 fired before 2s exponential backoff elapsed")
	}
	clock.advance(time.Millisecond)
	if composerText, fileText := savedCheckpointDrafts(t, s.resumeStore.Snapshot()); composerText != "latest during busy" || fileText != "latest editor during busy" {
		t.Fatalf("recovered write lost latest pending state: composer=%q file=%q", composerText, fileText)
	}
	q.mu.Lock()
	clean := q.err == nil && q.errClass == resumeCheckpointErrNone && q.retryAttempts == 0 && q.retryAt.IsZero() && q.pending == nil
	q.mu.Unlock()
	if !clean {
		t.Fatal("successful retry did not reset backoff and error state")
	}
}

func TestResumeCheckpointTransientIOExhaustsBudgetAndResumesOnExplicitRetry(t *testing.T) {
	s, q, tab, dir := checkpointFixture(t)
	clock := &checkpointTestClock{time: time.Unix(3000, 0)}
	q.now, q.after = clock.now, clock.after

	// Place a directory where go-resume.json belongs to trigger a real cross-platform I/O error.
	blocker := filepath.Join(dir, recovery.FileName)
	if err := os.Mkdir(blocker, 0700); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(blocker) })

	q.stage(captureCheckpoint(t, s), nil, clock.now())
	clock.advance(resumeCheckpointDelay)

	// Walk through the exact bounded exponential backoff schedule: 1s, 2s, 4s, 8s, 16s.
	for attempt := 1; attempt <= resumeCheckpointMaxRetries; attempt++ {
		q.mu.Lock()
		gotAttempts, hasTimer := q.retryAttempts, q.writeTimer != nil
		q.mu.Unlock()
		if gotAttempts != attempt || !hasTimer {
			t.Fatalf("before retry %d: attempts=%d hasTimer=%v", attempt, gotAttempts, hasTimer)
		}
		if banner := s.resumeCheckpointBanner(); banner != "" {
			t.Fatalf("banner appeared before retry budget exhausted (attempt %d): %q", attempt, banner)
		}
		clock.advance(resumeCheckpointBackoff(attempt))
	}

	// After retry #5 fails, retry budget is exhausted: no more timers, banner is visible.
	q.mu.Lock()
	exhaustedAttempts, exhaustedTimer, exhaustedClass := q.retryAttempts, q.writeTimer, q.errClass
	q.mu.Unlock()
	if exhaustedAttempts != resumeCheckpointMaxRetries+1 || exhaustedTimer != nil || exhaustedClass != resumeCheckpointErrRetryableWrite {
		t.Fatalf("exhausted state unexpected: attempts=%d timer=%v class=%d", exhaustedAttempts, exhaustedTimer, exhaustedClass)
	}
	if banner := s.resumeCheckpointBanner(); banner == "" {
		t.Fatal("exhausted retryable write error did not expose shell checkpoint banner")
	}

	// Further UI edits must not resume spinning while exhausted.
	s.composerDrafts["owned-session"].Text, tab.Draft = "edited after exhaustion", "editor after exhaustion"
	q.stage(captureCheckpoint(t, s), nil, clock.now())
	q.mu.Lock()
	stillStopped := q.writeTimer == nil
	q.mu.Unlock()
	if !stillStopped {
		t.Fatal("UI edit resumed background retries after retry budget was exhausted")
	}

	// Clear the I/O fault and trigger explicit Retry.
	if err := os.Remove(blocker); err != nil {
		t.Fatal(err)
	}
	s.retryResumeCheckpoint()
	if banner := s.resumeCheckpointBanner(); banner != "" {
		t.Fatalf("explicit Retry did not clear latched banner: %q", banner)
	}
	if !q.due(clock.now(), nil) {
		t.Fatal("explicit Retry did not force a fresh UI capture")
	}
	q.stage(captureCheckpoint(t, s), nil, clock.now())
	clock.advance(resumeCheckpointDelay)
	if composerText, fileText := savedCheckpointDrafts(t, s.resumeStore.Snapshot()); composerText != "edited after exhaustion" || fileText != "editor after exhaustion" {
		t.Fatalf("explicit Retry did not persist latest UI state: composer=%q file=%q", composerText, fileText)
	}
}

func TestResumeCheckpointOversizedCaptureAutoRecoversWhenTrimmed(t *testing.T) {
	s, q, tab, dir := checkpointFixture(t)
	clock := &checkpointTestClock{time: time.Unix(4000, 0)}
	q.now, q.after = clock.now, clock.after

	// Stage initial valid state A (not yet persisted to disk).
	a := captureCheckpoint(t, s)
	q.stage(a, nil, clock.now())

	// Oversized draft exceeds recovery.MaxBytes and latches a capture error.
	tab.Draft = strings.Repeat("x", recovery.MaxBytes+1024)
	q.stage(captureCheckpoint(t, s), nil, clock.now())
	q.mu.Lock()
	class, hasDigest, pending := q.errClass, q.hasDigest, q.pending
	q.mu.Unlock()
	if class != resumeCheckpointErrCapture || hasDigest || pending != nil {
		t.Fatalf("oversized capture state unexpected: class=%d hasDigest=%v pending=%v", class, hasDigest, pending)
	}
	if banner := s.resumeCheckpointBanner(); banner == "" {
		t.Fatal("oversized capture error did not expose shell checkpoint banner")
	}
	if _, err := os.Stat(filepath.Join(dir, recovery.FileName)); !os.IsNotExist(err) {
		t.Fatal("oversized capture unexpectedly wrote to disk")
	}

	// Trimming back to the exact prior valid payload A clears the capture error
	// automatically without calling retry() and still persists A because hasDigest was false.
	tab.Draft = "first editor draft"
	q.stage(captureCheckpoint(t, s), nil, clock.now())
	if banner := s.resumeCheckpointBanner(); banner != "" {
		t.Fatalf("valid capture after oversized draft did not clear banner: %q", banner)
	}
	clock.advance(resumeCheckpointDelay)
	if composerText, fileText := savedCheckpointDrafts(t, s.resumeStore.Snapshot()); composerText != "first composer draft" || fileText != "first editor draft" {
		t.Fatalf("trimmed valid snapshot was not persisted: composer=%q file=%q", composerText, fileText)
	}
}

func TestResumeCheckpointConflictBannerSurvivesSetLastActionAndClearsOnRetry(t *testing.T) {
	s, q, tab, dir := checkpointFixture(t)
	s.sessions = session.New()
	clock := &checkpointTestClock{time: time.Unix(5000, 0)}
	q.now, q.after = clock.now, clock.after

	q.stage(captureCheckpoint(t, s), nil, clock.now())
	clock.advance(resumeCheckpointDelay)

	filename := filepath.Join(dir, recovery.FileName)
	baseline, err := os.ReadFile(filename)
	if err != nil {
		t.Fatal(err)
	}
	other, err := recovery.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := other.Update(func(state *recovery.State) { state.SelectedSession = "other-window" }); err != nil {
		t.Fatal(err)
	}

	s.composerDrafts["owned-session"].Text, tab.Draft = "conflict draft", "conflict editor"
	q.stage(captureCheckpoint(t, s), nil, clock.now())
	clock.advance(resumeCheckpointDelay)

	banner := s.resumeCheckpointBanner()
	if banner == "" {
		t.Fatal("ErrConflict did not expose persistent shell checkpoint banner")
	}

	// Unrelated session LastAction updates must not hide the checkpoint banner.
	s.sessions.SetLastAction("unrelated action")
	if got := s.resumeCheckpointBanner(); got != banner {
		t.Fatalf("SetLastAction hid checkpoint banner: got %q want %q", got, banner)
	}
	if got := s.sessions.Snapshot().LastAction; got != "unrelated action" {
		t.Fatalf("unexpected LastAction overwrite: %q", got)
	}

	// Resolve conflict and trigger inline Retry wired through mainState.
	if err := os.WriteFile(filename, baseline, 0600); err != nil {
		t.Fatal(err)
	}
	s.retryResumeCheckpoint()
	if got := s.resumeCheckpointBanner(); got != "" {
		t.Fatalf("Retry did not clear conflict banner: %q", got)
	}
	q.stage(captureCheckpoint(t, s), nil, clock.now())
	clock.advance(resumeCheckpointDelay)
	if composerText, fileText := savedCheckpointDrafts(t, s.resumeStore.Snapshot()); composerText != "conflict draft" || fileText != "conflict editor" {
		t.Fatalf("conflict recovery did not persist latest UI state: composer=%q file=%q", composerText, fileText)
	}
	if got := s.resumeCheckpointBanner(); got != "" {
		t.Fatalf("banner stayed visible after successful write: %q", got)
	}
}

func TestResumeCheckpointCloseWaitsForInFlightWriteAndIsIdempotent(t *testing.T) {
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

	s.composerDrafts["owned-session"].Text, tab.Draft = "discarded draft", "discarded editor"
	q.stage(captureCheckpoint(t, s), nil, time.Now().Add(2*time.Hour))

	closed := make(chan struct{})
	go func() {
		q.close()
		close(closed)
	}()

	select {
	case <-closed:
		close(release)
		t.Fatal("close returned before in-flight write finished")
	case <-time.After(40 * time.Millisecond):
	}

	close(release)
	if err := <-blockerDone; err != nil {
		t.Fatal(err)
	}
	select {
	case <-closed:
	case <-time.After(3 * time.Second):
		t.Fatal("close did not unblock after in-flight write finished")
	}

	q.mu.Lock()
	ok := q.closed && q.running == nil && q.pending == nil && q.writeTimer == nil && q.captureTimer == nil
	q.mu.Unlock()
	if !ok {
		t.Fatal("close left checkpoint in non-idle state")
	}
	// Repeated close must be idempotent.
	q.close()
}

func TestResumeCheckpointFlushAndCloseDrainsInFlightAndPendingInOrder(t *testing.T) {
	s, q, tab, dir := checkpointFixture(t)
	q.stage(captureCheckpoint(t, s), nil, time.Now().Add(time.Hour))

	held, release, questionDone := make(chan struct{}), make(chan struct{}), make(chan error, 1)
	go func() {
		questionDone <- s.resumeStore.Update(func(state *recovery.State) {
			close(held)
			<-release
			state.QuestionDrafts = json.RawMessage(`{"draft":"question before flush"}`)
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

	// Stage a newer snapshot while the earlier async write is still in flight.
	s.composerDrafts["owned-session"].Text, tab.Draft = "pending during quit", "editor pending during quit"
	q.stage(captureCheckpoint(t, s), nil, time.Now().Add(2*time.Hour))

	flushed := make(chan error, 1)
	go func() {
		flushed <- s.flushAndCloseResumeCheckpoint()
	}()

	select {
	case err := <-flushed:
		close(release)
		t.Fatalf("flushAndClose returned before in-flight write finished: %v", err)
	case <-time.After(40 * time.Millisecond):
	}

	close(release)
	if err := <-questionDone; err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-flushed:
		if err != nil {
			t.Fatalf("flushAndClose returned unexpected error: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("flushAndClose did not finish after in-flight write released")
	}

	saved := s.resumeStore.Snapshot()
	if composerText, fileText := savedCheckpointDrafts(t, saved); composerText != "pending during quit" || fileText != "editor pending during quit" {
		t.Fatalf("flushAndClose lost newer pending snapshot: composer=%q file=%q", composerText, fileText)
	}
	if !bytes.Contains(saved.QuestionDrafts, []byte("question before flush")) {
		t.Fatal("flushAndClose overwrote independent question drafts")
	}

	q.mu.Lock()
	quiet := q.closed && q.running == nil && q.pending == nil && q.writeTimer == nil && q.captureTimer == nil
	q.mu.Unlock()
	if !quiet {
		t.Fatal("flushAndClose did not leave checkpoint closed and drained")
	}

	// Repeated flushAndClose and close calls must be idempotent and not rewrite disk.
	filename := filepath.Join(dir, recovery.FileName)
	before, err := os.ReadFile(filename)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.flushAndCloseResumeCheckpoint(); err != nil {
		t.Fatalf("second flushAndClose failed: %v", err)
	}
	s.closeResumeCheckpoint()
	after, err := os.ReadFile(filename)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(before, after) {
		t.Fatal("idempotent flushAndClose/close rewrote resume file")
	}
}

func TestResumeCheckpointFlushAndCloseAttemptsFinalWriteAfterInFlightFailureRefillsPending(t *testing.T) {
	s, q, _, dir := checkpointFixture(t)
	q.stage(captureCheckpoint(t, s), nil, time.Now().Add(time.Hour))

	lockPath := filepath.Join(dir, recovery.FileName+".lock")
	releaseLock := holdResumeLockForTest(t, lockPath)
	t.Cleanup(releaseLock)

	held, release, blockerDone := make(chan struct{}), make(chan struct{}), make(chan error, 1)
	go func() {
		blockerDone <- s.resumeStore.Update(func(state *recovery.State) {
			close(held)
			<-release
		})
	}()
	<-held

	// In-flight write dequeues q.pending (leaving q.pending == nil) and blocks on Store.Update.
	go writeCheckpointNow(q)
	deadline := time.Now().Add(3 * time.Second)
	for {
		q.mu.Lock()
		running := q.running != nil && q.pending == nil
		q.mu.Unlock()
		if running {
			break
		}
		if time.Now().After(deadline) {
			close(release)
			t.Fatal("checkpoint worker did not dequeue pending and enter Store.Update")
		}
		time.Sleep(time.Millisecond)
	}

	flushed := make(chan error, 1)
	go func() {
		flushed <- q.flushAndClose()
	}()

	select {
	case err := <-flushed:
		close(release)
		t.Fatalf("flushAndClose returned before in-flight write finished: %v", err)
	case <-time.After(40 * time.Millisecond):
	}

	// Releasing Store.Update lets the in-flight write hit ErrBusy and refill q.pending,
	// after which flushAndClose reads the refilled q.pending and performs one final sync write.
	close(release)
	_ = <-blockerDone

	select {
	case err := <-flushed:
		if !errors.Is(err, recovery.ErrBusy) {
			t.Fatalf("expected final sync write ErrBusy after refilled pending, got %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("flushAndClose did not complete after in-flight failure")
	}

	q.mu.Lock()
	attempts, pending, closed := q.retryAttempts, q.pending, q.closed
	q.mu.Unlock()
	if attempts != 2 || pending != nil || !closed {
		t.Fatalf("expected 2 write attempts (in-flight + final sync) and drained closed state, got attempts=%d pending=%v closed=%v", attempts, pending, closed)
	}
	// Subsequent flushAndClose is idempotent and does not retry again.
	if err := q.flushAndClose(); err != nil {
		t.Fatalf("second flushAndClose after failed final write returned %v, want nil", err)
	}
}

func TestResumeCheckpointOwnerSwitchClosesStaleOutsideMainStateLock(t *testing.T) {
	s, oldQ, _, _ := checkpointFixture(t)
	oldStore := s.resumeStore
	oldQ.stage(captureCheckpoint(t, s), nil, time.Now().Add(time.Hour))

	held, release, blockerDone := make(chan struct{}), make(chan struct{}), make(chan error, 1)
	go func() {
		blockerDone <- oldStore.Update(func(state *recovery.State) {
			close(held)
			<-release
		})
	}()
	<-held

	go writeCheckpointNow(oldQ)
	deadline := time.Now().Add(3 * time.Second)
	for {
		oldQ.mu.Lock()
		running := oldQ.running != nil
		oldQ.mu.Unlock()
		if running {
			break
		}
		if time.Now().After(deadline) {
			close(release)
			t.Fatal("old checkpoint worker did not enter Store.Update")
		}
		time.Sleep(time.Millisecond)
	}

	// Switch s.resumeStore to a fresh store so the next checkpoint capture replaces oldQ.
	newDir := t.TempDir()
	newStore, err := recovery.Open(newDir)
	if err != nil {
		close(release)
		t.Fatal(err)
	}
	s.mu.Lock()
	s.resumeStore = newStore
	s.mu.Unlock()

	done := make(chan struct{})
	go func() {
		s.checkpointResumeOnVisibilityChange()
		close(done)
	}()

	// Wait until oldQ.close() has started (oldQ.closed == true) while still blocked on oldQ.running.
	waitCloseDeadline := time.Now().Add(3 * time.Second)
	for {
		oldQ.mu.Lock()
		isClosed := oldQ.closed
		oldQ.mu.Unlock()
		if isClosed {
			break
		}
		if time.Now().After(waitCloseDeadline) {
			close(release)
			t.Fatal("checkpointResumeOnVisibilityChange did not begin closing stale checkpoint")
		}
		time.Sleep(time.Millisecond)
	}

	// s.mu must NOT be held while oldQ.close() is blocked waiting for disk I/O.
	lockAcquired := make(chan struct{})
	go func() {
		s.mu.Lock()
		replaced := s.resumeCheckpoint != nil && s.resumeCheckpoint != oldQ && s.resumeCheckpoint.owner == newStore
		s.mu.Unlock()
		if !replaced {
			t.Error("s.resumeCheckpoint was not switched to newStore before releasing s.mu")
		}
		close(lockAcquired)
	}()
	select {
	case <-lockAcquired:
	case <-time.After(500 * time.Millisecond):
		close(release)
		t.Fatal("s.mu remained locked while stale checkpoint.close() blocked on in-flight disk write")
	}

	close(release)
	if err := <-blockerDone; err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("checkpointResumeOnVisibilityChange did not complete after releasing stale write")
	}

	oldQ.mu.Lock()
	oldDrained := oldQ.closed && oldQ.running == nil && oldQ.pending == nil
	oldQ.mu.Unlock()
	if !oldDrained {
		t.Fatal("stale checkpoint was not left closed and drained")
	}
}

func TestResumeCheckpointWindowCloseFlushesBeforeAppQuit(t *testing.T) {
	s, q, tab, _ := checkpointFixture(t)
	s.composerDrafts["owned-session"].Text = "draft saved on window close"
	tab.Draft = "editor saved on window close"
	q.stage(captureCheckpoint(t, s), nil, time.Now().Add(time.Hour))

	// Simulate a quit path where win.OnClosed fires before mygo.App.OnQuit (bypassing finalizeQuit).
	s.flushAndCloseResumeCheckpointOnClose()
	if err := s.flushAndCloseResumeCheckpoint(); err != nil {
		t.Fatalf("subsequent App.OnQuit flushAndCloseResumeCheckpoint failed: %v", err)
	}

	saved := s.resumeStore.Snapshot()
	if composerText, fileText := savedCheckpointDrafts(t, saved); composerText != "draft saved on window close" || fileText != "editor saved on window close" {
		t.Fatalf("window close dropped pending draft before App.OnQuit: composer=%q file=%q", composerText, fileText)
	}
	q.mu.Lock()
	drained := q.closed && q.running == nil && q.pending == nil
	q.mu.Unlock()
	if !drained {
		t.Fatal("checkpoint was not left closed and drained after window close")
	}
}
