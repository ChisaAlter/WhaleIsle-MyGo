package sidebar

import (
	"fmt"
	"image/color"
	"math"
	"runtime"
	"slices"
	"testing"

	"github.com/egoist/mygo/ui"

	"whaleisle/internal/store/session"
	"whaleisle/internal/ui/i18n"
	"whaleisle/internal/ui/theme"
)

// TestSidebarFooterUsesAccountSeatWhenSignedIn keeps the production footer
// from rendering the settings gear and the account seat at the same time.
func TestSidebarFooterUsesAccountSeatWhenSignedIn(t *testing.T) {
	i18n.SetLocale("en")
	defer i18n.SetLocale(i18n.DefaultLocale)
	m := Model{
		ThemeID: "deepseek.dark", SystemDark: true,
		Snapshot:       session.ViewState{WorkspaceReady: true},
		OnOpenSettings: func() {},
		Account:        Account{Name: "Ayase", SignedIn: true, OnOpen: func() {}},
	}
	tt := ui.NewTester(func(c *ui.Context) { View(c, m) }, 280, 600)
	if !tt.HasText("Ayase") {
		t.Fatalf("signed-in footer lost the account seat: %q", tt.Texts())
	}
	if tt.HasText(i18n.T(i18n.KeySettingsAccountTitle)) {
		t.Fatalf("signed-in footer rendered two account/settings entries: %q", tt.Texts())
	}
}

func TestAccountRowShowsIdentityAndMenu(t *testing.T) {
	i18n.SetLocale("zh")
	defer i18n.SetLocale(i18n.DefaultLocale)
	opened, signedOut := 0, 0
	tt := ui.NewTester(func(c *ui.Context) {
		ui.Column(c).Fill().Children(func() {
			m := Model{Account: Account{
				Name:     "Ayase",
				Detail:   "a***@example.invalid",
				SignedIn: true,
				OnOpen:   func() { opened++ },
				OnSignOut: func() {
					signedOut++
				},
			}}
			accountRow(c, m, false)
		})
	}, 280, 120)

	row, ok := tt.Find("Ayase")
	if !ok || row.H != 44 || row.W != 252 || row.X != 2 {
		t.Fatalf("account row=%+v, want 252x44 inset 2 in the 280-DIP sidebar", row)
	}
	if tt.HasText("a***@example.invalid") {
		t.Fatalf("unexpected secondary detail line when name is present; texts=%q", tt.Texts())
	}
	if got := accountLabel(Account{Detail: "a***@example.invalid", SignedIn: true}); got != "a***@example.invalid" {
		t.Fatalf("fallback accountLabel=%q, want contact", got)
	}
	if got := accountInitial("Ayase"); got != "A" {
		t.Fatalf("initial=%q", got)
	}

	if err := tt.Click("Ayase"); err != nil {
		t.Fatal(err)
	}
	want := []string{i18n.T(i18n.KeySettingsOpen), i18n.T(i18n.KeySettingsAccountSignOut)}
	if got := tt.Menu(); !slices.Equal(got, want) {
		t.Fatalf("menu=%q, want %q", got, want)
	}
	if err := tt.ChooseMenuItem(i18n.T(i18n.KeySettingsAccountSignOut)); err != nil {
		t.Fatal(err)
	}
	if signedOut != 1 {
		t.Fatalf("sign out calls=%d", signedOut)
	}

	if err := tt.Click("Ayase"); err != nil {
		t.Fatal(err)
	}
	if err := tt.ChooseMenuItem(i18n.T(i18n.KeySettingsOpen)); err != nil {
		t.Fatal(err)
	}
	if opened != 1 {
		t.Fatalf("account open calls=%d", opened)
	}
}

