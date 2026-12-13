package theme

import (
	"reflect"
	"strconv"
	"time"

	"github.com/egoist/mygo/ui"
)

// PaletteRevealDuration is how long a window takes to reach a switched
// palette: the 200 ms the interface's other transitions use, so the window does
// not move at a speed nothing else in it does.
const PaletteRevealDuration = 200 * time.Millisecond

// paletteRevealKey keys the per-window paletteSwitch state stored on c.Root().
type paletteRevealKey struct{}

// paletteSwitch is the switch a window is showing: where its palette came from,
// where it goes, and what it shows now.
type paletteSwitch struct {
	primed bool
	on     bool
	from   Colors
	shown  Colors
	to     Colors
	start  time.Time
}

// BeginRevealFrame drives a window's palette reveal toward target for the
// current frame and returns the palette this window should paint now. A window
// calls this once per frame at its root; each native window keeps isolated
// reveal state on c.Root() so secondary windows, static previews, and
// background goroutines never interfere with one another.
func BeginRevealFrame(c *ui.Context, target Colors) Colors {
	if c == nil {
		return target
	}
	st := ui.Local(c.Root(), paletteRevealKey{}, func() paletteSwitch { return paletteSwitch{} })
	if st == nil {
		return target
	}
	if !st.primed {
		// The first palette of a window arrives as it is: nothing else has
		// painted in this window yet.
		st.primed = true
		st.on = false
		st.from = target
		st.shown = target
		st.to = target
		return target
	}
	if c.Preferences().ReduceMotion {
		st.on = false
		st.from = target
		st.shown = target
		st.to = target
		return target
	}
	now := c.Now()
	if target != st.to {
		if st.on {
			// Switched again before the last switch landed: start from what
			// the window shows now.
			st.from = st.shown
		} else {
			st.from = st.to
		}
		st.to = target
		st.on = true
		st.start = now
		st.shown = st.from
		c.AnimationFrame()
		return st.shown
	}
	if !st.on {
		return st.shown
	}
	k, done := st.progress(now)
	if done {
		st.on = false
		st.from = st.to
		st.shown = st.to
		return st.shown
	}
	st.shown = mixPalettes(st.from, st.to, k)
	c.AnimationFrame()
	return st.shown
}

// ShownColors returns the window's active revealed palette from c.Root()
// without mutating transition state, or fallback when c is nil or no reveal
// state has been primed on c.Root().
func ShownColors(c *ui.Context, fallback Colors) Colors {
	if c == nil {
		return fallback
	}
	st := ui.Local(c.Root(), paletteRevealKey{}, func() paletteSwitch { return paletteSwitch{} })
	if st == nil || !st.primed {
		return fallback
	}
	return st.shown
}

// ContextColors returns the window's active revealed palette when a palette
// reveal has been primed on c.Root(), falling back to the precomputed selected
// palette for the context's effective light/dark mode.
func ContextColors(c *ui.Context) Colors {
	if c == nil {
		return selectedPaletteForMode(false)
	}
	if st := ui.Local(c.Root(), paletteRevealKey{}, func() paletteSwitch { return paletteSwitch{} }); st != nil && st.primed {
		return st.shown
	}
	return selectedPaletteForMode(c.Theme().Dark)
}

func selectedPaletteForMode(dark bool) Colors {
	preferenceState.RLock()
	s := preferenceState.selected
	preferenceState.RUnlock()
	if dark {
		if s.hasDark {
			return s.dark
		}
		return deepseekDark
	}
	if s.hasLight {
		return s.light
	}
	return deepseekLight
}

// ActiveFor returns the window's active revealed palette for c when a palette
// reveal has been primed on c.Root(), falling back to t.Active(systemDark)
// otherwise. It never mutates transition state.
func (t Theme) ActiveFor(c *ui.Context, systemDark bool) Colors {
	return ShownColors(c, t.Active(systemDark))
}

// progress returns how far the switch has gone, and whether it has landed.
func (s *paletteSwitch) progress(now time.Time) (float32, bool) {
	k := float32(now.Sub(s.start)) / float32(PaletteRevealDuration)
	if k >= 1 {
		return 1, true
	}
	// Eased, so the window spends its time at the two palettes rather than at
	// the color between them, which is the one nobody chose.
	return ui.EaseInOut(max(k, 0)), false
}

// mixPalettes returns the palette k of the way from a to b, every color mixed
// with premultiplied alpha so a color fading from transparent keeps its hue.
func mixPalettes(a, b Colors, k float32) Colors {
	var out Colors
	av, bv, ov := reflect.ValueOf(a), reflect.ValueOf(b), reflect.ValueOf(&out).Elem()
	for i := 0; i < av.NumField(); i++ {
		if ov.Field(i).Kind() != reflect.String {
			continue
		}
		ov.Field(i).SetString(mixToken(av.Field(i).String(), bv.Field(i).String(), k))
	}
	return out
}

// mixToken returns the CSS color k of the way from a to b.
func mixToken(a, b string, k float32) string {
	if a == b {
		return a
	}
	from, to := Color(a), Color(b)
	aa, ba := float32(from.A)/255, float32(to.A)/255
	alpha := aa + (ba-aa)*k
	if alpha <= 0 {
		return "rgba(0, 0, 0, 0)"
	}
	channel := func(x, y uint8) int {
		v := (float32(x)*aa + (float32(y)*ba-float32(x)*aa)*k) / alpha
		return int(max(0, min(v+0.5, 255)))
	}
	return "rgba(" + strconv.Itoa(channel(from.R, to.R)) + ", " +
		strconv.Itoa(channel(from.G, to.G)) + ", " +
		strconv.Itoa(channel(from.B, to.B)) + ", " +
		strconv.FormatFloat(float64(alpha), 'f', 3, 32) + ")"
}
