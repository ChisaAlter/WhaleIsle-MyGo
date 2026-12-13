package renderpolicy

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
)

const (
	ThemeSkinDefault = "default"
	ThemeSkinCodex   = "codex"
	ThemeSkinClaude  = "claude"
)

const (
	keyThemeFontSizeRange     = "theme.validate.font_size_range"
	keyThemeNameRequired      = "theme.validate.name_required"
	keyThemeSkinUnsupported   = "theme.validate.skin_unsupported"
	keyThemeWallpaperFormat   = "theme.validate.wallpaper_format"
	keyThemeContrastRange     = "theme.validate.contrast_range"
	keyThemeColorFormatSyntax = "theme.validate.color_format"
	keyThemeSelectionRequired = "theme.validate.selection_required"
)

// ThemeValidationError is a preference the editor refuses before it saves anything.
// Its sentence is written for a person in the interface language, so it is the
// message itself rather than something to put behind 详情.
type ThemeValidationError struct{ Sentence string }

func (e ThemeValidationError) Error() string { return e.Sentence }

func invalidThemePref(key string, args ...any) error {
	sentence := localeT(key)
	if len(args) > 0 {
		sentence = fmt.Sprintf(sentence, args...)
	}
	return ThemeValidationError{Sentence: sentence}
}

// ThemeFontPreference uses MyGo's native font-family fallback list and DIP size.
type ThemeFontPreference struct {
	Family string  `json:"family"`
	Size   float32 `json:"size"`
}

// DefaultThemeCodeFamily deliberately omits a generic monospace tail from code:
// Windows CJK text should reach the explicit PingFang/YaHei fallback, not SimSun.
const DefaultThemeCodeFamily = "'SF Mono', 'JetBrains Mono', 'Fira Code', Consolas, 'Liberation Mono', Menlo, Courier, 'PingFang SC', 'Microsoft YaHei'"

const (
	MinThemeFontSize float32 = 8
	MaxThemeFontSize float32 = 48
)

type ThemeSeed struct {
	Background string            `json:"background"`
	Foreground string            `json:"foreground"`
	Accent     string            `json:"accent"`
	Contrast   *float64          `json:"contrast,omitempty"`
	Overrides  map[string]string `json:"overrides,omitempty"`
}

type ThemeFamily struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	Light     ThemeSeed `json:"light"`
	Dark      ThemeSeed `json:"dark"`
	Skin      string    `json:"skin,omitempty"`
	Wallpaper string    `json:"wallpaper,omitempty"`
}

// builtinThemeFamilyNamesEN pairs each localized built-in family ID with its
// English display name. It is code, not data: the stored ThemeFamily keeps one
// Name field so the Host-authoritative settings schema stays unchanged.
var builtinThemeFamilyNamesEN = map[string]string{
	"midnight": "Midnight",
	"celadon":  "Celadon",
	"violet":   "Violet",
	"amber":    "Amber",
	"paper":    "Paper",
	"contrast": "Contrast",
}

func builtinThemeFamilyName(id string) string {
	for _, f := range builtinThemeLibrary {
		if f.ID == id {
			return f.Name
		}
	}
	return ""
}

// LocalizedName renders the family name in the active locale. A library
// family whose ID and Name still match the built-in entry picks between the
// Chinese name and its built-in English one; anything else keeps the legacy
// behavior of splitting a stored "zh / en" name or showing Name as stored.
func (f ThemeFamily) LocalizedName() string {
	name := f.Name
	if en, ok := builtinThemeFamilyNamesEN[f.ID]; ok && name == builtinThemeFamilyName(f.ID) {
		return localePick(name, en)
	}
	if zh, en, ok := strings.Cut(name, " / "); ok {
		return localePick(zh, en)
	}
	return name
}

type ThemePreferences struct {
	Light     string              `json:"light"`
	Dark      string              `json:"dark"`
	Custom    []ThemeFamily       `json:"custom"`
	Interface ThemeFontPreference `json:"interface"`
	Chat      ThemeFontPreference `json:"chat"`
	Code      ThemeFontPreference `json:"code"`
	Composer  ThemeFontPreference `json:"composer"`
	Terminal  ThemeFontPreference `json:"terminal"`
}

func DefaultThemePreferences() ThemePreferences {
	return ThemePreferences{
		Light:     "deepseek",
		Dark:      "deepseek",
		Interface: ThemeFontPreference{Family: DefaultThemeTextFamily, Size: 16},
		Chat:      ThemeFontPreference{Family: DefaultThemeTextFamily, Size: 14},
		Code:      ThemeFontPreference{Family: DefaultThemeCodeFamily, Size: 13},
		Composer:  ThemeFontPreference{Family: DefaultThemeTextFamily, Size: 14},
		Terminal:  ThemeFontPreference{Family: "monospace", Size: 13},
	}
}

