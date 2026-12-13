package wallpapers

import "whaleisle/internal/renderpolicy"

const (
	// MinGlassOpacity is the lower end of the appearance slider and, matching
	// the Wisle install default, also the opacity a fresh or reset appearance uses.
	MinGlassOpacity     = renderpolicy.MinGlassOpacity
	DefaultGlassOpacity = renderpolicy.DefaultGlassOpacity
)

type Preferences = renderpolicy.WallpaperPreferences

func Defaults() Preferences { return renderpolicy.DefaultWallpaperPreferences() }

func NormalizeEffect(path string, p Preferences) Preferences {
	return renderpolicy.NormalizeWallpaperEffect(path, p)
}

func PresetColors(id string) [7]string { return renderpolicy.WallpaperPresetColors(id) }

func ClampEffectSpeed(v float64) float64 { return renderpolicy.ClampWallpaperEffectSpeed(v) }

func ClampEffectCount(v float64) float64 { return renderpolicy.ClampWallpaperEffectCount(v) }

func NormalizeEffectVariant(v string) string { return renderpolicy.NormalizeWallpaperEffectVariant(v) }

func NormalizeEffectPreset(v string) string { return renderpolicy.NormalizeWallpaperEffectPreset(v) }
