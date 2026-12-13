// Package harness runs DeepSeek Harness (`dsh web`) as a child process and
// tracks the authenticated endpoint it serves.
package harness

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"whaleisle/internal/harness/installctrl"
	"whaleisle/internal/paths"
	"whaleisle/internal/startuprec"
	"whaleisle/internal/startuptrace"
)

// State is the supervisor's lifecycle phase.
type State int

const (
	Stopped State = iota
	Starting
	Ready
	Failed
)

func (s State) String() string {
	switch s {
	case Starting:
		return "starting"
	case Ready:
		return "ready"
	case Failed:
		return "failed"
	}
	return "stopped"
}

// Status is one observable snapshot of the supervisor.
type Status struct {
	// Generation identifies the owned process attempt, including same-port restarts.
	Generation int
	State      State
	Endpoint   Endpoint
	// Err explains a Failed state.
	Err error
	// RuntimeFailure marks a Failed status whose process had already reached
	// Ready before it exited, the native snapshot's failure.phase="runtime";
	// the boot page titles it 桌面端意外退出 rather than 桌面端启动失败.
	RuntimeFailure bool
	// Source names the launcher of the current or last attempt.
	Source string
	// Attempt counts automatic restarts since the last stable Ready period.
	Attempt int
	// PluginLoad carries overlay/runtime plugin progress for the boot page.
	PluginLoad PluginProgress
	// Recovery is true when this attempt skips the user plugin layer.
	Recovery bool
	// RecoveryActive includes queued retries and their startup attempt.
	RecoveryActive bool
	// RecoveryScheduled distinguishes a queued retry from its running attempt.
	RecoveryScheduled bool
	// RecoveryCancelled suppresses automatic retries until the next manual start.
	RecoveryCancelled bool
	// FailureAt is when a Failed state was recorded; FailureCode and
	// FailureSignal carry the process exit detail when the failure had one.
	FailureAt     time.Time
	FailureCode   string
	FailureSignal string
	// ACPMounted reports whether the dsh-acp-agents overlay was mounted for this launch.
	ACPMounted bool
}

// Options configure a Supervisor.
type Options struct {
	Launch LaunchOptions
	// Prepare configures desktop plugin overlays/junctions before each start.
	Prepare PrepareOptions
	// ReadLaunchPatches prepares desktop-owned optional overlays for each start.
	// It runs outside the supervisor lock and reads committed local preferences.
	ReadLaunchPatches func(context.Context) ([]string, error)
	// Workspace is the optional child working directory when it still exists.
	// An unavailable saved workspace must not prevent access to other sessions.
	// Registering it here would suppress the Host's first-use initialization.
	Workspace string
	// AutoRestart relaunches dsh after an unexpected exit, up to MaxAttempts
	// times with doubling delays from BaseDelay.
	AutoRestart bool
	MaxAttempts int
	BaseDelay   time.Duration
	// ReadRestartPolicy returns committed settings for each new failure decision.
	// It runs outside the supervisor lock and must not mutate lifecycle state.
	ReadRestartPolicy func() RestartPolicy
	// ReadyTimeout bounds one start; npx downloads can take minutes.
	ReadyTimeout time.Duration
	// OnChange receives every status change, serialized on a background worker.
	OnChange func(Status)
	// OnPluginRecovery must persist the marker before a skipped-plugin retry.
	// Called outside the supervisor lock so callers may inspect Supervisor state safely.
	OnPluginRecovery func(reason string, logs []string) error
	// RecordPath is where the started Host is recorded, so a later shell can reap
	// one this shell could not stop. Empty keeps no record.
	RecordPath string
	// Install is the loopback install control server; started with the supervisor
	// and its env is injected into each harness child.
	Install *installctrl.Server
}

// logLimit is how many output lines the boot log keeps.
const logLimit = 400

// maxNotifyQueue bounds buffered OnChange events while preserving essential state transitions.
const maxNotifyQueue = 64

// stopGrace is how long dsh gets between SIGTERM and SIGKILL on Unix. Windows
// force-ends the tree on the first terminate, so Stop does not wait there.
const stopGrace = 5 * time.Second

// stopExitBudget bounds the wait for the child's reaper after the tree kill. The
// window's close request must finish whatever the Host's children do.
const stopExitBudget = 2 * time.Second

// stopDrainGrace is how long the Host's already-written output may keep the
// drain alive once the process itself is gone.
const stopDrainGrace = 2 * time.Second

// notifyDrainBudget bounds the wait for the status listener when shutdown ends
// the supervisor. A listener that never returns must not hold the window open.
const notifyDrainBudget = time.Second

// restartStablePeriod prevents a short-lived Ready state from replenishing the
// restart budget. Healthy hosts earn a fresh budget after one minute online.
const restartStablePeriod = time.Minute

type notifyItem struct {
	st        Status
	essential bool
}