func (p ThemePreferences) Clone() ThemePreferences {
	p.Custom = append([]ThemeFamily(nil), p.Custom...)
	for i := range p.Custom {
		p.Custom[i].Light = p.Custom[i].Light.Clone()
		p.Custom[i].Dark = p.Custom[i].Dark.Clone()
	}
	return p
}

func (s ThemeSeed) Clone() ThemeSeed {
	if s.Contrast != nil {
		value := *s.Contrast
		s.Contrast = &value
	}
	if s.Overrides != nil {
		values := map[string]string{}
		for k, v := range s.Overrides {
			values[k] = v
		}
		s.Overrides = values
	}
	return s
}

func (s ThemeSeed) ContrastValue() float64 {
	if s.Contrast == nil {
		return 46
	}
	return *s.Contrast
}

func (p ThemePreferences) Normalized() ThemePreferences {
	d := DefaultThemePreferences()
	if p.Light == "" {
		p.Light = d.Light
	}
	if p.Dark == "" {
		p.Dark = d.Dark
	}
	for _, pair := range []struct {
		p *ThemeFontPreference
		d ThemeFontPreference
	}{{&p.Interface, d.Interface}, {&p.Chat, d.Chat}, {&p.Code, d.Code}, {&p.Composer, d.Composer}, {&p.Terminal, d.Terminal}} {
		size := float64(pair.p.Size)
		switch {
		case math.IsNaN(size) || math.IsInf(size, 0) || pair.p.Size <= 0:
			pair.p.Size = pair.d.Size
		case pair.p.Size < MinThemeFontSize:
			pair.p.Size = MinThemeFontSize
		case pair.p.Size > MaxThemeFontSize:
			pair.p.Size = MaxThemeFontSize
		}
	}
	return p
}

func (p ThemePreferences) Validate() error {
	for _, f := range []ThemeFontPreference{p.Interface, p.Chat, p.Code, p.Composer, p.Terminal} {
		size := float64(f.Size)
		if math.IsNaN(size) || math.IsInf(size, 0) || f.Size < MinThemeFontSize || f.Size > MaxThemeFontSize {
			return invalidThemePref(keyThemeFontSizeRange)
		}
	}
	seen := map[string]bool{}
	for _, f := range BuiltinThemeLibrary() {
		seen[f.ID] = true
	}
	for _, f := range p.Custom {
		if strings.TrimSpace(f.ID) == "" || strings.TrimSpace(f.Name) == "" || seen[f.ID] {
			return invalidThemePref(keyThemeNameRequired)
		}
		seen[f.ID] = true
		if f.Skin != "" && f.Skin != ThemeSkinDefault && f.Skin != ThemeSkinCodex && f.Skin != ThemeSkinClaude {
			return invalidThemePref(keyThemeSkinUnsupported)
		}
		if f.Wallpaper != "" && !validThemeFamilyWallpaper(f.Wallpaper) {
			return invalidThemePref(keyThemeWallpaperFormat)
		}
		for _, s := range []ThemeSeed{f.Light, f.Dark} {
			if s.ContrastValue() < 0 || s.ContrastValue() > 100 {
				return invalidThemePref(keyThemeContrastRange)
			}
			for _, c := range []string{s.Background, s.Foreground, s.Accent} {
				if len(c) != 7 || c[0] != '#' {
					return invalidThemePref(keyThemeColorFormatSyntax)
				}
				if _, err := strconv.ParseUint(c[1:], 16, 24); err != nil {
					return err
				}
			}
		}
	}
	if !seen[p.Light] || !seen[p.Dark] {
		return invalidThemePref(keyThemeSelectionRequired)
	}
	return nil
}

// builtinThemeLibrary is the built-in palette. It is immutable, so it is built
// once: the render path asked for it on every frame (a ThemeFamily slice and its
// Seeds), which showed up as one of the largest per-frame allocators.
var builtinThemeLibrary = buildBuiltinThemeLibrary()

func BuiltinThemeLibrary() []ThemeFamily { return builtinThemeLibrary }

