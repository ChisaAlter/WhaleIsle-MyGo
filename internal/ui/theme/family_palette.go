package theme

import (
	"fmt"
	"math"
	"strconv"
	"strings"
)

func familyLuminance(color string) float64 {
	n, _ := strconv.ParseUint(strings.TrimPrefix(color, "#"), 16, 24)
	channel := func(shift uint) float64 {
		v := float64((n>>shift)&255) / 255
		if v <= .03928 {
			return v / 12.92
		}
		return math.Pow((v+.055)/1.055, 2.4)
	}
	return .2126*channel(16) + .7152*channel(8) + .0722*channel(0)
}
func familyContrast(a, b string) float64 {
	left, right := familyLuminance(a), familyLuminance(b)
	return (math.Max(left, right) + .05) / (math.Min(left, right) + .05)
}
func familyAlpha(color string, alpha float64) string {
	n, _ := strconv.ParseUint(strings.TrimPrefix(color, "#"), 16, 24)
	return fmt.Sprintf("rgba(%d, %d, %d, %.3f)", (n>>16)&255, (n>>8)&255, n&255, alpha)
}

// Native semantic tokens follow ui-theme/derive.ts. Unexposed CSS variables
// remain in the document so importing/exporting a family does not erase them.
func derivePalette(c Colors, s Seed) Colors {
	f := math.Max(0, math.Min(1, s.ContrastValue()/100))
	dark := familyLuminance(s.Background) < familyLuminance(s.Foreground)
	wash, strong := .10+f*.08, .18+f*.10
	cardFG, cardAccent, overlayFG, overlayAccent, layerFG, layerAccent := .006+f*.016, .05+f*.04, .012+f*.02, .06+f*.04, .02+f*.02, .07+f*.04
	if dark {
		wash, strong = .14+f*.10, .26+f*.12
		cardFG, cardAccent, overlayFG, overlayAccent, layerFG, layerAccent = .02+f*.04, .08+f*.05, .035+f*.05, .10+f*.05, .05+f*.05, .12+f*.06
	}
	c.Field = mix(mix(s.Background, s.Foreground, cardFG), s.Accent, cardAccent)
	c.Titlebar = mix(mix(s.Background, s.Foreground, overlayFG), s.Accent, overlayAccent)
	c.SelectorFill = mix(mix(s.Background, s.Foreground, layerFG), s.Accent, layerAccent)
	codeFG, codeAccent := .025+f*.02, .03+f*.02
	if dark {
		codeFG, codeAccent = .04+f*.03, .04+f*.03
	}
	c.CodeBlock = mix(mix(s.Background, s.Foreground, codeFG), s.Accent, codeAccent)
	c.Secondary = mix(s.Foreground, s.Background, .38-f*.14)
	c.Border = familyAlpha(s.Foreground, .1+f*.2)
	c.BorderL1 = familyAlpha(s.Foreground, .08+f*.18)
	c.BorderL3 = familyAlpha(s.Foreground, .13+f*.16)
	c.BorderL4 = familyAlpha(s.Foreground, .16+f*.08)
	hoverAlpha, pressedAlpha := .06, .10
	if dark {
		hoverAlpha, pressedAlpha = .08, .14
	}
	c.Hover = familyAlpha(s.Foreground, hoverAlpha)
	c.Pressed = familyAlpha(s.Foreground, pressedAlpha)
	c.Sidebar = mix(s.Background, s.Accent, strong)
	c.Muted = ensureTextContrast(s.Foreground, s.Background, .48-f*.14, []string{s.Background, c.Field, c.Sidebar}, 4.5)
	c.Caption = ensureTextContrast(s.Foreground, s.Background, .56-f*.14, []string{s.Background, c.Field, c.Sidebar}, 4.5)
	c.Bubble = mix(s.Background, s.Accent, wash)
	c.BubbleHighlight = mix(s.Background, s.Accent, strong)
	c.InputMajor = c.Titlebar
	c.ButtonFG = s.Foreground
	for _, candidate := range []string{s.Background, "#ffffff", "#0f1115"} {
		if familyContrast(s.Accent, candidate) > familyContrast(s.Accent, c.ButtonFG) {
			c.ButtonFG = candidate
		}
	}
	for name, value := range s.Overrides {
		if value == "" {
			continue
		}
		switch name {
		case "--dsw-alias-bg-base":
			c.BG = value
		case "--dsw-alias-bg-layer-1":
			c.Field = value
		case "--dsw-alias-bg-layer-2":
			c.SelectorFill = value
		case "--dsw-alias-bg-overlay":
			c.Titlebar = value
			c.InputMajor = value
		case "--dsw-alias-label-primary":
			c.FG = value
		case "--dsw-alias-label-secondary":
			c.Secondary = value
		case "--dsw-alias-label-primary-foreground":
			c.ButtonFG = value
		case "--dsw-alias-button-primary-fill":
			c.BrandPrimary = value
		case "--dsw-alias-button-primary-hover":
			c.BrandPrimaryHover = value
		case "--dsw-alias-button-info-fill":
			c.ButtonInfoFill = value
		case "--dsw-alias-button-info-hover":
			c.ButtonInfoHover = value
		case "--dsw-alias-state-error-primary":
			c.Danger = value
		case "--dsw-alias-border-l1":
			c.BorderL1 = value
		case "--dsw-alias-border-l2":
			c.Border = value
		case "--dsw-alias-border-l3":
			c.BorderL3 = value
		case "--dsw-alias-border-l4":
			c.BorderL4 = value
		case "--dsw-alias-label-tertiary":
			c.Muted = value
		case "--dsw-alias-label-caption":
			c.Caption = value
		case "--dsw-alias-markdown-code-block":
			c.CodeBlock = value
		case "--dsw-alias-interactive-bg-hover":
			c.Hover = value
		case "--dsw-alias-interactive-bg-active":
			c.Pressed = value
		case "--dsw-specific-sidebar-fill":
			c.Sidebar = value
		case "--dsw-specific-bubble":
			c.Bubble = value
		case "--dsw-specific-bubble-highlight":
			c.BubbleHighlight = value
		}
	}
	// Accent precedence is resolved outside the map loop so
	// --dsw-alias-state-business-primary deterministically overrides
	// --dsw-alias-brand-primary when both exist.
	if value := s.Overrides["--dsw-alias-brand-primary"]; value != "" {
		c.Accent = value
	}
	if value := s.Overrides["--dsw-alias-state-business-primary"]; value != "" {
		c.Accent = value
	}
	if value := s.Overrides["--dsw-alias-state-error-hover"]; value != "" {
		c.DangerHover = value
	} else if s.Overrides["--dsw-alias-state-error-primary"] != "" {
		target := s.Background
		if dark {
			target = s.Foreground
		}
		c.DangerHover = mixColor(c.Danger, target, .12)
	}
	// Specific surfaces override the layer aliases regardless of map iteration.
	if value := s.Overrides["--dsw-specific-input-major"]; value != "" {
		c.InputMajor = value
	}
	if value := s.Overrides["--dsw-specific-selector"]; value != "" {
		c.SelectorFill = value
	}
	// The trigger aliases follow the platform sheet's light/dark selection;
	// derived and overridden code-block/hover/active tokens flow through before
	// an explicit trigger override is applied.
	c.TriggerBG, c.TriggerHover = c.CodeBlock, c.Hover
	if dark {
		c.TriggerBG, c.TriggerHover = c.Hover, c.Pressed
	}
	if value := s.Overrides["--dsw-alias-turn-trigger-bg"]; value != "" {
		c.TriggerBG = value
	}
	if value := s.Overrides["--dsw-alias-turn-trigger-bg-hover"]; value != "" {
		c.TriggerHover = value
	}
	return c
}

