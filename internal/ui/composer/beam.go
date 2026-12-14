package composer

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"strings"
	"sync"

	"github.com/egoist/mygo/ui"
	"whaleisle/internal/ui/design"
	"whaleisle/internal/ui/theme"
)

type beamStyle struct {
	Direction  string  `json:"direction"`
	Period     float64 `json:"period"`
	Intensity  float64 `json:"intensity"`
	Bloom      float64 `json:"bloom"`
	Hue        float64 `json:"hue"`
	TrackWidth float32 `json:"trackWidth"`
	GlowBlur   float32 `json:"glowBlur"`
	Easing     string  `json:"easing"`
	Palette    struct {
		Kind   string   `json:"kind"`
		ID     string   `json:"id"`
		Colors []string `json:"colors"`
	} `json:"palette"`
	Breathing struct {
		Enabled   bool    `json:"enabled"`
		Amplitude float64 `json:"amplitude"`
		Period    float64 `json:"period"`
	} `json:"breathing"`
	HueCycle struct {
		Enabled bool    `json:"enabled"`
		Range   float64 `json:"range"`
		Period  float64 `json:"period"`
	} `json:"hueCycle"`
	Night struct {
		Enabled    bool    `json:"enabled"`
		FromMinute int     `json:"fromMinute"`
		ToMinute   int     `json:"toMinute"`
		Dim        float64 `json:"dim"`
	} `json:"night"`
}

var (
	beamStyleCacheMu    sync.RWMutex
	beamStyleCacheValid bool
	beamStyleCacheRaw   []byte
	beamStyleCacheVal   beamStyle
	defaultBeamStyle    = func() beamStyle {
		style := beamStyle{Direction: "clockwise", Period: 1.96, Intensity: 100, Bloom: 100, TrackWidth: 2, GlowBlur: 8, Easing: "linear"}
		style.Palette.Kind, style.Palette.ID = "preset", "legacy"
		style.Breathing.Amplitude, style.Breathing.Period = .3, 6
		style.HueCycle.Enabled, style.HueCycle.Range, style.HueCycle.Period = true, 30, 12
		style.Night.FromMinute, style.Night.ToMinute, style.Night.Dim = 1320, 360, 40
		return style
	}()
)

func cloneBeamStyle(s beamStyle) beamStyle {
	if len(s.Palette.Colors) > 0 {
		s.Palette.Colors = append([]string(nil), s.Palette.Colors...)
	}
	return s
}

func readBeamStyle(raw json.RawMessage) beamStyle {
	if len(raw) == 0 {
		return defaultBeamStyle
	}
	beamStyleCacheMu.RLock()
	if beamStyleCacheValid && bytes.Equal(beamStyleCacheRaw, raw) {
		hit := cloneBeamStyle(beamStyleCacheVal)
		beamStyleCacheMu.RUnlock()
		return hit
	}
	beamStyleCacheMu.RUnlock()

	style := defaultBeamStyle
	_ = json.Unmarshal(raw, &style)
	style.Period = min(60, max(.8, style.Period))
	style.Intensity = min(140, max(40, style.Intensity))
	style.Bloom = min(160, max(0, style.Bloom))
	style.Hue = min(180, max(-180, style.Hue))
	style.TrackWidth = min(4, max(.5, style.TrackWidth))
	style.GlowBlur = min(12, max(0, style.GlowBlur))
	style.Breathing.Amplitude = min(.8, max(0, style.Breathing.Amplitude))
	style.Breathing.Period = min(20, max(1, style.Breathing.Period))
	style.HueCycle.Range = min(360, max(0, style.HueCycle.Range))
	style.HueCycle.Period = min(60, max(1, style.HueCycle.Period))
	style.Night.Dim = min(100, max(0, style.Night.Dim))
	if bytes.Contains(raw, []byte("night")) {
		var values struct {
			Night map[string]any `json:"night"`
		}
		_ = json.Unmarshal(raw, &values)
		for key, out := range map[string]*int{"fromMinute": &style.Night.FromMinute, "toMinute": &style.Night.ToMinute} {
			if value, ok := values.Night[key].(float64); ok {
				*out = int(math.Round(min(1439, max(0, value))))
			}
		}
	}
	if style.Direction != "clockwise" && style.Direction != "counterclockwise" && style.Direction != "pingPong" {
		style.Direction = "clockwise"
	}
	if style.Easing != "linear" && style.Easing != "ease" && style.Easing != "ease-in-out" && style.Easing != "cubic-bezier" {
		style.Easing = "linear"
	}
	valid := style.Palette.Kind == "preset" && len(beamPalettes[style.Palette.ID]) > 0
	if style.Palette.Kind == "custom" {
		colors := style.Palette.Colors[:0]
		for _, color := range style.Palette.Colors {
			if effectHexColor(color) {
				colors = append(colors, strings.ToLower(color))
			}
		}
		style.Palette.Colors = colors
		valid = len(colors) >= 2 && len(colors) <= 6
	}
	if !valid {
		style.Palette.Kind, style.Palette.ID, style.Palette.Colors = "preset", "legacy", nil
	}
	beamStyleCacheMu.Lock()
	beamStyleCacheRaw = append(beamStyleCacheRaw[:0], raw...)
	beamStyleCacheVal = cloneBeamStyle(style)
	beamStyleCacheValid = true
	beamStyleCacheMu.Unlock()
	return style
}

