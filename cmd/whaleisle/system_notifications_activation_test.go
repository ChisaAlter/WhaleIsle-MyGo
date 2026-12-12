package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"whaleisle/internal/config"
	"whaleisle/internal/desktop/notifications"
	"whaleisle/internal/desktop/wallpapers"
	"whaleisle/internal/dsh"
	"whaleisle/internal/paths"
	"whaleisle/internal/store/interaction"
	"whaleisle/internal/ui/i18n"
	"whaleisle/internal/ui/settings"
)

func TestSystemToastPayloadStrictSchema(t *testing.T) {
	encode := func(raw string) string { return base64.RawURLEncoding.EncodeToString([]byte(raw)) }
	valid := systemToastPayload{Version: 1, AppID: notifications.AppUserModelID, Arguments: "mygo-notification:chat%3A1&action=open", UserInput: map[string]string{"reply": "yes"}}
	raw, _ := json.Marshal(valid)
	p, err := decodeSystemToastPayload(encode(string(raw)))
	if err != nil || p.UserInput["reply"] != "yes" {
		t.Fatal(p, err)
	}
	for _, bad := range []string{`{}`, `{"version":1,"appID":"other","arguments":"mygo-notification:x"}`, `{"version":1,"appID":"` + notifications.AppUserModelID + `","arguments":"https://example.com"}`, string(raw) + `{}`, strings.TrimSuffix(string(raw), "}") + `,"unknown":true}`} {
		if _, err := decodeSystemToastPayload(encode(bad)); err == nil {
			t.Errorf("accepted %s", bad)
		}
	}
	if _, err := decodeSystemToastPayload(strings.Repeat("a", 70000)); err == nil {
		t.Fatal("oversized payload accepted")
	}
	checkApprovalNotificationRoute(t)
}

func TestDesktopGlassPolicy(t *testing.T) {
	// Exact system API support is validated in the isolated native fixture.
	if got := desktopGlassMaterial("wallpaper.png", wallpapers.Defaults(), true, false); got != "" {
		t.Fatalf("wallpaper activated desktop glass: %q", got)
	}
	if got := desktopGlassMaterial("", wallpapers.Defaults(), false, false); got != "" {
		t.Fatalf("light activated desktop glass: %q", got)
	}
	if got := desktopGlassMaterial("", wallpapers.Defaults(), true, true); got != "" {
		t.Fatalf("high contrast activated desktop glass: %q", got)
	}
}

