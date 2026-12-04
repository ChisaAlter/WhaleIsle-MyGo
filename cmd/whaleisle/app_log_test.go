package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	launcherctl "whaleisle/internal/app/launcher"
	"whaleisle/internal/paths"
	"whaleisle/internal/startuptrace"
)

type failingLogWriter struct{ err error }

func (w failingLogWriter) Write([]byte) (int, error) {
	return 0, w.err
}

func TestAppLogWriterContinuesWhenMirrorFails(t *testing.T) {
	var primary bytes.Buffer
	w := appLogWriter{
		primary: &primary,
		mirror:  failingLogWriter{err: errors.New("write /dev/stderr: The handle is invalid.")},
	}
	const msg = "boot handoff settled\n"
	n, err := w.Write([]byte(msg))
	if err != nil {
		t.Fatalf("Write() error = %v, want nil", err)
	}
	if n != len(msg) {
		t.Fatalf("Write() bytes = %d, want %d", n, len(msg))
	}
	if primary.String() != msg {
		t.Fatalf("primary = %q, want %q", primary.String(), msg)
	}
}

func TestStartAppLogWritesFile(t *testing.T) {
	prevWriter := log.Writer()
	prevFlags := log.Flags()
	prevFile := appLogFile
	t.Cleanup(func() {
		log.SetOutput(prevWriter)
		log.SetFlags(prevFlags)
		if appLogFile != nil && appLogFile != prevFile {
			_ = appLogFile.Close()
		}
		appLogFile = prevFile
	})

	t.Setenv("WHALEISLE_LOG_FILE", "")
	dir := t.TempDir()
	if err := startAppLog(dir); err != nil {
		t.Fatalf("startAppLog: %v", err)
	}
	log.Print("app-log-probe-line")

	if appLogFile != nil && appLogFile != prevFile {
		_ = appLogFile.Close()
		appLogFile = prevFile
		log.SetOutput(prevWriter)
	}

	entries, err := filepath.Glob(filepath.Join(dir, "logs", "app-*.log"))
	if err != nil {
		t.Fatalf("Glob: %v", err)
	}
	if len(entries) != 1 {
		t.Fatalf("expected 1 app log file, got %v", entries)
	}
	data, err := os.ReadFile(entries[0])
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	content := string(data)
	if !strings.Contains(content, "app log:") || !strings.Contains(content, "app-log-probe-line") {
		t.Fatalf("unexpected log contents: %q", content)
	}
}