type notifyWorker struct {
	mu     sync.Mutex
	queue  []notifyItem
	closed bool
	sealed bool
	done   chan struct{}
}

func (w *notifyWorker) seal() {
	w.mu.Lock()
	w.sealed = true
	w.mu.Unlock()
}

func (w *notifyWorker) enqueue(item notifyItem) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed || w.sealed {
		return false
	}
	if !item.essential {
		if n := len(w.queue); n > 0 {
			last := &w.queue[n-1]
			if !last.essential && last.st.Generation == item.st.Generation && last.st.State == item.st.State {
				last.st = item.st
				return true
			}
		}
	}
	if len(w.queue) >= maxNotifyQueue {
		evicted := false
		for i, queued := range w.queue {
			if !queued.essential {
				copy(w.queue[i:], w.queue[i+1:])
				w.queue[len(w.queue)-1] = notifyItem{}
				w.queue = w.queue[:len(w.queue)-1]
				evicted = true
				break
			}
		}
		if !evicted && !item.essential {
			return true
		}
	}
	w.queue = append(w.queue, item)
	return true
}

func runNotifyWorker(w *notifyWorker, prev <-chan struct{}, cb func(Status)) {
	defer close(w.done)
	if prev != nil {
		<-prev
	}
	for {
		w.mu.Lock()
		if len(w.queue) == 0 {
			w.closed = true
			w.mu.Unlock()
			return
		}
		item := w.queue[0]
		copy(w.queue, w.queue[1:])
		w.queue[len(w.queue)-1] = notifyItem{}
		w.queue = w.queue[:len(w.queue)-1]
		w.mu.Unlock()
		cb(item.st)
	}
}

// Supervisor owns one dsh web child at a time.
type Supervisor struct {
	opts   Options
	client *http.Client

	protectionMu     sync.Mutex
	taskControlToken string
	platformToken    string
	// recordMu serializes reads, writes, and removals of opts.RecordPath.
	// Lock order: recordMu may briefly acquire mu; mu must never acquire recordMu.
	recordMu         sync.Mutex
	mu               sync.Mutex
	status           Status
	cmd              *exec.Cmd
	job              *childJob
	exited           chan struct{}
	stoppingChildren int
	gen              int
	logs             []string
	startLogs        []string     // current attempt only; old attempts cannot implicate plugins
	logSink          *hostLogSink // current attempt's persisted output, nil when unavailable
	attemptRecovery  bool         // flags captured for the current attempt, not mutable next-launch settings
	attempt          int
	readyAt          time.Time
	// progressPending and progressAt coalesce Starting log and plugin-progress
	// notifications to at most one per progressInterval (guarded by mu).
	progressPending bool
	progressAt      time.Time
	// skippedOnce is true after a plugin-tree failure retried with --skip-user-plugins.
	skippedOnce       bool
	recoveryActive    bool
	recoveryQueued    bool
	recoveryCancelled bool
	restartTimer      *time.Timer
	launchCtx         context.Context
	launchCancel      context.CancelFunc
	installCtx        context.Context
	installCancel     context.CancelFunc
	statusChanged     chan struct{}
	notify            *notifyWorker
	prevNotifyDone    <-chan struct{}
	// wrapPipeReader is an optional test seam to delay or observe child pipe
	// reads relative to process exit without affecting production behavior.
	wrapPipeReader func(r io.Reader, exited <-chan struct{}) io.Reader
}

// New returns a stopped supervisor.
func New(opts Options) *Supervisor {
	if opts.ReadyTimeout <= 0 {
		opts.ReadyTimeout = 3 * time.Minute
	}
	if opts.BaseDelay <= 0 {
		opts.BaseDelay = time.Second
	}
	return &Supervisor{opts: opts, client: &http.Client{Timeout: 10 * time.Second}}
}

// Status returns the current snapshot.
func (s *Supervisor) Status() Status {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.status
}

// Logs returns the retained output lines, oldest first.
func (s *Supervisor) Logs() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.logs...)
}

// CurrentStartLogs returns only evidence from the current process attempt.
func (s *Supervisor) CurrentStartLogs() []string {
	_, logs := s.CurrentStartLogSnapshot()
	return logs
}

// CurrentStartLogSnapshot reads the attempt status and its retained output together.
func (s *Supervisor) CurrentStartLogSnapshot() (Status, []string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.status, append([]string(nil), s.startLogs...)
}

// SetSkipUserPlugins changes the recovery flag used by the next start.
func (s *Supervisor) SetSkipUserPlugins(skip bool) {
	s.mu.Lock()
	s.opts.Launch.SkipUserPlugins = skip
	s.opts.Prepare.SkipUserPlugins = skip
	if !skip {
		s.skippedOnce = false
	}
	s.mu.Unlock()
}

