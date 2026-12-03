package boot

import (
	"time"

	"github.com/egoist/mygo/ui"

	"whaleisle/internal/ui/design"
)

// The reference brand block (boot.html:22, boot.css:222-268) is a serif
// wordmark with a highlight crossing it every 6s, the island's own two-character
// mark under it, and the harness line in tracked capitals. The page it replaces
// drew a 24 DIP sans title over the mascot bitmap.

const (
	// brandSize and brandLine are .brand's 44/54 DIP; a short window keeps
	// 34/42 (boot.css:222-225,453-459).
	brandSize      = float32(44)
	brandLine      = float32(54)
	brandShortSize = float32(34)
	brandShortLine = float32(42)
	// brandTracking is .brand's letter-spacing, 0.08em.
	brandTracking = .08
	// brandSheenPeriod is brand-sheen's 6s cycle: the highlight crosses between
	// 22% and 55% of it and the letters rest for the rest of the cycle
	// (boot.css:510-520).
	brandSheenPeriod = 6 * time.Second
	// brandMarkSize, brandMarkTracking, brandSubSize and brandSubTracking are
	// .tag-mark's 10.5px/0.12em and .brand-sub's 8px/0.32em (boot.css:255-268).
	brandMarkSize     = float32(10.5)
	brandMarkTracking = .12
	brandSubSize      = float32(8)
	brandSubTracking  = .32
	// brandMarkLine is .brand small's line box: line-height 1.5 over the smaller
	// font a small element takes (5/6 of the brand size), so 55 DIP at 44 and
	// 42.5 at 34 (boot.css:238-247). The 鲸屿 row sits in it.
	brandMarkLine = 1.25
	// brandMarkStrut is the font size of .brand small itself, 5/6 of the brand's
	// (the UA's font-size: smaller). The native page lays the 10.5 DIP .tag-mark
	// inline in that element's line box, so the mark sits on the strut baseline:
	// 39.76 DIP into the 55 DIP box at 44, 30.73 into 42.5 at 34 (boot.css:
	// 224-247). The engine has no inline baseline and centres a fixed-height line
	// on the text's own metrics, which would lift the mark 8.1 DIP at 44 and 5.3
	// at 34; the mark element therefore carries the strut's size and the span
	// keeps 10.5.
	brandMarkStrut = 5.0 / 6
)

// brandFont is the reference brand's serif stack: Didot on macOS, Bodoni MT and
// Playfair Display where they exist, then Georgia and the generic serif.
const brandFont = "Didot, Bodoni MT, Playfair Display, Georgia, Times New Roman, serif"

// brandShine is the sheen's color, --boot-shine: white in both schemes.
var brandShine = design.TW.White

// bootBrand paints .brand: the wordmark with its sheen, the mark and the harness
// line, centred over the sky.
func bootBrand(c *ui.Context, short bool, palette *scenePalette) {
	size, line := brandSize, brandLine
	if short {
		size, line = brandShortSize, brandShortLine
	}
	ui.Column(c).Key("boot-brand").AlignItems(ui.Center).Children(func() {
		wordmark(c, "Whale Isle", size, line, palette.brand)
		// .tag-mark, then .brand-sub in the code face's tracked capitals. The
		// mark keeps the small element's 1.5 line box, which is what sets the
		// block's vertical rhythm, and rides the strut baseline the native page
		// gives that box: the element takes .brand small's size for the line and
		// the span keeps the mark's 10.5 DIP, which is 39.76/30.73 DIP into the
		// 55/42.5 DIP box at 44/34 instead of the engine's centred 31.68/25.43
		// (boot.css:224-268).
		ui.RichText(c, ui.Span{Text: "鲸屿 · MyGo", Size: brandMarkSize, LetterSpacing: brandMarkSize * brandMarkTracking}).
			Font(bootCodeFont).FontSize(size*brandMarkStrut).
			FixedLineHeight(size*brandMarkLine).TextColor(palette.ink).Margin(design.Sp(2.75), 0, 0, 0)
		ui.Text(c, "BASED ON DEEPSEEK HARNESS").Font(bootCodeFont).
			FontSize(brandSubSize).LetterSpacing(brandSubSize*brandSubTracking).FixedLineHeight(12).
			TextColor(palette.muted).Margin(design.Sp(1.5), 0, 0, 0)
	})
}

// wordmark paints the serif wordmark with its sheen crossing it: a bright copy of
// the letters clipped to a moving band, since the painter fills text with one
// color. It reserves the .brand line box, so the status line below sits still.
func wordmark(c *ui.Context, text string, size, line float32, base ui.Color) {
	span := ui.Span{Text: text, Font: brandFont, Size: size, Weight: 400, Color: base, LetterSpacing: size * brandTracking}
	w, h := c.MeasureText(0, span)
	if h <= 0 {
		h = line
	}
	if w <= 0 {
		// A face the system does not have still reserves room for the word.
		w = size * 5.5
	}
	mark := ui.Box(c).Key("boot-wordmark").Width(w).Height(line).Shrink(0)
	mark.Label(text)
	reduced := c.Preferences().ReduceMotion
	shine := span
	shine.Color = brandShine
	mark.Draw(func(p *ui.Painter, r ui.Rect) {
		y := r.Y + (r.H-h)/2
		p.RichText(r.X, y, 0, span)
		if reduced {
			return
		}
		// Paint-only sheen keeps the full boot view tree from rebuilding at 20 Hz.
		now := p.Now()
		p.After(motionWait(now))
		phase := loopPhase(now, brandSheenPeriod)
		if phase < .22 || phase > .55 {
			return
		}
		sweep := (phase - .22) / .33
		band := max(r.W*.45, 28)
		x := r.X + r.W + band - (r.W+2*band)*sweep
		p.Clip(ui.Rect{X: x, Y: r.Y, W: band, H: r.H}, 0, func() {
			p.RichText(r.X, y, 0, shine)
		})
	})
}

// statusDots is the three-dot "starting" suffix .status shows while the Host
// comes up (boot.css:322-341): 4 DIP dots blinking on a 1.3s cycle, 0.2s apart.
// It replaces the spinner the page used to turn at the head of the status line.
func statusDots(c *ui.Context, color ui.Color) {
	row := ui.Row(c).Key("boot-status-dots").Gap(design.Sp(1)).AlignItems(ui.Center).Shrink(0).Role(ui.RoleNone)
	reduced := c.Preferences().ReduceMotion
	row.Children(func() {
		for i := 0; i < 3; i++ {
			idx := i
			dot := ui.Box(c).Size(4, 4).Radius(design.RadiusXS).Shrink(0)
			dot.Draw(func(p *ui.Painter, r ui.Rect) {
				alpha := float32(.22)
				if !reduced {
					rawNow := p.Now()
					if idx == 0 {
						p.After(motionWait(rawNow))
					}
					now := motionNow(rawNow)
					phase := float32(now.UnixMilli()%1300)/1300 + float32(idx)*.2/1.3
					alpha = dotBlink(phase - float32(int(phase)))
				}
				p.Fill(r, color.Alpha(alpha), design.RadiusXS)
			})
		}
	})
}

// dotBlink is dot-blink (boot.css:530-534): opacity 0.22 at 0%, 70% and 100%, 1
// at 30%.
func dotBlink(t float32) float32 {
	switch {
	case t < .3:
		return .22 + .78*(t/.3)
	case t < .7:
		return 1 - .78*((t-.3)/.4)
	}
	return .22
}
