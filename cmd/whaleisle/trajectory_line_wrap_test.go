package main

import (
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
	"whaleisle/internal/config"
	"whaleisle/internal/store/session"
	"whaleisle/internal/ui/chat"
	"whaleisle/internal/ui/frame"
	"whaleisle/internal/ui/i18n"
)

func TestTrajectoryWrapFromInspectorPersistsInDesktopConfig(t *testing.T) {
	i18n.SetLocale("en")
	t.Cleanup(func() { i18n.SetLocale(i18n.DefaultLocale) })
	dir := t.TempDir()
	cfg, err := config.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	s := &mainState{cfgStore: cfg}
	m := frame.Model{Store: session.New()}
	t.Cleanup(func() { _ = s.configWriterFor(cfg).Close() })
	selected, detail := "tool", "args"
	body := strings.Repeat("stored line ", 25)
	tt := ui.NewTester(func(c *ui.Context) {
		s.bindShellParity(c, &m, nil)
		chat.TrajectoryView(c, chat.TrajectoryModel{
			PaneWidth: 960, SelectedID: &selected, DetailTab: &detail, LineWrap: m.TrajectoryLineWrap,
			Snapshot: session.ViewState{SelectedID: "session", Messages: []session.Message{{ID: "tool", Kind: session.MessageKindTool, Args: body}}},
		})
	}, 960, 960)
	if err := tt.Click("Wrap lines"); err != nil {
		t.Fatal(err)
	}
	if err := s.flushExistingConfigWriter(cfg); err != nil {
		t.Fatal(err)
	}
	reopened, err := config.Open(dir)
	if err != nil || !reopened.Get().GoTrajectoryWrapLines {
		t.Fatalf("inspector toggle was not persisted: %v", err)
	}
	tt.Frame()
	if m.TrajectoryLineWrap == nil || !m.TrajectoryLineWrap.Default {
		t.Fatal("recent preference did not reach the next mounted source")
	}
}
