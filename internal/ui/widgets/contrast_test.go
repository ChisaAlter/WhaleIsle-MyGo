package widgets

import (
	"testing"

	"github.com/egoist/mygo/ui"

	"whaleisle/internal/ui/design"
	"whaleisle/internal/ui/theme"
)

// contrastCase is a pair of colors a primitive paints together, and the
// contrast the web's rules ask of it.
type contrastCase struct {
	what   string
	fg, bg ui.Color
	want   float64
}

func bindAppearanceTheme(colors theme.Colors, dark bool) (*ui.Theme, design.Scheme) {
	var base ui.Theme
	scheme := design.Light
	if dark {
		base = *ui.DarkTheme()
		scheme = design.Dark
	} else {
		base = *ui.LightTheme()
	}
	base.Dark = dark
	base.Background = theme.Color(colors.BG)
	base.Text = theme.Color(colors.FG)
	base.TextMuted = theme.Color(colors.Muted)
	base.Surface = theme.Color(colors.Field)
	base.SurfaceHover = theme.Color(colors.Hover)
	base.SurfacePressed = theme.Color(colors.Pressed)
	base.Border = theme.Color(colors.Border)
	base.Accent = theme.Color(colors.Accent)
	base.AccentHover = theme.Color(colors.ButtonInfoHover)
	base.AccentPressed = theme.Color(colors.ButtonInfoHover)
	base.AccentText = theme.Color(colors.ButtonFG)
	base.Danger = theme.Color(colors.Danger)
	base.Focus = design.FocusRing(scheme)
	base.Selection = base.Accent.Alpha(.3)
	return &base, scheme
}

func TestPrimitiveColorsMeetContrast(t *testing.T) {
	for _, th := range []*ui.Theme{ui.LightTheme(), ui.DarkTheme()} {
		name := "light"
		if th.Dark {
			name = "dark"
		}
		// The hover fill a disclosure row takes, over the page.
		hover := th.SurfaceHover.Alpha(0.5).Over(th.Background)
		hoverInk := th.TextMuted.Mix(th.Text, 0.35)
		track := th.Border.Mix(th.TextMuted, 0.7)
		cases := []contrastCase{
			{"disclosure title", th.TextMuted, th.Background, TextContrast},
			{"disclosure title on hover", hoverInk, hover, TextContrast},
			{"disclosure summary", th.TextMuted, th.Background, TextContrast},
			{"shimmer highlight", shimmerHighlight(th, th.TextMuted), th.Background, TextContrast},
			{"setting title", th.Text, th.Background, TextContrast},
			{"setting description", th.TextMuted, th.Background, TextContrast},
			{"dialog title", th.Text, th.Background, TextContrast},
			{"dialog message", th.TextMuted, th.Background, TextContrast},
			{"dialog confirm on danger", readableOn(th.Danger), th.Danger, TextContrast},
			{"dialog confirm on accent", readableOn(th.Accent), th.Accent, TextContrast},
			{"dialog cancel", th.Text, th.Surface, TextContrast},
			{"switch off track", track, th.Background, ControlContrast},
			{"switch on track", th.Accent, th.Background, ControlContrast},
			{"switch thumb on off track", ui.RGB(255, 255, 255), track, ControlContrast},
			{"switch thumb on on track", ui.RGB(255, 255, 255), th.Accent, ControlContrast},
		}
		for _, state := range []State{StateIdle, StateRunning, StateDone, StateWarning, StateError} {
			cases = append(cases, contrastCase{
				"state dot " + state.String(),
				StateColor(th, state).Over(th.Background),
				th.Background,
				ControlContrast,
			})
		}
		for _, c := range cases {
			if got := ContrastRatio(c.fg, c.bg); got < c.want {
				t.Errorf("%s %s: contrast %.2f, want at least %.1f", name, c.what, got, c.want)
			}
		}
	}

	previous := theme.CurrentPreferences()
	t.Cleanup(func() { theme.SetPreferences(previous) })
	for _, familyID := range []string{"deepseek", "codex", "claude"} {
		prefs := theme.Defaults()
		prefs.Light = familyID
		prefs.Dark = familyID
		theme.SetPreferences(prefs)
		for _, mode := range []struct {
			suffix string
			dark   bool
		}{
			{"Light", false},
			{"Dark", true},
		} {
			name := familyID + mode.suffix
			colors := theme.ResolveWithSystem(theme.IDSystem, mode.dark).Active(mode.dark)
			th, scheme := bindAppearanceTheme(colors, mode.dark)
			dt := design.Resolve(scheme, th.Accent, th.AccentText)
			sw := dt.SwitchColors()
			hover := th.SurfaceHover.Alpha(0.5).Over(th.Background)
			hoverInk := th.TextMuted.Mix(th.Text, 0.35)
			cases := []contrastCase{
				{"disclosure title", th.TextMuted, th.Background, TextContrast},
				{"disclosure title on hover", hoverInk, hover, TextContrast},
				{"disclosure summary", th.TextMuted, th.Background, TextContrast},
				{"shimmer highlight", shimmerHighlight(th, th.TextMuted), th.Background, TextContrast},
				{"setting title", th.Text, th.Background, TextContrast},
				{"setting description", th.TextMuted, th.Background, TextContrast},
				{"dialog title", th.Text, th.Background, TextContrast},
				{"dialog message", th.TextMuted, th.Background, TextContrast},
				{"dialog confirm on danger", readableOn(th.Danger), th.Danger, TextContrast},
				{"dialog confirm on accent", readableOn(th.Accent), th.Accent, TextContrast},
				{"dialog cancel", th.Text, th.Surface, TextContrast},
				{"primary foreground on accent", dt.PrimaryForeground, dt.Primary, TextContrast},
				{"button foreground on accent", th.AccentText, th.Accent, TextContrast},
				{"button foreground on accent hover", th.AccentText, th.AccentHover, TextContrast},
				{"accent on background", th.Accent, th.Background, ControlContrast},
				{"focus ring on background", th.Focus.Over(th.Background), th.Background, ControlContrast},
				{"switch on track", sw.OnTrack.Over(th.Background), th.Background, ControlContrast},
				{"switch thumb on on track", sw.OnThumb, sw.OnTrack, ControlContrast},
			}
			for _, state := range []State{StateIdle, StateRunning, StateDone, StateWarning, StateError} {
				cases = append(cases, contrastCase{
					"state dot " + state.String(),
					StateColor(th, state).Over(th.Background),
					th.Background,
					ControlContrast,
				})
			}
			for _, c := range cases {
				if got := ContrastRatio(c.fg, c.bg); got < c.want {
					t.Errorf("%s %s: contrast %.2f, want at least %.1f", name, c.what, got, c.want)
				}
			}
		}
	}
}

func TestReadableOnPicksTheBetterInk(t *testing.T) {
	for _, fill := range []ui.Color{
		ui.RGB(255, 255, 255), ui.RGB(0, 0, 0), ui.Hex("#dc2626"),
		ui.Hex("#3b82f6"), ui.Hex("#facc15"), ui.Hex("#808080"),
	} {
		ink := readableOn(fill)
		if got := ContrastRatio(ink, fill); got < TextContrast {
			t.Errorf("ink on %v reaches %.2f, want at least %.1f", fill, got, TextContrast)
		}
	}
}
