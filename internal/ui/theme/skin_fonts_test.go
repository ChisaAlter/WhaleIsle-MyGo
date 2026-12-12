package theme

import (
	"fmt"
	"math"
	"runtime"
	"testing"

	"github.com/egoist/mygo/ui"
	"golang.org/x/image/font"
	"golang.org/x/image/font/sfnt"
	"golang.org/x/image/math/fixed"
)

// skinFontMeasurementParams returns the font size and advance tolerance used to
// verify shaped faces against unhinted SFNT metrics. On Linux, Pango enables
// CAIRO_HINT_METRICS_ON and rounds glyph positions to whole pixels to match
// native GTK 3 labels, so scaling size and tolerance by 10x preserves 0.5%
// relative precision while accommodating whole-pixel metric rounding.
func skinFontMeasurementParams() (testSize int, tolerance float64) {
	if runtime.GOOS == "linux" {
		return 200, 1.0
	}
	return 20, 0.1
}

func TestSkinFontsShapeWithTheInstalledFaceAndFallback(t *testing.T) {
	if err := RegisterSkinFonts(); err != nil {
		t.Fatal(err)
	}
	testSize, tolerance := skinFontMeasurementParams()
	for _, stem := range []string{"inter-normal", "source-serif-4-normal", "source-serif-4-italic"} {
		family := "Source Serif 4"
		if stem == "inter-normal" {
			family = "Inter"
		}
		for _, weight := range []int{400, 500, 600, 700} {
			name := fmt.Sprintf("fonts/%s-%d.ttf", stem, weight)
			data, err := skinFontFiles.ReadFile(name)
			if err != nil {
				t.Fatal(err)
			}
			face, err := sfnt.Parse(data)
			if err != nil {
				t.Fatal(err)
			}
			for _, letter := range []rune{'M', 'é', 'Ā'} {
				index, err := face.GlyphIndex(nil, letter)
				if err != nil || index == 0 {
					t.Fatalf("%s lacks source glyph %U", name, letter)
				}
				advance, err := face.GlyphAdvance(nil, index, fixed.I(testSize), font.HintingNone)
				if err != nil {
					t.Fatal(err)
				}
				got, _ := ui.ShapeTextLine(string(letter), ui.Font{Family: family, Size: float32(testSize), Weight: weight, Italic: stem == "source-serif-4-italic"}, 0).Size()
				want := float32(advance) / 64
				if math.Abs(float64(got-want)) > tolerance {
					t.Errorf("%s %U resolved another face: advance %g want installed %g", name, letter, got, want)
				}
			}
		}
	}
	for _, text := range []string{"Ω", "鲸", "😀"} {
		width, height := ui.ShapeTextLine(text, ui.Font{Family: ClaudeProseFamily, Size: 20}, 0).Size()
		if width <= 0 || height <= 0 {
			t.Errorf("fallback text %q has no layout", text)
		}
	}
	if runtime.GOOS == "windows" {
		for _, weight := range []int{400, 500, 600, 700} {
			want, _ := ui.ShapeTextLine("WhaleIsle 123", ui.Font{Family: "Inter", Size: 16, Weight: weight}, 0).Size()
			got, _ := ui.ShapeTextLine("WhaleIsle 123", ui.Font{Family: DefaultTextFamily, Size: 16, Weight: weight}, 0).Size()
			if math.Abs(float64(got-want)) > 0.1 {
				t.Errorf("Windows DefaultTextFamily weight=%d advance=%g want Inter %g", weight, got, want)
			}
		}
		for _, text := range []string{"鲸屿设置", "WhaleIsle 鲸屿", "😀"} {
			w, h := ui.ShapeTextLine(text, ui.Font{Family: DefaultTextFamily, Size: 14, Weight: 500}, 0).Size()
			if w <= 0 || h <= 0 {
				t.Errorf("Windows DefaultTextFamily fallback text %q has no layout", text)
			}
		}
	}
}

func TestSkinFontsPreserveWeightAndFamilySeparation(t *testing.T) {
	if err := RegisterSkinFonts(); err != nil {
		t.Fatal(err)
	}
	testSize, _ := skinFontMeasurementParams()
	const sample = "MéĀ"

	type faceSpec struct {
		label  string
		family string
		italic bool
	}
	specs := []faceSpec{
		{label: "inter-normal", family: "Inter"},
		{label: "source-serif-4-normal", family: "Source Serif 4"},
		{label: "source-serif-4-italic", family: "Source Serif 4", italic: true},
	}

	regularAdvances := make(map[string]float32, len(specs))
	for _, spec := range specs {
		adv400, _ := ui.ShapeTextLine(sample, ui.Font{Family: spec.family, Size: float32(testSize), Weight: 400, Italic: spec.italic}, 0).Size()
		adv700, _ := ui.ShapeTextLine(sample, ui.Font{Family: spec.family, Size: float32(testSize), Weight: 700, Italic: spec.italic}, 0).Size()
		if adv400 == adv700 {
			t.Errorf("%s weight 400 and 700 collapsed to identical advance %g at size %d", spec.label, adv400, testSize)
		}
		regularAdvances[spec.label] = adv400
	}

	for i := 0; i < len(specs); i++ {
		for j := i + 1; j < len(specs); j++ {
			a, b := specs[i].label, specs[j].label
			if regularAdvances[a] == regularAdvances[b] {
				t.Errorf("%s and %s collapsed to identical weight-400 advance %g at size %d", a, b, regularAdvances[a], testSize)
			}
		}
	}
}