// SetPrepareOptions replaces desktop overlay selection for the next start
// (e.g. whale / dshbot toggles from config).
func (s *Supervisor) SetPrepareOptions(prep PrepareOptions) {
	s.mu.Lock()
	s.opts.Prepare = prep
	s.mu.Unlock()
}

// Start launches dsh unless it is already starting or ready.
func (s *Supervisor) Start() {
	s.startOwned()
}

// startOwned returns the exact generation allocated by this call. A settings
// waiter must never adopt an attempt launched by another concurrent owner.
func (s *Supervisor) startOwned() (int, bool) {
	s.mu.Lock()
	if s.status.State == Starting || s.status.State == Ready {
		s.mu.Unlock()
		return 0, false
	}
	install := s.opts.Install
	s.attempt = 0
	s.recoveryActive, s.recoveryQueued, s.recoveryCancelled = false, false, false
	s.attemptRecovery = s.opts.Launch.SkipUserPlugins
	gen := s.nextGenLocked()
	launchCtx, launchCancel := context.WithCancel(context.Background())
	s.launchCtx = launchCtx
	s.launchCancel = launchCancel
	var installCtx context.Context
	if install != nil {
		if s.installCtx == nil || s.installCtx.Err() != nil {
			s.installCtx, s.installCancel = context.WithCancel(context.Background())
		}
		installCtx = s.installCtx
	}
	s.setLocked(Status{State: Starting})
	s.mu.Unlock()
	if install != nil {
		if err := install.Start(installCtx); err != nil {
			if s.current(gen) {
				s.mu.Lock()
				if s.installCancel != nil {
					s.installCancel()
					s.installCancel = nil
				}
				s.installCtx = nil
				s.mu.Unlock()
				install.Stop()
				s.set(gen, Status{State: Failed, Err: fmt.Errorf("install control: %w", err)})
			}
			return gen, true
		}
	}
	go s.run(gen)
	return gen, true
}

// Restart stops the current child and starts a new one.
func (s *Supervisor) Restart() {
	s.Stop()
	s.Start()
}

// CancelRecovery cancels queued and in-progress automatic attempts without
// changing restart preferences or stopping an unrelated manual/ready Host.
func (s *Supervisor) CancelRecovery() Status {
	s.mu.Lock()
	if !s.recoveryActive || s.recoveryCancelled {
		st := s.status
		s.mu.Unlock()
		return st
	}
	st := s.status
	s.nextGenLocked()
	cmd, job, exited := s.cmd, s.job, s.exited
	s.cmd, s.job, s.exited = nil, nil, nil
	sink := s.logSink
	s.logSink = nil
	recordPID := 0
	if cmd != nil && cmd.Process != nil {
		recordPID = cmd.Process.Pid
	}
	if cmd != nil {
		s.stoppingChildren++
	}
	st.State, st.Endpoint = Failed, Endpoint{}
	if st.Err == nil {
		st.Err = context.Canceled
	}
	s.recoveryActive, s.recoveryQueued = false, false
	s.recoveryCancelled = true
	s.setLocked(st)
	st = s.status
	s.mu.Unlock()
	if sink != nil {
		sink.close()
	}
	if cmd != nil {
		stopped := stopChild(cmd, job, exited)
		if stopped && recordPID > 0 {
			s.removeHostRecord(recordPID)
		}
		s.mu.Lock()
		s.stoppingChildren--
		s.mu.Unlock()
	} else if job != nil {
		job.close()
	}
	return st
}

// Stop ends the child, waiting for it to exit.
func (s *Supervisor) Stop() {
	s.mu.Lock()
	install := s.opts.Install
	installCancel := s.installCancel
	s.installCtx, s.installCancel = nil, nil
	s.nextGenLocked()
	cmd, job, exited := s.cmd, s.job, s.exited
	s.cmd, s.job, s.exited = nil, nil, nil
	sink := s.logSink
	s.logSink = nil
	if cmd != nil {
		s.stoppingChildren++
	}
	s.recoveryActive, s.recoveryQueued, s.recoveryCancelled = false, false, false
	s.setLocked(Status{State: Stopped})
	recordPID := 0
	if cmd != nil && cmd.Process != nil {
		recordPID = cmd.Process.Pid
	}
	var notifyDone <-chan struct{}
	if w := s.notify; w != nil {
		w.seal()
		notifyDone = w.done
	} else if s.prevNotifyDone != nil {
		notifyDone = s.prevNotifyDone
	}
	s.mu.Unlock()
	if sink != nil {
		sink.close()
	}
	if installCancel != nil {
		installCancel()
	}
	if install != nil {
		install.Stop()
	}
	if cmd != nil {
		stopped := stopChild(cmd, job, exited)
		if stopped {
			s.removeHostRecord(recordPID)
		}
		s.mu.Lock()
		s.stoppingChildren--
		s.mu.Unlock()
	} else if job != nil {
		job.close()
	}
	if !waitExit(notifyDone, notifyDrainBudget) {
		log.Printf("harness: a status listener did not return within %s; continuing shutdown", notifyDrainBudget)
	}
}

