// Package theme provides shell design tokens inspired by the Electron
// harness --dsw-* CSS variables (see reference/electron mobile tokens and
// src/shared/themes.js FAMILY_SEEDS).
//
// Config stores a theme id. A profile with no stored theme starts on
// FirstRunThemeID, the dark palette the product ships; Resolve maps that id to
// a Theme with light and dark palettes. BackgroundColor returns a value
// suitable for mygo.WindowOptions.BackgroundColor, including the
// light-dark(#light, #dark) form when the theme follows the system scheme.
// Optional window wallpaper uses config goWallpaperPath; see wallpaper.go
// (mygo v0.3.5 has no WindowOptions.BackgroundImage — the shell paints
// wallpaper in the root view when the path is set).
package theme

import (
	"strings"

	"whaleisle/internal/renderpolicy"
)

// Well-known theme ids accepted by Resolve.
const (
	// DefaultID is the deepseek family id, which Resolve also uses for unknown
	// ids. internal/config Defaults stores FirstRunThemeID instead.
	DefaultID = "deepseek"
	// IDSystem follows the OS light/dark preference via light-dark() strings.
	IDSystem = "system"
	// IDDeepseekDark forces the deepseek dark palette.
	IDDeepseekDark = "deepseek.dark"
	// IDDeepseekLight forces the deepseek light palette.
	IDDeepseekLight = "deepseek.light"
	// FirstRunThemeID is the theme of a fresh profile (internal/config
	// DefaultTheme): the deepseek family, which follows the OS light/dark
	// preference like the harness install default. A stored theme id always
	// wins.
	FirstRunThemeID = DefaultID
)

// Scheme values for Theme.Scheme.
const (
	SchemeLight  = "light"
	SchemeDark   = "dark"
	SchemeSystem = "system"
)

// Colors holds semantic UI colors as CSS color strings (hex or rgba).
// Field names mirror the Electron chrome tokens (bg/fg/accent/…) plus
// shell chrome surfaces (sidebar, titlebar).
type Colors struct {
	BG              string // --dsw-alias-bg-base
	FG              string // --dsw-alias-label-primary
	Muted           string // --dsw-alias-label-tertiary
	Secondary       string // --dsw-alias-label-secondary
	Caption         string // --dsw-alias-label-caption / composer placeholder
	Accent          string // --dsw-alias-state-business-primary (deepseek-500 light, rgb(103, 158, 254) dark)
	Border          string // --dsw-alias-border-l2
	Field           string // raised surface: --dsw-alias-bg-layer-1 (dark #232324; light reads module-platform #f5f6f7 where the token is #ffffff)
	Sidebar         string // --dsw-specific-sidebar-fill
	Titlebar        string // titlebar / chrome strip
	Hover           string // --dsw-alias-interactive-bg-hover
	Pressed         string // --dsw-alias-interactive-bg-active
	ButtonFG        string // --dsw-alias-label-primary-foreground / on-accent text
	Bubble          string // --dsw-specific-bubble
	BubbleHighlight string // --dsw-specific-bubble-highlight
	InputMajor      string // --dsw-specific-input-major (glass-opacity 80%)
	ButtonInfoFill  string // --dsw-alias-button-info-fill
	ButtonInfoHover string // --dsw-alias-button-info-hover (also active)
	// BrandPrimary/Hover carry --dsw-alias-button-primary-fill/hover: the
	// monochrome primary button (nearly black in light, nearly white in dark),
	// not the blue info fill.
	BrandPrimary      string
	BrandPrimaryHover string
	// BorderL3 is --dsw-alias-border-l3, the 0.5 DIP outline-button stroke.
	BorderL3 string
	// BorderL4 is --dsw-alias-border-l4, the heavier 0.5 DIP panel stroke
	// (the reference's .guide panel).
	BorderL4 string
	// ToolbarFill/Hover are --dsw-alias-button-tool-bar-fill/hover.
	ToolbarFill  string
	ToolbarHover string
	// Danger/DangerHover are --dsw-alias-state-error-primary and the derived
	// pressed shade, the destructive fill.
	Danger       string
	DangerHover  string
	SelectorFill string // --dsw-specific-selector
	// Context and turn-trigger surfaces have distinct reference tokens.
	BorderL1     string // --dsw-alias-border-l1
	CodeBlock    string // --dsw-alias-markdown-code-block
	TriggerBG    string // --dsw-alias-turn-trigger-bg
	TriggerHover string // --dsw-alias-turn-trigger-bg-hover
}

