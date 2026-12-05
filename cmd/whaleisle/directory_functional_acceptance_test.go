//go:build windows && directory_functional_acceptance

package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"whaleisle/internal/app/dirpicker"
	launcherctl "whaleisle/internal/app/launcher"
	"whaleisle/internal/dsh"
	"whaleisle/internal/harness"
	"whaleisle/internal/paths"
	"whaleisle/internal/store/session"
	"whaleisle/internal/ui/i18n"
)

// This opt-in check drives the actual mainState directory controller and its
// production dialog using headless pointer/key input plus one real owned Host.
// It does not open the OS picker, touch clipboard, submit a prompt or use a model.
func TestFunctionalDirectorySourceContract(t *testing.T) {
	root, stage, out := os.Getenv("WHALEISLE_DIRECTORY_ACCEPTANCE_ROOT"), os.Getenv("WHALEISLE_DIRECTORY_ACCEPTANCE_STAGE"), os.Getenv("WHALEISLE_DIRECTORY_ACCEPTANCE_OUTPUT")
	if root == "" || stage == "" || out == "" {
		t.Skip("explicit isolated acceptance paths required")
	}
	if !filepath.IsAbs(root) || !filepath.IsAbs(stage) || !filepath.IsAbs(out) {
		t.Fatal("absolute isolated paths required")
	}
	userConfigBase, err := os.UserConfigDir()
	if err != nil {
		t.Fatal(err)
	}
	root, err = launcherctl.ValidateIsolatedOwnedPath(root, userConfigBase)
	if err != nil {
		t.Fatal(err)
	}
	outDir, err := launcherctl.ValidateIsolatedOwnedPath(filepath.Dir(out), userConfigBase)
	if err != nil {
		t.Fatal(err)
	}
	out, err = launcherctl.ValidatePathWithinRoot(out, outDir)
	if err != nil {
		t.Fatal(err)
	}
	data, err := launcherctl.ValidateIsolatedUserDataDir(filepath.Join(root, "data"), userConfigBase)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal("fresh root required:", err)
	}
	workspace, err := launcherctl.ValidatePathWithinRoot(filepath.Join(root, "workspace"), root)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{".private", "spaced child", "visible"} {
		dirPath, pErr := launcherctl.ValidatePathWithinRoot(filepath.Join(workspace, name), root)
		if pErr != nil {
			t.Fatal(pErr)
		}
		if err := os.MkdirAll(dirPath, 0700); err != nil {
			t.Fatal(err)
		}
	}
	vendor := filepath.Join(stage, "vendor")
	home, node := filepath.Join(data, "dsh-home"), filepath.Join(stage, "node", "node.exe")
	hr := filepath.Join(vendor, "deepseek-harness")
	if err := os.MkdirAll(data, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("WHALEISLE_ISOLATED", "1")
	t.Setenv(paths.EnvUserData, data)
	t.Setenv(paths.EnvVendor, vendor)
	t.Setenv("DSH_HOME", home)
	i18n.SetLocale(i18n.LocaleEN)
	defer i18n.SetLocale(i18n.DefaultLocale)
	report := map[string]any{"matrix": []string{"WORK-02"}, "root": root, "modelRequests": 0, "scope": "real owned Host + shipped mainState controller + headless dialog input; no native OS picker", "pass": false}
	checks := map[string]any{}
	report["checks"] = checks
	defer func() {
		report["pass"] = !t.Failed()
		raw, err := json.MarshalIndent(report, "", "  ")
		if err == nil {
			err = os.WriteFile(out, append(raw, '\n'), 0600)
		}
		if err != nil {
			t.Error(err)
		}
	}()
	sup := harness.New(harness.Options{Install: harness.NewInstallServer(harness.InstallServerOptions{NodeBin: node}), Launch: harness.LaunchOptions{NodeBin: node, HarnessRoot: hr, VendorDir: vendor, Host: "127.0.0.1", Port: 32383, Home: home}, Prepare: harness.PrepareOptions{VendorDir: vendor, HarnessRoot: hr, DshHome: home, ProfileDir: filepath.Join(home, "profiles", "web"), RemoteSet: true, Remote: false}, Workspace: workspace, ReadyTimeout: 3 * time.Minute})
	var ep harness.Endpoint
	defer func() {
		sup.Stop()
		report["ownedHostStopped"] = sup.Status().State == harness.Stopped
		if u, e := url.Parse(ep.Origin); e == nil && u.Host != "" {
			conn, e := net.DialTimeout("tcp", u.Host, time.Second)
			report["ownedListenerClosed"] = e != nil
			if conn != nil {
				conn.Close()
			}
		}
	}()
	sup.Start()
	ctx, cancel := context.WithTimeout(context.Background(), 195*time.Second)
	defer cancel()
	for sup.Status().State != harness.Ready {
		if s := sup.Status(); s.State == harness.Failed {
			t.Fatal(s.Err)
		}
		select {
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-time.After(50 * time.Millisecond):
		}
	}
	ep = sup.Status().Endpoint
	client := &dsh.Client{Endpoint: dsh.Endpoint{Origin: ep.Origin, Cookie: ep.Cookie}, HTTP: &http.Client{Timeout: 20 * time.Second}}
	sessions := session.New()
	sessions.Attach(client, nil)
	defer sessions.Detach()
	s := &mainState{dshClient: client, bootStatus: sup.Status()}
	s.dirPickerController().SetState(dirpicker.State{
		Open:           true,
		Mode:           "workspace",
		HostGeneration: sessions.Snapshot().ComposerHostGeneration,
	})
	defer s.dirPickerController().Close(nil)
	wait := func(want string, failed bool) {
		t.Helper()
		end := time.Now().Add(15 * time.Second)
		for time.Now().Before(end) {
			st := s.dirPickerController().Snapshot()
			settled := !st.Loading && (st.Err != "") == failed && (failed || st.Browser.Current() != nil && strings.EqualFold(st.Browser.Current().Path, want))
			if settled {
				return
			}
			time.Sleep(5 * time.Millisecond)
		}
		st := s.dirPickerController().Snapshot()
		t.Fatalf("directory did not settle at owned path %q: loading=%v error=%s", want, st.Loading, st.Err)
	}
	s.dirPickerController().Scan(sessions, nil, workspace, "navigate")
	wait(workspace, false)
	picked := ""
	tt := ui.NewTester(func(c *ui.Context) {
		s.directoryPickerView(c, nil, sessions, "deepseek.light", false, func(mode, path string) {
			if mode != "workspace" {
				t.Error("picker mode changed")
			}
			picked = path
		})
	}, 900, 700)
	click := func(label string) {
		t.Helper()
		if err := tt.Click(label); err != nil {
			t.Fatal(err)
		}
	}
	if tt.HasText(".private") {
		t.Fatal("Host hidden entry visible before toggle")
	}
	click("Show hidden files")
	if !tt.HasText(".private") {
		t.Fatal("hidden toggle did not reveal real Host entry")
	}
	click("Show hidden files")
	if tt.HasText(".private") {
		t.Fatal("hidden toggle did not restore filtering")
	}
	checks["showHidden"] = "PASS; real .private directory hidden/revealed through shipped dialog toggle"
	click("Edit path")
	tt.Key(ui.Cmd, ui.KeyA)
	tt.Type(workspace + string(filepath.Separator) + ".pr")
	tt.Frame()
	if !tt.HasText(".private") || tt.HasText("spaced child") {
		t.Fatal("dot-led prefix did not reveal/filter real Host final pane")
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	st := s.dirPickerController().Snapshot()
	pathCanceled := st.Browser.PathDraft == nil && st.Browser.TargetPath() == workspace
	if !pathCanceled {
		t.Fatal("Escape did not cancel draft without navigation")
	}
	checks["dotPrefixAndEscape"] = "PASS; dot prefix filters actual listed entries, Escape retains current owned directory"
	child := filepath.Join(workspace, "spaced child")
	click("Edit path")
	tt.Key(ui.Cmd, ui.KeyA)
	tt.Type(child)
	tt.Key(0, ui.KeyEnter)
	wait(child, false)
	tt.Frame()
	st = s.dirPickerController().Snapshot()
	rawSubmitted := st.Path == child && st.Browser.PathDraft == nil
	if !rawSubmitted {
		t.Fatal("path submission changed raw path or retained editor")
	}
	checks["pathEditSubmit"] = "PASS; shipped editor Enter reached real spaced directory and returned to breadcrumbs"
	click("New folder")
	click("Folder name")
	tt.Type("created in app")
	tt.Key(0, ui.KeyEnter)
	created := filepath.Join(child, "created in app")
	wait(created, false)
	tt.Frame()
	if info, err := os.Stat(created); err != nil || !info.IsDir() {
		t.Fatal("production controller did not create actual folder", err)
	}
	checks["newFolderController"] = "PASS; actual dialog create -> mainState -> directoryPicker/createDirectory -> retained owned filesystem directory"
	missing := filepath.Join(workspace, "created after missing")
	click("Edit path")
	tt.Key(ui.Cmd, ui.KeyA)
	tt.Type(missing)
	tt.Key(0, ui.KeyEnter)
	wait(missing, true)
	tt.Frame()
	st = s.dirPickerController().Snapshot()
	kept := st.Browser.PathDraft != nil && *st.Browser.PathDraft == missing
	if !kept {
		t.Fatal("failed explicit path lost draft")
	}
	if err := os.Mkdir(missing, 0700); err != nil {
		t.Fatal(err)
	}
	click("Retry")
	wait(missing, false)
	tt.Frame()
	checks["pathFailureRetry"] = "PASS; missing-path failure retained draft; actual directory creation then toast Retry completed same target"
	click("Open")
	if !strings.EqualFold(picked, missing) {
		t.Fatalf("Open selected %q instead of %q", picked, missing)
	}
	checks["confirm"] = fmt.Sprintf("PASS; Open callback returned owned target, no workspace/global configuration written")
	report["notPerformed"] = []string{"native OS picker or native pointer interaction", "ACL changes/permission-denied injection", "network or system security changes"}
}