// TestAccountMenuDispatchesNativeAccountActions keeps Contact, sign out and
// sign in wired: account.go dispatches each native action exactly once from the
// seat's menu, independent of any launcher hook.
func TestAccountMenuDispatchesNativeAccountActions(t *testing.T) {
	previous := i18n.Locale()
	i18n.SetLocale(i18n.LocaleEN)
	t.Cleanup(func() { i18n.SetLocale(previous) })
	for _, action := range []string{"contact", "signout", "signin"} {
		t.Run(action, func(t *testing.T) {
			calls := 0
			a := Account{
				Name: "Fixture", SignedIn: action != "signin", OnOpen: func() {},
				OnContact: func() {
					if action == "contact" {
						calls++
					}
				},
				OnSignOut: func() {
					if action == "signout" {
						calls++
					}
				},
				OnSignIn: func() {
					if action == "signin" {
						calls++
					}
				},
			}
			tt := ui.NewTester(func(c *ui.Context) {
				ui.Column(c).Fill().Children(func() {
					accountRow(c, Model{Account: a}, false)
				})
			}, 280, 200)
			if err := tt.Click("Fixture"); err != nil {
				t.Fatal(err)
			}
			label := workspaceText("联系我们", "Contact us")
			switch action {
			case "signout":
				label = i18n.T(i18n.KeySettingsAccountSignOut)
			case "signin":
				label = i18n.T(i18n.KeySettingsAccountSignIn)
			}
			if err := tt.ChooseMenuItem(label); err != nil {
				t.Fatal(err)
			}
			if calls != 1 {
				t.Fatalf("%s calls=%d after choosing %q", action, calls, label)
			}
		})
	}
}

// TestAccountRowFallsBackToSettings keeps the seat usable before the shell
// publishes a profile: the profile-less seat is the merged settings/account
// trigger, labelled launcherLabel (设置与账号) with the accessible name 账号菜单,
// and the settings entry is the destination. The collapsed rail is 36x36.
func TestAccountRowFallsBackToSettings(t *testing.T) {
	i18n.SetLocale("zh")
	defer i18n.SetLocale(i18n.DefaultLocale)
	settings := 0
	tt := ui.NewTester(func(c *ui.Context) {
		ui.Column(c).Fill().Children(func() {
			m := Model{OnOpenSettings: func() { settings++ }}
			// Two fixture seats need independent parents; production renders one
			// stable account trigger in its footer, changing only its compact style.
			ui.Column(c.Key("wide-fixture")).FillWidth().Children(func() { accountRow(c, m, false) })
			ui.Column(c.Key("rail-fixture")).FillWidth().Children(func() { accountRow(c, m, true) })
		})
	}, 280, 160)

	// Without a name the row shows the merged seat label and no detail.
	if !tt.HasText(i18n.T(i18n.KeySettingsAccountSeat)) {
		t.Fatalf("missing merged settings label; texts=%q", tt.Texts())
	}
	row, ok := tt.Find(i18n.T(i18n.KeySettingsAccountMenu))
	if !ok || row.H != 36 || row.W != 252 || row.X != 2 {
		t.Fatalf("merged settings seat=%+v, want 252x36 inset 2", row)
	}
	if err := tt.Click(i18n.T(i18n.KeySettingsAccountSeat)); err != nil {
		t.Fatal(err)
	}
	want := []string{i18n.T(i18n.KeySettingsOpen)}
	if got := tt.Menu(); !slices.Equal(got, want) {
		t.Fatalf("menu=%q, want %q", got, want)
	}
	if err := tt.ChooseMenuItem(i18n.T(i18n.KeySettingsOpen)); err != nil {
		t.Fatal(err)
	}
	if settings != 1 {
		t.Fatalf("settings calls=%d", settings)
	}
}

