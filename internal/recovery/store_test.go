package recovery

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestRestartAndConflictingInstance(t *testing.T) {
	dir := t.TempDir()
	a, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	b, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	err = a.Update(func(s *State) {
		s.Workspace = "/project"
		s.SelectedSession = "session-1"
		s.Layout = Layout{Sidebar: 300, Right: 450, RightOpen: true}
		s.Drafts = map[string]json.RawMessage{"session-1": json.RawMessage(`{"text":"unfinished draft"}`)}
		s.Files = json.RawMessage(`{"dirty":"unsaved buffer"}`)
	})
	if err != nil {
		t.Fatal(err)
	}
	if err = b.Update(func(s *State) { s.Workspace = "stale" }); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale writer: %v", err)
	}
	resumed, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	got := resumed.Snapshot()
	if got.Workspace != "/project" || got.SelectedSession != "session-1" || got.Layout.Sidebar != 300 || !bytes.Contains(got.Drafts["session-1"], []byte("unfinished")) || !bytes.Contains(got.Files, []byte("unsaved")) {
		t.Fatalf("resume lost state: %+v", got)
	}
	got.Drafts["session-1"][0] = 'x'
	if !json.Valid(resumed.Snapshot().Drafts["session-1"]) {
		t.Fatal("snapshot aliased")
	}
}

func assertValidLockOwnerDiagnostics(t *testing.T, lockPath string, wantPID int) {
	t.Helper()
	raw, err := os.ReadFile(lockPath)
	if err != nil {
		t.Fatalf("read lock diagnostics: %v", err)
	}
	var info lockOwnerInfo
	if err := json.Unmarshal(raw, &info); err != nil {
		t.Fatalf("invalid lock diagnostic payload %q: %v", raw, err)
	}
	if info.PID != wantPID {
		t.Fatalf("lock pid = %d, want %d", info.PID, wantPID)
	}
	if _, err := time.Parse(time.RFC3339Nano, info.CreatedAt); err != nil {
		t.Fatalf("invalid lock timestamp %q: %v", info.CreatedAt, err)
	}
}

func TestInvalidAndLockedFilesArePreserved(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, FileName)
	broken := []byte(`{"drafts": incomplete`)
	if err := os.WriteFile(path, broken, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(dir); err == nil {
		t.Fatal("corrupt file accepted")
	}
	got, _ := os.ReadFile(path)
	if !bytes.Equal(got, broken) {
		t.Fatal("corrupt original changed")
	}
	os.Remove(path)
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	release, err := acquireLock(path + ".lock")
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if err := s.Update(func(v *State) { v.Workspace = "blocked" }); !errors.Is(err, ErrBusy) {
		t.Fatalf("locked writer: %v", err)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("locked write changed disk")
	}
	if s.Snapshot().Workspace != "" {
		t.Fatal("failed write changed memory")
	}
}

func TestEmptyAndMalformedLockFileDoNotBlockUpdate(t *testing.T) {
	cases := []struct {
		name    string
		content []byte
	}{
		{name: "zero-byte", content: nil},
		{name: "truncated-json", content: []byte(`{"pid":`)},
		{name: "malformed-payload", content: []byte("not-json-at-all\n")},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			lockPath := filepath.Join(dir, FileName+".lock")
			if err := os.WriteFile(lockPath, tc.content, 0o600); err != nil {
				t.Fatal(err)
			}
			s, err := Open(dir)
			if err != nil {
				t.Fatal(err)
			}
			if err := s.Update(func(v *State) { v.Workspace = "/recovered-" + tc.name }); err != nil {
				t.Fatalf("Update blocked by %s lock file: %v", tc.name, err)
			}
			if got := s.Snapshot().Workspace; got != "/recovered-"+tc.name {
				t.Fatalf("workspace = %q, want %q", got, "/recovered-"+tc.name)
			}
			assertValidLockOwnerDiagnostics(t, lockPath, os.Getpid())
		})
	}
}

