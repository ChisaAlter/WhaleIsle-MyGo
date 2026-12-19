package installctrl

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"whaleisle/internal/paths"
)

func TestEnsurePnpmShimDirEscapesPercentAndAtomic(t *testing.T) {
	userData := t.TempDir()
	t.Setenv(paths.EnvUserData, userData)

	nodeBin := filepath.Join(userData, "100%node", "node.exe")
	pnpmCJS := filepath.Join(userData, "50%pnpm", "pnpm.cjs")
	dir, err := ensurePnpmShimDir(nodeBin, pnpmCJS)
	if err != nil {
		t.Fatalf("ensurePnpmShimDir: %v", err)
	}
	if runtime.GOOS == "windows" {
		raw, err := os.ReadFile(filepath.Join(dir, "pnpm.cmd"))
		if err != nil {
			t.Fatal(err)
		}
		got := string(raw)
		if !strings.Contains(got, "100%%node") || !strings.Contains(got, "50%%pnpm") {
			t.Fatalf("pnpm.cmd missing escaped %% paths:\n%s", got)
		}
	} else {
		raw, err := os.ReadFile(filepath.Join(dir, "pnpm"))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(raw), nodeBin) || !strings.Contains(string(raw), pnpmCJS) {
			t.Fatalf("pnpm shim missing paths:\n%s", string(raw))
		}
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if strings.Contains(entry.Name(), ".tmp") {
			t.Fatalf("unexpected temp file leftover: %s", entry.Name())
		}
	}
}

