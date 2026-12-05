package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	assistantctl "whaleisle/internal/app/assistant"
	launcherctl "whaleisle/internal/app/launcher"
	"whaleisle/internal/config"
	"whaleisle/internal/dsh"
	"whaleisle/internal/harness"
	"whaleisle/internal/paths"
	"whaleisle/internal/store/session"
	"whaleisle/internal/ui/i18n"
)

type lifecycleRoundTripFunc func(*http.Request) (*http.Response, error)

func (f lifecycleRoundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestSkillHubTimeoutAndLifecycleCancellation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		release := make(chan struct{})
		var releaseOnce sync.Once
		unblock := func() { releaseOnce.Do(func() { close(release) }) }
		defer unblock()

		var (
			mu       sync.Mutex
			callCtxs []context.Context
		)
		client := &dsh.Client{
			Endpoint: dsh.Endpoint{Origin: "http://owned-fixture.invalid"},
			HTTP: &http.Client{
				Transport: lifecycleRoundTripFunc(func(r *http.Request) (*http.Response, error) {
					var env struct {
						RPCID string `json:"rpcId"`
					}
					if err := json.NewDecoder(r.Body).Decode(&env); err != nil {
						return nil, err
					}
					mu.Lock()
					callCtxs = append(callCtxs, r.Context())
					mu.Unlock()
					<-release
					raw, _ := json.Marshal(map[string]any{"type": "server-response", "rpcId": env.RPCID, "result": map[string]any{"ok": true, "value": []any{}}})
					return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": []string{"application/json"}}, Body: io.NopCloser(strings.NewReader(string(raw)))}, nil
				}),
			},
		}
		source := session.New()
		source.Attach(client, nil)
		source.SetWorkspaceCwd(t.TempDir())
		s := &mainState{sessions: source, dshClient: client}
		s.skillsController().OpenHub()
		s.skillsController().SearchHub("synthetic")
		synctest.Wait()
		mu.Lock()
		gotCalls := len(callCtxs)
		var callCtx context.Context
		if gotCalls > 0 {
			callCtx = callCtxs[0]
		}
		mu.Unlock()
		if gotCalls != 1 {
			t.Fatalf("expected 1 search call, got %d", gotCalls)
		}
		if _, ok := callCtx.Deadline(); !ok {
			t.Fatal("skill hub search RPC lacked bounded timeout")
		}
		// Trigger lifecycle cancellation directly as quit does without nil window dependencies.
		s.mu.Lock()
		s.quitting = true
		cancel := s.lifecycleCancel
		s.mu.Unlock()
		if cancel != nil {
			cancel()
		}
		synctest.Wait()
		if callCtx.Err() != context.Canceled {
			t.Fatalf("expected lifecycle quit to cancel in-flight search RPC, got %v", callCtx.Err())
		}
		// Allow held transport to drain so goroutine exits cleanly inside synctest bubble.
		unblock()
		synctest.Wait()
	})
}