func TestLockFileContainsOwnerDiagnosticsAndRespectsErrBusy(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	lockPath := filepath.Join(dir, FileName+".lock")
	release, err := acquireLock(lockPath)
	if err != nil {
		t.Fatal(err)
	}
	released := false
	defer func() {
		if !released {
			release()
		}
	}()

	var rawBefore []byte
	if runtime.GOOS != "windows" {
		assertValidLockOwnerDiagnostics(t, lockPath, os.Getpid())
		rawBefore, err = os.ReadFile(lockPath)
		if err != nil {
			t.Fatal(err)
		}
	}

	if _, err := acquireLock(lockPath); !errors.Is(err, ErrBusy) {
		t.Fatalf("second acquireLock got %v, want ErrBusy", err)
	}
	if err := s.Update(func(v *State) { v.Workspace = "blocked" }); !errors.Is(err, ErrBusy) {
		t.Fatalf("Update while locked got %v, want ErrBusy", err)
	}
	if runtime.GOOS != "windows" {
		afterRaw, err := os.ReadFile(lockPath)
		if err != nil || !bytes.Equal(afterRaw, rawBefore) {
			t.Fatalf("lock diagnostics altered while busy: %q vs %q (%v)", afterRaw, rawBefore, err)
		}
	}

	release()
	released = true
	// Persistent lock file must remain on disk after release so inodes are never split.
	if _, err := os.Stat(lockPath); err != nil {
		t.Fatalf("lock file removed after release: %v", err)
	}
	assertValidLockOwnerDiagnostics(t, lockPath, os.Getpid())

	if err := s.Update(func(v *State) { v.Workspace = "/ok" }); err != nil {
		t.Fatalf("Update after release failed: %v", err)
	}
	assertValidLockOwnerDiagnostics(t, lockPath, os.Getpid())
}

func TestHelperRecoveryHoldLock(t *testing.T) {
	dir := os.Getenv("WHALEISLE_TEST_RECOVERY_HOLD_LOCK_DIR")
	if dir == "" {
		return
	}
	release, err := acquireLock(filepath.Join(dir, FileName+".lock"))
	if err != nil {
		fmt.Fprintf(os.Stderr, "acquireLock failed: %v\n", err)
		os.Exit(2)
	}
	defer release()
	fmt.Println("LOCKED")
	select {}
}

func TestKilledLockHolderReleasesOSLock(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(exe, "-test.run=^TestHelperRecoveryHoldLock$")
	cmd.Env = append(os.Environ(), "WHALEISLE_TEST_RECOVERY_HOLD_LOCK_DIR="+dir)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		}
	})

	ready := make(chan string, 1)
	go func() {
		scanner := bufio.NewScanner(stdout)
		if scanner.Scan() {
			ready <- scanner.Text()
			return
		}
		ready <- ""
	}()

	select {
	case line := <-ready:
		if line != "LOCKED" {
			t.Fatalf("child did not acquire lock (got %q, stderr=%q)", line, stderr.String())
		}
	case <-time.After(10 * time.Second):
		t.Fatalf("timed out waiting for child lock holder (stderr=%q)", stderr.String())
	}

	// While child holds the OS lock, Update must fail with ErrBusy without writing.
	if err := s.Update(func(v *State) { v.Workspace = "/blocked" }); !errors.Is(err, ErrBusy) {
		t.Fatalf("Update while child holds lock got %v, want ErrBusy", err)
	}
	if _, err := os.Stat(filepath.Join(dir, FileName)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("blocked Update created resume file: %v", err)
	}
	if s.Snapshot().Workspace != "" {
		t.Fatalf("blocked Update mutated memory: %q", s.Snapshot().Workspace)
	}

	// Killing the child must release the OS lock immediately without manual cleanup.
	if err := cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = cmd.Wait()

	if err := s.Update(func(v *State) { v.Workspace = "/after-crash" }); err != nil {
		t.Fatalf("Update after killing lock holder failed: %v", err)
	}
	if got := s.Snapshot().Workspace; got != "/after-crash" {
		t.Fatalf("workspace = %q, want /after-crash", got)
	}
	assertValidLockOwnerDiagnostics(t, filepath.Join(dir, FileName+".lock"), os.Getpid())
}

