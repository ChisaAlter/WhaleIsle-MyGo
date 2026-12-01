package main

import (
	"errors"
	"testing"

	"github.com/egoist/mygo/ui"
	"whaleisle/internal/harness"
	"whaleisle/internal/store/session"
	"whaleisle/internal/ui/frame"
	"whaleisle/internal/ui/i18n"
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
	st = harness.Status{State: harness.Ready}
	tt.Frame()
	if tt.HasText("The local service did not start. Retry, and check the log for the cause.") || tt.HasText("Retry") || !tt.HasText("New session") {
		t.Fatal("healthy workbench retained startup controls or lost navigation")
	}
}