func checkApprovalNotificationRoute(t *testing.T) {
	t.Helper()
	// No native application, notification request or real profile is opened.
	// Use the actual General settings surface with a disposable config store.
	t.Setenv("WHALEISLE_ISOLATED", "")
	previousRoot := paths.SetPortableDesktopRoot("")
	t.Cleanup(func() { paths.SetPortableDesktopRoot(previousRoot) })
	locale := i18n.Locale()
	i18n.SetLocale(i18n.LocaleEN)
	t.Cleanup(func() { i18n.SetLocale(locale) })
	dir := t.TempDir()
	store, err := config.Open(dir)
	if err != nil || store.ApprovalNotificationsEnabled() {
		t.Fatalf("new desktop profile is not safely opt-in: %v", err)
	}
	s := &mainState{cfgStore: store}
	tt := ui.NewTester(func(c *ui.Context) {
		desktop := &settings.DesktopAccess{}
		s.bindApprovalNotificationSettings(desktop)
		settings.View(c, settings.Model{DesktopActive: true, Desktop: desktop})
	}, 900, 900)
	if err := tt.Click("Off"); err != nil {
		t.Fatal("approval notice preference did not expose the default:", err)
	}
	if err := tt.Click("On"); err != nil {
		t.Fatal(err)
	}
	reopened, err := config.Open(dir)
	if err != nil || !reopened.ApprovalNotificationsEnabled() {
		t.Fatalf("explicit opt-in did not survive a reopen: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	client, mux := &dsh.Client{}, &dsh.Mux{}
	inter := interaction.New()
	inter.AttachClient(client, mux)
	defer inter.Detach()
	owner := inter.BeginEventsDelivery(ctx, client, mux)
	start := func(eventID, requestID string, kind ...string) (interaction.ApprovalNoticeTarget, <-chan *dsh.EventResultOutcome) {
		t.Helper()
		finished := make(chan *dsh.EventResultOutcome, 1)
		event := interaction.EventApproval
		request, _ := json.Marshal(map[string]string{"requestId": requestID, "toolName": "private-fixture-tool", "reason": "private-fixture-body"})
		onlyOrdinary := len(kind) != 0 && kind[0] == "ordinary"
		if len(kind) != 0 {
			event = interaction.EventUserQuestions
			switch kind[0] {
			case "plan":
				request = json.RawMessage(`{"callId":"private-fixture-call","questions":[{"id":"review","question":"Review the plan","detail":"private-fixture-plan","intent":{"kind":"plan-review","approve":"Approve","callId":"private-fixture-plan-call"},"options":[{"label":"Discuss"},{"label":"Approve"}]}]}`)
			case "permission":
				request = json.RawMessage(`{"callId":"private-fixture-permission-call","questions":[{"id":"approval","question":"Allow this tool?","detail":"private-fixture-command-scope","intent":{"kind":"approval","approve":"Allow once","reject":"Reject"},"options":[{"label":"Reject"},{"label":"Allow once"}]}]}`)
			case "ordinary":
				request = json.RawMessage(`{"callId":"private-fixture-ordinary","questions":[{"id":"question","question":"What would you like?","options":[{"label":"Option A"},{"label":"Option B"}]}]}`)
			}
		}
		go func() {
			out, _ := inter.HandleWaterfallForDelivery(owner, dsh.EventsWaterfall{
				EventID: eventID, AgentID: "private-fixture-session", Event: event, Request: request,
			})
			finished <- out
		}()
		timer := time.NewTimer(2 * time.Second)
		defer timer.Stop()
		for {
			changed := inter.Changed()
			if target, ok := inter.CaptureApprovalNotice(eventID); ok {
				if onlyOrdinary {
					t.Fatal("an ordinary question became a background approval")
				}
				return target, finished
			}
			if onlyOrdinary {
				for _, pending := range inter.Snapshot().Value.Pending {
					if pending.EventID == eventID {
						return interaction.ApprovalNoticeTarget{}, finished
					}
				}
			}
			select {
			case <-changed:
			case <-timer.C:
				t.Fatal("synthetic approval never entered its live delivery")
			}
		}
	}
	first, done := start("private-fixture-event", "private-fixture-request")
	var activations []func()
	closed := 0
	present := func(options mygo.NotificationOptions, valid func() bool, activate func()) func() {
		if !valid() || options.Toast != nil || options.Subtitle != "" || !options.Silent ||
			strings.Contains(options.ID+options.Title+options.Body+options.Group, "private-fixture") ||
			genericNotificationMayReveal(options.ID) {
			t.Fatal("an approval notice exposed private data or had a generic/command route")
		}
		activations = append(activations, activate)
		return func() { closed++ }
	}
	var opened []interaction.ApprovalNoticeTarget
	open := func(target interaction.ApprovalNoticeTarget) { opened = append(opened, target) }
	sync := func(allowed, background bool, targets ...interaction.ApprovalNoticeTarget) {
		s.approvalNotices.sync(client, allowed, background, targets, inter.ApprovalNoticeCurrent, present, open)
	}
	sync(false, true, first)
	sync(true, false, first)
	if len(activations) != 0 {
		t.Fatal("opt-out or a foreground window allowed delivery")
	}
	sync(true, true, first)
	sync(true, true, first)
	if len(activations) != 1 {
		t.Fatalf("expected exactly one background reminder, got %d", len(activations))
	}
	activations[0]()
	activations[0]()
	if len(opened) != 1 || opened[0] != first || closed != 1 {
		t.Fatal("activation did not only open its exact original conversation once")
	}
	select {
	case out := <-done:
		t.Fatalf("notification activation answered an approval: %+v", out)
	default:
	}
	// The same Host replays the same request on a fresh delivery; that must
	// neither re-alert nor make the already clicked listener valid again.
	inter.RetireEventsDelivery(owner)
	owner = inter.BeginEventsDelivery(ctx, client, mux)
	replayed, _ := start(first.EventID, first.RequestID)
	sync(true, true, replayed)
	activations[0]()
	if len(activations) != 1 || len(opened) != 1 || inter.ApprovalNoticeCurrent(first) {
		t.Fatal("a replay re-alerted or kept the old approval authority")
	}
	other, _ := start("private-fixture-later", "private-fixture-request-2", "plan")
	if !other.PlanReview {
		t.Fatal("structured plan review was not recognized")
	}
	sync(true, true, other)
	if len(activations) != 2 {
		t.Fatal("a distinct live approval was not eligible")
	}
	inter.OnCancelForDelivery(owner, dsh.EventsCancel{EventID: other.EventID})
	activations[1]()
	sync(true, true)
	if len(opened) != 1 || closed != 2 {
		t.Fatal("a canceled notification navigated or stayed active")
	}
	start("private-fixture-ordinary-event", "", "ordinary")
	permission, permissionDone := start("private-fixture-permission", "", "permission")
	if !permission.PermissionQuestion || permission.PlanReview || permission.RequestID != "private-fixture-permission-call" {
		t.Fatal("the explicit permission question was not kept separate from an ordinary question or plan review")
	}
	sync(true, true, permission)
	if len(activations) != 3 {
		t.Fatal("the explicit permission question did not get its own review-only notification")
	}
	activations[2]()
	if len(opened) != 2 || opened[1] != permission {
		t.Fatal("notification did not return to its exact permission question")
	}
	select {
	case out := <-permissionDone:
		t.Fatalf("notification activation answered the permission question: %+v", out)
	default:
	}

	tt.Frame()
	if err := tt.Click("On"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("Off"); err != nil {
		t.Fatal(err)
	}
	reopened, err = config.Open(dir)
	if err != nil || reopened.ApprovalNotificationsEnabled() {
		t.Fatalf("revocation did not survive a reopen: %v", err)
	}
}
