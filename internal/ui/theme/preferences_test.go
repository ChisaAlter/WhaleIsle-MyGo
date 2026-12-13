package theme

import (
	"math"
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestEmptyPreferencesPreserveRawFamiliesAndRestoreRoleSizes(t *testing.T) {
	p := (Preferences{}).Normalized()
	for name, pair := range map[string]struct {
		got  FontPreference
		size float32
	}{"interface": {p.Interface, 16}, "chat": {p.Chat, 14}, "composer": {p.Composer, 14}, "code": {p.Code, 13}, "terminal": {p.Terminal, 13}} {
		if pair.got.Family != "" || pair.got.Size != pair.size {
			t.Errorf("%s raw default=%+v", name, pair.got)
		}
	}
	if TextFamily(p.Interface.Family) != DefaultTextFamily || CodeFamily(p.Code.Family) != DefaultCodeFamily {
		t.Fatal("render fallback missing for empty raw Host family")
	}
}

func TestNormalizePreservesExplicitTextPreferences(t *testing.T) {
	want := FontPreference{Family: "'Custom Sans', 'Microsoft YaHei'", Size: 18}
	p := Preferences{Interface: want, Chat: want, Composer: want}.Normalized()
	if p.Interface != want || p.Chat != want || p.Composer != want {
		t.Fatalf("normalization changed explicit fonts: %+v", p)
	}
	explicitCode := FontPreference{Family: "monospace", Size: 16}
	if got := (Preferences{Code: explicitCode}).Normalized().Code; got != explicitCode {
		t.Fatal("explicit saved code family was migrated", got)
	}
}

func TestApplyInterfaceUsesFallbackStackAndPreservesPalette(t *testing.T) {
	previous := CurrentPreferences()
	t.Cleanup(func() { SetPreferences(previous) })
	SetPreferences(Preferences{})
	ui.NewTester(func(c *ui.Context) {
		before := *c.Theme()
		ApplyInterface(c)
		after := *c.Theme()
		if after.Font != DefaultTextFamily || after.FontSize != 16 {
			t.Errorf("native interface font=%q size=%g", after.Font, after.FontSize)
		}
		after.Font, after.FontSize = before.Font, before.FontSize
		if after != before {
			t.Error("applying typography changed native control palette")
		}
		ui.Text(c, "WhaleIsle 鲸屿").FontSize(14)
	}, 320, 80)
}

func TestNormalizedClampsFontSizesAndHandlesNonFiniteValues(t *testing.T) {
	defaults := Defaults()
	nan := float32(math.NaN())
	posInf := float32(math.Inf(1))
	negInf := float32(math.Inf(-1))

	p := Preferences{
		Interface: FontPreference{Size: nan},
		Chat:      FontPreference{Size: posInf},
		Code:      FontPreference{Size: negInf},
		Composer:  FontPreference{Size: -5},
		Terminal:  FontPreference{Size: 0},
	}.Normalized()
	if p.Interface.Size != defaults.Interface.Size ||
		p.Chat.Size != defaults.Chat.Size ||
		p.Code.Size != defaults.Code.Size ||
		p.Composer.Size != defaults.Composer.Size ||
		p.Terminal.Size != defaults.Terminal.Size {
		t.Fatalf("non-finite/non-positive sizes not restored to defaults: %+v", p)
	}

	clamped := Preferences{
		Interface: FontPreference{Size: 0.5},
		Chat:      FontPreference{Size: 7.9},
		Code:      FontPreference{Size: 8},
		Composer:  FontPreference{Size: 48},
		Terminal:  FontPreference{Size: 99},
	}.Normalized()
	if clamped.Interface.Size != minFontSize ||
		clamped.Chat.Size != minFontSize ||
		clamped.Code.Size != minFontSize ||
		clamped.Composer.Size != maxFontSize ||
		clamped.Terminal.Size != maxFontSize {
		t.Fatalf("out-of-range sizes not clamped to [%g, %g]: %+v", minFontSize, maxFontSize, clamped)
	}
}

func TestSaveAppearanceFontNormalizesFamilyAcrossRoles(t *testing.T) {
	previous := CurrentPreferences()
	t.Cleanup(func() { SetPreferences(previous) })

	var saved Preferences
	e := NewEditor(Defaults(), func(p Preferences) error {
		saved = p.Clone()
		return nil
	})

	cases := []struct {
		role  string
		input FontPreference
		want  string
		check func(p Preferences) string
	}{
		{
			role:  "interface",
			input: FontPreference{Family: `  Microsoft   YaHei , <bad>\n, sans-serif  `, Size: 16},
			want:  `"Microsoft YaHei", "badn", sans-serif`,
			check: func(p Preferences) string { return p.Interface.Family },
		},
		{
			role:  "code",
			input: FontPreference{Family: `'JetBrains Mono', monospace`, Size: 14},
			want:  `"JetBrains Mono", monospace`,
			check: func(p Preferences) string { return p.Code.Family },
		},
		{
			role:  "composer",
			input: FontPreference{Family: "  \"PingFang SC\"  ", Size: 14},
			want:  `"PingFang SC"`,
			check: func(p Preferences) string { return p.Composer.Family },
		},
		{
			role:  "terminal",
			input: FontPreference{Family: "Fira\x00 Code, ui-monospace", Size: 13},
			want:  `"Fira Code", ui-monospace`,
			check: func(p Preferences) string { return p.Terminal.Family },
		},
	}

	for _, tc := range cases {
		if !e.SaveAppearanceFont(tc.role, tc.input) {
			t.Fatalf("%s: SaveAppearanceFont failed: %s", tc.role, e.Status)
		}
		if got := tc.check(saved); got != tc.want {
			t.Fatalf("%s: persisted family = %q, want %q", tc.role, got, tc.want)
		}
		if got := tc.check(e.Saved); got != tc.want {
			t.Fatalf("%s: e.Saved family = %q, want %q", tc.role, got, tc.want)
		}
		if got := tc.check(e.Draft); got != tc.want {
			t.Fatalf("%s: e.Draft family = %q, want %q", tc.role, got, tc.want)
		}
		if tc.role == "interface" && (saved.Chat.Family != tc.want || e.Saved.Chat.Family != tc.want || e.Draft.Chat.Family != tc.want) {
			t.Fatalf("interface role did not sync normalized Chat.Family: saved=%q e.Saved=%q e.Draft=%q", saved.Chat.Family, e.Saved.Chat.Family, e.Draft.Chat.Family)
		}
	}
}

func TestEditorNormalizesOutOfRangeSizesOnInitAndAcceptHost(t *testing.T) {
	previous := CurrentPreferences()
	t.Cleanup(func() { SetPreferences(previous) })

	corrupt := Defaults()
	corrupt.Interface.Size = float32(math.NaN())
	corrupt.Chat.Size = 3
	corrupt.Code.Size = 120
	corrupt.Terminal.Size = float32(math.Inf(1))

	var saved Preferences
	e := NewEditor(corrupt, func(p Preferences) error {
		saved = p.Clone()
		return nil
	})
	if err := e.Saved.Validate(); err != nil {
		t.Fatalf("NewEditor left invalid Saved preferences: %v", err)
	}
	if !e.SaveAppearanceFont("composer", FontPreference{Family: "Inter", Size: 14}) {
		t.Fatalf("SaveAppearanceFont blocked after NewEditor normalization: %s", e.Status)
	}
	if saved.Composer.Family != `"Inter"` {
		t.Fatalf("saved composer family = %q, want %q", saved.Composer.Family, `"Inter"`)
	}

	hostCorrupt := Defaults()
	hostCorrupt.Code.Size = 2
	hostCorrupt.Terminal.Size = 99
	hostCorrupt.Chat.Size = float32(math.Inf(-1))
	hostCorrupt.Interface.Size = float32(math.NaN())
	e.AcceptHost(hostCorrupt, false, "")
	if err := e.Saved.Validate(); err != nil {
		t.Fatalf("AcceptHost left invalid Saved preferences: %v", err)
	}
	if e.Saved.Code.Size != minFontSize || e.Saved.Terminal.Size != maxFontSize || e.Saved.Chat.Size != Defaults().Chat.Size || e.Saved.Interface.Size != Defaults().Interface.Size {
		t.Fatalf("AcceptHost did not normalize font sizes: %+v", e.Saved)
	}
	if !e.SaveAppearanceFont("terminal", FontPreference{Family: "Cascadia Mono", Size: 13}) {
		t.Fatalf("SaveAppearanceFont blocked after AcceptHost normalization: %s", e.Status)
	}
	if saved.Terminal.Family != `"Cascadia Mono"` {
		t.Fatalf("saved terminal family = %q, want %q", saved.Terminal.Family, `"Cascadia Mono"`)
	}
}
