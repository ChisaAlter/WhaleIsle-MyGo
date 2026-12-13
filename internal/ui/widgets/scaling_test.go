package widgets

import (
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"whaleisle/internal/ui/i18n"
	"whaleisle/internal/ui/theme"
)

func setInterfaceSizeForTest(t *testing.T, size float32) {
	t.Helper()
	p := theme.Defaults()
	p.Interface.Size = size
	theme.SetPreferences(p)
}

func assertRectInside(t *testing.T, name string, child, parent ui.Rect) {
	t.Helper()
	const eps = 0.5
	if child.Y < parent.Y-eps || child.Y+child.H > parent.Y+parent.H+eps {
		t.Fatalf("%s vertically clipped outside parent: child=%+v parent=%+v", name, child, parent)
	}
}

func TestDisclosureRowExpandsAt24DIPWithoutClipping(t *testing.T) {
	old := theme.CurrentPreferences()
	t.Cleanup(func() { theme.SetPreferences(old) })

	for _, tc := range []struct {
		name        string
		interactive bool
		running     bool
	}{
		{name: "collapsible-static", interactive: true, running: false},
		{name: "collapsible-running", interactive: true, running: true},
		{name: "plain-static", interactive: false, running: false},
		{name: "plain-running", interactive: false, running: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			measure := func(ifaceSize float32) (row, title, summary ui.Rect) {
				setInterfaceSizeForTest(t, ifaceSize)
				open := false
				var openPtr *bool
				if tc.interactive {
					openPtr = &open
				}
				tt, _ := newTester(t, func(c *ui.Context) {
					ui.Column(c).Fill().Children(func() {
						DisclosureRow(c, DisclosureRowOptions{
							Label:   "disclosure-row",
							Title:   "Thinking",
							Summary: "analyzing repository layout",
							Open:    openPtr,
							Running: tc.running,
						})
					})
				}, 520, 200)
				row, ok := tt.Find("disclosure-row")
				if !ok {
					t.Fatalf("size=%g: row not found", ifaceSize)
				}
				title, ok = tt.Find("Thinking")
				if !ok {
					t.Fatalf("size=%g: title not found", ifaceSize)
				}
				summary, ok = tt.Find("analyzing repository layout")
				if !ok {
					t.Fatalf("size=%g: summary not found", ifaceSize)
				}
				return row, title, summary
			}

			defRow, _, _ := measure(16)
			if defRow.H != 24 {
				t.Fatalf("default 16 DIP height = %g, want 24", defRow.H)
			}

			bigRow, bigTitle, bigSummary := measure(24)
			if bigRow.H <= defRow.H {
				t.Fatalf("24 DIP disclosure row did not expand: got %g default %g", bigRow.H, defRow.H)
			}
			assertRectInside(t, "title", bigTitle, bigRow)
			assertRectInside(t, "summary", bigSummary, bigRow)
		})
	}
}

func TestButtonExpandsAt24DIPWithoutClipping(t *testing.T) {
	old := theme.CurrentPreferences()
	t.Cleanup(func() { theme.SetPreferences(old) })
	colors := theme.Resolve(theme.IDDeepseekLight).Light

	measure := func(ifaceSize float32, spec ButtonSpec) (btn, label ui.Rect) {
		setInterfaceSizeForTest(t, ifaceSize)
		tt := ui.NewTester(func(c *ui.Context) {
			ui.Row(c).Fill().Padding(8).AlignItems(ui.Start).Children(func() {
				Button(c, colors, "Save changes", spec)
			})
		}, 360, 120)
		all := tt.FindAll("Save changes")
		if len(all) == 0 {
			t.Fatalf("size=%g: button not found", ifaceSize)
		}
		btn = all[0]
		label = all[len(all)-1]
		return btn, label
	}

	for _, tc := range []struct {
		name     string
		spec     ButtonSpec
		wantBase float32
	}{
		{name: "medium-primary", spec: ButtonSpec{Variant: ButtonPrimary}, wantBase: 36},
		{name: "medium-outline", spec: ButtonSpec{Variant: ButtonOutline}, wantBase: 36},
		{name: "small-outline", spec: ButtonSpec{Variant: ButtonOutline, Size: ButtonSmall}, wantBase: 28},
		{name: "small-primary", spec: ButtonSpec{Variant: ButtonPrimary, Size: ButtonSmall}, wantBase: 28},
	} {
		t.Run(tc.name, func(t *testing.T) {
			defBtn, _ := measure(16, tc.spec)
			if defBtn.H != tc.wantBase {
				t.Fatalf("default 16 DIP height = %g, want %g", defBtn.H, tc.wantBase)
			}
			bigBtn, bigLabel := measure(24, tc.spec)
			if bigBtn.H <= defBtn.H {
				t.Fatalf("24 DIP button did not expand: got %g default %g", bigBtn.H, defBtn.H)
			}
			assertRectInside(t, "label", bigLabel, bigBtn)
		})
	}

	// Explicit spec.Height override remains respected.
	overrideBtn, _ := measure(24, ButtonSpec{Variant: ButtonPrimary, Height: 32})
	if overrideBtn.H != 32 {
		t.Fatalf("explicit Height override = %g, want 32", overrideBtn.H)
	}
}

