package projects

import (
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
	"whaleisle/internal/projectflow"
	"whaleisle/internal/ui/i18n"
)

func TestProjectFailureTextLocalizesCodesAndKeepsAuthoredCopy(t *testing.T) {
	old := i18n.Locale()
	i18n.SetLocale(i18n.LocaleEN)
	defer i18n.SetLocale(old)

	if got := projectFailureText("", "path_not_found"); got != "Target path was not found or has been moved." {
		t.Fatalf("snake code sentence = %q", got)
	}
	if got := projectFailureText("", "MISSING_CREDENTIAL"); strings.Contains(got, "MISSING_CREDENTIAL") || !strings.Contains(got, "Settings → Models") {
		t.Fatalf("screaming code sentence = %q", got)
	}
	for _, authored := range []string{"Waiting for source approval", "找不到这个目录。"} {
		if got := projectFailureText("", authored); got != authored {
			t.Fatalf("authored copy was rewritten: %q -> %q", authored, got)
		}
	}
}

func TestProjectTaskCardDoesNotPaintAuthorityCode(t *testing.T) {
	old := i18n.Locale()
	i18n.SetLocale(i18n.LocaleEN)
	defer i18n.SetLocale(old)
	m, o := observerTaskFixture(t)
	m.RequestPage.Items[0].AuthorityError = "path_not_found"
	tt := ui.NewTester(func(c *ui.Context) { ObserverView(c, m, o) }, 900, 800)
	tt.Frame()
	joined := strings.Join(tt.Texts(), "\n")
	if strings.Contains(joined, "path_not_found") {
		t.Fatalf("authority code leaked into task card:\n%s", joined)
	}
	if !strings.Contains(joined, "Target path was not found or has been moved.") {
		t.Fatalf("localized authority sentence missing:\n%s", joined)
	}
}

func TestWaitingReasonLabelDoesNotPaintStableCode(t *testing.T) {
	old := i18n.Locale()
	i18n.SetLocale(i18n.LocaleEN)
	defer i18n.SetLocale(old)
	label := waitingReasonLabel(&projectflow.WaitingReason{Kind: "directory", Code: "path_not_found"})
	if strings.Contains(label, "path_not_found") {
		t.Fatalf("waiting reason leaked code: %q", label)
	}
	if !strings.Contains(label, "Target path was not found or has been moved.") {
		t.Fatalf("waiting reason missing localized sentence: %q", label)
	}
}

func TestProcessRecordFailureRendersSentenceNotCode(t *testing.T) {
	old := i18n.Locale()
	i18n.SetLocale(i18n.LocaleEN)
	defer i18n.SetLocale(old)
	var records []projectflow.ProcessRecord
	projectJSON(t, `[{"type":"event","event":{"type":"tool/result","seq":1,"data":{"message":{"toolCallId":"call-1","isError":true},"error":{"code":"path_not_found"}}}}]`, &records)
	m := projectFixture()
	tt := ui.NewTester(func(c *ui.Context) {
		ui.Column(c).Fill().Children(func() { projectProcessRecords(c, m, "test", records) })
	}, 700, 500)
	if err := tt.Click("Failed: Tool"); err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(tt.Texts(), "\n")
	if strings.Contains(joined, "path_not_found") {
		t.Fatalf("process record leaked failure code:\n%s", joined)
	}
	if !strings.Contains(joined, "Target path was not found or has been moved.") {
		t.Fatalf("process record localized sentence missing:\n%s", joined)
	}
}

func TestProjectWorkbenchShowsMissingDirectoryWithoutFakeRebind(t *testing.T) {
	old := i18n.Locale()
	i18n.SetLocale(i18n.LocaleEN)
	defer i18n.SetLocale(old)
	m, o := observerTaskFixture(t)
	m.ProjectDirectoryReasons = map[string]string{"project-fixture": "missing"}
	tt := ui.NewTester(func(c *ui.Context) { ObserverView(c, m, o) }, 900, 800)
	tt.Frame()
	if !tt.HasText("This folder cannot be found.") {
		t.Fatalf("missing-directory banner absent: %v", tt.Texts())
	}
	// Without a controller-owned write path there is no button that could fake success.
	if tt.HasText("Choose folder") {
		t.Fatal("missing-directory state offered a rebind action without a callback")
	}

	rebound := ""
	m.OnRebindDirectory = func(projectID string) {
		rebound = projectID
		delete(m.ProjectDirectoryReasons, projectID)
		m.Listing.Projects[0].CanonicalWorkingDirectory = "/fixture/rebound"
	}
	tt.Frame()
	if !tt.HasText("Choose folder") {
		t.Fatalf("rebind action absent with controller callback: %v", tt.Texts())
	}
	if err := tt.Click("Choose folder"); err != nil {
		t.Fatal(err)
	}
	if rebound != "project-fixture" {
		t.Fatalf("rebind project identity = %q", rebound)
	}
	tt.Frame()
	if tt.HasText("This folder cannot be found.") || tt.HasText("Choose folder") {
		t.Fatal("successful rebind did not clear the missing-directory capsule")
	}
}