// waitExit reports whether the child's reaper saw the process go before budget
// expired. A nil channel means there is no child to wait for.
func waitExit(exited <-chan struct{}, budget time.Duration) bool {
	if exited == nil {
		return true
	}
	timer := time.NewTimer(budget)
	defer timer.Stop()
	select {
	case <-exited:
		return true
	case <-timer.C:
		return false
	}
}

// terminateChild is overridden in tests to observe termination calls.
var terminateChild = terminateWithJob

func childExited(exited <-chan struct{}) bool {
	if exited == nil {
		return false
	}
	select {
	case <-exited:
		return true
	default:
		return false
	}
}

// claimChild atomically transfers ownership of the current generation's child
// from the supervisor to the caller so only one goroutine can terminate and
// close its job handle.
func (s *Supervisor) claimChild(gen int, cmd *exec.Cmd) (*exec.Cmd, *childJob, <-chan struct{}, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.gen != gen || s.cmd == nil || s.cmd != cmd {
		return nil, nil, nil, false
	}
	claimedCmd, job, exited := s.cmd, s.job, s.exited
	s.cmd, s.job, s.exited = nil, nil, nil
	s.stoppingChildren++
	return claimedCmd, job, exited, true
}

func (s *Supervisor) finishClaimedStop(cmd *exec.Cmd, job *childJob, exited <-chan struct{}, forceFirst bool) bool {
	recordPID := 0
	if cmd != nil && cmd.Process != nil {
		recordPID = cmd.Process.Pid
	}
	stopped := stopChildWithMode(cmd, job, exited, forceFirst)
	if stopped && recordPID > 0 {
		s.removeHostRecord(recordPID)
	}
	s.mu.Lock()
	s.stoppingChildren--
	s.mu.Unlock()
	return stopped
}

// The caller retains this exact child until its wait goroutine confirms exit.
// Every wait is bounded: a Host that never reports exit must cost the window a
// fixed delay and a log line, not the close itself.
func stopChild(cmd *exec.Cmd, job *childJob, exited <-chan struct{}) bool {
	return stopChildWithMode(cmd, job, exited, false)
}

func stopChildWithMode(cmd *exec.Cmd, job *childJob, exited <-chan struct{}, forceFirst bool) bool {
	defer func() {
		if job != nil {
			job.close()
		}
	}()
	if cmd == nil {
		return true
	}
	if childExited(exited) {
		return true
	}
	if !forceFirst {
		_ = terminateChild(cmd, job, false)
		if waitExit(exited, stopGrace) {
			return true
		}
		if childExited(exited) {
			return true
		}
	}
	_ = terminateChild(cmd, job, true)
	if waitExit(exited, stopExitBudget) {
		return true
	}
	pid := 0
	if cmd.Process != nil {
		pid = cmd.Process.Pid
	}
	log.Printf("harness: Host %d did not report exit within %s after a forced stop; leaving its record for the next launch", pid, stopExitBudget)
	return false
}

// nextGenLocked invalidates every goroutine of earlier attempts.
func (s *Supervisor) nextGenLocked() int {
	if s.launchCancel != nil {
		s.launchCancel()
		s.launchCancel = nil
	}
	s.launchCtx = nil
	if s.restartTimer != nil {
		s.restartTimer.Stop()
		s.restartTimer = nil
	}
	s.gen++
	s.readyAt = time.Time{}
	s.taskControlToken = ""
	s.platformToken = ""
	return s.gen
}

func (s *Supervisor) current(gen int) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.gen == gen
}

func (s *Supervisor) enqueueNotifyLocked(st Status, essential bool) {
	cb := s.opts.OnChange
	if cb == nil {
		return
	}
	item := notifyItem{st: st, essential: essential}
	if w := s.notify; w != nil {
		if w.enqueue(item) {
			return
		}
	}
	w := &notifyWorker{
		queue: []notifyItem{item},
		done:  make(chan struct{}),
	}
	prev := s.prevNotifyDone
	s.notify = w
	s.prevNotifyDone = w.done
	go runNotifyWorker(w, prev, cb)
}

func (s *Supervisor) setLocked(st Status) {
	if st.State == Ready {
		if s.status.State != Ready || s.status.Generation != s.gen {
			s.readyAt = time.Now()
		}
	} else {
		s.readyAt = time.Time{}
	}
	if st.State == Stopped || st.State == Failed {
		if s.launchCancel != nil {
			s.launchCancel()
			s.launchCancel = nil
		}
		s.launchCtx = nil
	}
	st.Generation = s.gen
	st.Attempt = s.attempt
	st.Recovery = s.attemptRecovery
	if st.State == Failed && st.FailureAt.IsZero() {
		st.FailureAt = time.Now()
		st.FailureCode, st.FailureSignal = exitDetail(st.Err)
	}
	if st.State != Starting {
		s.recoveryActive, s.recoveryQueued = false, false
	}
	st.RecoveryActive = s.recoveryActive
	st.RecoveryScheduled = s.recoveryQueued
	st.RecoveryCancelled = s.recoveryCancelled
	s.status = st
	if s.statusChanged != nil {
		close(s.statusChanged)
		s.statusChanged = nil
	}
	s.enqueueNotifyLocked(st, true)
}

