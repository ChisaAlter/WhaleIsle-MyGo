package pet

import (
	"math"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

func parseHexRGB(t *testing.T, hex string) (r, g, b float64) {
	t.Helper()
	s := strings.TrimPrefix(strings.TrimSpace(hex), "#")
	if len(s) == 3 {
		s = string([]byte{s[0], s[0], s[1], s[1], s[2], s[2]})
	}
	if len(s) != 6 {
		t.Fatalf("invalid hex color %q", hex)
	}
	rv, err := strconv.ParseUint(s[0:2], 16, 8)
	if err != nil {
		t.Fatalf("invalid hex color %q: %v", hex, err)
	}
	gv, err := strconv.ParseUint(s[2:4], 16, 8)
	if err != nil {
		t.Fatalf("invalid hex color %q: %v", hex, err)
	}
	bv, err := strconv.ParseUint(s[4:6], 16, 8)
	if err != nil {
		t.Fatalf("invalid hex color %q: %v", hex, err)
	}
	return float64(rv), float64(gv), float64(bv)
}

func relativeLuminance(r, g, b float64) float64 {
	lin := func(c float64) float64 {
		v := c / 255.0
		if v <= 0.04045 {
			return v / 12.92
		}
		return math.Pow((v+0.055)/1.055, 2.4)
	}
	return 0.2126*lin(r) + 0.7152*lin(g) + 0.0722*lin(b)
}

func wcagContrast(r1, g1, b1, r2, g2, b2 float64) float64 {
	l1 := relativeLuminance(r1, g1, b1)
	l2 := relativeLuminance(r2, g2, b2)
	if l1 < l2 {
		l1, l2 = l2, l1
	}
	return (l1 + 0.05) / (l2 + 0.05)
}

func mixRGB(r1, g1, b1, r2, g2, b2, ratio float64) (float64, float64, float64) {
	return r1*(1-ratio) + r2*ratio, g1*(1-ratio) + g2*ratio, b1*(1-ratio) + b2*ratio
}

func TestPetAccessibilityContrastTokens(t *testing.T) {
	page, err := assets.ReadFile("assets/pet.html")
	if err != nil {
		t.Fatal(err)
	}
	html := string(page)

	tokenRe := regexp.MustCompile(`(--pet-[a-z-]+):(#[0-9a-fA-F]{3,6})`)
	tokens := map[string]string{}
	for _, m := range tokenRe.FindAllStringSubmatch(html, -1) {
		tokens[m[1]] = m[2]
	}

	for name, want := range map[string]string{
		"--pet-bg":     "#fff",
		"--pet-fg":     "#20252c",
		"--pet-muted":  "#59606b",
		"--pet-accent": "#1d5fa7",
		"--pet-danger": "#b92d45",
	} {
		if got := tokens[name]; got != want {
			t.Fatalf("token %s = %q, want %q", name, got, want)
		}
	}

	bgR, bgG, bgB := parseHexRGB(t, tokens["--pet-bg"])
	hoverR, hoverG, hoverB := parseHexRGB(t, tokens["--pet-hover"])

	for _, name := range []string{"--pet-fg", "--pet-muted", "--pet-accent", "--pet-danger"} {
		r, g, b := parseHexRGB(t, tokens[name])
		if cr := wcagContrast(r, g, b, bgR, bgG, bgB); cr < 4.5 {
			t.Errorf("token %s (%s) on %s contrast = %.2f:1, want >= 4.5:1", name, tokens[name], tokens["--pet-bg"], cr)
		}
	}
	fgR, fgG, fgB := parseHexRGB(t, tokens["--pet-fg"])
	if cr := wcagContrast(fgR, fgG, fgB, hoverR, hoverG, hoverB); cr < 4.5 {
		t.Errorf("--pet-fg on --pet-hover contrast = %.2f:1, want >= 4.5:1", cr)
	}
	accR, accG, accB := parseHexRGB(t, tokens["--pet-accent"])
	tintR, tintG, tintB := mixRGB(bgR, bgG, bgB, accR, accG, accB, 0.14)
	if cr := wcagContrast(accR, accG, accB, tintR, tintG, tintB); cr < 4.5 {
		t.Errorf("--pet-accent on 14%% tinted #feed-tokens background contrast = %.2f:1, want >= 4.5:1", cr)
	}
}

func TestPetGrowthTierTextColorsMeetContrast(t *testing.T) {
	if len(growthTextColors) != len(growthColors) || len(growthDarkTextColors) != len(growthColors) {
		t.Fatalf("growth tier color table length mismatch: fills=%d lightText=%d darkText=%d",
			len(growthColors), len(growthTextColors), len(growthDarkTextColors))
	}
	lightBgR, lightBgG, lightBgB := parseHexRGB(t, "#ffffff")
	darkBgR, darkBgG, darkBgB := parseHexRGB(t, "#151517")

	for i := range growthColors {
		fillR, fillG, fillB := parseHexRGB(t, growthColors[i])

		ltR, ltG, ltB := parseHexRGB(t, growthTextColors[i])
		if cr := wcagContrast(ltR, ltG, ltB, lightBgR, lightBgG, lightBgB); cr < 4.5 {
			t.Errorf("tier %d light text %s on #ffffff contrast = %.2f:1, want >= 4.5:1", i+1, growthTextColors[i], cr)
		}
		lPillR, lPillG, lPillB := mixRGB(lightBgR, lightBgG, lightBgB, fillR, fillG, fillB, 0.15)
		if cr := wcagContrast(ltR, ltG, ltB, lPillR, lPillG, lPillB); cr < 4.5 {
			t.Errorf("tier %d light text %s on 15%% pill tint of %s contrast = %.2f:1, want >= 4.5:1", i+1, growthTextColors[i], growthColors[i], cr)
		}

		dtR, dtG, dtB := parseHexRGB(t, growthDarkTextColors[i])
		if cr := wcagContrast(dtR, dtG, dtB, darkBgR, darkBgG, darkBgB); cr < 4.5 {
			t.Errorf("tier %d dark text %s on #151517 contrast = %.2f:1, want >= 4.5:1", i+1, growthDarkTextColors[i], cr)
		}
		dPillR, dPillG, dPillB := mixRGB(darkBgR, darkBgG, darkBgB, fillR, fillG, fillB, 0.15)
		if cr := wcagContrast(dtR, dtG, dtB, dPillR, dPillG, dPillB); cr < 4.5 {
			t.Errorf("tier %d dark text %s on 15%% dark pill tint of %s contrast = %.2f:1, want >= 4.5:1", i+1, growthDarkTextColors[i], growthColors[i], cr)
		}
	}
}

func TestPetAccessibilityTargetSizesAndSemantics(t *testing.T) {
	page, err := assets.ReadFile("assets/pet.html")
	if err != nil {
		t.Fatal(err)
	}
	html := string(page)

	// 24px minimum target size rules.
	for _, want := range []string{
		".pet-icon{display:inline-flex;align-items:center;justify-content:center;min-width:24px;min-height:24px;",
		".pet-extra button,.pet-extra a{display:inline-flex;align-items:center;min-height:24px;",
		"color:var(--pet-tier-text,var(--pet-accent))",
		"button:focus-visible,a:focus-visible,summary:focus-visible,#pet-body-hit:focus-visible",
		`<div id="pet-body-hit" hidden role="button" tabindex="0" lang="en" aria-label="Desktop pet body"></div>`,
		`<div class="pet-actions">`,
	} {
		if !strings.Contains(html, want) {
			t.Errorf("pet.html missing expected accessibility rule or markup %q", want)
		}
	}

	if strings.Contains(html, `<nav class="pet-actions">`) {
		t.Error("pet.html must use <div class=\"pet-actions\"> instead of <nav class=\"pet-actions\">")
	}

	// All 10 command controls must be native <button type="button" data-action="..."> elements.
	commandActions := []string{
		"feed-tokens",
		"quick-chat",
		"look-screen",
		"pat-pet",
		"{{REST_ACTION}}",
		"settings",
		"hide",
		"feed-file",
		"refresh-growth",
		"chat",
	}
	for _, action := range commandActions {
		wantAttr := `type="button"`
		actionAttr := `data-action="` + action + `"`
		buttonRe := regexp.MustCompile(`<button\b[^>]*` + regexp.QuoteMeta(actionAttr) + `[^>]*>`)
		match := buttonRe.FindString(html)
		if match == "" || !strings.Contains(match, wantAttr) {
			t.Errorf("command %q must be a <button type=\"button\" data-action=%q>, got %q", action, action, match)
		}
		if strings.Contains(html, `href="`+action+`"`) {
			t.Errorf("command %q must not remain an <a href=%q> link", action, action)
		}
	}

	// renderRestPage must still populate data-action and label on #rest-pet.
	rendered := string(renderRestPage(page, RestStatus{Sleeping: true, Action: "wake-pet", Label: "Wake"}))
	if !strings.Contains(rendered, `<button id="rest-pet" type="button" data-action="wake-pet">Wake</button>`) {
		t.Errorf("renderRestPage did not render wake-pet button as expected")
	}

	// Verify runtime script contracts.
	runtimeBytes, err := assets.ReadFile("assets/pet-runtime.js")
	if err != nil {
		t.Fatal(err)
	}
	runtime := string(runtimeBytes)
	for _, want := range []string{
		"function ensureContrast(",
		"window.WhalePetContrast",
		"lookClose.className='pet-icon'",
		"button[data-action]:not(:disabled)",
		"location.href = 'whale-pet://localhost/' + action",
		"el.disabled = !enabled",
		"el.setAttribute('data-action', action)",
	} {
		if !strings.Contains(runtime, want) {
			t.Errorf("pet-runtime.js missing %q", want)
		}
	}
	if strings.Contains(runtime, "aria-disabled") {
		t.Error("pet-runtime.js must toggle native disabled instead of aria-disabled")
	}

	// Verify status card script contracts.
	status := string(statusCardScript)
	for _, want := range []string{
		"event.key==='ContextMenu'",
		"a[href],button[data-action]:not(:disabled)",
		"--pet-tier-text",
	} {
		if !strings.Contains(status, want) {
			t.Errorf("pet-status.js missing %q", want)
		}
	}

	// Verify interaction script keyboard handler.
	interactionBytes, err := assets.ReadFile("assets/pet-interaction.js")
	if err != nil {
		t.Fatal(err)
	}
	interaction := string(interactionBytes)
	if !strings.Contains(interaction, "listen(c,'keydown'") {
		t.Error("pet-interaction.js missing keydown handler for pet body targets")
	}
}
