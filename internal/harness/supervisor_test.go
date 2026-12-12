package harness

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"whaleisle/internal/harness/installctrl"
	"whaleisle/internal/paths"
)

// TestMain lets the test binary stand in for dsh: with FAKE_DSH set it
// serves the launch-token handshake on the --port it is given.
func TestMain(m *testing.M) {
	switch os.Getenv("FAKE_DSH") {
	case "hold":
		time.Sleep(time.Hour)
		return
	case "serve", "flap", "runtimecrash":
		fakeDsh()
		return
	case "leak":
		startStdoutLeaker()
		fakeDsh()
		return
	case "leaker":
		time.Sleep(time.Hour)
		return
	case "earlyparent":
		exe, err := os.Executable()
		if err != nil {
			os.Exit(4)
		}
		gc := exec.Command(exe)
		gc.Env = append(os.Environ(), "FAKE_DSH=leaker")
		if err := gc.Start(); err != nil {
			os.Exit(5)
		}
		if pidFile := os.Getenv("FAKE_DSH_GRANDCHILD_PID"); pidFile != "" {
			_ = os.WriteFile(pidFile, []byte(strconv.Itoa(gc.Process.Pid)), 0o600)
		}
		os.Exit(2)
	case "crash":
		fmt.Println("boom")
		os.Exit(3)
	case "trailinglogs":
		fmt.Println("trailing line one")
		fmt.Println("trailing line two")
		fmt.Print("plugin tree failed to load\n")
		os.Exit(2)
	case "plugintree":
		for _, a := range os.Args {
			if a == "--skip-user-plugins" {
				fakeDsh()
				return
			}
		}
		fmt.Println("plugin tree failed to load")
		os.Exit(2)
	}
	release, err := isolateProfile()
	if err != nil {
		fmt.Fprintln(os.Stderr, "isolate test profile:", err)
		os.Exit(1)
	}
	code := m.Run()
	release()
	os.Exit(code)
}

// isolateProfile points the tests at a throwaway profile before any of them
// run. Every capability check here hashes artifacts through
// paths.UserDataDir(), which falls back to the user's real data directory, so a
// test that does not isolate the profile would write the machine it runs on.
func isolateProfile() (release func(), err error) {
	if strings.TrimSpace(os.Getenv(paths.EnvUserData)) != "" {
		return func() {}, nil
	}
	dir, err := os.MkdirTemp("", "whaleisle-harness-profile-")
	if err != nil {
		return nil, err
	}
	if err = os.Setenv(paths.EnvUserData, dir); err != nil {
		return nil, err
	}
	return func() { _ = os.RemoveAll(dir) }, nil
}

func fakeDsh() {
	if marker := os.Getenv("FAKE_DSH_WORKSPACE_MARKER"); marker != "" {
		cwd, err := os.Getwd()
		if err != nil {
			fmt.Println("cwd:", err)
			os.Exit(1)
		}
		raw, _ := json.Marshal(map[string]string{"cwd": cwd})
		if err := os.WriteFile(marker, raw, 0600); err != nil {
			fmt.Println("cwd marker:", err)
			os.Exit(1)
		}
	}
	var host, port string
	for i, a := range os.Args {
		switch a {
		case "--host":
			host = os.Args[i+1]
		case "--port":
			port = os.Args[i+1]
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
			switch os.Getenv("FAKE_DSH") {
			case "flap":
				// Allow the successful handshake to complete before dying online.
				time.AfterFunc(200*time.Millisecond, func() { os.Exit(3) })
			case "runtimecrash":
				// Allow the successful handshake to complete, then emit trailing
				// crash lines immediately before exiting.
				time.AfterFunc(100*time.Millisecond, func() {
					fmt.Println("runtime crash detail one")
					fmt.Println("runtime crash detail two")
					os.Exit(3)
				})
			}
			return
		}
		w.WriteHeader(http.StatusUnauthorized)
	})
	fmt.Printf("dsh web: http://%s/?token=secret\n", l.Addr())
	http.Serve(l, mux)
}

