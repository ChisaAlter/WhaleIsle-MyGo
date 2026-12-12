package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
	"whaleisle/internal/store/session"
	"whaleisle/internal/ui/i18n"
)

// TestNewSessionWithoutAWorkspaceAsksForAFolder covers AYA-33's copy half: with
// no workspace at all, pressing 新会话 used to answer "the workspace list is not
// ready, wait for the connection to come back". Nothing is reconnecting in that
// state; the next step is choosing a folder.
func TestNewSessionWithoutAWorkspaceAsksForAFolder(t *testing.T) {
	i18n.SetLocale(i18n.LocaleZH)
	t.Cleanup(func() { i18n.SetLocale(i18n.DefaultLocale) })
	home := filepath.Join(t.TempDir(), "home")
	project := filepath.Join(home, "fixture-project")
	if err := os.MkdirAll(project, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	store := session.New()
	s := &mainState{}
	s.openGlobalWorkspaceSession(nil, store)
	ctl := s.dirPickerController()
	if !ctl.IsOpen() {
		t.Fatal("new session described a folder but did not open the chooser")
	}
	awaitDirectoryPicker(t, func() bool { return !ctl.Snapshot().Loading })
	var picked string
	tt := ui.NewTester(func(c *ui.Context) {
		s.directoryPickerView(c, nil, store, "system", false, func(mode, path string) {
			if mode != "workspace" {
				t.Fatalf("unexpected picker mode %q", mode)
			}
			picked = path
		})
	}, 660, 500)
	if err := tt.Click("fixture-project"); err != nil {
		t.Fatal("could not select the temporary workspace", err, tt.Texts())
	}
	awaitDirectoryPicker(t, func() bool {
		state := ctl.Snapshot()
		return !state.Loading && filepath.Clean(state.Browser.TargetPath()) == project
	})
	tt.Frame()
	if err := tt.Click("打开"); err != nil || filepath.Clean(picked) != project || ctl.IsOpen() {
		t.Fatalf("folder confirmation did not hand off the chosen path: %q, %v", picked, err)
	}

	action := store.Snapshot().LastAction
	if action == "" {
		t.Fatal("no answer to 新会话")
	}
	if !strings.Contains(action, "选择") || !strings.Contains(action, "文件夹") {
		t.Fatalf("the answer does not say to pick a folder: %q", action)
	}
	if strings.Contains(action, "尚未就绪") || strings.Contains(action, "连接恢复") {
		t.Fatalf("an actionable state is still described as a wait: %q", action)
	}
}

// TestNewSessionWaitsOnlyWhenAWorkspaceIsRecorded keeps the waiting sentence for
// the state it is true in: a folder is chosen and the Host has not caught up.
func TestNewSessionWaitsOnlyWhenAWorkspaceIsRecorded(t *testing.T) {
	i18n.SetLocale(i18n.LocaleZH)
	t.Cleanup(func() { i18n.SetLocale(i18n.DefaultLocale) })
	store := session.New()
	store.SetWorkspaceCwd(`C:\work\project`)
	s := &mainState{}
	s.openGlobalWorkspaceSession(nil, store)

	action := store.Snapshot().LastAction
	if s.dirPickerOpen() {
		t.Fatal("reconnecting an existing workspace opened another folder chooser")
	}
	if !strings.Contains(action, "尚未就绪") {
		t.Fatalf("a recorded workspace lost the waiting sentence: %q", action)
	}
}