func TestEnsurePnpmShimDirRejectsInvalidPaths(t *testing.T) {
	t.Run("ensurePnpmShimDir rejects control chars without writing shim", func(t *testing.T) {
		badPaths := []struct {
			name string
			val  string
		}{
			{name: "empty", val: ""},
			{name: "nul", val: "/tmp/node\x00bin"},
			{name: "lf", val: "/tmp/node\necho pwned"},
			{name: "cr", val: "/tmp/node\recho pwned"},
		}
		if runtime.GOOS == "windows" {
			badPaths = append(badPaths,
				struct {
					name string
					val  string
				}{name: "double_quote", val: `C:\tmp\node" & calc\node.exe`},
				struct {
					name string
					val  string
				}{name: "tab", val: "C:\\tmp\\node\tbin\\node.exe"},
			)
		}

		for _, tc := range badPaths {
			t.Run("nodeBin_"+tc.name, func(t *testing.T) {
				userData := t.TempDir()
				t.Setenv(paths.EnvUserData, userData)
				if _, err := ensurePnpmShimDir(tc.val, filepath.Join(userData, "pnpm.cjs")); err == nil {
					t.Fatalf("expected error for invalid nodeBin %q", tc.val)
				}
				if _, err := os.Stat(filepath.Join(userData, "bin", "pnpm")); !os.IsNotExist(err) {
					t.Fatalf("unexpected Unix shim written on error: %v", err)
				}
				if _, err := os.Stat(filepath.Join(userData, "bin", "pnpm.cmd")); !os.IsNotExist(err) {
					t.Fatalf("unexpected Windows shim written on error: %v", err)
				}
			})
			t.Run("pnpmCJS_"+tc.name, func(t *testing.T) {
				userData := t.TempDir()
				t.Setenv(paths.EnvUserData, userData)
				if _, err := ensurePnpmShimDir(filepath.Join(userData, "node"), tc.val); err == nil {
					t.Fatalf("expected error for invalid pnpmCJS %q", tc.val)
				}
				if _, err := os.Stat(filepath.Join(userData, "bin", "pnpm")); !os.IsNotExist(err) {
					t.Fatalf("unexpected Unix shim written on error: %v", err)
				}
				if _, err := os.Stat(filepath.Join(userData, "bin", "pnpm.cmd")); !os.IsNotExist(err) {
					t.Fatalf("unexpected Windows shim written on error: %v", err)
				}
			})
		}
	})

	t.Run("validatePnpmShimPath platform rules", func(t *testing.T) {
		winRejected := []string{
			"",
			"C:\\dir\x00\\node.exe",
			"C:\\dir\r\\node.exe",
			"C:\\dir\n\\node.exe",
			`C:\dir" & echo pwn\node.exe`,
			"C:\\dir\t\\node.exe",
			"C:\\dir\x01\\node.exe",
			"C:\\dir\x1f\\node.exe",
			"C:\\dir\x7f\\node.exe",
		}
		for _, p := range winRejected {
			if err := validatePnpmShimPath(p, "windows"); err == nil {
				t.Errorf("validatePnpmShimPath(%q, windows) = nil, want error", p)
			}
		}

		winAllowed := []string{
			`C:\Program Files\WhaleIsle 中文\100%node\node.exe`,
			`C:\Users\o'connor\pnpm.cjs`,
		}
		for _, p := range winAllowed {
			if err := validatePnpmShimPath(p, "windows"); err != nil {
				t.Errorf("validatePnpmShimPath(%q, windows) = %v, want nil", p, err)
			}
		}

		unixRejected := []string{
			"",
			"/tmp/a\x00b/node",
			"/tmp/a\rb/node",
			"/tmp/a\nb/node",
		}
		for _, p := range unixRejected {
			if err := validatePnpmShimPath(p, "linux"); err == nil {
				t.Errorf("validatePnpmShimPath(%q, linux) = nil, want error", p)
			}
		}

		unixAllowed := []string{
			`/tmp/vendor-$(touch m)-root/o'connor/"$VAR"/` + "`id`" + `/中文 100%/pnpm.cjs`,
		}
		for _, p := range unixAllowed {
			if err := validatePnpmShimPath(p, "linux"); err != nil {
				t.Errorf("validatePnpmShimPath(%q, linux) = %v, want nil", p, err)
			}
		}
	})

	t.Run("prependPnpmToPath does not prepend shim dir on invalid path", func(t *testing.T) {
		userData := t.TempDir()
		t.Setenv(paths.EnvUserData, userData)
		t.Setenv("PATH", t.TempDir())

		harnessRoot := t.TempDir()
		pnpmCJS := filepath.Join(harnessRoot, "node_modules", "pnpm", "bin", "pnpm.cjs")
		if err := os.MkdirAll(filepath.Dir(pnpmCJS), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(pnpmCJS, []byte("// pnpm\n"), 0o644); err != nil {
			t.Fatal(err)
		}

		cfg := InstallConfig{
			HarnessRoot: harnessRoot,
			NodeBin:     "/tmp/bad\nnode",
		}
		if got := prependPnpmToPath(cfg); got != "" {
			t.Fatalf("prependPnpmToPath returned %q on invalid NodeBin, want empty string", got)
		}
	})
}

func TestEnsurePnpmShimDirEscapesPOSIXShellMetacharacters(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX /bin/sh shim execution test")
	}

	userData := t.TempDir()
	t.Setenv(paths.EnvUserData, userData)

	workDir := t.TempDir()
	markerDollar := filepath.Join(workDir, "dollar.marker")
	markerBacktick := filepath.Join(workDir, "backtick.marker")

	nodeDir := filepath.Join(workDir, `node-'single'-"double"-$SHIM_TEST_VAR`)
	if err := os.MkdirAll(nodeDir, 0o755); err != nil {
		t.Fatal(err)
	}
	nodeBin := filepath.Join(nodeDir, "fake-node")
	nodeScript := "#!/bin/sh\nfor arg in \"$@\"; do\n  printf 'ARG=%s\\n' \"$arg\"\ndone\n"
	if err := os.WriteFile(nodeBin, []byte(nodeScript), 0o755); err != nil {
		t.Fatal(err)
	}

	pnpmDir := filepath.Join(workDir,
		`p-$(touch `+markerDollar+`)-`+"`touch "+markerBacktick+"`"+`-'sq'-"dq"-$SHIM_TEST_VAR`,
	)
	pnpmCJS := filepath.Join(pnpmDir, "pnpm.cjs")

	shimDir, err := ensurePnpmShimDir(nodeBin, pnpmCJS)
	if err != nil {
		t.Fatalf("ensurePnpmShimDir: %v", err)
	}

	shimPath := filepath.Join(shimDir, "pnpm")
	raw, err := os.ReadFile(shimPath)
	if err != nil {
		t.Fatal(err)
	}
	wantBody := "#!/bin/sh\nexec " + quotePOSIXShell(nodeBin) + " " + quotePOSIXShell(pnpmCJS) + " \"$@\"\n"
	if string(raw) != wantBody {
		t.Fatalf("unexpected shim content:\ngot:\n%s\nwant:\n%s", string(raw), wantBody)
	}

	cmd := exec.Command("/bin/sh", shimPath, "--shim-invoked", "arg with spaces")
	cmd.Dir = workDir
	cmd.Env = append(os.Environ(), "SHIM_TEST_VAR=SHOULD_NOT_EXPAND")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("executing shim failed: %v\noutput:\n%s", err, string(out))
	}

	for _, marker := range []string{markerDollar, markerBacktick} {
		if _, err := os.Stat(marker); !os.IsNotExist(err) {
			t.Fatalf("command substitution executed and created marker %s", marker)
		}
	}

	gotOut := string(out)
	if !strings.Contains(gotOut, "ARG="+pnpmCJS+"\n") {
		t.Fatalf("fake node did not receive literal pnpmCJS path:\nwant line: ARG=%s\ngot:\n%s", pnpmCJS, gotOut)
	}
	if !strings.Contains(gotOut, "ARG=--shim-invoked\n") || !strings.Contains(gotOut, "ARG=arg with spaces\n") {
		t.Fatalf("fake node did not receive forwarded args:\n%s", gotOut)
	}
	if strings.Contains(gotOut, "SHOULD_NOT_EXPAND") {
		t.Fatalf("environment variable unexpectedly expanded in shim output:\n%s", gotOut)
	}
}

