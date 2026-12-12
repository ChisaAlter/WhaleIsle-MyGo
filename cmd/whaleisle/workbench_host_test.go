package main

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"whaleisle/internal/harness"
	"whaleisle/internal/store/session"
	"whaleisle/internal/ui/frame"
	"whaleisle/internal/ui/i18n"
	"whaleisle/internal/ui/launcher"
)

func TestHostFailureKeepsWorkbenchMounted(t *testing.T) {
	i18n.SetLocale("en")
	defer i18n.SetLocale(i18n.DefaultLocale)
	s := &mainState{}
	store, sizes := session.New(), frame.DefaultLayout()
	st := harness.Status{State: harness.Failed, Err: errors.New("workspace unavailable")}
	tt := ui.NewTester(func(c *ui.Context) {
		frame.View(c, frame.Model{
			Store: store, Sizes: &sizes,
			HostStatus: func(c *ui.Context) { s.workbenchHostStatus(c, nil, st, nil, nil) },
		})
	}, 1440, 900)
	// The strip names the failure in localized copy; the raw message stays in
	// the logs, so the workbench never prints "workspace unavailable" itself.
	for _, label := range []string{"New session", "The local service did not start. Retry, and check the log for the cause.", "Export log"} {
		if !tt.HasText(label) {
			t.Fatalf("workbench lost %q with Host unavailable", label)
		}
	}
	if tt.HasText("workspace unavailable") {
		t.Fatal("raw Host error reached the workbench strip")
	}
	if err := tt.Click("Startup diagnostics"); err != nil {
		t.Fatal(err)
	}
	if s.currentRoute() != routeStartupDiagnostics {
		t.Fatalf("startup diagnostics did not select the in-window route: %v", s.currentRoute())
	}
	// Open the real diagnostics view from this route, without a Host, native
	// save dialog, or profile. Capture only what explicit activation exports.
	s.bootStatus = harness.Status{State: harness.Failed, Err: errors.New("fixture failure: http://127.0.0.1:9123/?token=fixture-private")}
	var exported string
	diagnostics := ui.NewTester(func(c *ui.Context) {
		m := s.withStartupLogExport(launcher.Model{}, func(st harness.Status, logs []string) {
			exported = harness.BootLogDump("fixture", time.Unix(0, 0), st, logs)
		})
		launcher.Maintenance(c, launcher.MaintenanceDiagnostics, m)
	}, 900, 640)
	if exported != "" {
		t.Fatal("showing startup diagnostics exported before explicit save")
	}
	if err := diagnostics.Click("Export log"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(exported, "fixture failure") || strings.Contains(exported, "fixture-private") {
		t.Fatalf("diagnostics saved the wrong or unredacted evidence: %q", exported)
	}
	s.bootStatus = harness.Status{State: harness.Ready}
	diagnostics.Frame()
	if diagnostics.HasText("Export log") {
		t.Fatal("healthy diagnostics offered a stale failure export")
	}
	st = harness.Status{State: harness.Ready}
	tt.Frame()
	if tt.HasText("The local service did not start. Retry, and check the log for the cause.") || tt.HasText("Retry") || !tt.HasText("New session") {
		t.Fatal("healthy workbench retained startup controls or lost navigation")
	}
}