// Theme is a resolved family with both palettes and a scheme preference.
type Theme struct {
	ID     string // family id after resolve (never empty)
	Name   string
	Scheme string // light | dark | system
	Light  Colors
	Dark   Colors
}

// deepseekLight mirrors official dsh web light tokens (dsh-webui-tokens.css).
var deepseekLight = Colors{
	BG:        renderpolicy.DefaultLightPalette.Background,
	FG:        renderpolicy.DefaultLightPalette.Text,
	Muted:     renderpolicy.DefaultLightPalette.Secondary,
	Secondary: "#61666b",
	Caption:   "#6c7179",
	Accent:    renderpolicy.DefaultLightPalette.Accent,
	Border:    renderpolicy.DefaultLightPalette.Border,
	// Raised surface. --dsw-alias-bg-layer-1 is rgb(255, 255, 255) here
	// (mixWallpaperSurfaces' light "raised" fallback, neutral-bluish-00); this
	// value instead reads --dsw-alias-bg-module-platform (rgb(245, 246, 247)),
	// which keeps light-mode wells visible against the white base. Matching the
	// sheet would need #ffffff and is left to a wave that can retune the surfaces
	// sharing the token (see the Wave 9 token report).
	Field:             renderpolicy.DefaultLightPalette.Surface,
	Sidebar:           "#f9fafb",
	Titlebar:          "#f9fafb",
	Hover:             "rgba(38, 49, 72, 0.06)",
	Pressed:           "rgba(38, 49, 72, 0.1)",
	ButtonFG:          "#ffffff",
	Bubble:            "rgb(237, 243, 254)",
	BubbleHighlight:   "rgb(211, 226, 255)",
	InputMajor:        "rgba(255, 255, 255, 0.8)",
	ButtonInfoFill:    "rgb(47, 99, 212)",
	ButtonInfoHover:   "rgb(36, 80, 181)",
	BrandPrimary:      "#0f1115",         // --dsw-alias-brand-primary (neutral-bluish-1000)
	BrandPrimaryHover: "rgb(67, 69, 74)", // --dsw-alias-button-primary-hover (neutral-bluish-750)
	BorderL3:          "rgba(0, 0, 0, 0.12)",
	BorderL4:          "rgba(0, 0, 0, 0.16)",
	ToolbarFill:       "rgba(84, 85, 87, 0.5)",
	ToolbarHover:      "rgba(84, 85, 87, 0.6)",
	Danger:            "rgb(209, 18, 18)",
	DangerHover:       "rgb(184, 16, 16)",
	SelectorFill:      "rgb(245, 246, 247)",
	BorderL1:          "rgba(0, 0, 0, 0.04)",
	CodeBlock:         "#f9fafb",
	TriggerBG:         "#f9fafb",
	TriggerHover:      "rgba(38, 49, 72, 0.06)",
}

// deepseekDark mirrors official dsh web dark tokens.
var deepseekDark = Colors{
	BG:        renderpolicy.DefaultDarkPalette.Background,
	FG:        renderpolicy.DefaultDarkPalette.Text,
	Muted:     renderpolicy.DefaultDarkPalette.Secondary,
	Secondary: "#cfd3d6",
	Caption:   "#8a8e96",
	// --dsw-alias-state-business-primary: the harness stylesheet resolves it to
	// --dsw-static-deepseek-400 (rgb(122, 170, 255)) in the dark half. The
	// app-level dsh-webui-tokens.css copy says rgb(103, 158, 254); the cascaded
	// value is the harness one, which the shell follows.
	Accent: renderpolicy.DefaultDarkPalette.Accent,
	Border: renderpolicy.DefaultDarkPalette.Border,
	// Raised surface, --dsw-alias-bg-layer-1: rgb(35, 35, 36), which is also
	// mixWallpaperSurfaces' dark "raised" fallback (neutral-bluish-875). The light
	// half reads --dsw-alias-bg-module-platform instead (see deepseekLight.Field).
	Field:           renderpolicy.DefaultDarkPalette.Surface,
	Sidebar:         "#1b1b1c",
	Titlebar:        "#232324",
	Hover:           "rgba(255, 255, 255, 0.08)",
	Pressed:         "rgba(255, 255, 255, 0.14)",
	ButtonFG:        "#0f1115",
	Bubble:          "rgb(44, 44, 46)",
	BubbleHighlight: "rgb(67, 69, 74)",
	// --dsw-specific-input-major: color-mix(rgb(44, 44, 46) 80%, transparent).
	InputMajor: "rgba(44, 44, 46, 0.8)",
	// --dsw-alias-button-info-fill follows state-business-primary here
	// (--dsw-static-deepseek-400); its hover is deepseek-500.
	ButtonInfoFill:  "rgb(122, 170, 255)",
	ButtonInfoHover: "rgb(103, 158, 254)",
	// --dsw-alias-brand-primary is neutral-bluish-50 in the dark half; the
	// primary button there is nearly white with dark foreground text.
	BrandPrimary:      "rgb(249, 250, 251)",
	BrandPrimaryHover: "rgb(235, 238, 242)",
	BorderL3:          "rgba(255, 255, 255, 0.16)",
	BorderL4:          "rgba(255, 255, 255, 0.20)",
	ToolbarFill:       "rgba(84, 85, 87, 0.5)",
	ToolbarHover:      "rgba(84, 85, 87, 0.6)",
	Danger:            "rgb(242, 90, 90)",
	DangerHover:       "rgb(244, 102, 102)",
	SelectorFill:      "rgb(53, 54, 56)",
	BorderL1:          "rgba(255, 255, 255, 0.06)",
	CodeBlock:         "#1b1b1c",
	TriggerBG:         "rgba(255, 255, 255, 0.08)",
	TriggerHover:      "rgba(255, 255, 255, 0.14)",
}