func (s *Supervisor) set(gen int, st Status) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.gen != gen {
		return false
	}
	s.setLocked(st)
	return true
}

func (s *Supervisor) log(line string, generation ...int) {
	s.mu.Lock()
	if len(generation) > 0 && generation[0] != s.gen {
		s.mu.Unlock()
		return
	}
	s.logs = append(s.logs, line)
	s.startLogs = append(s.startLogs, line)
	if len(s.startLogs) > logLimit {
		s.startLogs = append([]string(nil), s.startLogs[len(s.startLogs)-logLimit:]...)
	}
	if over := len(s.logs) - logLimit; over > 0 {
		s.logs = append(s.logs[:0], s.logs[over:]...)
	}
	if s.logSink != nil {
		s.logSink.add(line)
	}
	// Notify while Starting so the launcher can stream logs. Copy status under
	// the lock; refreshBoot ignores Starting after Ready/Failed.
	if s.status.State == Starting {
		s.notifyProgressLocked()
	}
	s.mu.Unlock()
}

func (s *Supervisor) run(gen int) {
	// Generate only at actual child launch, not during configuration or inspection.
	var secret [24]byte
	if _, err := rand.Read(secret[:]); err != nil {
		s.set(gen, Status{State: Failed, Err: fmt.Errorf("task-control token initialization failed")})
		return
	}
	token := hex.EncodeToString(secret[:])
	if _, err := rand.Read(secret[:]); err != nil {
		s.set(gen, Status{State: Failed, Err: fmt.Errorf("platform token initialization failed")})
		return
	}
	platformToken := hex.EncodeToString(secret[:])
	s.mu.Lock()
	if s.gen != gen {
		s.mu.Unlock()
		return
	}
	s.recoveryQueued = false
	s.restartTimer = nil
	s.taskControlToken = token
	s.platformToken = platformToken
	s.startLogs = nil
	oldSink := s.logSink
	s.logSink = nil
	launch := s.opts.Launch
	readPatches := s.opts.ReadLaunchPatches
	wrapPipeReader := s.wrapPipeReader
	launchCtx, launchCancel := s.launchCtx, s.launchCancel
	if launchCtx == nil || launchCancel == nil {
		launchCtx, launchCancel = context.WithCancel(context.Background())
		s.launchCtx = launchCtx
		s.launchCancel = launchCancel
	}
	defer launchCancel()
	s.attemptRecovery = launch.SkipUserPlugins
	if s.recoveryActive {
		s.setLocked(s.status)
	}
	launch.ExtraEnv = append([]string(nil), launch.ExtraEnv...)
	install := s.opts.Install
	dshbot := s.opts.Prepare.Dshbot
	s.mu.Unlock()
	if oldSink != nil {
		oldSink.close()
	}
	if install != nil {
		launch.ExtraEnv = append(launch.ExtraEnv, install.Env()...)
	}
	launch.ExtraEnv = append(launch.ExtraEnv, "DSHD_TASK_CONTROL_TOKEN="+token, "DSHD_PLATFORM_TOKEN="+platformToken)
	if dshbot {
		launch.ExtraEnv = append(launch.ExtraEnv, "DSHD_DSHBOT_ENABLED=1")
	}
	tokens := s.collectSecretTokens(token, platformToken)
	tokens = uniqueNonEmpty(tokens, extractInjectedTokens(launch.ExtraEnv))

	s.reapOrphan(gen)
	port, err := freePort(launch.Host, launch.Port, launch.ReservedPorts)
	if err != nil {
		s.set(gen, Status{State: Failed, Err: err})
		return
	}
	startuptrace.Mark("host.port_selected", strconv.Itoa(port))
	var plan Plan
	var patches []string
	acpMounted := false
	if launch.DshBin != "" {
		launch, err = readLaunchPatches(launchCtx, launch, readPatches)
		if err != nil {
			s.set(gen, Status{State: Failed, Err: err})
			return
		}
		endPlan := startuptrace.Begin("host.plan")
		// Configured / test launchers skip desktop overlay preparation.
		plan, err = Resolve(launch, port)
		acpMounted = hasACPOverlay(launch.PatchFiles)
		endPlan()
	} else {
		endPlan := startuptrace.Begin("host.plan")
		s.mu.Lock()
		prep := s.opts.Prepare
		s.mu.Unlock()
		var start StartPlan
		start, err = planStartWithLaunchPatches(launchCtx, launch, prep, port, readPatches)
		plan, patches, acpMounted = start.Plan, start.PatchFiles, start.ACPMounted
		endPlan()
	}
	if err != nil {
		s.set(gen, Status{State: Failed, Err: err})
		return
	}
	if !s.set(gen, Status{State: Starting, Source: plan.Source, PluginLoad: PluginProgress{Phase: "runtime"}, ACPMounted: acpMounted}) {
		return
	}
	s.log(fmt.Sprintf("» %s %s", plan.Command, strings.Join(plan.Args, " ")), gen)
	if n := len(patches); n > 0 {
		overlayLine := fmt.Sprintf("» %d desktop --patch overlay(s)", n)
		s.log(overlayLine, gen)
		s.notePluginLog(overlayLine, gen)
	}

	cmd := exec.Command(plan.Command, plan.Args...)
	cmd.Env = plan.Env
	if workspace := s.opts.Workspace; workspace != "" {
		if info, err := os.Stat(workspace); err == nil && info.IsDir() {
			cmd.Dir = workspace
		} else {
			s.log("workspace unavailable; starting Host with the application's working directory", gen)
		}
	}
	detach(cmd)
	// The pipe is owned here, not by exec: the Host starts long-lived daemons
	// (MCP servers) that inherit fd 1, so the write end can stay open long
	// after the Host is gone. Owning the read end lets shutdown close it and
	// stop waiting on a writer nothing will ever close, while the Host's own
	// lines still drain in full.
	out, writeOut, err := os.Pipe()
	if err != nil {
		s.set(gen, Status{State: Failed, Err: err, Source: plan.Source})
		return
	}
	cmd.Stdout = writeOut
	cmd.Stderr = writeOut
	exited := make(chan struct{})
	s.mu.Lock()
	// Starting and assigning ownership are atomic with cancellation. A cancelled
	// preparation must never create a child after CancelRecovery has returned.
	if s.gen != gen {
		s.mu.Unlock()
		_ = out.Close()
		_ = writeOut.Close()
		return
	}
	if err := cmd.Start(); err != nil {
		s.mu.Unlock()
		_ = out.Close()
		_ = writeOut.Close()
		s.set(gen, Status{State: Failed, Err: err, Source: plan.Source})
		return
	}
	_ = writeOut.Close()
	job := bindChildJob(cmd)
	s.cmd, s.job, s.exited = cmd, job, exited
	if sink := newHostLogSink(filepath.Join(paths.UserDataDir(), "logs"), cmd.Process.Pid); sink != nil {
		// The file's pid needs the started process; the lines logged before
		// Start (the plan, overlays) belong to this attempt, so replay them.
		for _, line := range s.startLogs {
			sink.add(line)
		}
		s.logSink = sink
	}
	s.mu.Unlock()
	startuptrace.Mark("host.spawned", strconv.Itoa(cmd.Process.Pid))
	s.recordHost(cmd.Process.Pid, port, plan.Command, gen)

	ready := make(chan string, 1)
	scanDone := make(chan struct{})
	var pipeReader io.Reader = out
	if wrapPipeReader != nil {
		pipeReader = wrapPipeReader(out, exited)
	}
	go func() {
		defer close(scanDone)
		s.scanWithTokens(pipeReader, ready, tokens, gen)
	}()
	drained := make(chan struct{})
	var waitErr error
	go func() {
		// Reap the Host beside the drain instead of after it. Waiting for stdout
		// EOF first made a pipe inherited by a surviving daemon the owner of the
		// exit path: the child was dead, the shell waited forever, and the window
		// never closed. The grace keeps trailing lines when the pipe does close
		// with the Host.
		waitErr = cmd.Wait()
		close(exited)
		drainTimer := time.NewTimer(stopDrainGrace)
		select {
		case <-scanDone:
			drainTimer.Stop()
		case <-drainTimer.C:
			s.log("Host output pipe still open after exit; closing it", gen)
		}
		_ = out.Close()
		close(drained)
	}()

	timer := time.NewTimer(s.opts.ReadyTimeout)
	defer timer.Stop()
	probe := time.NewTicker(750 * time.Millisecond)
	defer probe.Stop()
	probeC := probe.C
	loggedListen := false
	for {
		select {
		case url := <-ready:
			probe.Stop()
			probeC = nil
			startuptrace.Mark("host.readyline")
			ctx, cancel := context.WithTimeout(launchCtx, 15*time.Second)
			endHandshake := startuptrace.Begin("host.handshake")
			ep, err := redeemWithRetry(ctx, s.client, url)
			endHandshake()
			cancel()
			if err != nil {
				claimedCmd, claimedJob, claimedExited, ok := s.claimChild(gen, cmd)
				if !ok {
					return
				}
				s.log("auth: "+redactScanLine(err.Error(), tokens), gen)
				confirmed := s.finishClaimedStop(claimedCmd, claimedJob, claimedExited, true)
				s.failWithExit(gen, err, plan.Source, confirmed)
				return
			}
			// A successful transport handshake must not register a workspace.
			// The current UI owner initializes the Host's default only after the
			// workspace/session baselines; pre-registering the launch cwd here
			// suppresses that first-use initialization even in an empty profile.
			startuptrace.Mark("host.ready")
			if !s.set(gen, Status{State: Ready, Endpoint: ep, Source: plan.Source, ACPMounted: acpMounted}) {
				return
			}
			select {
			case <-drained:
			case <-launchCtx.Done():
				return
			}
			s.exitedUnexpectedly(gen, waitErr, plan.Source)
			return
		case <-exited:
			select {
			case <-drained:
			case <-launchCtx.Done():
				return
			}
			s.exitedUnexpectedly(gen, waitErr, plan.Source)
			return
		case <-timer.C:
			claimedCmd, claimedJob, claimedExited, ok := s.claimChild(gen, cmd)
			if !ok {
				return
			}
			confirmed := s.finishClaimedStop(claimedCmd, claimedJob, claimedExited, true)
			s.failWithExit(gen, fmt.Errorf("dsh web did not become ready within %s", s.opts.ReadyTimeout), plan.Source, confirmed)
			return
		case <-probeC:
			if loggedListen {
				continue
			}
			addr := net.JoinHostPort(launch.Host, strconv.Itoa(port))
			c, err := net.DialTimeout("tcp", addr, 200*time.Millisecond)
			if err != nil {
				continue
			}
			_ = c.Close()
			loggedListen = true
			probe.Stop()
			probeC = nil
			s.log("listening on http://"+addr+" — waiting for dsh web ready URL", gen)
		}
	}
}

