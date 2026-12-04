package main

import (
	"bufio"
	"fmt"
	"log"
	"os"
	"runtime"
	"runtime/pprof"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	launcherctl "whaleisle/internal/app/launcher"
	"whaleisle/internal/startuptrace"
	"whaleisle/internal/store/session"
)

// ui_diagnostics.go holds the opt-in diagnostics used to hunt UI-thread stalls.
// Every hook is inert unless its environment variable is set, so normal runs pay
// one getenv each and nothing else.
//
//	WHALEISLE_LOG_FILE         redirect the process log (std log package) to a file
//	WHALEISLE_CPU_PROFILE      write a pprof CPU profile to a file
//	   _DELAY seconds before it starts (default 0), _SECONDS how long (default 120)
//	WHALEISLE_UI_SAMPLE        sample goroutine 1's stack into a file
//	   _SAMPLE_MS sampling interval in milliseconds (default 250)
var (
	uiDiagFrames         atomic.Int64
	uiDiagLastFrameNs    atomic.Int64
	uiDiagSlowFrames     atomic.Int64
	uiDiagRefreshHits    atomic.Int64
	uiDiagRefreshNil     atomic.Int64
	uiDiagWorkspaceReady atomic.Bool
)

func uiDiagSeconds(name string, fallback int) int {
	raw := strings.TrimSpace(os.Getenv(name))
	if raw == "" {
		return fallback
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < 0 {
		return fallback
	}
	return n
}

func openDiagnosticOutputFile(path string, flag int, perm os.FileMode) (*os.File, error) {
	if launcherctl.IsolatedDesktopRun() {
		f, _, err := launcherctl.OpenIsolatedDiagnosticFile(path, flag, perm)
		return f, err
	}
	return os.OpenFile(path, flag, perm)
}

var uiDiagLogFile *os.File

// startUIDiagnostics installs the hooks named by the environment. It is called
// once from main after isolated profile containment has been validated.
func startUIDiagnostics() error {
	if path := strings.TrimSpace(os.Getenv("WHALEISLE_LOG_FILE")); path != "" {
		f, err := openDiagnosticOutputFile(path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
		if err != nil {
			if launcherctl.IsolatedDesktopRun() {
				return fmt.Errorf("ui diagnostics: log file %q: %w", path, err)
			}
			log.Printf("ui diagnostics: log file %q: %v", path, err)
		} else {
			if uiDiagLogFile != nil {
				_ = uiDiagLogFile.Close()
			}
			uiDiagLogFile = f
			log.SetOutput(f)
			log.SetFlags(log.Ltime | log.Lmicroseconds)
		}
	}
	if path := strings.TrimSpace(os.Getenv("WHALEISLE_CPU_PROFILE")); path != "" {
		if launcherctl.IsolatedDesktopRun() {
			if _, err := launcherctl.ValidateIsolatedDiagnosticPath(path); err != nil {
				return fmt.Errorf("ui diagnostics: cpu profile %q: %w", path, err)
			}
		}
		delay := uiDiagSeconds("WHALEISLE_CPU_PROFILE_DELAY", 0)
		seconds := uiDiagSeconds("WHALEISLE_CPU_PROFILE_SECONDS", 120)
		go func() {
			if delay > 0 {
				time.Sleep(time.Duration(delay) * time.Second)
			}
			f, err := openDiagnosticOutputFile(path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
			if err != nil {
				log.Printf("ui diagnostics: cpu profile: %v", err)
				return
			}
			if err := pprof.StartCPUProfile(f); err != nil {
				log.Printf("ui diagnostics: cpu profile: %v", err)
				_ = f.Close()
				return
			}
			time.Sleep(time.Duration(seconds) * time.Second)
			pprof.StopCPUProfile()
			_ = f.Close()
			log.Printf("ui diagnostics: cpu profile written to %s after %ds", path, seconds)
		}()
	}
	if path := strings.TrimSpace(os.Getenv("WHALEISLE_ALLOC_PROFILE")); path != "" {
		if launcherctl.IsolatedDesktopRun() {
			if _, err := launcherctl.ValidateIsolatedDiagnosticPath(path); err != nil {
				return fmt.Errorf("ui diagnostics: alloc profile %q: %w", path, err)
			}
		}
		delay := uiDiagSeconds("WHALEISLE_ALLOC_PROFILE_DELAY", 60)
		go func() {
			time.Sleep(time.Duration(delay) * time.Second)
			f, err := openDiagnosticOutputFile(path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
			if err != nil {
				log.Printf("ui diagnostics: alloc profile: %v", err)
				return
			}
			_ = pprof.Lookup("allocs").WriteTo(f, 0)
			_ = f.Close()
			log.Printf("ui diagnostics: alloc profile written to %s", path)
		}()
	}
	if path := strings.TrimSpace(os.Getenv("WHALEISLE_UI_SAMPLE")); path != "" {
		if launcherctl.IsolatedDesktopRun() {
			if _, err := launcherctl.ValidateIsolatedDiagnosticPath(path); err != nil {
				return fmt.Errorf("ui diagnostics: ui sample %q: %w", path, err)
			}
		}
		interval := time.Duration(uiDiagSeconds("WHALEISLE_UI_SAMPLE_MS", 250)) * time.Millisecond
		if interval < 20*time.Millisecond {
			interval = 20 * time.Millisecond
		}
		go func() {
			f, err := openDiagnosticOutputFile(path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
			if err != nil {
				log.Printf("ui diagnostics: ui sample: %v", err)
				return
			}
			defer f.Close()
			w := bufio.NewWriterSize(f, 1<<20)
			defer w.Flush()
			start := time.Now()
			buf := make([]byte, 4<<20)
			ticker := time.NewTicker(interval)
			defer ticker.Stop()
			for range ticker.C {
				n := runtime.Stack(buf, true)
				frames := uiDiagFrames.Load()
				last := uiDiagLastFrameNs.Load()
				builds, hits := uiDiagSnapshotCounters()
				fmt.Fprintf(w, "=== t=%dms wall=%s frames=%d slowFrames=%d lastViewUs=%d snapBuilds=%d snapHits=%d refresh=%d refreshNilWin=%d\n%s\n",
					time.Since(start).Milliseconds(), time.Now().Format("15:04:05.000"), frames, uiDiagSlowFrames.Load(), last/1000, builds, hits, uiDiagRefreshHits.Load(), uiDiagRefreshNil.Load(),
					uiDiagGoroutineOne(string(buf[:n])))
				if trace := session.ViewTraceReport(); trace != "" {
					fmt.Fprintf(w, "### viewTrace\n%s\n", trace)
				}
				_ = w.Flush()
			}
		}()
	}
	return nil
}

// recordViewFrame records one mainView build for the sampler. It is deferred
// first in mainView so it covers the whole build, overlay included.
func recordViewFrame(start time.Time) {
	if uiDiagFrames.Add(1) == 1 {
		// This ends the first native view build, before engine layout/paint.
		// Keep that name precise: it is not a visible/presented frame latency.
		startuptrace.Mark("ui.first_view_built")
	}
	took := time.Since(start)
	uiDiagLastFrameNs.Store(int64(took))
	if took > 16*time.Millisecond {
		uiDiagSlowFrames.Add(1)
	}
	// The startup offer for minimal mode reads the same cost the sampler does,
	// so it never samples anything of its own.
	state.observeStartupSlowdown(took)
}

// recordStartupWorkspaceReady completes the startup trace only after the
// current store can operate on the workspace. Host readiness is a separate
// earlier milestone. Called by the existing store-change callback; no polling.
func (s *mainState) recordStartupWorkspaceReady(sessions *session.Store) {
	if sessions == nil {
		return
	}
	s.mu.Lock()
	current := s.sessions == sessions && s.dshMuxReady
	loading := s.coldLoading
	s.mu.Unlock()
	if !current || (!loading && (!startuptrace.Enabled() || uiDiagWorkspaceReady.Load())) {
		return
	}
	snapshot := sessions.Published()
	_ = snapshot
	baseline := sessions.WorkbenchBaseline()
	if loading && baseline {
		s.mu.Lock()
		if s.sessions == sessions && s.dshMuxReady && s.coldLoading {
			s.coldHandoffArmed = true
		}
		s.mu.Unlock()
	}
	if baseline && startuptrace.Enabled() && uiDiagWorkspaceReady.CompareAndSwap(false, true) {
		startuptrace.Mark("workspace.ready")
		startuptrace.Finish("ready")
	}
}

// uiDiagSnapshotCounters reports the session store's projected-versus-cached
// snapshots, so a frame that rebuilds every time is visible in the samples.
func uiDiagSnapshotCounters() (uint64, uint64) {
	state.mu.Lock()
	s := state.sessions
	state.mu.Unlock()
	if s == nil {
		return 0, 0
	}
	return s.SnapshotStats()
}

// uiDiagGoroutineOne returns the first 18 lines of goroutine 1's stack, which is
// the window thread: whatever it is inside when a ping waits is the answer.
func uiDiagGoroutineOne(all string) string {
	start := -1
	if strings.HasPrefix(all, "goroutine 1 ") {
		start = 0
	} else if i := strings.Index(all, "\ngoroutine 1 "); i >= 0 {
		start = i + 1
	}
	if start < 0 {
		return "(goroutine 1 not found)"
	}
	block := all[start:]
	if end := strings.Index(block, "\n\n"); end >= 0 {
		block = block[:end]
	}
	lines := strings.Split(block, "\n")
	if len(lines) > 18 {
		lines = lines[:18]
	}
	for i, line := range lines {
		lines[i] = strings.TrimSuffix(line, "\r")
	}
	return strings.Join(lines, "\n")
}
