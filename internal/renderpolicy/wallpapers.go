package renderpolicy

import (
	"context"
	"image"
	"math"
	"strings"

	"whaleisle/internal/store/storelocale"
)

const (
	// MinGlassOpacity is the lower end of the appearance slider and, matching
	// the Wisle install default, also the opacity a fresh or reset appearance uses.
	MinGlassOpacity     = 40
	DefaultGlassOpacity = MinGlassOpacity
)

// WallpaperCrop describes the normalized crop rectangle for an imported wallpaper.
type WallpaperCrop struct {
	Aspect float64 `json:"aspect"`
	Zoom   float64 `json:"zoom"`
	X      float64 `json:"x"`
	Y      float64 `json:"y"`
}

// DefaultWallpaperCrop returns the default 16:9 centered wallpaper crop.
func DefaultWallpaperCrop() WallpaperCrop {
	return WallpaperCrop{Aspect: 16.0 / 9, Zoom: 1, X: .5, Y: .5}
}

// WallpaperSource describes one wallpaper catalog source entry.
type WallpaperSource struct {
	ID   string `json:"id"`
	Kind string `json:"kind"`
	Name string `json:"name"`
	URL  string `json:"url,omitempty"`
}

// WallpaperItem describes one catalog or favorite wallpaper entry.
type WallpaperItem struct {
	ID        string `json:"id"`
	SourceID  string `json:"sourceId"`
	Title     string `json:"title"`
	Copyright string `json:"copyright,omitempty"`
	ThumbURL  string `json:"thumbUrl"`
	ImageURL  string `json:"imageUrl"`
}

// WallpaperQuery describes a catalog query against a wallpaper source.
type WallpaperQuery struct {
	Source     WallpaperSource
	Search     string
	Categories string
	Year       int
	Page       int
}

// WallpaperResult holds one page of catalog query items.
type WallpaperResult struct {
	Items    []WallpaperItem
	NextPage int
	Warning  string
}

// DefaultWallpaperSources returns the built-in catalog source list.
func DefaultWallpaperSources() []WallpaperSource {
	return []WallpaperSource{
		{ID: "bing", Kind: "bing", Name: localeT(storelocale.KeyStoreWallpapersBing)},
		{ID: "wallhaven", Kind: "wallhaven", Name: "Wallhaven"},
	}
}

func localeT(key string) string       { return storelocale.T(key) }
func localePick(zh, en string) string { return storelocale.Pick(zh, en) }

// WallpaperPreferences holds all pure appearance, backdrop, glass, and cursor
// decoration settings shared across desktop, settings, theme, and chrome layers.
type WallpaperPreferences struct {
	SkinWallpaperEnabled bool              `json:"skinWallpaperEnabled"`
	CursorEnabled        bool              `json:"cursorEffectEnabled"`
	CursorEffect         string            `json:"cursorEffect"`
	CursorPreset         string            `json:"cursorEffectPreset"`
	CursorColors         [6]string         `json:"cursorEffectColors"`
	CursorSpeed          float64           `json:"cursorEffectSpeed"`
	CursorSize           float64           `json:"cursorEffectSize"`
	MetallicButtons      bool              `json:"metallicPaintEnabled"`
	Sources              []WallpaperSource `json:"wallpaperSources"`
	Favorites            []WallpaperItem   `json:"wallpaperFavorites"`
	Original             string            `json:"wallpaperOriginal"`
	Crop                 WallpaperCrop     `json:"wallpaperCrop"`
	Blur                 float64           `json:"wallpaperBlur"`
	Pixelate             float64           `json:"wallpaperPixelate"`
	Glass                float64           `json:"glassOpacity"`
	Terminal             float64           `json:"terminalOpacity"`
	Transparent          bool              `json:"transparentTheme"`
	HideSidebarMask      bool              `json:"sidebarMaskHidden"`
	Preset               string            `json:"backgroundEffectPreset"`
	Effect               string            `json:"backgroundEffect"`
	// EffectExplicit records that the user/Host chose backgroundEffect, so an
	// untouched profile stays flat instead of inheriting a seeded gradient.
	EffectExplicit bool      `json:"-"`
	Variant        string    `json:"backgroundEffectVariant"`
	Speed          float64   `json:"backgroundEffectSpeed"`
	Count          float64   `json:"backgroundEffectCount"`
	Colors         [7]string `json:"backgroundEffectColors"`
}

// DefaultWallpaperPreferences returns the baseline appearance preferences used
// as the rendering reference and schema fallback for legacy stored profiles.
func DefaultWallpaperPreferences() WallpaperPreferences {
	return WallpaperPreferences{
		SkinWallpaperEnabled: true,
		CursorEffect:         "trail",
		CursorPreset:         "default",
		CursorSpeed:          100,
		CursorSize:           100,
		Sources:              DefaultWallpaperSources(),
		Crop:                 DefaultWallpaperCrop(),
		Glass:                80,
		Terminal:             75,
		HideSidebarMask:      true,
		Preset:               "default",
		Effect:               "none",
		Variant:              "orbs",
		Speed:                190,
		Count:                5,
		Colors:               [7]string{},
	}
}