func TestHelperRecoveryConcurrentWorker(t *testing.T) {
	dir := os.Getenv("WHALEISLE_TEST_RECOVERY_WORKER_DIR")
	if dir == "" {
		return
	}
	iters, err := strconv.Atoi(os.Getenv("WHALEISLE_TEST_RECOVERY_WORKER_ITERS"))
	if err != nil || iters <= 0 {
		fmt.Fprintf(os.Stderr, "invalid worker iters: %v\n", err)
		os.Exit(2)
	}
	lockPath := filepath.Join(dir, FileName+".lock")
	markerPath := filepath.Join(dir, "critical-section.active")
	counterPath := filepath.Join(dir, "counter.txt")

	for i := 0; i < iters; i++ {
		var release func()
		deadline := time.Now().Add(15 * time.Second)
		for {
			release, err = acquireLock(lockPath)
			if err == nil {
				break
			}
			if !errors.Is(err, ErrBusy) {
				fmt.Fprintf(os.Stderr, "acquireLock unexpected error: %v\n", err)
				os.Exit(3)
			}
			if time.Now().After(deadline) {
				fmt.Fprintf(os.Stderr, "timed out waiting for lock at iter %d\n", i)
				os.Exit(4)
			}
			time.Sleep(time.Millisecond)
		}

		// Exclusive marker file proves no two processes enter the critical section simultaneously.
		marker, err := os.OpenFile(markerPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err != nil {
			release()
			fmt.Fprintf(os.Stderr, "mutual exclusion violated at iter %d: %v\n", i, err)
			os.Exit(5)
		}
		_ = marker.Close()

		count := 0
		if raw, err := os.ReadFile(counterPath); err == nil {
			count, _ = strconv.Atoi(strings.TrimSpace(string(raw)))
		}
		time.Sleep(time.Millisecond)
		if err := os.WriteFile(counterPath, []byte(strconv.Itoa(count+1)+"\n"), 0o600); err != nil {
			_ = os.Remove(markerPath)
			release()
			fmt.Fprintf(os.Stderr, "write counter failed: %v\n", err)
			os.Exit(6)
		}
		if err := os.Remove(markerPath); err != nil {
			release()
			fmt.Fprintf(os.Stderr, "remove marker failed: %v\n", err)
			os.Exit(7)
		}
		release()
	}
	os.Exit(0)
}

func TestCrossProcessMutualExclusionPreservesLockFile(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Update(func(v *State) { v.Workspace = "/init" }); err != nil {
		t.Fatal(err)
	}
	lockPath := filepath.Join(dir, FileName+".lock")
	lockInfoBefore, err := os.Stat(lockPath)
	if err != nil {
		t.Fatal(err)
	}

	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	const workers = 4
	const itersPerWorker = 10

	var wg sync.WaitGroup
	errs := make(chan error, workers)
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			cmd := exec.Command(exe, "-test.run=^TestHelperRecoveryConcurrentWorker$")
			cmd.Env = append(os.Environ(),
				"WHALEISLE_TEST_RECOVERY_WORKER_DIR="+dir,
				"WHALEISLE_TEST_RECOVERY_WORKER_ITERS="+strconv.Itoa(itersPerWorker),
			)
			out, err := cmd.CombinedOutput()
			if err != nil {
				errs <- fmt.Errorf("worker %d failed: %v\n%s", id, err, string(out))
			}
		}(w)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}

	raw, err := os.ReadFile(filepath.Join(dir, "counter.txt"))
	if err != nil {
		t.Fatal(err)
	}
	gotCount, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	if err != nil {
		t.Fatalf("parse counter %q: %v", string(raw), err)
	}
	if want := workers * itersPerWorker; gotCount != want {
		t.Fatalf("counter = %d, want %d", gotCount, want)
	}

	lockInfoAfter, err := os.Stat(lockPath)
	if err != nil {
		t.Fatalf("lock file missing after concurrent updates: %v", err)
	}
	if !os.SameFile(lockInfoBefore, lockInfoAfter) {
		t.Fatal("lock file inode changed; active lock was unlinked or replaced")
	}
}

func TestOpenInRootLockConfinement(t *testing.T) {
	dir := t.TempDir()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()

	s, err := OpenInRoot(dir, root)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Update(func(v *State) { v.Workspace = "/confined" }); err != nil {
		t.Fatalf("OpenInRoot Update failed: %v", err)
	}
	lockPath := filepath.Join(dir, FileName+".lock")
	assertValidLockOwnerDiagnostics(t, lockPath, os.Getpid())

	// Held OS lock must return ErrBusy for OpenInRoot as well.
	release, err := acquireLockAt(lockPath, root)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Update(func(v *State) { v.Workspace = "/busy" }); !errors.Is(err, ErrBusy) {
		release()
		t.Fatalf("OpenInRoot Update while locked got %v, want ErrBusy", err)
	}
	release()

	// Hard-linked lock file must be refused by OpenInRoot.
	linkPath := filepath.Join(dir, "extra-hardlink")
	if err := os.Link(lockPath, linkPath); err != nil {
		t.Skipf("os.Link unsupported in test environment: %v", err)
	}
	if err := s.Update(func(v *State) { v.Workspace = "/hardlinked" }); err == nil || errors.Is(err, ErrBusy) {
		t.Fatalf("expected hard-link refusal error, got %v", err)
	}
	if err := os.Remove(linkPath); err != nil {
		t.Fatal(err)
	}

	// Symlink lock file must be refused by OpenInRoot.
	if err := os.Remove(lockPath); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(t.TempDir(), "outside.lock")
	if err := os.WriteFile(outside, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, lockPath); err != nil {
		t.Skipf("os.Symlink unsupported in test environment: %v", err)
	}
	if err := s.Update(func(v *State) { v.Workspace = "/symlinked" }); err == nil || errors.Is(err, ErrBusy) {
		t.Fatalf("expected symlink refusal error, got %v", err)
	}
}
