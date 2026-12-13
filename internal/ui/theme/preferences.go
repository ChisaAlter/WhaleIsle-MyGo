package theme

import (
	"fmt"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"

	"whaleisle/internal/renderpolicy"
	"whaleisle/internal/ui/i18n"
)

// ValidationError is a preference the editor refuses before it saves anything.
// Its sentence is written for a person in the interface language, so it is the
// message itself rather than something to put behind 详情.
type ValidationError = renderpolicy.ThemeValidationError

func invalid(key string, args ...any) error {
	sentence := i18n.T(key)
	if len(args) > 0 {
		sentence = fmt.Sprintf(sentence, args...)
	}
	return ValidationError{Sentence: sentence}
}

// FontPreference uses MyGo's native font-family fallback list and DIP size.
type FontPreference = renderpolicy.ThemeFontPreference

// DefaultTextFamily mirrors ui-theme/src/styles/base.css (with Inter prioritized on Windows).
const DefaultTextFamily = renderpolicy.DefaultThemeTextFamily

// base.css deliberately omits a generic monospace tail from code: Windows
// CJK text should reach the explicit PingFang/YaHei fallback, not SimSun.
const DefaultCodeFamily = renderpolicy.DefaultThemeCodeFamily

const (
	minFontSize = renderpolicy.MinThemeFontSize
	maxFontSize = renderpolicy.MaxThemeFontSize
)

type Seed = renderpolicy.ThemeSeed
type Family = renderpolicy.ThemeFamily
type Preferences = renderpolicy.ThemePreferences

var library = renderpolicy.BuiltinThemeLibrary()

func Defaults() Preferences { return renderpolicy.DefaultThemePreferences() }
func Library() []Family     { return library }

var preferenceState = struct {
	sync.RWMutex
	value    Preferences
	rendered Preferences
	selected selectedFamilies
}{value: Defaults(), rendered: renderPreferences(Defaults()), selected: selectFamilies(Defaults())}

// selectedFamilies holds the palettes the chosen families derive. Resolve runs
// for themed elements throughout every frame (each sidebar row among them), so
// they are derived once per SetPreferences rather than on every call.
type selectedFamilies struct {
	light, dark       Colors
	hasLight, hasDark bool
}

func selectFamilies(p Preferences) selectedFamilies {
	var out selectedFamilies
	l, d := p.Family(p.Light), p.Family(p.Dark)
	if l.ID != "deepseek" {
		out.light, out.hasLight = palette(l.Light, false), true
	}
	if d.ID != "deepseek" {
		out.dark, out.hasDark = palette(d.Dark, true), true
	}
	return out
}

func preferencesEqual(a, b Preferences) bool {
	if a.Light != b.Light || a.Dark != b.Dark ||
		a.Interface != b.Interface || a.Chat != b.Chat ||
		a.Code != b.Code || a.Composer != b.Composer || a.Terminal != b.Terminal ||
		len(a.Custom) != len(b.Custom) {
		return false
	}
	for i := range a.Custom {
		x, y := a.Custom[i], b.Custom[i]
		if x.ID != y.ID || x.Name != y.Name || x.Skin != y.Skin || x.Wallpaper != y.Wallpaper || !seedEqual(x.Light, y.Light) || !seedEqual(x.Dark, y.Dark) {
			return false
		}
	}
	return true
}

func seedEqual(a, b Seed) bool {
	if a.Background != b.Background || a.Foreground != b.Foreground || a.Accent != b.Accent ||
		(a.Contrast == nil) != (b.Contrast == nil) || len(a.Overrides) != len(b.Overrides) {
		return false
	}
	if a.Contrast != nil && *a.Contrast != *b.Contrast {
		return false
	}
	for k, v := range a.Overrides {
		if bV, ok := b.Overrides[k]; !ok || bV != v {
			return false
		}
	}
	return true
}

func SetPreferences(p Preferences) {
	p = p.Normalized()
	preferenceState.RLock()
	same := preferencesEqual(preferenceState.value, p)
	preferenceState.RUnlock()
	if same {
		return
	}
	p = p.Clone()
	rendered := renderPreferences(p)
	selected := selectFamilies(p)
	preferenceState.Lock()
	preferenceState.value = p
	preferenceState.rendered = rendered
	preferenceState.selected = selected
	preferencesRev.Add(1)
	preferenceState.Unlock()
}

var preferencesRev atomic.Uint64

// Revision counts committed preference changes. A memo key folding
// preference-derived metrics (Interface.Size, font choices) mixes it in, so
// a preference change rebuilds the region.
func Revision() uint64 { return preferencesRev.Load() }

func CurrentPreferences() Preferences {
	preferenceState.RLock()
	defer preferenceState.RUnlock()
	return preferenceState.value.Clone()
}
func InterfaceSize(base float32) float32 { return base * CurrentPreferences().Interface.Size / 16 }
func ChatSize(base float32) float32      { return base * CurrentPreferences().Chat.Size / 14 }
func CodeSize(base float32) float32      { return base * CurrentPreferences().Code.Size / 13 }
func mix(a, b string, t float64) string {
	x, _ := strconv.ParseUint(strings.TrimPrefix(a, "#"), 16, 24)
	y, _ := strconv.ParseUint(strings.TrimPrefix(b, "#"), 16, 24)
	var out uint64
	for _, shift := range []uint{16, 8, 0} {
		u := float64((x >> shift) & 255)
		v := float64((y >> shift) & 255)
		out |= uint64(u+(v-u)*t+.5) << shift
	}
	return fmt.Sprintf("#%06x", out)
}
func palette(s Seed, dark bool) Colors {
	c := deepseekLight
	if dark {
		c = deepseekDark
	}
	c.BG = s.Background
	c.FG = s.Foreground
	c.Accent = s.Accent
	c.Muted = mix(c.FG, c.BG, .42)
	c.Caption = mix(c.FG, c.BG, .6)
	c.Field = mix(c.BG, c.FG, .06)
	c.Sidebar = mix(c.BG, c.FG, .025)
	c.Titlebar = c.Sidebar
	c.Border = mix(c.BG, c.FG, .12)
	hoverAlpha, pressedAlpha := .06, .10
	if dark {
		hoverAlpha, pressedAlpha = .08, .14
	}
	c.Hover = familyAlpha(c.FG, hoverAlpha)
	c.Pressed = familyAlpha(c.FG, pressedAlpha)
	c.Bubble = mix(c.BG, c.Accent, .12)
	c.InputMajor = c.Field
	c.SelectorFill = c.Field
	c.ButtonInfoFill = c.Accent
	// Custom families use the original derive.ts info-hover tint. The original
	// info button has no separate active rule, so native pressed uses this too.
	tint := "#000000"
	if dark {
		tint = "#ffffff"
	}
	c.ButtonInfoHover = mix(c.Accent, tint, .18)
	c.ButtonFG = c.BG
	return derivePalette(c, s)
}
func selectedPalettes(t Theme) Theme {
	preferenceState.RLock()
	s := preferenceState.selected
	preferenceState.RUnlock()
	if s.hasLight {
		t.Light = s.light
	}
	if s.hasDark {
		t.Dark = s.dark
	}
	return t
}
