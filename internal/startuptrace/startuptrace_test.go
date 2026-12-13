package startuptrace

import (
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"whaleisle/internal/paths"
)

func TestTraceRecorderLogRedactsSecretsAndStopsWriterOnFinish(t *testing.T) {
	dir := t.TempDir()
	tracePath := filepath.Join(dir, "trace.json")
	r := startRecorder(tracePath)
	done := r.doneCh

	r.meta("mode", "unit")
	endSpan := r.begin("boot.phase", "ok")
	endDynamic := r.beginWithDetail("runtime.verify.office")
	r.log("dsh web: http://127.0.0.1:4321/?token=synthetic-launch-secret")
	r.log("Authorization: Bearer synthetic-bearer-secret")
	r.log("DSH_DESKTOP_INSTALL_TOKEN=synthetic-install-secret ?token=synthetic-q-secret")
	endDynamic("cache=memory")
	endSpan()

	r.finish("ready")

	// writer() must have completely exited before finish() returns.
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("writer goroutine did not exit during finish")
	}

	// Second finish is safe and idempotent.
	r.finish("ready-again")

	raw, err := os.ReadFile(tracePath)
	if err != nil {
		t.Fatal(err)
	}
	text := string(raw)
	for _, secret := range []string{
		"synthetic-launch-secret",
		"synthetic-bearer-secret",
		"synthetic-install-secret",
		"synthetic-q-secret",
	} {
		if strings.Contains(text, secret) {
			t.Fatalf("secret %q leaked into trace file:\n%s", secret, text)
		}
	}

	var rep Report
	if err := json.Unmarshal(raw, &rep); err != nil {
		t.Fatal(err)
	}
	if !rep.Finished || rep.Reason != "ready-again" {
		t.Fatalf("unexpected report termination state: %+v", rep)
	}
	if rep.Meta["mode"] != "unit" {
		t.Fatalf("missing meta: %+v", rep.Meta)
	}
	foundOfficeSpan := false
	for _, ev := range rep.Events {
		if ev.Stage == "runtime.verify.office" && ev.Kind == "span" && ev.Detail == "cache=memory" {
			foundOfficeSpan = true
			break
		}
	}
	if !foundOfficeSpan {
		t.Fatalf("missing runtime.verify.office span with cache=memory: %+v", rep.Events)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != "trace.json" {
		t.Fatalf("unexpected temp files left in %s", dir)
	}
}

func TestPackageTraceInitLogAndFinishSubprocess(t *testing.T) {
	if os.Getenv("FAKE_TRACE_RUN") == "1" {
		if !Enabled() {
			os.Exit(2)
		}
		Log("http://127.0.0.1:9999/?token=child-secret-val")
		Mark("child.marked")
		Finish("done")
		if !strings.Contains(Summary(), "reason=done") {
			os.Exit(3)
		}
		return
	}
	tracePath := filepath.Join(t.TempDir(), "sub-trace.json")
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(exe, "-test.run=^TestPackageTraceInitLogAndFinishSubprocess$")
	cmd.Env = append(os.Environ(), "FAKE_TRACE_RUN=1", EnvPath+"="+tracePath)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("subprocess failed: %v\n%s", err, out)
	}
	raw, err := os.ReadFile(tracePath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "child-secret-val") {
		t.Fatalf("secret leaked in package trace:\n%s", raw)
	}
	var rep Report
	if err := json.Unmarshal(raw, &rep); err != nil {
		t.Fatal(err)
	}
	if !rep.Finished || rep.Reason != "done" {
		t.Fatalf("unexpected report: %+v", rep)
	}
}

func TestIsolatedInitDoesNotCreateDirsOrWriteBeforeArm(t *testing.T) {
	if mode := os.Getenv("FAKE_ISO_TRACE_MODE"); mode != "" {
		Mark("early.mark")
		switch mode {
		case "unarmed":
			Finish("rejected-before-arm")
			return
		case "nil-policy":
			if err := ArmOutput(nil); err == nil {
				os.Exit(2)
			}
			Finish("nil-policy")
			return
		case "portable-unarmed":
			prev := paths.SetPortableDesktopRoot(filepath.Join(filepath.Dir(os.Getenv(EnvPath)), "portable-root"))
			defer paths.SetPortableDesktopRoot(prev)
			Finish("portable-unarmed")
			return
		case "armed-policy":
			if err := ArmOutput(&IsolatedOutputPolicy{
				Validate: func(targetPath string) (string, error) {
					return targetPath, nil
				},
				WriteAtomic: func(targetPath string, data []byte, perm os.FileMode) error {
					if err := os.MkdirAll(filepath.Dir(targetPath), 0o755); err != nil {
						return err
					}
					return os.WriteFile(targetPath, data, perm)
				},
			}); err != nil {
				os.Exit(3)
			}
			Finish("ready")
			return
		case "rejected-policy":
			if err := ArmOutput(&IsolatedOutputPolicy{
				Validate: func(string) (string, error) {
					return "", errors.New("protected path rejected")
				},
				WriteAtomic: func(string, []byte, os.FileMode) error {
					os.Exit(4)
					return nil
				},
			}); err == nil {
				os.Exit(5)
			}
			Finish("rejected-policy")
			return
		default:
			os.Exit(6)
		}
	}

	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		mode     string
		isolated string
		wantFile bool
	}{
		{"unarmed", "1", false},
		{"nil-policy", "1", false},
		{"portable-unarmed", "", false},
		{"rejected-policy", "1", false},
		{"armed-policy", "1", true},
	} {
		base := t.TempDir()
		nestedParent := filepath.Join(base, "never", "created")
		tracePath := filepath.Join(nestedParent, "trace.json")
		cmd := exec.Command(exe, "-test.run=^TestIsolatedInitDoesNotCreateDirsOrWriteBeforeArm$")
		env := append([]string{}, os.Environ()...)
		env = append(env, "FAKE_ISO_TRACE_MODE="+tc.mode, EnvPath+"="+tracePath)
		if tc.isolated != "" {
			env = append(env, "WHALEISLE_ISOLATED="+tc.isolated)
		} else {
			env = append(env, "WHALEISLE_ISOLATED=")
		}
		cmd.Env = env
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("mode %s failed: %v\n%s", tc.mode, err, string(out))
		}
		_, statErr := os.Stat(nestedParent)
		if tc.wantFile {
			if statErr != nil {
				t.Fatalf("mode %s expected trace dir %q to exist: %v", tc.mode, nestedParent, statErr)
			}
			raw, rerr := os.ReadFile(tracePath)
			if rerr != nil {
				t.Fatalf("mode %s missing trace file: %v", tc.mode, rerr)
			}
			var rep Report
			if err := json.Unmarshal(raw, &rep); err != nil || !rep.Finished || rep.Reason != "ready" {
				t.Fatalf("mode %s invalid report: %+v err=%v", tc.mode, rep, err)
			}
		} else if !os.IsNotExist(statErr) {
			t.Fatalf("mode %s created directory %q before arm/on rejection (statErr=%v)", tc.mode, nestedParent, statErr)
		}
	}
}
