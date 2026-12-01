package design

import "github.com/egoist/mygo/ui"

// Settings surface, badge, warning, and shadow tokens used by the settings UI
// when a theme palette does not expose a dedicated slot.
var (
	// SettingsInstallBadgeFill is the near-black installer badge fill (#4b5563)
	// that stays legible even when the control is disabled.
	SettingsInstallBadgeFill = ui.RGB(75, 85, 99)

	// SettingsProviderEnvWarn is the amber ink for missing-environment-variable
	// warnings in model provider cards.
	SettingsProviderEnvWarn = ui.RGB(217, 119, 6)

	// SettingsLightSurface is the white elevated card surface used in light mode
	// for model wells and theme library cards.
	SettingsLightSurface = ui.RGB(255, 255, 255)

	// SettingsCheckmarkLight is the high-contrast white checkmark ink painted on
	// dark selection badges in theme previews.
	SettingsCheckmarkLight = ui.RGB(255, 255, 255)

	// SettingsThemeCardHoverShadow is the soft elevation shadow applied when a
	// theme library card is hovered.
	SettingsThemeCardHoverShadow = ui.RGBA(0, 0, 0, .08)

	// SettingsThemeSwatchShadow is the subtle drop shadow under a theme preview
	// accent swatch dot.
	SettingsThemeSwatchShadow = ui.RGBA(0, 0, 0, .18)
)

const (
	// SettingsDefaultLightFieldHex is the historical light-mode Field hex used to
	// detect the default module-platform surface in ThemeLibrary.
	SettingsDefaultLightFieldHex = "#f5f6f7"

	// SettingsBeamDefaultAddHex is the initial hex color appended when a user
	// adds a new custom stop to the beam effect palette.
	SettingsBeamDefaultAddHex = "#ffffff"

	// Settings corner radii that sit between the base coss radius steps.
	SettingsRadiusSwatchBar float32 = 3
	SettingsRadiusChip      float32 = 4
	SettingsRadiusCard      float32 = 12
	SettingsRadiusPanel     float32 = 20
)

// SettingsTypingCustomDefault is the default [echo, caret, text] seed palette
// for custom typing effects.
var SettingsTypingCustomDefault = [3]string{"#e2e8f0", "#60a5fa", "#64748b"}

var settingsTypingPalettes = map[string][3]string{
	"ocean":  {"#7dd3fc", "#38bdf8", "#0284c7"},
	"sunset": {"#fdba74", "#fb923c", "#ea580c"},
	"candy":  {"#f9a8d4", "#ec4899", "#db2777"},
	"forest": {"#86efac", "#34d399", "#059669"},
	"violet": {"#c4b5fd", "#8b5cf6", "#7c3aed"},
	"ember":  {"#fcd34d", "#f59e0b", "#d97706"},
}

// SettingsTypingPalette returns the preset [echo, caret, text] hex triplet for
// the named typing effect color scheme, or the zero value if unknown.
func SettingsTypingPalette(id string) [3]string {
	return settingsTypingPalettes[id]
}

var settingsBeamPalettes = map[string][]string{
	"legacy":  {"#ff3264", "#288cff", "#32c850", "#1eb9aa", "#6446ff", "#ff7828", "#f032b4"},
	"warm":    {"#ff4d6d", "#ff8c42", "#ffd166", "#ef476f", "#ff4d6d"},
	"aurora":  {"#42e8c8", "#3f8cff", "#8a5cf6", "#e45bff", "#42e8c8"},
	"rose":    {"#ff4f81", "#ff79c6", "#c77dff", "#7b61ff", "#ff4f81"},
	"glacier": {"#d9f7ff", "#6edff6", "#328bff", "#5b6dff", "#d9f7ff"},
	"cyber":   {"#00f0ff", "#00ff8f", "#b6ff00", "#ffed00", "#00f0ff"},
	"sunset":  {"#ff5f6d", "#ffc371", "#ff9a8b", "#ff6a88", "#ff5f6d"},
	"cyan":    {"#31d7ff", "#1eb9aa", "#64a8ff", "#31d7ff"},
}

// SettingsBeamPalette returns a fresh copy of the named beam preset palette.
func SettingsBeamPalette(id string) ([]string, bool) {
	colors, ok := settingsBeamPalettes[id]
	if !ok {
		return nil, false
	}
	return append([]string(nil), colors...), true
}

// SettingsPointerPreviewPalette returns a fresh copy of the three preview swatch
// hex colors for a pointer effect kind ("trail" or "splash").
func SettingsPointerPreviewPalette(kind string) []string {
	if kind == "trail" {
		return []string{"#22d3ee", "#a78bfa", "#f472b6"}
	}
	return []string{"#60a5fa", "#2dd4bf", "#34d399"}
}