// The installed trigger is one retained button across the 1024 breakpoint.
// A style-only collapse must keep focus without opening or choosing a menu.
func TestAccountRowFocusAndMenuAcrossResponsiveWidths(t *testing.T) {
	previous := i18n.Locale()
	i18n.SetLocale(i18n.LocaleEN)
	defer i18n.SetLocale(previous)
	for _, signedIn := range []bool{false, true} {
		name := "signed-out"
		if signedIn {
			name = "signed-in"
		}
		t.Run(name, func(t *testing.T) {
			opened, signedOut := 0, 0
			m := Model{OnOpenSettings: func() { opened++ }}
			label := i18n.T(i18n.KeySettingsAccountMenu)
			if signedIn {
				m.Account = Account{Name: "Ayase", SignedIn: true, OnOpen: func() { opened++ }, OnSignOut: func() { signedOut++ }}
				label = "Ayase"
			}
			tt := ui.NewTester(func(c *ui.Context) {
				width, _ := c.Size()
				compact := width < 1024
				seatWidth := float32(280)
				if compact {
					seatWidth = 36
				}
				ui.Column(c.Key("footer")).Width(seatWidth).Children(func() {
					accountRow(c, m, compact)
				})
			}, 1200, 300)
			if err := tt.Click(label); err != nil {
				t.Fatal(err)
			}
			tt.CloseMenu()
			if !tt.Focused(label) {
				t.Fatal("account trigger did not take focus")
			}
			for _, width := range []int{1023, 900, 768, 1024, 1200, 1023} {
				tt.SetSize(width, 300)
				if !tt.Focused(label) {
					t.Fatalf("width%d replaced the focused trigger", width)
				}
				if len(tt.Menu()) != 0 || opened != 0 || signedOut != 0 {
					t.Fatalf("width%d triggered a menu/action during resize", width)
				}
				seat, ok := tt.Find(label)
				wantWidth := float32(252)
				if width < 1024 {
					wantWidth = 36
				}
				if !ok || seat.W != wantWidth {
					t.Fatalf("width%d seat=%+v want width%v", width, seat, wantWidth)
				}
			}
			// An explicit narrow trigger click still opens the menu. Expansion
			// keeps that menu and choosing settings dispatches exactly once.
			if err := tt.Click(label); err != nil {
				t.Fatal(err)
			}
			want := []string{i18n.T(i18n.KeySettingsOpen)}
			if signedIn {
				want = append(want, i18n.T(i18n.KeySettingsAccountSignOut))
			}
			if got := tt.Menu(); !slices.Equal(got, want) {
				t.Fatalf("compact menu=%q want%q", got, want)
			}
			tt.SetSize(1024, 300)
			if got := tt.Menu(); !slices.Equal(got, want) || opened != 0 || signedOut != 0 {
				t.Fatalf("expansion changed an open menu or invoked an action: %q", got)
			}
			if err := tt.ChooseMenuItem(i18n.T(i18n.KeySettingsOpen)); err != nil {
				t.Fatal(err)
			}
			if opened != 1 || signedOut != 0 {
				t.Fatalf("settings=%d signout=%d", opened, signedOut)
			}
		})
	}
}

// TestAccountRowSkipWithoutAnyDestination keeps the footer stable when the
// shell publishes neither an account entry point nor a sign-out flow.
func TestAccountRowSkipWithoutAnyDestination(t *testing.T) {
	tt := ui.NewTester(func(c *ui.Context) {
		ui.Column(c).Fill().Children(func() {
			accountRow(c, Model{}, false)
		})
	}, 280, 80)
	if texts := tt.Texts(); len(texts) != 0 {
		t.Fatalf("row rendered without a destination: %q", texts)
	}
}

func TestWhaleAssistantNavLabelAndUpdateFooterWidth(t *testing.T) {
	i18n.SetLocale("zh")
	defer i18n.SetLocale(i18n.DefaultLocale)

	if got := whaleAssistantNavLabel(Model{ConnectionReady: false, AssistantName: "Claude Duts"}); got != i18n.T(i18n.KeySidebarAssistant) {
		t.Fatalf("disconnected whaleAssistantNavLabel=%q, want fallback", got)
	}
	if got := whaleAssistantNavLabel(Model{ConnectionReady: true, AssistantName: "Claude Duts"}); got != "Claude Duts" {
		t.Fatalf("connected whaleAssistantNavLabel=%q, want Claude Duts", got)
	}
	if got := whaleAssistantNavLabel(Model{ConnectionReady: true}); got != i18n.T(i18n.KeySidebarAssistant) {
		t.Fatalf("unnamed whaleAssistantNavLabel=%q, want fallback", got)
	}

	const onePixelPNG = "data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8BQDwAEhQGAhKmMIQAAAABJRU5ErkJggg=="
	updateOpened := 0
	m := Model{
		ConnectionReady:    true,
		AssistantName:      "Claude Duts",
		OnOpenAssistant:    func() {},
		DesktopUpdatePhase: "available",
		OnOpenDesktopUpdate: func() {
			updateOpened++
		},
		Account: Account{
			Name:      "Ayase",
			AvatarURL: onePixelPNG,
			SignedIn:  true,
			OnOpen:    func() {},
		},
	}
	tt := ui.NewTester(func(c *ui.Context) { View(c, m) }, 280, 600)
	if !tt.HasText("Claude Duts") {
		t.Fatalf("missing configured assistant name in sidebar: %q", tt.Texts())
	}
	row, ok := tt.Find("Ayase")
	if !ok || row.W != 212 {
		t.Fatalf("account row with update button=%+v, want width 212", row)
	}
}