// Default returns the deepseek family with system scheme (light-dark window bg).
func Default() Theme {
	return Resolve(DefaultID)
}

// Resolve maps a config theme id to a Theme. Unknown or empty ids fall back
// to deepseek. Accepted ids:
//
//	deepseek          – family deepseek, scheme system (default)
//	system            – same as deepseek / system
//	deepseek.dark     – family deepseek, scheme dark
//	deepseek.light    – family deepseek, scheme light
//	dark / light      – deepseek family pinned to that scheme
func Resolve(id string) Theme {
	id = strings.TrimSpace(strings.ToLower(id))
	base := Theme{
		ID:     DefaultID,
		Name:   "DeepSeek",
		Scheme: SchemeSystem,
		Light:  deepseekLight,
		Dark:   deepseekDark,
	}
	base = selectedPalettes(base)
	switch id {
	case "", DefaultID, IDSystem:
		return base
	case IDDeepseekDark, SchemeDark:
		base.Scheme = SchemeDark
		return base
	case IDDeepseekLight, SchemeLight:
		base.Scheme = SchemeLight
		return base
	default:
		// Native hosts persist any installed family with a scheme suffix
		// ("codex.dark", "claude.light", …). When that family's palettes are not
		// installed the shell still uses the deepseek tokens, but the requested
		// scheme must survive: falling back to system left a persisted dark id
		// painting light on a light OS.
		switch {
		case strings.HasSuffix(id, ".dark"):
			base.Scheme = SchemeDark
		case strings.HasSuffix(id, ".light"):
			base.Scheme = SchemeLight
		}
		return base
	}
}

// ResolveWithSystem pins scheme to light or dark when the theme follows the
// system preference. Fixed light/dark themes ignore systemDark.
func ResolveWithSystem(id string, systemDark bool) Theme {
	t := Resolve(id)
	if t.Scheme != SchemeSystem {
		return t
	}
	if systemDark {
		t.Scheme = SchemeDark
	} else {
		t.Scheme = SchemeLight
	}
	return t
}

// BackgroundColor returns a CSS color for mygo.WindowOptions.BackgroundColor.
// System (and default deepseek) themes use light-dark so the empty window
// matches the desktop appearance before the first paint.
func (t Theme) BackgroundColor() string {
	switch t.Scheme {
	case SchemeDark:
		return t.Dark.BG
	case SchemeLight:
		return t.Light.BG
	default:
		return LightDark(t.Light.BG, t.Dark.BG)
	}
}

// Active returns the palette for the theme's scheme. For system scheme it
// uses systemDark to pick light or dark colors. Active is pure and stateless:
// it always returns t.Dark or t.Light directly.
func (t Theme) Active(systemDark bool) Colors {
	switch t.Scheme {
	case SchemeDark:
		return t.Dark
	case SchemeLight:
		return t.Light
	default:
		if systemDark {
			return t.Dark
		}
		return t.Light
	}
}

// LightDark formats a CSS light-dark() pair accepted by MyGo color fields.
func LightDark(light, dark string) string {
	return "light-dark(" + light + ", " + dark + ")"
}

// KnownIDs lists the theme ids Resolve treats as first-class (not unknown).
func KnownIDs() []string {
	return []string{DefaultID, IDSystem, IDDeepseekDark, IDDeepseekLight, SchemeDark, SchemeLight}
}
