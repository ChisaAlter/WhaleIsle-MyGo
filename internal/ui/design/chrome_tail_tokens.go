package design

import "github.com/egoist/mygo/ui"

// OpaqueRGB returns an opaque sRGB color computed from dynamic RGB channels
// (such as ANSI 256/24-bit codes or sampled wallpaper averages).
func OpaqueRGB(r, g, b uint8) ui.Color {
	return ui.RGB(r, g, b)
}

// WithAlpha returns base with its alpha replaced by alpha clamped to [0, 1].
// Unlike ui.Color.Alpha (which multiplies existing alpha), this overrides
// stored alpha so material opacity sliders drive surface solidity once.
func WithAlpha(base ui.Color, alpha float32) ui.Color {
	return ui.RGBA(base.R, base.G, base.B, max(0, min(alpha, 1)))
}

// ParseHexColor parses a runtime #rrggbb color string into a ui.Color.
func ParseHexColor(raw string) ui.Color {
	return ui.Hex(raw)
}

// Shared glass, scrim, cursor, contrast, and fallback titlebar color tokens.
var (
	// GlassLightScrim is the restrained light-mode modal dim mask used when
	// glass or an active backdrop is visible behind a dialog.
	GlassLightScrim = ui.RGBA(18, 22, 30, 0.12)

	// DarkGlassDialogBase is the dark-mode frosted modal panel tint base.
	DarkGlassDialogBase = ui.RGB(30, 32, 38)

	// DarkGlassCardBase is the dark-mode frosted card tint base.
	DarkGlassCardBase = ui.RGB(42, 44, 48)

	// DarkGlassPopoverBase is the dark-mode frosted menu/popover tint base.
	DarkGlassPopoverBase = ui.RGB(42, 44, 50)

	// DarkGlassSurfaceRim is the default dark-glass container inner rim.
	DarkGlassSurfaceRim = ui.RGBA(255, 255, 255, 0.11)

	// DarkGlassPopoverRim is the dark-glass floating menu inner rim.
	DarkGlassPopoverRim = ui.RGBA(255, 255, 255, 0.14)

	// DarkGlassShadowColor is the dark-glass elevated surface shadow tint.
	DarkGlassShadowColor = ui.RGBA(0, 0, 0, 0.40)

	// DarkSwitchOffTrack is the dark-mode unchecked switch track wash.
	DarkSwitchOffTrack = ui.RGBA(255, 255, 255, 0.16)

	// DarkSwitchOffThumb is the dark-mode unchecked switch silver knob.
	DarkSwitchOffThumb = ui.RGB(173, 178, 184)

	// LightSwitchOffTrack is the light-glass unchecked switch track wash.
	LightSwitchOffTrack = ui.RGBA(0, 0, 0, 0.16)

	// FocusRingDark is the monochrome pale-silver focus ring for dark mode.
	FocusRingDark = ui.RGB(184, 189, 197)

	// FocusRingLight is the neutral graphite-silver focus ring for light mode.
	FocusRingLight = ui.RGB(115, 120, 128)

	// InputFocusBorderDark is the pale-silver border color on focused dark inputs.
	InputFocusBorderDark = ui.RGBA(212, 218, 226, 0.56)

	// InputFocusBorderLight is the neutral-silver border color on focused light inputs.
	InputFocusBorderLight = ui.RGBA(76, 82, 90, 0.90)

	// SidebarNewSessionDarkGlassFill is the frosted dark-glass pill fill for "新会话".
	SidebarNewSessionDarkGlassFill = ui.RGBA(255, 255, 255, 0.08)

	// SidebarNewSessionDarkGlassHover is the hovered frosted dark-glass fill for "新会话".
	SidebarNewSessionDarkGlassHover = ui.RGBA(255, 255, 255, 0.13)

	// SidebarNewSessionLightGlassFill is the frosted light-glass pill fill for "新会话".
	SidebarNewSessionLightGlassFill = ui.RGBA(0, 0, 0, 0.06)

	// SidebarNewSessionLightGlassHover is the hovered frosted light-glass fill for "新会话".
	SidebarNewSessionLightGlassHover = ui.RGBA(0, 0, 0, 0.10)

	// SidebarGlassSelectedDark is the calm dark-glass active sidebar row wash.
	SidebarGlassSelectedDark = ui.RGBA(255, 255, 255, 0.095)

	// SidebarGlassHoverDark is the calm dark-glass hovered sidebar row wash.
	SidebarGlassHoverDark = ui.RGBA(255, 255, 255, 0.055)

	// SidebarGlassSelectedLight is the calm light-glass active sidebar row wash.
	SidebarGlassSelectedLight = ui.RGBA(0, 0, 0, 0.095)

	// SidebarGlassHoverLight is the calm light-glass hovered sidebar row wash.
	SidebarGlassHoverLight = ui.RGBA(0, 0, 0, 0.055)

	// CursorFallbackColor keeps pointer decoration visible when no theme accent
	// has resolved yet.
	CursorFallbackColor = ui.RGB(0x88, 0x88, 0x88)

	// ContrastDarkInk is the near-black ink paired with TW.White when picking
	// readable text over an arbitrary filled control background.
	ContrastDarkInk = ui.RGB(15, 17, 21)
)