func TestAccountMenuReflectsSignInState(t *testing.T) {
	previous := i18n.Locale()
	i18n.SetLocale(i18n.LocaleEN)
	t.Cleanup(func() { i18n.SetLocale(previous) })
	noop := func() {}
	for _, signedIn := range []bool{false, true} {
		name := "signed-out"
		if signedIn {
			name = "signed-in"
		}
		t.Run(name, func(t *testing.T) {
			tt := ui.NewTester(func(c *ui.Context) {
				ui.Column(c).Fill().Children(func() {
					accountRow(c, Model{Account: Account{
						Name: "Fixture", SignedIn: signedIn, OnOpen: noop,
						OnSignIn: noop, OnSignOut: noop,
					}}, false)
				})
			}, 280, 160)
			if err := tt.Click("Fixture"); err != nil {
				t.Fatal(err)
			}
			items := tt.Menu()
			hasSignIn := slices.Contains(items, i18n.T(i18n.KeySettingsAccountSignIn))
			hasSignOut := slices.Contains(items, i18n.T(i18n.KeySettingsAccountSignOut))
			if signedIn {
				if hasSignIn || !hasSignOut {
					t.Fatalf("signed-in menu=%q, want sign-out and no sign-in", items)
				}
			} else if !hasSignIn || hasSignOut {
				t.Fatalf("signed-out menu=%q, want sign-in and no sign-out", items)
			}
		})
	}
}

func TestAccountMenuRefreshUpdatesAnOpenMenuOncePerOpen(t *testing.T) {
	previous := i18n.Locale()
	i18n.SetLocale(i18n.LocaleEN)
	t.Cleanup(func() { i18n.SetLocale(previous) })
	noop := func() {}
	signedIn := false
	refreshes := 0
	tt := ui.NewTester(func(c *ui.Context) {
		ui.Column(c).Fill().Children(func() {
			accountRow(c, Model{Account: Account{
				Name: "Fixture", SignedIn: signedIn, OnOpen: noop,
				OnSignIn: noop, OnSignOut: noop,
				OnMenuOpen: func() { refreshes++ },
			}}, false)
		})
	}, 280, 160)
	if err := tt.Click("Fixture"); err != nil {
		t.Fatal(err)
	}
	if refreshes != 1 {
		t.Fatalf("menu-open refreshes=%d, want 1", refreshes)
	}
	items := tt.Menu()
	if !slices.Contains(items, i18n.T(i18n.KeySettingsAccountSignIn)) || slices.Contains(items, i18n.T(i18n.KeySettingsAccountSignOut)) {
		t.Fatalf("initial stale menu=%q, want sign-in only", items)
	}

	signedIn = true
	tt.Frame()
	items = tt.Menu()
	if slices.Contains(items, i18n.T(i18n.KeySettingsAccountSignIn)) || !slices.Contains(items, i18n.T(i18n.KeySettingsAccountSignOut)) {
		t.Fatalf("refreshed open menu=%q, want sign-out and no sign-in", items)
	}
	tt.Frame()
	if refreshes != 1 {
		t.Fatalf("live menu rebuilt the open callback: refreshes=%d, want 1", refreshes)
	}

	tt.CloseMenu()
	tt.Frame()
	if err := tt.Click("Fixture"); err != nil {
		t.Fatal(err)
	}
	if refreshes != 2 {
		t.Fatalf("reopened menu refreshes=%d, want 2", refreshes)
	}
}

