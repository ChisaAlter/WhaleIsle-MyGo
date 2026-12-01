package remote

import (
	"testing"

	"github.com/egoist/mygo/ui"

	"whaleisle/internal/store/phonedevices"
	"whaleisle/internal/ui/i18n"
)

func useEnglishRemoteTestLocale(t *testing.T) {
	t.Helper()
	i18n.SetLocale(i18n.LocaleEN)
	t.Cleanup(func() { i18n.SetLocale(i18n.DefaultLocale) })
}

func securityCopyModel(embedded bool, harnessReady, workspaceEnabled bool) Model {
	return Model{
		Embedded:               embedded,
		SettingsPage:           map[bool]string{true: "workspace"}[embedded],
		HarnessReady:           harnessReady,
		RemoteWorkspaceEnabled: workspaceEnabled,
		PhoneDevices: PhoneDevicesModel{
			Loaded: true,
			Status: phonedevices.StatusWithLeftovers(nil),
		},
	}
}

func assertHonestTransportCopyVisible(t *testing.T, tt *ui.Tester) {
	t.Helper()
	for _, want := range []string{
		"Connection and encryption",
		"SSH machines",
		"SFTP sync",
		"not WebRTC P2P",
		"not a LAN end-to-end-encrypted phone-pairing channel",
		"no live paired phone devices to inspect or revoke here",
	} {
		if !tt.HasText(want) {
			t.Fatalf("visible copy missing %q; texts: %#v", want, tt.Texts())
		}
	}
	for _, forbidden := range []string{"Unbind", "解除配对", "Online", "在线"} {
		if tt.HasText(forbidden) {
			t.Fatalf("native phone status falsely shows %q; texts: %#v", forbidden, tt.Texts())
		}
	}
}

func TestConnectionSecurityCardVisibleInSettingsEarlyReturnStates(t *testing.T) {
	useEnglishRemoteTestLocale(t)
	for _, tc := range []struct {
		name            string
		harnessReady    bool
		workspaceEnable bool
	}{
		{name: "host-not-ready", harnessReady: false, workspaceEnable: true},
		{name: "workspace-disabled", harnessReady: true, workspaceEnable: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := securityCopyModel(true, tc.harnessReady, tc.workspaceEnable)
			tt := ui.NewTester(func(c *ui.Context) { View(c, m) }, 800, 700)
			tt.Frame()
			assertHonestTransportCopyVisible(t, tt)
		})
	}
}

func TestConnectionSecurityCardVisibleOnStandaloneRemoteView(t *testing.T) {
	useEnglishRemoteTestLocale(t)
	m := securityCopyModel(false, false, false)
	tt := ui.NewTester(func(c *ui.Context) { View(c, m) }, 800, 700)
	tt.Frame()
	assertHonestTransportCopyVisible(t, tt)
}

func TestPhoneLeftoverForgetIsExplicitlyLocalOnly(t *testing.T) {
	useEnglishRemoteTestLocale(t)
	var m Model
	m = securityCopyModel(true, false, true)
	m.PhoneEditor = &PhoneDeviceEditor{}
	m.PhoneDevices.Status = phonedevices.StatusWithLeftovers([]phonedevices.PublicPhoneDevice{{ID: "phone-one", Name: "Pixel"}})
	forgotten := ""
	m.PhoneDevices.OnForgetLocal = func(id string) {
		forgotten = id
		m.PhoneDevices.Status = phonedevices.StatusWithLeftovers(nil)
		m.PhoneDevices.Notice = PhoneForgetLocalNotice()
	}
	tt := ui.NewTester(func(c *ui.Context) { View(c, m) }, 800, 700)
	tt.Frame()
	for _, want := range []string{"Leftover local records", "Pixel", "they are not online sessions", "does not disconnect a phone"} {
		if !tt.HasText(want) {
			t.Fatalf("leftover copy missing %q; texts: %#v", want, tt.Texts())
		}
	}
	if tt.HasText("token") || tt.HasText("deviceSecret") {
		t.Fatalf("leftover row exposes credential field names: %#v", tt.Texts())
	}
	if err := tt.Click("Forget local record"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	for _, want := range []string{"Forget local record?", "only removes the leftover record", "does not disconnect the phone", "does not revoke a binding"} {
		if !tt.HasText(want) {
			t.Fatalf("confirm copy missing %q; texts: %#v", want, tt.Texts())
		}
	}
	matches := tt.FindAll("Forget local record")
	if len(matches) < 2 {
		t.Fatalf("confirm button not present; matches=%d texts=%#v", len(matches), tt.Texts())
	}
	last := matches[len(matches)-1]
	tt.ClickAt(last.X+last.W/2, last.Y+last.H/2)
	tt.Frame()
	if forgotten != "phone-one" {
		t.Fatalf("forgotten id = %q, want phone-one", forgotten)
	}
	if tt.HasText("Pixel") {
		t.Fatalf("forgotten row still visible: %#v", tt.Texts())
	}
	if !tt.HasText("only affects this computer's credentials") || !tt.HasText("does not disconnect any phone") {
		t.Fatalf("success notice does not repeat the local-only limit: %#v", tt.Texts())
	}
}

func TestPhoneDeviceDisplayNameFallbacks(t *testing.T) {
	if got := phoneDeviceDisplayName(phonedevices.PublicPhoneDevice{ID: "phone-id"}, 0); got != "phone-id" {
		t.Fatalf("id fallback = %q", got)
	}
	if got := phoneDeviceDisplayName(phonedevices.PublicPhoneDevice{}, 1); got != "#2" {
		t.Fatalf("positional fallback = %q", got)
	}
}