// NormalizeWallpaperEffect resolves the backdrop effect for a profile: without
// a wallpaper image only an explicit choice can paint the ambient gradient; an
// unset or empty effect falls back to the flat theme base.
func NormalizeWallpaperEffect(path string, p WallpaperPreferences) WallpaperPreferences {
	p.Effect = strings.TrimSpace(p.Effect)
	if strings.TrimSpace(path) != "" {
		return p
	}
	if !p.EffectExplicit || p.Effect == "" {
		p.Effect = "none"
	}
	return p
}

// Clone returns a copy of p with detached Sources and Favorites slices.
func (p WallpaperPreferences) Clone() WallpaperPreferences {
	p.Sources = append([]WallpaperSource(nil), p.Sources...)
	p.Favorites = append([]WallpaperItem(nil), p.Favorites...)
	return p
}

// ApplyCursorPreset preserves the original e9 palette/speed/size bundles.
func (p *WallpaperPreferences) ApplyCursorPreset(id string) {
	p.CursorPreset = id
	p.CursorColors = [6]string{}
	p.CursorSpeed = 100
	p.CursorSize = 100
	switch id {
	case "rainbow":
		p.CursorColors = [6]string{"#f87171", "#fbbf24", "#4ade80", "#38bdf8", "#a78bfa", "#f472b6"}
		p.CursorSpeed = 120
	case "aurora":
		p.CursorColors = [6]string{"#34d399", "#22d3ee", "#a78bfa", "#4ade80", "#38bdf8", "#818cf8"}
		p.CursorSize = 110
	case "sunset":
		p.CursorColors = [6]string{"#fb923c", "#fb7185", "#f472b6", "#fbbf24", "#f87171", "#fdba74"}
		p.CursorSpeed = 90
		p.CursorSize = 120
	case "ocean":
		p.CursorColors = [6]string{"#38bdf8", "#2dd4bf", "#60a5fa", "#818cf8", "#22d3ee", "#67e8f9"}
	case "sakura":
		p.CursorColors = [6]string{"#f9a8d4", "#f472b6", "#c4b5fd", "#fda4af", "#fbcfe8", "#e879f9"}
		p.CursorSpeed = 80
		p.CursorSize = 90
	}
}

// WallpaperPresetColors returns the 7-slot color palette for a named ambient
// background preset.
func WallpaperPresetColors(id string) [7]string {
	switch id {
	case "dune":
		return [7]string{"#D1D6DC", "#C6C4DB", "#F4F4F8", "#B7D4C8", "#B2D0CB", "#D0D4DD", "#CED5DD"}
	case "aurora":
		return [7]string{"", "", "#34d399", "#22d3ee", "#a78bfa", "#4ade80", "#38bdf8"}
	case "sunset":
		return [7]string{"", "", "#fb923c", "#fb7185", "#f472b6", "#fbbf24", "#f87171"}
	case "ocean":
		return [7]string{"", "", "#38bdf8", "#2dd4bf", "#60a5fa", "#818cf8", "#22d3ee"}
	case "sakura":
		return [7]string{"", "", "#f9a8d4", "#f472b6", "#c4b5fd", "#fda4af", "#fbcfe8"}
	}
	return [7]string{}
}

// ClampWallpaperEffectSpeed clamps background effect speed to [20, 300]
// (rounded integer), defaulting non-finite values to 190.
func ClampWallpaperEffectSpeed(v float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return 190
	}
	return math.Min(300, math.Max(20, math.Round(v)))
}

// ClampWallpaperEffectCount clamps background effect blob count to [1, 5],
// defaulting non-finite values to 5.
func ClampWallpaperEffectCount(v float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return 5
	}
	return math.Min(5, math.Max(1, math.Round(v)))
}

// NormalizeWallpaperEffectVariant maps unknown background variants to "orbs".
func NormalizeWallpaperEffectVariant(v string) string {
	switch strings.TrimSpace(v) {
	case "aurora", "chaos", "rays":
		return strings.TrimSpace(v)
	default:
		return "orbs"
	}
}

// NormalizeWallpaperEffectPreset resolves unknown preset IDs to "default".
func NormalizeWallpaperEffectPreset(v string) string {
	switch strings.TrimSpace(v) {
	case "default", "aurora", "sunset", "ocean", "sakura", "dune", "custom":
		return strings.TrimSpace(v)
	default:
		return "default"
	}
}

// StartGradientRender executes an ambient gradient raster pass off the UI
// thread and delivers the rendered RGBA image (or nil if canceled/failed) to
// onDone so UI caches can clear in-flight flags deterministically.
func StartGradientRender(ctx context.Context, render func(context.Context) *image.RGBA, onDone func(*image.RGBA)) {
	go func() {
		var pixels *image.RGBA
		if render != nil && (ctx == nil || ctx.Err() == nil) {
			pixels = render(ctx)
		}
		if onDone != nil {
			onDone(pixels)
		}
	}()
}