func buildBuiltinThemeLibrary() []ThemeFamily {
	seed := func(bg, fg, accent string, contrast float64) ThemeSeed {
		return ThemeSeed{Background: bg, Foreground: fg, Accent: accent, Contrast: &contrast}
	}
	return []ThemeFamily{
		{ID: "deepseek", Name: "DeepSeek", Light: seed("#ffffff", "#0f1115", "#4176e6", 46), Dark: seed("#151517", "#f5f5f5", "#6ea8ff", 41)},
		codexBuiltinFamily(),
		claudeBuiltinFamily(),
		{ID: "midnight", Name: "午夜", Light: seed("#f3f6fb", "#1a1f2b", "#3b6fd4", 44), Dark: seed("#0b0d12", "#e8eef9", "#6ea8ff", 48)},
		{ID: "celadon", Name: "青瓷", Light: seed("#f3faf7", "#10211c", "#0f766e", 44), Dark: seed("#071411", "#e7f6f1", "#3dd6b5", 50)},
		{ID: "violet", Name: "暮紫", Light: seed("#f7f3fc", "#1c1524", "#7c3aed", 46), Dark: seed("#120e18", "#f3eefc", "#c4a1ff", 50)},
		{ID: "amber", Name: "琥珀", Light: seed("#fbf6ee", "#1c1915", "#b45309", 48), Dark: seed("#14100b", "#f6efe4", "#e2b15c", 52)},
		{ID: "paper", Name: "宣纸", Light: seed("#f3efe6", "#1c1915", "#0f766e", 50), Dark: seed("#1a1712", "#f6efe4", "#5eead4", 48)},
		{ID: "contrast", Name: "对比", Light: seed("#ffffff", "#050505", "#111111", 68), Dark: seed("#050505", "#f5f5f5", "#ffffff", 64)},
	}
}

func (p ThemePreferences) Families() []ThemeFamily { return append(BuiltinThemeLibrary(), p.Custom...) }

func (p ThemePreferences) Family(id string) ThemeFamily {
	for _, f := range p.Families() {
		if f.ID == id {
			return f
		}
	}
	return BuiltinThemeLibrary()[0]
}

var themeSlugRe = regexp.MustCompile(`[^a-z0-9]+`)

func themeFamilyID(value string) string {
	value = strings.Trim(themeSlugRe.ReplaceAllString(strings.ToLower(strings.TrimSpace(value)), "-"), "-")
	if value == "" {
		return "custom-theme"
	}
	return value
}

func (p ThemePreferences) UniqueFamilyID(base string) string {
	base = themeFamilyID(base)
	seen := map[string]bool{}
	for _, f := range p.Families() {
		seen[f.ID] = true
	}
	if !seen[base] {
		return base
	}
	for i := 2; ; i++ {
		candidate := fmt.Sprintf("%s-%d", base, i)
		if !seen[candidate] {
			return candidate
		}
	}
}

func (p ThemePreferences) DuplicateFamily(f ThemeFamily) ThemeFamily {
	f.Light, f.Dark = f.Light.Clone(), f.Dark.Clone()
	f.ID = p.UniqueFamilyID(f.ID + "-copy")
	f.Name = f.LocalizedName() + " Copy"
	return f
}

func canonicalThemeFamily(f ThemeFamily) ThemeFamily {
	if f.Skin == ThemeSkinDefault {
		f.Skin = ""
	}
	f.Light, f.Dark = f.Light.Clone(), f.Dark.Clone()
	for _, s := range []*ThemeSeed{&f.Light, &f.Dark} {
		if s.Contrast == nil {
			value := float64(46)
			s.Contrast = &value
		}
		for key, value := range s.Overrides {
			if value == "" {
				delete(s.Overrides, key)
			}
		}
		if len(s.Overrides) == 0 {
			s.Overrides = nil
		}
	}
	return f
}

func SerializeThemeFamily(f ThemeFamily) string {
	f = canonicalThemeFamily(f)
	value := struct {
		ThemeFamily
		Origin string `json:"origin"`
	}{f, "custom"}
	data, _ := json.MarshalIndent(value, "", "  ")
	return string(data) + "\n"
}

func (p ThemePreferences) ImportFamily(raw string) (ThemeFamily, error) {
	var f ThemeFamily
	if err := json.Unmarshal([]byte(raw), &f); err != nil {
		return f, err
	}
	if f.ID == "" {
		f.ID = f.Name
	}
	f.ID = p.UniqueFamilyID(f.ID)
	f = canonicalThemeFamily(f)
	check := p.Clone()
	check.Custom = append(check.Custom, f)
	if err := check.Validate(); err != nil {
		return ThemeFamily{}, err
	}
	return f, nil
}

func validThemeFamilyWallpaper(value string) bool {
	if len(value) > 16<<20 {
		return false
	}
	header, data, ok := strings.Cut(value, ",")
	if !ok {
		return false
	}
	switch header {
	case "data:image/png;base64", "data:image/jpeg;base64", "data:image/webp;base64", "data:image/gif;base64":
	default:
		return false
	}
	_, err := base64.StdEncoding.DecodeString(data)
	return err == nil && data != ""
}