// TitleBarFallbackPalette holds the default light titlebar colors used before a
// named workbench theme is resolved.
type TitleBarFallbackPalette struct {
	Background ui.Color
	Foreground ui.Color
	Muted      ui.Color
	Border     ui.Color
}

// DefaultTitleBarPalette is the DeepSeek-aligned light fallback titlebar palette.
var DefaultTitleBarPalette = TitleBarFallbackPalette{
	Background: ui.Hex("#f5f5f7"),
	Foreground: ui.Hex("#1d1d1f"),
	Muted:      ui.Hex("#6e6e73"),
	Border:     ui.Hex("#d2d2d7"),
}

// AmbientGradientDefaultHex returns the 7-slot default hex palette for the
// ambient gradient backdrop in light or dark mode.
func AmbientGradientDefaultHex(dark bool) [7]string {
	if dark {
		return [7]string{"#283142", "#172554", "#4176e6", "#2563eb", "#5686fe", "#22c55e", "#f59e0b"}
	}
	return [7]string{"#edf3fe", "#dbeafe", "#7aaaff", "#60a5fa", "#b7c8fe", "#4ed17e", "#f7ad31"}
}

// ANSIBasicPalette holds the 16 classic xterm/VGA ANSI base colors (SGR 0..15)
// used by the inert ANSI text projector in internal/ui/widgets/ansi.
var ANSIBasicPalette = [16]ui.Color{
	ui.RGB(0, 0, 0),
	ui.RGB(187, 0, 0),
	ui.RGB(0, 187, 0),
	ui.RGB(187, 187, 0),
	ui.RGB(0, 0, 187),
	ui.RGB(187, 0, 187),
	ui.RGB(0, 187, 187),
	ui.RGB(187, 187, 187),
	ui.RGB(85, 85, 85),
	ui.RGB(255, 85, 85),
	ui.RGB(0, 255, 0),
	ui.RGB(255, 255, 85),
	ui.RGB(85, 85, 255),
	ui.RGB(255, 85, 255),
	ui.RGB(85, 255, 255),
	ui.RGB(255, 255, 255),
}

// ANSI semantic blue/cyan projection accents used on transparent backgrounds.
var (
	ANSIBrightBlue = ui.RGB(96, 165, 250)
	ANSICyan       = ui.RGB(37, 99, 235)
	ANSIBrightCyan = ui.RGB(59, 130, 246)
)

// BootSceneStop is one vertical color stop in the startup sea/sky backdrop.
type BootSceneStop struct {
	At    float32
	Color ui.Color
}