func TestSettingRowExpandsAndAdaptsAt24DIP(t *testing.T) {
	old := theme.CurrentPreferences()
	t.Cleanup(func() { theme.SetPreferences(old) })
	colors := theme.Resolve(theme.IDDeepseekLight).Light

	measure := func(ifaceSize float32, width int) (title, desc, ctrl ui.Rect) {
		setInterfaceSizeForTest(t, ifaceSize)
		tt, _ := newTester(t, func(c *ui.Context) {
			ui.Column(c).Fill().Children(func() {
				SettingRow(c, SettingRowOptions{
					Title:       "Interface theme",
					Description: "Follows the system appearance",
					Control: func() {
						Button(c, colors, "Customize appearance settings", ButtonSpec{Variant: ButtonOutline})
					},
					Last: true,
				})
			})
		}, width, 320)
		tt.Frame()
		title, _ = tt.Find("Interface theme")
		desc, _ = tt.Find("Follows the system appearance")
		ctrl, _ = tt.Find("Customize appearance settings")
		return title, desc, ctrl
	}

	// Wide viewport: typography scales and control column expands past 180 DIP.
	defTitle, defDesc, _ := measure(16, 900)
	bigTitle, bigDesc, bigCtrl := measure(24, 900)
	if bigTitle.H <= defTitle.H || bigDesc.H <= defDesc.H {
		t.Fatalf("24 DIP SettingRow text did not scale: title=%g/%g desc=%g/%g",
			bigTitle.H, defTitle.H, bigDesc.H, defDesc.H)
	}
	if bigCtrl.W <= settingRowControl {
		t.Fatalf("24 DIP wide control was squeezed to %g DIP, want > %d", bigCtrl.W, settingRowControl)
	}
	if bigCtrl.X < bigTitle.X+bigTitle.W {
		t.Fatalf("24 DIP wide control overlapped text column: title=%+v ctrl=%+v", bigTitle, bigCtrl)
	}

	// Mid viewport (500 DIP): side-by-side at 16 DIP (>=420), stacked at 24 DIP (<630).
	_, defMidDesc, defMidCtrl := measure(16, 500)
	if defMidCtrl.Y > defMidDesc.Y+defMidDesc.H {
		t.Fatalf("16 DIP at 500px unexpectedly stacked: desc=%+v ctrl=%+v", defMidDesc, defMidCtrl)
	}
	_, bigMidDesc, bigMidCtrl := measure(24, 500)
	if bigMidCtrl.Y <= bigMidDesc.Y+bigMidDesc.H {
		t.Fatalf("24 DIP at 500px did not stack below description: desc=%+v ctrl=%+v", bigMidDesc, bigMidCtrl)
	}
}