func extractInjectedTokens(env []string) []string {
	var tokens []string
	for _, kv := range env {
		key, val, ok := strings.Cut(kv, "=")
		if !ok || val == "" {
			continue
		}
		switch strings.ToUpper(key) {
		case installctrl.EnvToken, "DSHD_TASK_CONTROL_TOKEN", "DSHD_PLATFORM_TOKEN":
			tokens = append(tokens, val)
		}
	}
	return tokens
}

func uniqueNonEmpty(items ...[]string) []string {
	seen := make(map[string]struct{})
	var out []string
	for _, list := range items {
		for _, v := range list {
			if v == "" {
				continue
			}
			if _, ok := seen[v]; ok {
				continue
			}
			seen[v] = struct{}{}
			out = append(out, v)
		}
	}
	return out
}

func (s *Supervisor) collectSecretTokens(extra ...string) []string {
	s.mu.Lock()
	taskTok := s.taskControlToken
	platTok := s.platformToken
	install := s.opts.Install
	env := append([]string(nil), s.opts.Launch.ExtraEnv...)
	s.mu.Unlock()
	var installTok string
	if install != nil {
		installTok = install.Token()
	}
	return uniqueNonEmpty(extra, []string{taskTok, platTok, installTok}, extractInjectedTokens(env))
}