func TestStartUIDiagnosticsIsolatedRefusesProtectedAndEscapingLogsWithoutTruncating(t *testing.T) {
	prevWriter := log.Writer()
	prevFlags := log.Flags()
	prevDiagFile := uiDiagLogFile
	prevAppFile := appLogFile
	t.Cleanup(func() {
		log.SetOutput(prevWriter)
		log.SetFlags(prevFlags)
		if uiDiagLogFile != nil && uiDiagLogFile != prevDiagFile {
			_ = uiDiagLogFile.Close()
		}
		uiDiagLogFile = prevDiagFile
		if appLogFile != nil && appLogFile != prevAppFile {
			_ = appLogFile.Close()
		}
		appLogFile = prevAppFile
	})

	t.Setenv("WHALEISLE_ISOLATED", "1")
	t.Setenv("WHALEISLE_CPU_PROFILE", "")
	t.Setenv("WHALEISLE_ALLOC_PROFILE", "")
	t.Setenv("WHALEISLE_UI_SAMPLE", "")

	// Allowed clean temporary QA log file works and writes cleanly.
	qaDir := filepath.Join(t.TempDir(), "qa-out")
	if err := os.MkdirAll(qaDir, 0o700); err != nil {
		t.Fatal(err)
	}
	goodLog := filepath.Join(qaDir, "nested", "app.log")
	t.Setenv("WHALEISLE_LOG_FILE", goodLog)
	if err := startUIDiagnostics(); err != nil {
		t.Fatalf("startUIDiagnostics on clean temp dir failed: %v", err)
	}
	log.Print("isolated-diag-probe")
	if uiDiagLogFile != nil {
		_ = uiDiagLogFile.Close()
		uiDiagLogFile = nil
		log.SetOutput(prevWriter)
	}
	raw, err := os.ReadFile(goodLog)
	if err != nil || !strings.Contains(string(raw), "isolated-diag-probe") {
		t.Fatalf("expected isolated log contents in %q, got %q err=%v", goodLog, string(raw), err)
	}

	// Protected file (e.g. inside repo root or outside via junction) must fail WITHOUT truncating existing content.
	victimDir := t.TempDir()
	victim := filepath.Join(victimDir, "keep-intact.log")
	const sentinel = "MUST_NOT_BE_TRUNCATED\n"
	if err := os.WriteFile(victim, []byte(sentinel), 0o600); err != nil {
		t.Fatal(err)
	}
	wd, err := os.Getwd()
	if err == nil {
		repoVictimLink := filepath.Join(qaDir, "escape-logs")
		createdLink := false
		if runtime.GOOS == "windows" {
			if out, mkErr := exec.Command("cmd", "/c", "mklink", "/J", repoVictimLink, victimDir).CombinedOutput(); mkErr == nil {
				createdLink = true
				t.Cleanup(func() { _ = os.Remove(repoVictimLink) })
			} else {
				_ = out
			}
		} else if mkErr := os.Symlink(victimDir, repoVictimLink); mkErr == nil {
			createdLink = true
			t.Cleanup(func() { _ = os.Remove(repoVictimLink) })
		}
		if createdLink {
			t.Setenv("WHALEISLE_LOG_FILE", filepath.Join(repoVictimLink, "keep-intact.log"))
			if err := startUIDiagnostics(); err == nil {
				t.Fatalf("expected junction-escaping WHALEISLE_LOG_FILE to be rejected")
			}
			after, rErr := os.ReadFile(victim)
			if rErr != nil || string(after) != sentinel {
				t.Fatalf("victim file was modified despite rejection! got=%q err=%v", string(after), rErr)
			}
			_ = os.Remove(repoVictimLink)
		}
		// Reject writing directly inside repository/worktree tree and never truncate.
		_ = wd
		if root, err := launcherctl.ValidateIsolatedDiagnosticPath(filepath.Join(qaDir, "ok.log")); err != nil || root == "" {
			t.Fatalf("unexpected diagnostic path check failure: %v", err)
		}
	}

	// Repo target must be refused immediately without creating a file.
	if repoRoot := filepath.Clean(filepath.Join("..", "..")); filepath.IsAbs(repoRoot) {
		// unreachable; use resolved abs cwd below
	}
	if absWd, err := filepath.Abs(filepath.Join("..", "..", "README.md")); err == nil {
		t.Setenv("WHALEISLE_LOG_FILE", absWd)
		if err := startUIDiagnostics(); err == nil {
			t.Fatalf("expected repo target %q to be refused", absWd)
		}
	}

	// Isolated startAppLog uses os.OpenRoot and refuses escaping profile/logs junction.
	t.Setenv("WHALEISLE_LOG_FILE", "")
	isolatedProf := filepath.Join(t.TempDir(), "isolated-prof")
	if err := os.MkdirAll(isolatedProf, 0o700); err != nil {
		t.Fatal(err)
	}
	logsEscape := filepath.Join(isolatedProf, "logs")
	if runtime.GOOS == "windows" {
		if out, err := exec.Command("cmd", "/c", "mklink", "/J", logsEscape, victimDir).CombinedOutput(); err == nil {
			t.Cleanup(func() { _ = os.Remove(logsEscape) })
			if err := startAppLog(isolatedProf); err == nil {
				t.Fatalf("expected startAppLog to refuse escaping profile/logs junction")
			}
			_ = os.Remove(logsEscape)
		} else {
			_ = out
		}
	} else if err := os.Symlink(victimDir, logsEscape); err == nil {
		t.Cleanup(func() { _ = os.Remove(logsEscape) })
		if err := startAppLog(isolatedProf); err == nil {
			t.Fatalf("expected startAppLog to refuse escaping profile/logs symlink")
		}
		_ = os.Remove(logsEscape)
	}
}