func TestConfirmDialogExpandsAt24DIPWithoutClipping(t *testing.T) {
	old := theme.CurrentPreferences()
	t.Cleanup(func() { theme.SetPreferences(old) })

	measure := func(ifaceSize float32) (panel, title, msg, confirmBtn ui.Rect) {
		setInterfaceSizeForTest(t, ifaceSize)
		open := true
		hits := 0
		tt, _ := newTester(t, func(c *ui.Context) {
			ui.Column(c).Fill().Children(func() {
				ui.Text(c, "Behind")
			})
			if ConfirmDialog(c, ConfirmDialogOptions{
				Open:         &open,
				Label:        "confirm-panel",
				Title:        "Delete workspace files?",
				Message:      "This action removes the selected files permanently.",
				ConfirmLabel: "Delete",
				CancelLabel:  "Cancel",
				Danger:       true,
			}) {
				hits++
			}
		}, 800, 600)
		start := time.Unix(1000, 0)
		tt.SetTime(start)
		tt.SetTime(start.Add(OverlayDuration + time.Millisecond))
		panel, _ = tt.Find("confirm-panel")
		title, _ = tt.Find("Delete workspace files?")
		msg, _ = tt.Find("This action removes the selected files permanently.")
		confirmBtn, _ = tt.Find("Delete")
		return panel, title, msg, confirmBtn
	}

	defPanel, defTitle, defMsg, defBtn := measure(16)
	bigPanel, bigTitle, bigMsg, bigBtn := measure(24)

	if bigPanel.W <= defPanel.W {
		t.Fatalf("24 DIP ConfirmDialog width did not expand: got %g default %g", bigPanel.W, defPanel.W)
	}
	if bigPanel.H <= defPanel.H {
		t.Fatalf("24 DIP ConfirmDialog height did not expand: got %g default %g", bigPanel.H, defPanel.H)
	}
	if bigTitle.H <= defTitle.H || bigMsg.H <= defMsg.H || bigBtn.H <= defBtn.H {
		t.Fatalf("24 DIP ConfirmDialog children did not scale: title=%g/%g msg=%g/%g btn=%g/%g",
			bigTitle.H, defTitle.H, bigMsg.H, defMsg.H, bigBtn.H, defBtn.H)
	}
	assertRectInside(t, "title", bigTitle, bigPanel)
	assertRectInside(t, "message", bigMsg, bigPanel)
	assertRectInside(t, "confirm button", bigBtn, bigPanel)
}

func TestAlertExpandsAt24DIPWithoutClipping(t *testing.T) {
	old := theme.CurrentPreferences()
	t.Cleanup(func() { theme.SetPreferences(old) })
	oldLocale := i18n.Locale()
	i18n.SetLocale(i18n.LocaleEN)
	t.Cleanup(func() { i18n.SetLocale(oldLocale) })

	measure := func(ifaceSize float32) (box, icon, msg, detail, retryBtn ui.Rect) {
		setInterfaceSizeForTest(t, ifaceSize)
		tt := ui.NewTester(func(c *ui.Context) {
			ui.Column(c).Fill().Children(func() {
				Alert(c, AlertOptions{
					ID:        "scale-alert",
					Message:   "The operation did not finish. Try again.",
					Detail:    "dial tcp 127.0.0.1:1: connection refused",
					Action:    "Retry",
					OnAction:  func() {},
					Dismiss:   "Dismiss",
					OnDismiss: func() {},
				})
			})
		}, 680, 400)
		if err := tt.Click("Details"); err != nil {
			t.Fatalf("size=%g: click Details failed: %v", ifaceSize, err)
		}
		allMsg := tt.FindAll("The operation did not finish. Try again.")
		if len(allMsg) < 2 {
			t.Fatalf("size=%g: expected alert box and message text, got %d", ifaceSize, len(allMsg))
		}
		box = allMsg[0]
		msg = allMsg[len(allMsg)-1]
		icon, _ = tt.Find("Error")
		detail, _ = tt.Find("dial tcp 127.0.0.1:1: connection refused")
		retryBtn, _ = tt.Find("Retry")
		return box, icon, msg, detail, retryBtn
	}

	defBox, defIcon, defMsg, defDetail, defBtn := measure(16)
	bigBox, bigIcon, bigMsg, bigDetail, bigBtn := measure(24)

	if bigBox.H <= defBox.H {
		t.Fatalf("24 DIP Alert height did not expand: got %g default %g", bigBox.H, defBox.H)
	}
	if bigIcon.H <= defIcon.H {
		t.Fatalf("24 DIP Alert icon did not scale: got %g default %g", bigIcon.H, defIcon.H)
	}
	if bigMsg.H <= defMsg.H || bigDetail.H <= defDetail.H {
		t.Fatalf("24 DIP Alert texts did not scale: msg=%g/%g detail=%g/%g",
			bigMsg.H, defMsg.H, bigDetail.H, defDetail.H)
	}
	if bigBtn.H <= defBtn.H {
		t.Fatalf("24 DIP Alert button did not expand: got %g default %g", bigBtn.H, defBtn.H)
	}
	assertRectInside(t, "icon", bigIcon, bigBox)
	assertRectInside(t, "message", bigMsg, bigBox)
	assertRectInside(t, "detail", bigDetail, bigBox)
	assertRectInside(t, "retry button", bigBtn, bigBox)
}