func minContrastAgainst(color string, surfaces []string) float64 {
	lowest := math.MaxFloat64
	for _, bg := range surfaces {
		if r := familyContrast(color, bg); r < lowest {
			lowest = r
		}
	}
	return lowest
}

func ensureTextContrast(fg, bg string, mixT float64, surfaces []string, minRatio float64) string {
	t := math.Max(0, math.Min(1, mixT))
	candidate := mix(fg, bg, t)
	if minContrastAgainst(candidate, surfaces) >= minRatio {
		return candidate
	}
	if minContrastAgainst(fg, surfaces) < minRatio {
		surfaces = []string{bg}
		if minContrastAgainst(candidate, surfaces) >= minRatio {
			return candidate
		}
		if minContrastAgainst(fg, surfaces) < minRatio {
			return fg
		}
	}
	lo, hi := 0.0, t
	best := fg
	for range 16 {
		mid := (lo + hi) / 2
		c := mix(fg, bg, mid)
		if minContrastAgainst(c, surfaces) >= minRatio {
			best = c
			lo = mid
		} else {
			hi = mid
		}
	}
	return best
}

func mixColor(a, b string, t float64) string {
	ca, cb := Color(a), Color(b)
	lerp := func(u, v uint8) uint8 {
		return uint8(float64(u) + (float64(v)-float64(u))*t + .5)
	}
	return fmt.Sprintf("#%02x%02x%02x", lerp(ca.R, cb.R), lerp(ca.G, cb.G), lerp(ca.B, cb.B))
}
