package theme

import "testing"

func TestSkinSidebarFontScalesWithInterfaceSize(t *testing.T) {
	old := CurrentPreferences()
	t.Cleanup(func() { SetPreferences(old) })

	cases := []struct {
		family    string
		baseFont  float32
		baseBrand float32
		baseNew   float32
		baseNav   float32
	}{
		{"deepseek", 14, 60, 38, 36},
		{"codex", 13, 44, 32, 32},
		{"claude", 13, 60, 38, 36},
	}
	for _, tc := range cases {
		for _, ifaceSize := range []float32{8, 16, 20, 24, 32, 48} {
			p := Defaults()
			p.Light = tc.family
			p.Dark = tc.family
			p.Interface.Size = ifaceSize
			SetPreferences(p)
			got := ResolvedSkinLayout(IDSystem, false)
			wantFont := tc.baseFont * ifaceSize / 16
			heightScale := max(float32(1), ifaceSize/16)
			wantBrand := tc.baseBrand * heightScale
			wantNew := tc.baseNew * heightScale
			wantNav := tc.baseNav * heightScale
			if got.SidebarFont != wantFont {
				t.Fatalf("family=%s interface=%g: SidebarFont=%g want %g", tc.family, ifaceSize, got.SidebarFont, wantFont)
			}
			if got.BrandHeight != wantBrand {
				t.Fatalf("family=%s interface=%g: BrandHeight=%g want %g", tc.family, ifaceSize, got.BrandHeight, wantBrand)
			}
			if got.NewHeight != wantNew {
				t.Fatalf("family=%s interface=%g: NewHeight=%g want %g", tc.family, ifaceSize, got.NewHeight, wantNew)
			}
			if got.NavHeight != wantNav {
				t.Fatalf("family=%s interface=%g: NavHeight=%g want %g", tc.family, ifaceSize, got.NavHeight, wantNav)
			}
		}
	}
}

func TestCodexSkinComposerBackgroundReadsToken(t *testing.T) {
	old := CurrentPreferences()
	t.Cleanup(func() { SetPreferences(old) })

	p := Defaults()
	p.Light = "codex"
	p.Dark = "codex"
	SetPreferences(p)

	if got := ResolvedSkinLayout(IDSystem, false).ComposerBackground; got != "#ffffff" {
		t.Fatalf("codex light ComposerBackground = %q, want %q", got, "#ffffff")
	}
	if got := ResolvedSkinLayout(IDSystem, true).ComposerBackground; got != "#111111" {
		t.Fatalf("codex dark ComposerBackground = %q, want %q", got, "#111111")
	}

	contrast := 48.0
	custom := Family{
		ID:   "custom-codex",
		Name: "Custom Codex",
		Skin: SkinCodex,
		Light: Seed{
			Background: "#f8f9fb",
			Foreground: "#12151c",
			Accent:     "#2563eb",
			Contrast:   &contrast,
			Overrides: map[string]string{
				"--dsh-codex-composer": "#fefefe",
			},
		},
		Dark: Seed{
			Background: "#14161a",
			Foreground: "#f3f5f8",
			Accent:     "#60a5fa",
			Contrast:   &contrast,
		},
	}
	p.Custom = []Family{custom}
	p.Light = custom.ID
	p.Dark = custom.ID
	SetPreferences(p)

	if got := ResolvedSkinLayout(IDSystem, false).ComposerBackground; got != "#fefefe" {
		t.Fatalf("custom codex light ComposerBackground = %q, want %q", got, "#fefefe")
	}
	wantDarkField := ResolveWithSystem(IDSystem, true).Active(true).Field
	if got := ResolvedSkinLayout(IDSystem, true).ComposerBackground; got != wantDarkField {
		t.Fatalf("custom codex dark ComposerBackground without override = %q, want Field %q", got, wantDarkField)
	}
}

func TestHeroBadgeColorsDerivedAndOverridePrecedence(t *testing.T) {
	old := CurrentPreferences()
	t.Cleanup(func() { SetPreferences(old) })

	for _, familyID := range []string{"midnight", "celadon", "violet", "amber", "paper", "contrast"} {
		p := Defaults()
		p.Light = familyID
		p.Dark = familyID
		SetPreferences(p)

		for _, dark := range []bool{false, true} {
			bg, fg := HeroBadgeColors(IDSystem, dark)
			if !dark && fg == "#0e3074" {
				t.Fatalf("%s light HeroBadgeColors kept hardcoded deepseek foreground %q", familyID, fg)
			}
			if ratio := familyContrast(fg, bg); ratio < 4.5 {
				t.Fatalf("%s dark=%v HeroBadgeColors (%s on %s) contrast = %.2f, want >= 4.5", familyID, dark, fg, bg, ratio)
			}
		}
	}

	contrast := 50.0
	custom := Family{
		ID:   "custom-badge",
		Name: "Custom Badge",
		Light: Seed{
			Background: "#ffffff",
			Foreground: "#101820",
			Accent:     "#0f766e",
			Contrast:   &contrast,
			Overrides: map[string]string{
				"--dsw-alias-state-business-tertiary": "#142433",
			},
		},
		Dark: Seed{
			Background: "#101820",
			Foreground: "#f0f6fc",
			Accent:     "#3dd6b5",
			Contrast:   &contrast,
			Overrides: map[string]string{
				"--dsw-alias-label-primary-bluish": "#ffe082",
			},
		},
	}
	p := Defaults()
	p.Custom = []Family{custom}
	p.Light = custom.ID
	p.Dark = custom.ID
	SetPreferences(p)

	lightBG, lightFG := HeroBadgeColors(IDSystem, false)
	if lightBG != "#142433" {
		t.Fatalf("custom light badge bg = %q, want #142433", lightBG)
	}
	if ratio := familyContrast(lightFG, lightBG); ratio < 4.5 {
		t.Fatalf("custom light dark-badge contrast (%s on %s) = %.2f, want >= 4.5", lightFG, lightBG, ratio)
	}
	_, darkFG := HeroBadgeColors(IDSystem, true)
	if darkFG != "#ffe082" {
		t.Fatalf("custom dark badge explicit override fg = %q, want #ffe082", darkFG)
	}
}