func redactScanLine(line string, tokens []string) string {
	for _, tok := range tokens {
		if tok != "" {
			line = strings.ReplaceAll(line, tok, "[redacted]")
		}
	}
	return startuprec.RedactLine(line)
}

// scan copies output lines into the log and reports the first ready URL.
func (s *Supervisor) scan(r io.Reader, ready chan<- string, taskToken string, generation ...int) {
	s.scanWithTokens(r, ready, s.collectSecretTokens(taskToken), generation...)
}

func (s *Supervisor) scanWithTokens(r io.Reader, ready chan<- string, tokens []string, generation ...int) {
	sent := false
	err := readHostOutputLines(crToLF{r}, func(line string) {
		if url, ok := ParseReady(line); ok && !sent {
			sent = true
			ready <- url
		}
		line = redactScanLine(line, tokens)
		s.notePluginLog(line, generation...)
		startuptrace.Log(line)
		s.log(line, generation...)
	})
	if err != nil && !errors.Is(err, os.ErrClosed) && !errors.Is(err, io.ErrClosedPipe) {
		s.log(redactScanLine("host output read: "+err.Error(), tokens), generation...)
	}
}

type crToLF struct{ r io.Reader }

func (c crToLF) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	for i := 0; i < n; i++ {
		if p[i] == '\r' {
			p[i] = '\n'
		}
	}
	return n, err
}

func (s *Supervisor) notePluginLog(line string, generation ...int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.status.State != Starting || (len(generation) > 0 && generation[0] != s.gen) {
		return
	}
	if ApplyPluginLogLine(&s.status.PluginLoad, line) {
		s.notifyProgressLocked()
	}
}