func TestIsolatedDesktopRejectsJunctionToInstalledDataDir(t *testing.T) {
	root := t.TempDir()
	userConfigBase := filepath.Join(root, "AppData")
	installed := paths.DefaultUserDataDirUnder(userConfigBase)
	if err := os.MkdirAll(installed, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{
		"",
		"relative-dir",
		installed,
		filepath.Join(installed, "nested"),
		userConfigBase,
	} {
		if _, err := launcherctl.ValidateIsolatedUserDataDir(bad, userConfigBase); err == nil {
			t.Fatalf("expected rejection for %q", bad)
		}
	}
	lowerInstalled := strings.ToLower(installed)
	if lowerInstalled != installed {
		stOrig, errOrig := os.Stat(installed)
		stLower, errLower := os.Stat(lowerInstalled)
		sameVolume := errOrig == nil && errLower == nil && os.SameFile(stOrig, stLower)
		_, valErr := launcherctl.ValidateIsolatedUserDataDir(lowerInstalled, userConfigBase)
		if sameVolume && valErr == nil {
			t.Fatalf("expected rejection for case-folding alias %q on case-insensitive volume", lowerInstalled)
		}
		if sameVolume {
			if _, err := launcherctl.ValidateIsolatedUserDataDir(filepath.Join(lowerInstalled, "nested"), userConfigBase); err == nil {
				t.Fatalf("expected rejection for nested child under case-folding alias %q", lowerInstalled)
			}
		} else if !sameVolume && valErr != nil {
			t.Fatalf("expected distinct case path %q to pass on case-sensitive volume: %v", lowerInstalled, valErr)
		}
	}
	// Non-existent case variant on case-insensitive volume vs case-sensitive volume.
	uncreatedBase := t.TempDir()
	uncreatedInstalled := paths.DefaultUserDataDirUnder(uncreatedBase)
	if _, err := launcherctl.ValidateIsolatedUserDataDir(uncreatedInstalled, uncreatedBase); err == nil {
		t.Fatalf("expected rejection for uncreated default dir %q", uncreatedInstalled)
	}
	uncreatedLower := filepath.Join(uncreatedBase, strings.ToLower(config.AppDirName), strings.ToLower(config.DefaultDataDirName))
	probeUpper := filepath.Join(uncreatedBase, "CaseProbeDir")
	if err := os.Mkdir(probeUpper, 0o700); err != nil {
		t.Fatal(err)
	}
	stB, errB := os.Stat(probeUpper)
	stBL, errBL := os.Stat(filepath.Join(uncreatedBase, "caseprobedir"))
	uncreatedCaseInsensitive := errB == nil && errBL == nil && os.SameFile(stB, stBL)
	_, uncreatedValErr := launcherctl.ValidateIsolatedUserDataDir(uncreatedLower, uncreatedBase)
	if uncreatedCaseInsensitive && uncreatedValErr == nil {
		t.Fatalf("expected rejection for uncreated case variant %q on case-insensitive volume", uncreatedLower)
	}
	if !uncreatedCaseInsensitive && uncreatedValErr != nil {
		t.Fatalf("expected uncreated case variant %q to pass on case-sensitive volume: %v", uncreatedLower, uncreatedValErr)
	}
	good := filepath.Join(root, "isolated-profile", "child")
	if canonical, err := launcherctl.ValidateIsolatedUserDataDir(good, userConfigBase); err != nil || canonical == "" {
		t.Fatalf("expected unrelated isolated path to pass, got canonical=%q err=%v", canonical, err)
	}

	linkPath := filepath.Join(root, "junction-data")
	if runtime.GOOS == "windows" {
		if out, err := exec.Command("cmd", "/c", "mklink", "/J", linkPath, installed).CombinedOutput(); err != nil {
			t.Skipf("mklink /J unavailable in test environment: %v (%s)", err, string(out))
		}
	} else {
		if err := os.Symlink(installed, linkPath); err != nil {
			t.Skipf("symlink unavailable: %v", err)
		}
	}
	t.Cleanup(func() { _ = os.Remove(linkPath) })

	if _, err := launcherctl.ValidateIsolatedUserDataDir(linkPath, userConfigBase); err == nil {
		t.Fatalf("expected link pointing to installed data dir %q to be rejected", linkPath)
	}
	// Prefix inside a non-existent child still resolves via its link parent, never equal to installed unless target is itself; verify canonical target escapes check when pointing straight at installed.
	subInstalled := filepath.Join(installed, "sub")
	linkParent := filepath.Join(root, "junction-parent")
	if runtime.GOOS == "windows" {
		if out, err := exec.Command("cmd", "/c", "mklink", "/J", linkParent, userConfigBase).CombinedOutput(); err != nil {
			t.Skipf("mklink /J parent unavailable: %v (%s)", err, string(out))
		}
	} else {
		if err := os.Symlink(userConfigBase, linkParent); err != nil {
			t.Skipf("symlink parent unavailable: %v", err)
		}
	}
	t.Cleanup(func() { _ = os.Remove(linkParent) })

	aliasedInstalledChild := filepath.Join(paths.DefaultUserDataDirUnder(linkParent), "sub")
	resolvedChild, err := launcherctl.ResolveCanonicalPath(aliasedInstalledChild)
	if err != nil {
		t.Fatalf("ResolveCanonicalPath failed: %v", err)
	}
	if !strings.EqualFold(resolvedChild, subInstalled) {
		t.Fatalf("expected canonical child %q, got %q", subInstalled, resolvedChild)
	}
	aliasedInstalled := paths.DefaultUserDataDirUnder(linkParent)
	if _, err := launcherctl.ValidateIsolatedUserDataDir(aliasedInstalled, userConfigBase); err == nil {
		t.Fatalf("expected alias via parent junction %q to be rejected", aliasedInstalled)
	}

	// Escaping dsh-home subpaths and repo/workspace write targets must be rejected.
	dshRoot := filepath.Join(root, "data-root")
	dshEscape := filepath.Join(root, "escape-target")
	if err := os.MkdirAll(dshRoot, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dshEscape, 0o700); err != nil {
		t.Fatal(err)
	}
	dshLink := filepath.Join(dshRoot, "dsh-home")
	if runtime.GOOS == "windows" {
		if out, err := exec.Command("cmd", "/c", "mklink", "/J", dshLink, dshEscape).CombinedOutput(); err != nil {
			t.Skipf("mklink /J dsh-home unavailable: %v (%s)", err, string(out))
		}
	} else if err := os.Symlink(dshEscape, dshLink); err != nil {
		t.Skipf("symlink dsh-home unavailable: %v", err)
	}
	t.Cleanup(func() { _ = os.Remove(dshLink) })
	if _, err := launcherctl.ValidatePathWithinRoot(filepath.Join(dshLink, "data", "whale", "settings.json"), dshRoot); err == nil {
		t.Fatalf("expected escaping dsh-home target %q to be rejected", dshLink)
	}
	if wd, wdErr := os.Getwd(); wdErr == nil && strings.TrimSpace(wd) != "" {
		if _, err := launcherctl.ValidateIsolatedOwnedPath(wd, userConfigBase); err == nil {
			t.Fatalf("expected repo dir %q to be rejected by ValidateIsolatedOwnedPath", wd)
		}
	}
}

func TestCachedWhaleDigestLocked(t *testing.T) {
	var s mainState
	svc := s.assistantService()
	c1 := &dsh.Client{}
	ep := harness.Endpoint{Origin: "http://127.0.0.1:1234", Cookie: "super-secret-cookie"}
	d1 := svc.WhaleDigest(c1, ep, 1)
	if d1 == "" || strings.Contains(d1, "super-secret") {
		t.Fatalf("unexpected digest %q", d1)
	}
	d2 := svc.WhaleDigest(c1, ep, 1)
	if d1 != d2 {
		t.Fatalf("digest did not hit cache: %q vs %q", d1, d2)
	}
	d3 := svc.WhaleDigest(c1, ep, 2)
	if d3 == d1 {
		t.Fatal("digest did not change across host generations")
	}
	if svc.WhaleDigest(nil, ep, 2) != "" {
		t.Fatal("nil client produced non-empty digest")
	}
}

func TestObserveWhaleNavLabelRetainsNameAndBackoffOnError(t *testing.T) {
	var failMode atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if failMode.Load() {
			http.Error(w, "transient down", http.StatusInternalServerError)
			return
		}
		var req struct {
			RPCID string `json:"rpcId"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"type":  "server-response",
			"rpcId": req.RPCID,
			"result": map[string]any{
				"ok": true,
				"value": map[string]any{
					"name":    "小鲸",
					"memory":  "m",
					"homeDir": "/tmp/whale",
				},
			},
		})
	}))
	defer srv.Close()

	cfgStore, err := config.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ep := harness.Endpoint{Origin: srv.URL, Cookie: "cookie-a"}
	client := &dsh.Client{Endpoint: dsh.Endpoint{Origin: ep.Origin, Cookie: ep.Cookie}}
	s := &mainState{
		cfgStore:   cfgStore,
		dshClient:  client,
		bootStatus: harness.Status{State: harness.Ready, Generation: 1, Endpoint: ep},
	}
	t.Cleanup(func() {
		s.mu.Lock()
		s.quitting = true
		cancel := s.lifecycleCancel
		s.mu.Unlock()
		if cancel != nil {
			cancel()
		}
	})

	svc := s.assistantService()
	s.observeWhaleNavLabel(ep)
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		st := svc.WhaleNavStatus()
		if !st.Busy && st.Name == "小鲸" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	st := svc.WhaleNavStatus()
	if st.Name != "小鲸" {
		t.Fatalf("expected whaleNavName=小鲸, got %q", st.Name)
	}
	// Expire cache to force refetch under transient RPC error.
	svc.ExpireWhaleNavForTest()

	failMode.Store(true)
	s.observeWhaleNavLabel(ep)
	deadline = time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		st = svc.WhaleNavStatus()
		if !st.Busy && !st.FetchedAt.IsZero() && st.Name == "小鲸" {
			// Verify backoff is ~5s remaining before next retry (< WhaleNavRefetch ago, > WhaleNavRefetch-10s ago).
			if age := time.Since(st.FetchedAt); age < assistantctl.WhaleNavRefetch-10*time.Second {
				t.Fatalf("expected backoff timestamp near retry window, got age=%v", age)
			}
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	st = svc.WhaleNavStatus()
	t.Fatalf("timed out waiting for error retention/backoff: busy=%v name=%q fetchedAt=%v", st.Busy, st.Name, st.FetchedAt)
}

func TestNativeReleaseNotifyProgressThrottles(t *testing.T) {
	var s mainState
	u := s.updaterCenter()
	u.NotifyProgress(nil)
	first := u.LastProgressNotifyAt()
	if first == 0 {
		t.Fatal("expected initial progress timestamp to be recorded")
	}
	u.NotifyProgress(nil)
	if second := u.LastProgressNotifyAt(); second != first {
		t.Fatalf("expected immediate second call within 120ms to throttle: %d vs %d", first, second)
	}
}

func TestLauncherNoWorkspaceLocalizationAndQuitLifecycleCtx(t *testing.T) {
	if got := i18n.T(i18n.KeyLauncherNoWorkspace); strings.TrimSpace(got) == "" || got == "workspace not configured" {
		t.Fatalf("expected localized missing workspace text, got %q", got)
	}
	var s mainState
	ctx := s.lifecycleContext()
	if ctx.Err() != nil {
		t.Fatalf("expected live lifecycle context, got %v", ctx.Err())
	}
	s.mu.Lock()
	s.quitting = true
	cancel := s.lifecycleCancel
	s.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	if ctx.Err() != context.Canceled {
		t.Fatalf("expected canceled lifecycle context on quit, got %v", ctx.Err())
	}
	if postQuit := s.lifecycleContext(); postQuit.Err() != context.Canceled {
		t.Fatalf("expected post-quit lifecycleContext to return already-canceled ctx, got %v", postQuit.Err())
	}
}