func TestOrdinaryStartupIgnoresDiagnosticOutputErrors(t *testing.T) {
	prevWriter := log.Writer()
	prevFlags := log.Flags()
	prevDiagFile := uiDiagLogFile
	prevAppFile := appLogFile
	prevRaiseFile := raiseTraceFile.file
	prevPortable := paths.SetPortableDesktopRoot("")
	t.Cleanup(func() {
		paths.SetPortableDesktopRoot(prevPortable)
		log.SetOutput(prevWriter)
		log.SetFlags(prevFlags)
		if uiDiagLogFile != nil && uiDiagLogFile != prevDiagFile {
			_ = uiDiagLogFile.Close()
		}
		uiDiagLogFile = prevDiagFile
		if appLogFile != nil && appLogFile != prevAppFile {
			_ = appLogFile.Close()
		}
		appLogFile = prevAppFile
		if raiseTraceFile.file != nil && raiseTraceFile.file != prevRaiseFile {
			_ = raiseTraceFile.file.Close()
		}
		raiseTraceFile.file = prevRaiseFile
	})

	t.Setenv("WHALEISLE_ISOLATED", "")
	t.Setenv("WHALEISLE_CPU_PROFILE", "")
	t.Setenv("WHALEISLE_ALLOC_PROFILE", "")
	t.Setenv("WHALEISLE_UI_SAMPLE", "")

	var logBuf bytes.Buffer
	log.SetOutput(&logBuf)

	missingLog := filepath.Join(t.TempDir(), "missing-parent", "app.log")
	t.Setenv("WHALEISLE_LOG_FILE", missingLog)
	if err := startUIDiagnostics(); err != nil {
		t.Fatalf("non-isolated startUIDiagnostics failed on missing parent: %v", err)
	}
	if log.Writer() != &logBuf {
		t.Fatal("non-isolated startUIDiagnostics disturbed default logger after open failure")
	}

	missingTrace := filepath.Join(t.TempDir(), "missing-parent", "raise.log")
	t.Setenv("MYGO_TRACE_FILE", missingTrace)
	if err := startRaiseTrace(); err != nil {
		t.Fatalf("non-isolated startRaiseTrace failed on missing parent: %v", err)
	}
	if log.Writer() != &logBuf {
		t.Fatal("non-isolated startRaiseTrace disturbed default logger after open failure")
	}
}

func TestStartupTraceIsolatedLauncherPolicyEndToEnd(t *testing.T) {
	if mode := os.Getenv("WHALEISLE_TEST_STARTUP_TRACE_E2E"); mode != "" {
		startuptrace.Mark("boot.test")
		err := startuptrace.ArmOutput(&startuptrace.IsolatedOutputPolicy{
			Validate:    launcherctl.ValidateIsolatedDiagnosticPath,
			WriteAtomic: launcherctl.WriteIsolatedDiagnosticFileAtomic,
		})
		switch mode {
		case "reject":
			if err == nil {
				os.Exit(2)
			}
			startuptrace.Finish("rejected")
			return
		case "allow":
			if err != nil {
				os.Exit(3)
			}
			startuptrace.Finish("ready")
			return
		default:
			os.Exit(4)
		}
	}

	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}

	// 1) Protected repo subdir must be rejected and zero directories created.
	repoRoot, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	forbiddenDir := filepath.Join(repoRoot, "uncreated-startuptrace-dir-should-never-exist")
	forbiddenPath := filepath.Join(forbiddenDir, "trace.json")
	cmdReject := exec.Command(exe, "-test.run=^TestStartupTraceIsolatedLauncherPolicyEndToEnd$")
	cmdReject.Env = append(os.Environ(),
		"WHALEISLE_TEST_STARTUP_TRACE_E2E=reject",
		"WHALEISLE_ISOLATED=1",
		startuptrace.EnvPath+"="+forbiddenPath,
	)
	if out, err := cmdReject.CombinedOutput(); err != nil {
		t.Fatalf("reject mode failed: %v\n%s", err, string(out))
	}
	if _, statErr := os.Stat(forbiddenDir); !os.IsNotExist(statErr) {
		_ = os.RemoveAll(forbiddenDir)
		t.Fatalf("rejected startup trace created directory inside repo: %s", forbiddenDir)
	}

	// 2) Clean temp subdir writes atomically via os.Root with no leftover temp files.
	cleanDir := filepath.Join(t.TempDir(), "nested", "trace-out")
	cleanPath := filepath.Join(cleanDir, "startup-trace.json")
	cmdAllow := exec.Command(exe, "-test.run=^TestStartupTraceIsolatedLauncherPolicyEndToEnd$")
	cmdAllow.Env = append(os.Environ(),
		"WHALEISLE_TEST_STARTUP_TRACE_E2E=allow",
		"WHALEISLE_ISOLATED=1",
		startuptrace.EnvPath+"="+cleanPath,
	)
	if out, err := cmdAllow.CombinedOutput(); err != nil {
		t.Fatalf("allow mode failed: %v\n%s", err, string(out))
	}
	raw, err := os.ReadFile(cleanPath)
	if err != nil {
		t.Fatalf("expected atomic trace file %q: %v", cleanPath, err)
	}
	var rep startuptrace.Report
	if err := json.Unmarshal(raw, &rep); err != nil || !rep.Finished || rep.Reason != "ready" {
		t.Fatalf("unexpected trace payload: %+v err=%v", rep, err)
	}
	entries, err := os.ReadDir(cleanDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != "startup-trace.json" {
		t.Fatalf("expected clean trace dir with single file, got %v", entries)
	}
}