func TestConnectionTriggerMenuGatesSignOutOnSignedIn(t *testing.T) {
	previous := i18n.Locale()
	i18n.SetLocale(i18n.LocaleEN)
	t.Cleanup(func() { i18n.SetLocale(previous) })
	noop := func() {}
	for _, signedIn := range []bool{false, true} {
		name := "signed-out"
		if signedIn {
			name = "signed-in"
		}
		t.Run(name, func(t *testing.T) {
			tt := ui.NewTester(func(c *ui.Context) {
				settingsConnectionTrigger(c, Model{
					OnOpenSettings: noop,
					Account:        Account{SignedIn: signedIn, OnSignOut: noop},
				}, false)
			}, 280, 120)
			if err := tt.Click(i18n.T(i18n.KeySettingsAccountSeat)); err != nil {
				t.Fatal(err)
			}
			hasSignOut := slices.Contains(tt.Menu(), i18n.T(i18n.KeySettingsAccountSignOut))
			if hasSignOut != signedIn {
				t.Fatalf("menu=%q signedIn=%v: sign-out presence %v", tt.Menu(), signedIn, hasSignOut)
			}
		})
	}
}

func TestSidebarFooterAccountAndUpdateSeatAlignment(t *testing.T) {
	previous := i18n.Locale()
	i18n.SetLocale(i18n.LocaleZH)
	t.Cleanup(func() { i18n.SetLocale(previous) })

	prevPrefs := theme.CurrentPreferences()
	t.Cleanup(func() { theme.SetPreferences(prevPrefs) })

	widths := []int{264, 280, 420}
	for _, skin := range []string{theme.SkinDefault, theme.SkinCodex} {
		for _, signedIn := range []bool{false, true} {
			for _, width := range widths {
				name := fmt.Sprintf("skin=%s/signedIn=%v/w=%d", skin, signedIn, width)
				t.Run(name, func(t *testing.T) {
					p := theme.Defaults()
					if skin == theme.SkinCodex {
						p.Light = "codex"
					}
					theme.SetPreferences(p)

					updateClicked := 0
					m := Model{
						ThemeID:             theme.IDDeepseekLight,
						Snapshot:            session.ViewState{WorkspaceReady: true},
						DesktopUpdatePhase:  "available",
						OnOpenDesktopUpdate: func() { updateClicked++ },
						OnOpenSettings:      func() {},
					}
					accountKey := i18n.T(i18n.KeySettingsAccountMenu)
					if signedIn {
						m.Account = Account{Name: "Ayase", SignedIn: true, OnOpen: func() {}}
						accountKey = "Ayase"
					}
					tt := ui.NewTester(func(c *ui.Context) { View(c, m) }, width, 600)
					tt.SetPreferences(ui.Preferences{ReduceMotion: true, TextScale: 1})
					tt.Frame()

					accountRect, ok := tt.Find(accountKey)
					if !ok {
						t.Fatalf("missing account trigger %q; texts=%q", accountKey, tt.Texts())
					}
					updateRect, ok := tt.Find("有可用更新")
					if !ok {
						t.Fatalf("missing update seat; texts=%q", tt.Texts())
					}

					accountCenterY := accountRect.Y + accountRect.H/2
					updateCenterY := updateRect.Y + updateRect.H/2
					if diff := math.Abs(float64(accountCenterY - updateCenterY)); diff > 0.1 {
						t.Fatalf("vertical misalignment: account=%+v (centerY=%.2f) update=%+v (centerY=%.2f) diff=%.2f",
							accountRect, accountCenterY, updateRect, updateCenterY, diff)
					}

					if accountRect.X+accountRect.W >= updateRect.X {
						t.Fatalf("horizontal overlap or zero gap: account=%+v update=%+v", accountRect, updateRect)
					}
					if skin == theme.SkinDefault {
						switch width {
						case 280:
							if math.Abs(float64(accountRect.X-14)) > 0.1 || math.Abs(float64(accountRect.W-212)) > 0.1 ||
								math.Abs(float64(updateRect.X-230)) > 0.1 || math.Abs(float64(updateRect.W-36)) > 0.1 {
								t.Fatalf("280 default geometry: account=%+v update=%+v, want account(x=14,w=212) update(x=230,w=36)",
									accountRect, updateRect)
							}
						case 264:
							if math.Abs(float64(accountRect.X-14)) > 0.1 || math.Abs(float64(accountRect.W-196)) > 0.1 ||
								math.Abs(float64(updateRect.X-214)) > 0.1 || math.Abs(float64(updateRect.W-36)) > 0.1 {
								t.Fatalf("264 default geometry: account=%+v update=%+v, want account(x=14,w=196) update(x=214,w=36)",
									accountRect, updateRect)
							}
						}
					}

					if !signedIn {
						labelRect, ok := tt.Find(i18n.T(i18n.KeySettingsAccountSeat))
						if !ok {
							t.Fatalf("missing signed-out label %q; texts=%q", i18n.T(i18n.KeySettingsAccountSeat), tt.Texts())
						}
						if diff := math.Abs(float64(labelRect.H - 22)); diff > 0.1 {
							t.Fatalf("signed-out label rect=%+v, want H=22", labelRect)
						}
						labelCenterY := labelRect.Y + labelRect.H/2
						if diff := math.Abs(float64(labelCenterY - accountCenterY)); diff > 0.1 {
							t.Fatalf("signed-out label not vertically centered: label=%+v account=%+v", labelRect, accountRect)
						}
					}

					if err := tt.Click("有可用更新"); err != nil {
						t.Fatalf("click update seat: %v", err)
					}
					if updateClicked != 1 {
						t.Fatalf("updateClicked=%d, want 1", updateClicked)
					}
					if err := tt.Click(accountKey); err != nil {
						t.Fatalf("click account seat: %v", err)
					}
					if len(tt.Menu()) == 0 {
						t.Fatalf("expected account menu to open")
					}
				})
			}
		}
	}

	t.Run("focus-preserved-across-update-and-collapse", func(t *testing.T) {
		p := theme.Defaults()
		theme.SetPreferences(p)
		accountKey := i18n.T(i18n.KeySettingsAccountMenu)
		m := Model{
			ThemeID:             theme.IDDeepseekLight,
			Snapshot:            session.ViewState{WorkspaceReady: true},
			OnOpenSettings:      func() {},
			OnOpenDesktopUpdate: func() {},
		}
		tt := ui.NewTester(func(c *ui.Context) { View(c, m) }, 280, 600)
		tt.SetPreferences(ui.Preferences{ReduceMotion: true, TextScale: 1})
		if err := tt.Click(accountKey); err != nil {
			t.Fatal(err)
		}
		tt.CloseMenu()
		if !tt.Focused(accountKey) {
			t.Fatal("account seat did not take focus")
		}
		for _, tc := range []struct {
			phase     string
			collapsed bool
		}{
			{"available", false},
			{"", false},
			{"available", true},
			{"available", false},
		} {
			m.DesktopUpdatePhase = tc.phase
			m.Collapsed = tc.collapsed
			tt.Frame()
			if !tt.Focused(accountKey) {
				t.Fatalf("focus lost after transition phase=%q collapsed=%v", tc.phase, tc.collapsed)
			}
			if len(tt.Menu()) != 0 {
				t.Fatalf("menu opened unexpectedly at phase=%q collapsed=%v: %q", tc.phase, tc.collapsed, tt.Menu())
			}
		}
	})

	t.Run("hover-focus-zero-shift", func(t *testing.T) {
		p := theme.Defaults()
		theme.SetPreferences(p)
		m := Model{
			ThemeID:             theme.IDDeepseekLight,
			Snapshot:            session.ViewState{WorkspaceReady: true},
			DesktopUpdatePhase:  "available",
			OnOpenDesktopUpdate: func() {},
			OnOpenSettings:      func() {},
		}
		tt := ui.NewTester(func(c *ui.Context) { View(c, m) }, 280, 600)
		tt.SetPreferences(ui.Preferences{ReduceMotion: true, TextScale: 1})
		tt.Frame()
		tt.Frame()
		ui.AssertHoverFocusZeroShift(t, tt)
	})
}