func TestPNPMInstallContextShimPreventsCommandSubstitution(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX /bin/sh shim execution test")
	}

	runDir := t.TempDir()
	userData := filepath.Join(runDir, "userdata")
	homeDir := filepath.Join(runDir, "home")
	profileDir := filepath.Join(runDir, "profile")
	dshHome := filepath.Join(runDir, "dsh-home")
	safePathDir := filepath.Join(runDir, "safe-bin")
	for _, d := range []string{userData, homeDir, profileDir, dshHome, safePathDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	// Provide touch on PATH (without pnpm) so any unescaped $(touch ...) would create the marker.
	if touchPath, err := exec.LookPath("touch"); err == nil {
		if err := os.Symlink(touchPath, filepath.Join(safePathDir, "touch")); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv(paths.EnvUserData, userData)
	t.Setenv("PATH", safePathDir)

	injectedSegment := "vendor-$(touch pnpm_shim_injected.marker)-root"
	harnessRoot := filepath.Join(runDir, injectedSegment, "deepseek-harness")
	binJS := filepath.Join(harnessRoot, "apps", "cli", "lib", "bin.js")
	pnpmCJS := filepath.Join(harnessRoot, "node_modules", "pnpm", "bin", "pnpm.cjs")
	for _, f := range []string{binJS, pnpmCJS} {
		if err := os.MkdirAll(filepath.Dir(f), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(f, []byte("// fixture\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	nodeBin := filepath.Join(runDir, "fake-node")
	nodeScript := "#!/bin/sh\nif [ \"$2\" = \"--shim-invoked\" ]; then\n  printf 'SHIM_ARG1=%s\\nSHIM_ARG2=%s\\n' \"$1\" \"$2\"\n  exit 0\nfi\npnpm --shim-invoked\n"
	if err := os.WriteFile(nodeBin, []byte(nodeScript), 0o755); err != nil {
		t.Fatal(err)
	}

	cfg := InstallConfig{
		ProfileDir:  profileDir,
		DshHome:     dshHome,
		HarnessRoot: harnessRoot,
		NodeBin:     nodeBin,
		HomeDir:     homeDir,
		Timeout:     30 * time.Second,
	}

	res := PNPMInstallContext(context.Background(), cfg)("github:acme/widget", InstallOpts{})

	markerPath := filepath.Join(homeDir, "pnpm_shim_injected.marker")
	if _, err := os.Stat(markerPath); !os.IsNotExist(err) {
		t.Fatalf("command injection marker was created at %s", markerPath)
	}

	shimRaw, err := os.ReadFile(filepath.Join(userData, "bin", "pnpm"))
	if err != nil {
		t.Fatalf("expected generated shim at <UserDataDir>/bin/pnpm: %v", err)
	}
	wantExec := "exec " + quotePOSIXShell(nodeBin) + " " + quotePOSIXShell(pnpmCJS) + " \"$@\""
	if !strings.Contains(string(shimRaw), wantExec) {
		t.Fatalf("generated shim does not single-quote arguments:\ngot:\n%s\nwant substring:\n%s", string(shimRaw), wantExec)
	}

	if !strings.Contains(res.Log, "SHIM_ARG1="+pnpmCJS+"\n") || !strings.Contains(res.Log, injectedSegment) {
		t.Fatalf("fake-node did not receive literal harness path via shim:\nlog:\n%s", res.Log)
	}
	if !strings.Contains(res.Log, "SHIM_ARG2=--shim-invoked\n") {
		t.Fatalf("fake-node did not receive --shim-invoked:\nlog:\n%s", res.Log)
	}
}

func TestMergeAllowBuildsLeavesNoFixedTmp(t *testing.T) {
	profile := t.TempDir()
	file, err := mergeAllowBuildsIntoWorkspace(profile, []string{"esbuild", "sharp"})
	if err != nil {
		t.Fatalf("mergeAllowBuildsIntoWorkspace: %v", err)
	}
	raw, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"esbuild": true`) || !strings.Contains(string(raw), `"sharp": true`) {
		t.Fatalf("unexpected workspace content:\n%s", string(raw))
	}
	entries, err := os.ReadDir(profile)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if strings.Contains(entry.Name(), ".tmp") {
			t.Fatalf("unexpected temp file leftover: %s", entry.Name())
		}
	}
}

func TestConcurrentInstallAndRemoveSerializePerProfileDir(t *testing.T) {
	profile := filepath.Join(t.TempDir(), "web-profile")
	if err := os.MkdirAll(profile, 0o755); err != nil {
		t.Fatal(err)
	}
	var inFlight atomic.Int32
	var maxInFlight atomic.Int32

	recordEnter := func() {
		cur := inFlight.Add(1)
		for {
			prev := maxInFlight.Load()
			if cur <= prev || maxInFlight.CompareAndSwap(prev, cur) {
				break
			}
		}
		time.Sleep(25 * time.Millisecond)
		inFlight.Add(-1)
	}

	makeCfg := func(prof string) InstallConfig {
		return InstallConfig{
			ProfileDir:  prof,
			DshHome:     t.TempDir(),
			HarnessRoot: fakeHarnessRoot(t),
			NodeBin:     fakeNode(t),
			Runner: func(_ context.Context, _ string, _ string, args ...string) (int, string, error) {
				recordEnter()
				if len(args) >= 4 && args[len(args)-2] == "add" {
					plantLoadablePackage(t, prof, "widget")
				}
				return 0, "ok\n", nil
			},
		}
	}

	altProfile := profile + string(filepath.Separator) + "."
	var wg sync.WaitGroup
	wg.Add(3)
	go func() {
		defer wg.Done()
		res := PNPMInstallContext(context.Background(), makeCfg(profile))("github:acme/widget", InstallOpts{})
		if !res.OK {
			t.Errorf("install 1 failed: %+v", res)
		}
	}()
	go func() {
		defer wg.Done()
		res := PNPMInstallContext(context.Background(), makeCfg(altProfile))("github:acme/widget", InstallOpts{})
		if !res.OK {
			t.Errorf("install 2 failed: %+v", res)
		}
	}()
	go func() {
		defer wg.Done()
		res := RemovePluginContext(context.Background(), makeCfg(profile), "widget")
		if !res.OK {
			t.Errorf("remove failed: %+v", res)
		}
	}()
	wg.Wait()

	if max := maxInFlight.Load(); max > 1 {
		t.Fatalf("same profile operations overlapped: maxInFlight=%d", max)
	}
}

func TestDesktopEndpointsBoundedJSONDecoding(t *testing.T) {
	var (
		proactiveCalls atomic.Int64
		proactiveBytes atomic.Int64
		captainCalls   atomic.Int64
		captainBytes   atomic.Int64
		botsCalls      atomic.Int64
		botsBytes      atomic.Int64
		confirmCalls   atomic.Int64
		confirmBytes   atomic.Int64
	)

	srv := New(Options{Desktop: DesktopOps{
		Proactive: func(_ context.Context, _ string, payload json.RawMessage) (any, error) {
			proactiveCalls.Add(1)
			proactiveBytes.Add(int64(len(payload)))
			return map[string]any{"ok": true}, nil
		},
		Captain: func(_ context.Context, _, _ string, payload json.RawMessage) (any, error) {
			captainCalls.Add(1)
			captainBytes.Add(int64(len(payload)))
			return map[string]any{"ok": true}, nil
		},
		Bots: func(_ context.Context, _, _ string, payload json.RawMessage) (any, error) {
			botsCalls.Add(1)
			botsBytes.Add(int64(len(payload)))
			return map[string]any{"ok": true}, nil
		},
		Confirm: func(_ context.Context, ask ConfirmRequest) (any, error) {
			confirmCalls.Add(1)
			confirmBytes.Add(int64(len(ask.Details)))
			return map[string]any{"ok": true}, nil
		},
	}})
	if err := srv.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	defer srv.Stop()

	post := func(t *testing.T, path string, body []byte) (int, map[string]any) {
		t.Helper()
		req, err := http.NewRequest(http.MethodPost, srv.URL()+path, bytes.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+srv.Token())
		req.Header.Set("Content-Type", "application/json")
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		var out map[string]any
		if err := json.NewDecoder(res.Body).Decode(&out); err != nil {
			t.Fatalf("decode response for %s (status=%d): %v", path, res.StatusCode, err)
		}
		return res.StatusCode, out
	}

	const largeActionBytes = 180 * 1024
	const oversized20MiB = 20 * 1024 * 1024

	cases := []struct {
		name            string
		path            string
		calls           *atomic.Int64
		bytes           *atomic.Int64
		validBody       []byte
		largeValidBody  []byte
		justOverBody    []byte
		oversized20Body []byte
		trailingBody    []byte
		checkNullObject bool
	}{
		{
			name:            "proactive",
			path:            "/desktop/proactive",
			calls:           &proactiveCalls,
			bytes:           &proactiveBytes,
			validBody:       []byte(`{"action":"verify/probe","payload":{"content":"ok"}}`),
			largeValidBody:  []byte(`{"action":"verify/probe","payload":{"content":"` + strings.Repeat("A", largeActionBytes) + `"}}`),
			justOverBody:    []byte(`{"action":"verify/probe","payload":{"content":"` + strings.Repeat("A", maxDesktopActionBodyBytes) + `"}}`),
			oversized20Body: []byte(`{"action":"verify/probe","payload":{"content":"` + strings.Repeat("A", oversized20MiB) + `"}}`),
			trailingBody:    []byte(`{"action":"verify/probe","payload":{}} {"extra":true}`),
			checkNullObject: true,
		},
		{
			name:            "captain",
			path:            "/desktop/captain",
			calls:           &captainCalls,
			bytes:           &captainBytes,
			validBody:       []byte(`{"action":"verify/probe","sessionId":"sess-1","payload":{"content":"ok"}}`),
			largeValidBody:  []byte(`{"action":"verify/probe","sessionId":"sess-1","payload":{"content":"` + strings.Repeat("A", largeActionBytes) + `"}}`),
			justOverBody:    []byte(`{"action":"verify/probe","sessionId":"sess-1","payload":{"content":"` + strings.Repeat("A", maxDesktopActionBodyBytes) + `"}}`),
			oversized20Body: []byte(`{"action":"verify/probe","sessionId":"sess-1","payload":{"content":"` + strings.Repeat("A", oversized20MiB) + `"}}`),
			trailingBody:    []byte(`{"action":"verify/probe","sessionId":"sess-1","payload":{}} {"extra":true}`),
			checkNullObject: true,
		},
		{
			name:            "bots",
			path:            "/desktop/bots",
			calls:           &botsCalls,
			bytes:           &botsBytes,
			validBody:       []byte(`{"action":"verify/probe","sessionId":"sess-1","payload":{"content":"ok"}}`),
			largeValidBody:  []byte(`{"action":"verify/probe","sessionId":"sess-1","payload":{"content":"` + strings.Repeat("A", largeActionBytes) + `"}}`),
			justOverBody:    []byte(`{"action":"verify/probe","sessionId":"sess-1","payload":{"content":"` + strings.Repeat("A", maxDesktopActionBodyBytes) + `"}}`),
			oversized20Body: []byte(`{"action":"verify/probe","sessionId":"sess-1","payload":{"content":"` + strings.Repeat("A", oversized20MiB) + `"}}`),
			trailingBody:    []byte(`{"action":"verify/probe","sessionId":"sess-1","payload":{}} {"extra":true}`),
			checkNullObject: true,
		},
		{
			name:            "confirm",
			path:            "/desktop/confirm",
			calls:           &confirmCalls,
			bytes:           &confirmBytes,
			validBody:       []byte(`{"tool":"verify_probe","action":"check","effect":"inert","summary":"size-check","details":"ok"}`),
			justOverBody:    []byte(`{"tool":"verify_probe","action":"check","effect":"inert","summary":"size-check","details":"` + strings.Repeat("A", maxConfirmBodyBytes) + `"}`),
			oversized20Body: []byte(`{"tool":"verify_probe","action":"check","effect":"inert","summary":"size-check","details":"` + strings.Repeat("A", oversized20MiB) + `"}`),
			trailingBody:    []byte(`{"tool":"verify_probe","action":"check","effect":"inert","summary":"size-check","details":"ok"} {"extra":true}`),
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tc.calls.Store(0)
			tc.bytes.Store(0)

			// 1. Small valid payload -> 200 and callback invoked.
			status, out := post(t, tc.path, tc.validBody)
			if status != http.StatusOK || out["ok"] != true {
				t.Fatalf("valid request: status=%d out=%#v, want 200 ok=true", status, out)
			}
			if tc.calls.Load() != 1 {
				t.Fatalf("valid request: calls=%d want 1", tc.calls.Load())
			}

			// 2. Legitimate ~180 KiB payload on action endpoints -> 200 and not truncated.
			if tc.largeValidBody != nil {
				status, out = post(t, tc.path, tc.largeValidBody)
				if status != http.StatusOK || out["ok"] != true {
					t.Fatalf("large valid request: status=%d out=%#v, want 200 ok=true", status, out)
				}
				if tc.calls.Load() != 2 {
					t.Fatalf("large valid request: calls=%d want 2", tc.calls.Load())
				}
			}

			// Reset counters before testing rejection paths.
			tc.calls.Store(0)
			tc.bytes.Store(0)

			// 3. Just over endpoint limit -> 413 with ok=false and 0 callback invocations.
			status, out = post(t, tc.path, tc.justOverBody)
			if status != http.StatusRequestEntityTooLarge {
				t.Fatalf("just-over-limit request: status=%d want %d (out=%#v)", status, http.StatusRequestEntityTooLarge, out)
			}
			if out["ok"] != false || out["error"] != "request too large" {
				t.Fatalf("just-over-limit request: out=%#v want ok=false error=%q", out, "request too large")
			}
			if tc.calls.Load() != 0 || tc.bytes.Load() != 0 {
				t.Fatalf("just-over-limit request invoked callback: calls=%d bytes=%d", tc.calls.Load(), tc.bytes.Load())
			}

			// 4. 20 MiB inert JSON payload -> 413 with ok=false and 0 callback invocations.
			status, out = post(t, tc.path, tc.oversized20Body)
			if status != http.StatusRequestEntityTooLarge {
				t.Fatalf("20 MiB request: status=%d want %d (out=%#v)", status, http.StatusRequestEntityTooLarge, out)
			}
			if out["ok"] != false || out["error"] != "request too large" {
				t.Fatalf("20 MiB request: out=%#v want ok=false error=%q", out, "request too large")
			}
			if tc.calls.Load() != 0 || tc.bytes.Load() != 0 {
				t.Fatalf("20 MiB request invoked callback: calls=%d bytes=%d", tc.calls.Load(), tc.bytes.Load())
			}

			// 5. Trailing JSON value -> 400 with ok=false and 0 callback invocations.
			status, out = post(t, tc.path, tc.trailingBody)
			if status != http.StatusBadRequest {
				t.Fatalf("trailing JSON request: status=%d want %d (out=%#v)", status, http.StatusBadRequest, out)
			}
			if out["ok"] != false {
				t.Fatalf("trailing JSON request: out=%#v want ok=false", out)
			}
			if tc.calls.Load() != 0 || tc.bytes.Load() != 0 {
				t.Fatalf("trailing JSON request invoked callback: calls=%d bytes=%d", tc.calls.Load(), tc.bytes.Load())
			}

			// 6. Null JSON body on action endpoints -> 400 with ok=false and 0 callback invocations.
			if tc.checkNullObject {
				status, out = post(t, tc.path, []byte(`null`))
				if status != http.StatusBadRequest || out["ok"] != false {
					t.Fatalf("null JSON request: status=%d out=%#v, want 400 ok=false", status, out)
				}
				if tc.calls.Load() != 0 || tc.bytes.Load() != 0 {
					t.Fatalf("null JSON request invoked callback: calls=%d bytes=%d", tc.calls.Load(), tc.bytes.Load())
				}
			}
		})
	}
}