func effectHexColor(value string) bool {
	if len(value) != 7 || value[0] != '#' {
		return false
	}
	for _, r := range value[1:] {
		if !strings.ContainsRune("0123456789abcdefABCDEF", r) {
			return false
		}
	}
	return true
}

var beamPalettes = map[string][]ui.Color{
	"legacy":  {design.TW.Rose500, design.TW.Blue500, design.TW.Green500, design.TW.Teal500, design.TW.Violet500, design.TW.Orange500, design.TW.Fuchsia500},
	"warm":    {design.TW.Rose500, design.TW.Orange400, design.TW.Amber300, design.TW.Rose500, design.TW.Rose500},
	"aurora":  {design.TW.Teal400, design.TW.Blue500, design.TW.Violet500, design.TW.Fuchsia400, design.TW.Teal400},
	"rose":    {design.TW.Pink500, design.TW.Pink400, design.TW.Purple400, design.TW.Indigo500, design.TW.Pink500},
	"glacier": {design.TW.Cyan100, design.TW.Sky300, design.TW.Blue500, design.TW.Indigo500, design.TW.Cyan100},
	"cyber":   {design.TW.Cyan400, design.TW.Emerald400, design.TW.Lime400, design.TW.Yellow400, design.TW.Cyan400},
	"sunset":  {design.TW.Rose400, design.TW.Amber300, design.TW.Rose300, design.TW.Pink400, design.TW.Rose400},
	"cyan":    {design.TW.Cyan400, design.TW.Teal400, design.TW.Blue400, design.TW.Cyan400},
}

func formatEffectHex(c ui.Color) string {
	return fmt.Sprintf("#%02x%02x%02x", c.R, c.G, c.B)
}

// BeamPaletteColors returns the configured stops for the settings color editor.
func BeamPaletteColors(raw json.RawMessage) []string {
	style := readBeamStyle(raw)
	if style.Palette.Kind == "custom" {
		return append([]string(nil), style.Palette.Colors...)
	}
	swatches := beamPalettes[style.Palette.ID]
	out := make([]string, len(swatches))
	for i, c := range swatches {
		out[i] = formatEffectHex(c)
	}
	return out
}

func composerRunning(m *Model) bool {
	if m.Snapshot.PromptBusy || m.State != nil && (m.State.Sending || m.State.Preparing > 0) {
		return true
	}
	for _, item := range m.Snapshot.Items {
		if item.SessionID == m.Snapshot.SelectedID {
			return item.Running
		}
	}
	return false
}

// Native painter paths keep all beam layers pointer-inert and preserve the
// composer's native text, toolbar and drag-resize event ownership.
func paintComposerBeam(p *ui.Painter, r ui.Rect, style beamStyle, timeline *beamTimeline, active, reduced bool) {
	now := p.Now()
	frame := timeline.frame(now, style, active, reduced)
	if frame.animate {
		p.AnimationFrame()
	}
	if frame.opacity == (beamOpacities{}) {
		return
	}
	phase := 0.0
	hue := 0.0
	// Removing .cardBeam cancels spin/hue/breathe immediately. Its registered
	// angle falls back to 0deg while the child opacity transition fades out.
	if active {
		phase = beamPhase(frame.seconds, style)
		hue = beamHue(frame.hueSeconds, style)
	}
	var inks []ui.Color
	if style.Palette.Kind == "custom" {
		// Normalized custom palettes contain 2..6 colors; presets at most seven.
		// Keep the common paint path on the stack and retain larger raw palettes
		// without allocating a fresh color slice on every animation frame.
		var palette [7]ui.Color
		inks = palette[:]
		if len(style.Palette.Colors) > len(palette) {
			if cap(timeline.palette) < len(style.Palette.Colors) {
				timeline.palette = make([]ui.Color, len(style.Palette.Colors))
			}
			inks = timeline.palette[:len(style.Palette.Colors)]
		}
		for i, value := range style.Palette.Colors {
			inks[i] = theme.Color(value)
		}
		inks = inks[:len(style.Palette.Colors)]
	} else {
		inks = beamPalettes[style.Palette.ID]
		if len(inks) == 0 {
			inks = beamPalettes["legacy"]
		}
	}
	// Source closes only open palettes. Already closed presets use n-1
	// intervals; an extra repeated first color would shift every stop.
	intervals := len(inks)
	if len(inks) > 0 && inks[0] == inks[len(inks)-1] {
		intervals--
	}
	timeline.raster.paint(p, r, style, inks, intervals, phase, hue, active && style.HueCycle.Enabled, frame.opacity)
}