// BootScenePalette holds the Whale Isle 0.3.15 boot-tokens.css sea/sky colors
// for one color scheme.
type BootScenePalette struct {
	Ink, Muted, Brand, Alert, Hairline, Log, Panel ui.Color
	Underwater, Falloff, Abyss                     ui.Color
	UnderAlert                                     ui.Color
	Clouds                                         [3]ui.Color
	Stops                                          []BootSceneStop
	MilkyWayBand                                   ui.Color
	StarDust                                       ui.Color
	BrightStar                                     ui.Color
	WarmStar                                       ui.Color
	SeaParticle                                    ui.Color
}

var (
	bootDayPalette = BootScenePalette{
		Ink:          ui.RGB(24, 42, 54),
		Muted:        ui.RGB(96, 116, 128),
		Brand:        ui.RGB(24, 42, 54),
		Alert:        ui.RGB(198, 46, 36),
		Hairline:     ui.RGBA(30, 60, 76, .38),
		Log:          ui.RGB(230, 244, 249),
		Panel:        ui.RGBA(248, 251, 253, .92),
		UnderAlert:   ui.RGB(140, 30, 22),
		Underwater:   ui.RGBA(96, 150, 176, .30),
		Falloff:      ui.RGBA(255, 255, 255, .5),
		Abyss:        ui.RGBA(40, 80, 105, .18),
		Clouds:       [3]ui.Color{ui.RGBA(255, 240, 214, .7), ui.RGBA(182, 212, 228, .62), ui.RGBA(208, 228, 238, .6)},
		Stops:        []BootSceneStop{{0, ui.RGB(241, 246, 248)}, {.55, ui.RGB(229, 239, 243)}, {.62, ui.RGB(204, 227, 235)}, {.70, ui.RGB(160, 192, 210)}, {.85, ui.RGB(118, 160, 182)}, {1, ui.RGB(84, 128, 152)}},
		MilkyWayBand: ui.RGB(160, 200, 228),
		StarDust:     ui.RGB(214, 232, 246),
		BrightStar:   ui.RGB(240, 248, 254),
		WarmStar:     ui.RGB(255, 232, 200),
		SeaParticle:  ui.RGBA(60, 110, 135, .28),
	}
	bootNightPalette = BootScenePalette{
		Ink:          ui.RGB(234, 240, 244),
		Muted:        ui.RGB(118, 132, 144),
		Brand:        ui.RGBA(214, 226, 236, .68),
		Alert:        ui.RGB(255, 92, 80),
		Hairline:     ui.RGBA(190, 224, 240, .4),
		Log:          ui.RGB(132, 194, 214),
		Panel:        ui.RGBA(8, 16, 26, .88),
		UnderAlert:   ui.RGB(255, 140, 128),
		Underwater:   ui.RGBA(14, 44, 66, .52),
		Falloff:      ui.RGBA(96, 170, 200, .16),
		Abyss:        ui.RGBA(1, 6, 12, .55),
		Clouds:       [3]ui.Color{ui.RGBA(72, 112, 168, .22), ui.RGBA(116, 88, 154, .17), ui.RGBA(60, 120, 150, .16)},
		Stops:        []BootSceneStop{{0, ui.RGB(2, 4, 9)}, {.40, ui.RGB(4, 9, 17)}, {.55, ui.RGB(8, 18, 30)}, {.62, ui.RGB(12, 34, 48)}, {.78, ui.RGB(8, 24, 38)}, {1, ui.RGB(4, 13, 23)}},
		MilkyWayBand: ui.RGB(160, 200, 228),
		StarDust:     ui.RGB(214, 232, 246),
		BrightStar:   ui.RGB(240, 248, 254),
		WarmStar:     ui.RGB(255, 232, 200),
		SeaParticle:  ui.RGBA(175, 212, 230, .5),
	}
)

// BootSceneColors returns the startup page sea/sky palette for dark or light mode.
func BootSceneColors(dark bool) *BootScenePalette {
	if dark {
		return &bootNightPalette
	}
	return &bootDayPalette
}