func TestSidebarFooterAlignedPixelsAt150DPI(t *testing.T) {
	previous := i18n.Locale()
	i18n.SetLocale(i18n.LocaleZH)
	t.Cleanup(func() { i18n.SetLocale(previous) })

	prevPrefs := theme.CurrentPreferences()
	t.Cleanup(func() { theme.SetPreferences(prevPrefs) })
	theme.SetPreferences(theme.Defaults())

	const scale = float32(1.5)
	m := Model{
		ThemeID:             theme.IDDeepseekLight,
		Snapshot:            session.ViewState{WorkspaceReady: true},
		DesktopUpdatePhase:  "available",
		OnOpenDesktopUpdate: func() {},
		OnOpenSettings:      func() {},
	}
	tt := ui.NewTester(func(c *ui.Context) { View(c, m) }, 280, 200)
	tt.SetScale(scale)
	tt.SetPreferences(ui.Preferences{ReduceMotion: true, TextScale: 1})
	tt.Frame()

	accountRect, ok := tt.Find(i18n.T(i18n.KeySettingsAccountMenu))
	if !ok {
		t.Fatalf("missing account seat")
	}
	labelRect, ok := tt.Find(i18n.T(i18n.KeySettingsAccountSeat))
	if !ok {
		t.Fatalf("missing account label")
	}
	updateRect, ok := tt.Find("有可用更新")
	if !ok {
		t.Fatalf("missing update seat")
	}

	img := tt.Image()
	b := img.Bounds()
	px := func(v float32) int { return int(math.Round(float64(v * scale))) }
	bg := img.RGBAAt(max(0, px(accountRect.X)-6), max(0, px(accountRect.Y)-6))

	colorDiff := func(a, b color.RGBA) int {
		abs := func(v int) int {
			if v < 0 {
				return -v
			}
			return v
		}
		return abs(int(a.R)-int(b.R)) + abs(int(a.G)-int(b.G)) + abs(int(a.B)-int(b.B))
	}

	scanCenterY := func(x0, x1, y0, y1 int, match func(color.RGBA) bool) (float64, bool) {
		minY, maxY := y1, y0-1
		for y := max(b.Min.Y, y0); y < min(b.Max.Y, y1); y++ {
			for x := max(b.Min.X, x0); x < min(b.Max.X, x1); x++ {
				if match(img.RGBAAt(x, y)) {
					if y < minY {
						minY = y
					}
					if y > maxY {
						maxY = y
					}
				}
			}
		}
		if maxY < minY {
			return 0, false
		}
		return float64(minY+maxY) / 2.0, true
	}

	y0 := px(min(accountRect.Y, updateRect.Y)) - 4
	y1 := px(max(accountRect.Y+accountRect.H, updateRect.Y+updateRect.H)) + 4
	nonBg := func(c color.RGBA) bool { return colorDiff(c, bg) > 35 }

	gearCY, ok := scanCenterY(px(accountRect.X), px(labelRect.X)-2, y0, y1, nonBg)
	if !ok {
		t.Fatalf("no gear icon pixels found in footer")
	}
	textCY, textOK := scanCenterY(px(labelRect.X), px(labelRect.X+labelRect.W), y0, y1, nonBg)
	if !textOK && runtime.GOOS != "linux" {
		t.Fatalf("no label text pixels found in footer")
	}
	bluePx := func(c color.RGBA) bool { return int(c.B)-int(c.R) > 30 }
	downloadCY, ok := scanCenterY(px(updateRect.X), px(updateRect.X+updateRect.W), y0, y1, bluePx)
	if !ok {
		t.Fatalf("no blue download icon pixels found in footer")
	}

	if diff := math.Abs(gearCY - downloadCY); diff > 1.5 {
		t.Fatalf("150%% DPI pixel vertical offset between gear (centerY=%.1f) and download (centerY=%.1f): diff=%.1fpx > 1.5px",
			gearCY, downloadCY, diff)
	}
	if !textOK {
		// Headless Linux runners without Pango (mygo stubEngine) or CJK system
		// fonts rasterize zero pixels for Chinese text; icon alignment above
		// still runs, and full text-pixel alignment is covered on Windows/macOS.
		t.Log("skipping label text pixel alignment assertion: no text pixels rasterized on Linux runner")
		return
	}
	if diff := math.Abs(gearCY - textCY); diff > 2.0 {
		t.Fatalf("150%% DPI pixel vertical offset between gear (centerY=%.1f) and text (centerY=%.1f): diff=%.1fpx > 2.0px",
			gearCY, textCY, diff)
	}
}