func (s *Supervisor) exitedUnexpectedly(gen int, waitErr error, source string) {
	if !s.current(gen) {
		return
	}
	if waitErr == nil {
		waitErr = errors.New("dsh web exited")
	}
	s.log("exit: "+waitErr.Error(), gen)
	s.fail(gen, fmt.Errorf("dsh web exited: %w", waitErr), source)
}

// fail records the failure, or schedules a restart when attempts remain.
func (s *Supervisor) fail(gen int, err error, source string) {
	s.failWithExit(gen, err, source, true)
}

func (s *Supervisor) failWithExit(gen int, err error, source string, confirmedExit bool) {
	var oldSink *hostLogSink
	var oldJob *childJob
	var removePID int
	defer func() {
		if removePID > 0 {
			s.removeHostRecord(removePID)
		}
		if oldSink != nil {
			oldSink.close()
		}
		if oldJob != nil {
			_ = oldJob.terminate()
			oldJob.close()
		}
	}()
	// Take one policy snapshot without holding the supervisor mutex. A save
	// never changes this decision or any timer it has already scheduled.
	policy := s.RestartPolicy()
	s.mu.Lock()
	if s.gen != gen {
		s.mu.Unlock()
		return
	}
	oldSink = s.logSink
	s.logSink = nil
	oldJob = s.job
	s.job = nil
	if s.status.State == Ready && !s.readyAt.IsZero() && time.Since(s.readyAt) >= restartStablePeriod {
		s.attempt = 0
	}
	// A ready process that failed was a running Host; anything before Ready is
	// a start failure, which is how the native snapshot names its phase.
	runtime := s.status.State == Ready
	s.readyAt = time.Time{}
	failedPID := 0
	if s.cmd != nil && s.cmd.Process != nil {
		failedPID = s.cmd.Process.Pid
	}
	s.cmd, s.exited = nil, nil
	if s.recoveryCancelled {
		s.setLocked(Status{State: Failed, Err: err, Source: source, RuntimeFailure: runtime})
		s.mu.Unlock()
		return
	}
	if confirmedExit && failedPID > 0 {
		removePID = failedPID
	}
	blob := err.Error() + "\n" + strings.Join(s.startLogs, "\n")
	if !s.opts.Launch.SkipUserPlugins && !s.skippedOnce && looksLikePluginTreeFailure(blob) {
		if persist := s.opts.OnPluginRecovery; persist != nil {
			logsCopy := append([]string(nil), s.startLogs...)
			s.mu.Unlock()
			saveErr := persist(err.Error(), logsCopy)
			s.mu.Lock()
			if s.gen != gen || s.recoveryCancelled {
				s.mu.Unlock()
				return
			}
			if saveErr != nil {
				s.setLocked(Status{State: Failed, Err: fmt.Errorf("plugin recovery could not be saved: %w", saveErr), Source: source, RuntimeFailure: runtime})
				s.mu.Unlock()
				return
			}
		}
		s.opts.Launch.SkipUserPlugins = true
		s.opts.Prepare.SkipUserPlugins = true
		s.attemptRecovery = true
		s.skippedOnce = true
		next := s.nextGenLocked()
		s.recoveryActive, s.recoveryQueued = true, true
		s.setLocked(Status{State: Starting, Err: err, Source: source})
		s.mu.Unlock()
		s.log("plugin tree failed; retrying with --skip-user-plugins", next)
		go s.run(next)
		return
	}
	delay, retry := policy.retryDelay(s.attempt)
	if !retry {
		s.setLocked(Status{State: Failed, Err: err, Source: source, RuntimeFailure: runtime})
		s.mu.Unlock()
		return
	}
	s.attempt++
	attempt := s.attempt
	next := s.nextGenLocked()
	s.recoveryActive, s.recoveryQueued = true, true
	s.setLocked(Status{State: Starting, Err: err, Source: source})
	s.restartTimer = time.AfterFunc(delay, func() { s.run(next) })
	s.mu.Unlock()
	s.log(fmt.Sprintf("restart %d/%d in %s", attempt, policy.MaxAttempts, delay), next)
}

// progressInterval caps Starting progress notifications at five a second. A
// Host can print hundreds of lines while it loads plugins; each notification
// re-reads the log and repaints the boot page, so per-line delivery made the
// log, not the Host, the startup's cost.
const progressInterval = 200 * time.Millisecond

// notifyProgressLocked schedules one non-essential Starting notification,
// merging every line that arrives before it fires. State changes still go
// through setLocked immediately. Caller holds s.mu.
func (s *Supervisor) notifyProgressLocked() {
	if s.progressPending || s.opts.OnChange == nil {
		return
	}
	s.progressPending = true
	wait := max(0, progressInterval-time.Since(s.progressAt))
	time.AfterFunc(wait, func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.progressPending = false
		s.progressAt = time.Now()
		if s.status.State == Starting {
			s.enqueueNotifyLocked(s.status, false)
		}
	})
}