func supervisorFor(t *testing.T, mode string, opts Options) *Supervisor {
	t.Helper()
	t.Setenv("FAKE_DSH", mode)
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	opts.Launch = LaunchOptions{DshBin: exe, Host: "127.0.0.1", Port: 47900, Home: t.TempDir()}
	return New(opts)
}

func waitFor(t *testing.T, s *Supervisor, want State) Status {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if st := s.Status(); st.State == want {
			return st
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("state %v, want %v; logs:\n%s", s.Status().State, want, strings.Join(s.Logs(), "\n"))
	return Status{}
}

func TestStartRedeemsCookieAndStops(t *testing.T) {
	s := supervisorFor(t, "serve", Options{})
	s.Start()
	st := waitFor(t, s, Ready)
	if st.Endpoint.Cookie != "dsh-auth-x=v1.ok" || !strings.HasPrefix(st.Endpoint.Origin, "http://127.0.0.1:") {
		t.Fatalf("endpoint %+v", st.Endpoint)
	}
	for _, line := range s.Logs() {
		if strings.Contains(line, "secret") {
			t.Fatalf("launch token leaked into the log: %q", line)
		}
	}
	stopStart := time.Now()
	s.Stop()
	// Reaching stopGrace means the first terminate left the child running.
	if took := time.Since(stopStart); took >= stopGrace {
		t.Fatalf("Stop took %s; the first terminate did not end the child", took)
	}
	if st := s.Status(); st.State != Stopped {
		t.Fatalf("after Stop: %v", st.State)
	}
	if _, err := http.Get(st.Endpoint.Origin); err == nil {
		t.Fatal("child still serving after Stop")
	}
}

func TestCrashRestartsThenFails(t *testing.T) {
	s := supervisorFor(t, "crash", Options{AutoRestart: true, MaxAttempts: 2, BaseDelay: 10 * time.Millisecond})
	s.Start()
	st := waitFor(t, s, Failed)
	if st.Attempt != 2 || st.Err == nil {
		t.Fatalf("status %+v", st)
	}
	restarts := 0
	for _, line := range s.Logs() {
		if strings.HasPrefix(line, "restart ") {
			restarts++
		}
	}
	if restarts != 2 {
		t.Fatalf("%d restarts; logs:\n%s", restarts, strings.Join(s.Logs(), "\n"))
	}
}

func TestPluginTreeRetrySkipsUserPlugins(t *testing.T) {
	s := supervisorFor(t, "plugintree", Options{})
	s.Start()
	st := waitFor(t, s, Ready)
	if st.Endpoint.Cookie != "dsh-auth-x=v1.ok" {
		t.Fatalf("endpoint %+v", st.Endpoint)
	}
	found := false
	for _, line := range s.Logs() {
		if strings.Contains(line, "--skip-user-plugins") || strings.Contains(line, "retrying with --skip-user-plugins") {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("expected skip retry; logs:\n%s", strings.Join(s.Logs(), "\n"))
	}
	s.Stop()
}

func TestParseReady(t *testing.T) {
	url, ok := ParseReady("dsh web: http://127.0.0.1:3080/?token=abc")
	if !ok || url != "http://127.0.0.1:3080/?token=abc" {
		t.Fatalf("got %q %v", url, ok)
	}
	if _, ok := ParseReady("compiling profile"); ok {
		t.Fatal("matched a non-ready line")
	}
}

func TestRedeemWithoutTokenIsOpen(t *testing.T) {
	ep, err := Redeem(context.Background(), http.DefaultClient, "http://127.0.0.1:1/")
	if err != nil || ep.Cookie != "" || ep.Origin != "http://127.0.0.1:1" {
		t.Fatalf("got %+v %v", ep, err)
	}
}

func assertInstallControlActive(t *testing.T, srv *installctrl.Server) {
	t.Helper()
	var baseURL, token string
	for _, kv := range srv.Env() {
		k, v, ok := strings.Cut(kv, "=")
		if !ok {
			continue
		}
		if k == installctrl.EnvURL {
			baseURL = v
		}
		if k == installctrl.EnvToken {
			token = v
		}
	}
	if baseURL == "" || token == "" {
		t.Fatalf("installctrl env missing credentials: %v", srv.Env())
	}
	for _, tc := range []struct {
		path string
		body string
	}{
		{path: "/install", body: `{"spec":"github:acme/widget"}`},
		{path: "/desktop/project", body: `{"action":"ping"}`},
	} {
		req, err := http.NewRequest(http.MethodPost, baseURL+tc.path, bytes.NewBufferString(tc.body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("%s request failed: %v", tc.path, err)
		}
		var decoded map[string]any
		decodeErr := json.NewDecoder(resp.Body).Decode(&decoded)
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK || decodeErr != nil {
			t.Fatalf("%s status=%d decodeErr=%v body=%v", tc.path, resp.StatusCode, decodeErr, decoded)
		}
		if decoded["ok"] != true {
			t.Fatalf("%s expected ok=true, got %v", tc.path, decoded)
		}
	}
}

func TestInstallControlSurvivesAutoRestartAndManualRetry(t *testing.T) {
	makeInstall := func() *installctrl.Server {
		return installctrl.New(installctrl.Options{
			InstallContext: func(ctx context.Context, spec string, _ installctrl.InstallOpts) installctrl.Result {
				if err := ctx.Err(); err != nil {
					return installctrl.Result{OK: false, Spec: spec, Error: err.Error()}
				}
				return installctrl.Result{OK: true, Spec: spec}
			},
			Project: func(ctx context.Context, _ map[string]any) map[string]any {
				if err := ctx.Err(); err != nil {
					return map[string]any{"ok": false, "error": err.Error()}
				}
				return map[string]any{"ok": true}
			},
		})
	}

	t.Run("PluginTreeAutoRestart", func(t *testing.T) {
		srv := makeInstall()
		s := supervisorFor(t, "plugintree", Options{Install: srv})
		defer s.Stop()
		s.Start()
		waitFor(t, s, Ready)
		assertInstallControlActive(t, srv)
	})

	t.Run("CrashFailureThenManualStart", func(t *testing.T) {
		srv := makeInstall()
		s := supervisorFor(t, "crash", Options{
			AutoRestart: true,
			MaxAttempts: 1,
			BaseDelay:   10 * time.Millisecond,
			Install:     srv,
		})
		defer s.Stop()
		s.Start()
		waitFor(t, s, Failed)

		t.Setenv("FAKE_DSH", "serve")
		s.Start()
		waitFor(t, s, Ready)
		assertInstallControlActive(t, srv)
	})
}

type delayedAfterExitReader struct {
	r      io.Reader
	exited <-chan struct{}
	delay  time.Duration
	once   sync.Once
}

func (d *delayedAfterExitReader) Read(p []byte) (int, error) {
	d.once.Do(func() {
		<-d.exited
		if d.delay > 0 {
			time.Sleep(d.delay)
		}
	})
	return d.r.Read(p)
}

type delayedAfterFirstReadReader struct {
	r       io.Reader
	exited  <-chan struct{}
	delay   time.Duration
	readOne bool
	delayed bool
}

func (d *delayedAfterFirstReadReader) Read(p []byte) (int, error) {
	if !d.readOne {
		d.readOne = true
		return d.r.Read(p)
	}
	if !d.delayed {
		d.delayed = true
		<-d.exited
		if d.delay > 0 {
			time.Sleep(d.delay)
		}
	}
	return d.r.Read(p)
}

type blockingAfterExitReader struct {
	r       io.Reader
	exited  <-chan struct{}
	inDrain chan<- struct{}
	release <-chan struct{}
	once    sync.Once
}

func (b *blockingAfterExitReader) Read(p []byte) (int, error) {
	b.once.Do(func() {
		<-b.exited
		close(b.inDrain)
		<-b.release
	})
	return b.r.Read(p)
}

func readAllHostLogs(t *testing.T, userDataDir string) string {
	t.Helper()
	matches, err := filepath.Glob(filepath.Join(userDataDir, "logs", "host-*.log"))
	if err != nil {
		t.Fatalf("glob host logs: %v", err)
	}
	if len(matches) == 0 {
		t.Fatalf("no host-*.log files created under %s", filepath.Join(userDataDir, "logs"))
	}
	var sb strings.Builder
	for _, m := range matches {
		raw, err := os.ReadFile(m)
		if err != nil {
			t.Fatalf("read %s: %v", m, err)
		}
		sb.Write(raw)
		sb.WriteByte('\n')
	}
	return sb.String()
}

func TestPluginTreeRetryWaitsForPipeDrainAfterExit(t *testing.T) {
	userData := t.TempDir()
	t.Setenv(paths.EnvUserData, userData)

	captured := make(chan []string, 1)
	s := supervisorFor(t, "plugintree", Options{
		OnPluginRecovery: func(_ string, logs []string) error {
			captured <- append([]string(nil), logs...)
			return nil
		},
	})
	var launches atomic.Int32
	s.wrapPipeReader = func(r io.Reader, exited <-chan struct{}) io.Reader {
		if launches.Add(1) == 1 {
			return &delayedAfterExitReader{r: r, exited: exited, delay: 50 * time.Millisecond}
		}
		return r
	}

	s.Start()
	st := waitFor(t, s, Ready)
	if !st.Recovery || st.Endpoint.Cookie != "dsh-auth-x=v1.ok" {
		t.Fatalf("expected recovery Ready, got %+v", st)
	}

	select {
	case logs := <-captured:
		if !strings.Contains(strings.Join(logs, "\n"), "plugin tree failed to load") {
			t.Fatalf("OnPluginRecovery missing plugin failure line: %v", logs)
		}
	case <-time.After(time.Second):
		t.Fatal("OnPluginRecovery was not invoked")
	}

	joinedLogs := strings.Join(s.Logs(), "\n")
	for _, want := range []string{"plugin tree failed to load", "retrying with --skip-user-plugins"} {
		if !strings.Contains(joinedLogs, want) {
			t.Fatalf("supervisor logs missing %q:\n%s", want, joinedLogs)
		}
	}

	s.Stop()
	hostLog := readAllHostLogs(t, userData)
	if !strings.Contains(hostLog, "plugin tree failed to load") {
		t.Fatalf("host-*.log missing trailing plugin failure line:\n%s", hostLog)
	}
}

func TestUnexpectedExitDrainsTrailingLogsToMemoryAndHostLog(t *testing.T) {
	t.Run("StartupCrash", func(t *testing.T) {
		userData := t.TempDir()
		t.Setenv(paths.EnvUserData, userData)

		captured := make(chan []string, 1)
		s := supervisorFor(t, "trailinglogs", Options{
			OnPluginRecovery: func(_ string, logs []string) error {
				captured <- append([]string(nil), logs...)
				return errors.New("halt after capture")
			},
		})
		s.wrapPipeReader = func(r io.Reader, exited <-chan struct{}) io.Reader {
			return &delayedAfterExitReader{r: r, exited: exited, delay: 50 * time.Millisecond}
		}

		s.Start()
		waitFor(t, s, Failed)

		wantLines := []string{"trailing line one", "trailing line two", "plugin tree failed to load"}
		select {
		case logs := <-captured:
			joined := strings.Join(logs, "\n")
			for _, want := range wantLines {
				if !strings.Contains(joined, want) {
					t.Fatalf("OnPluginRecovery missing %q in:\n%s", want, joined)
				}
			}
		case <-time.After(time.Second):
			t.Fatal("OnPluginRecovery was not invoked")
		}

		allLogs := strings.Join(s.Logs(), "\n")
		startLogs := strings.Join(s.CurrentStartLogs(), "\n")
		hostLog := readAllHostLogs(t, userData)
		for _, want := range wantLines {
			if !strings.Contains(allLogs, want) {
				t.Fatalf("s.Logs() missing %q:\n%s", want, allLogs)
			}
			if !strings.Contains(startLogs, want) {
				t.Fatalf("s.CurrentStartLogs() missing %q:\n%s", want, startLogs)
			}
			if !strings.Contains(hostLog, want) {
				t.Fatalf("host-*.log missing %q:\n%s", want, hostLog)
			}
		}
	})

	t.Run("RuntimeCrashAfterReady", func(t *testing.T) {
		userData := t.TempDir()
		t.Setenv(paths.EnvUserData, userData)

		s := supervisorFor(t, "runtimecrash", Options{})
		s.wrapPipeReader = func(r io.Reader, exited <-chan struct{}) io.Reader {
			return &delayedAfterFirstReadReader{r: r, exited: exited, delay: 50 * time.Millisecond}
		}

		s.Start()
		waitFor(t, s, Ready)
		st := waitFor(t, s, Failed)
		if !st.RuntimeFailure {
			t.Fatalf("expected RuntimeFailure=true, got %+v", st)
		}

		wantLines := []string{"runtime crash detail one", "runtime crash detail two"}
		allLogs := strings.Join(s.Logs(), "\n")
		startLogs := strings.Join(s.CurrentStartLogs(), "\n")
		hostLog := readAllHostLogs(t, userData)
		for _, want := range wantLines {
			if !strings.Contains(allLogs, want) {
				t.Fatalf("s.Logs() missing %q:\n%s", want, allLogs)
			}
			if !strings.Contains(startLogs, want) {
				t.Fatalf("s.CurrentStartLogs() missing %q:\n%s", want, startLogs)
			}
			if !strings.Contains(hostLog, want) {
				t.Fatalf("host-*.log missing %q:\n%s", want, hostLog)
			}
		}
	})
}

func TestStopAndCancelRecoveryAbortDrainWaitPromptly(t *testing.T) {
	t.Run("StopDuringDrain", func(t *testing.T) {
		inDrain := make(chan struct{})
		release := make(chan struct{})
		t.Cleanup(func() { close(release) })

		s := supervisorFor(t, "crash", Options{})
		s.wrapPipeReader = func(r io.Reader, exited <-chan struct{}) io.Reader {
			return &blockingAfterExitReader{r: r, exited: exited, inDrain: inDrain, release: release}
		}

		s.Start()
		select {
		case <-inDrain:
		case <-time.After(5 * time.Second):
			t.Fatal("child never reached post-exit drain wait")
		}

		start := time.Now()
		s.Stop()
		if took := time.Since(start); took >= stopDrainGrace/2 {
			t.Fatalf("Stop took %s; blocked on pipe drain", took)
		}
		if st := s.Status(); st.State != Stopped {
			t.Fatalf("after Stop: %+v", st)
		}
	})

	t.Run("CancelRecoveryDuringDrain", func(t *testing.T) {
		inDrain := make(chan struct{})
		release := make(chan struct{})
		t.Cleanup(func() { close(release) })

		s := supervisorFor(t, "crash", Options{
			AutoRestart: true,
			MaxAttempts: 2,
			BaseDelay:   5 * time.Millisecond,
		})
		var launches atomic.Int32
		s.wrapPipeReader = func(r io.Reader, exited <-chan struct{}) io.Reader {
			if launches.Add(1) == 2 {
				return &blockingAfterExitReader{r: r, exited: exited, inDrain: inDrain, release: release}
			}
			return r
		}

		s.Start()
		select {
		case <-inDrain:
		case <-time.After(5 * time.Second):
			t.Fatal("retry attempt never reached post-exit drain wait")
		}

		start := time.Now()
		st := s.CancelRecovery()
		if took := time.Since(start); took >= stopDrainGrace/2 {
			t.Fatalf("CancelRecovery took %s; blocked on pipe drain", took)
		}
		if st.State != Failed || !st.RecoveryCancelled {
			t.Fatalf("CancelRecovery status = %+v", st)
		}
	})
}
