package coss

import (
	"github.com/egoist/mygo/ui"

	"whaleisle/internal/ui/design"
)

// FocusRingOptions configures ApplyFocusRing on custom controls that disable
// the toolkit's built-in ring with FocusRing(false).
type FocusRingOptions struct {
	// Radius is the corner radius of the focus ring in DIPs.
	Radius float32
	// Inset paints the focus ring as an inset DrawOver stroke inside the
	// element's bounds instead of an outer shadow, preventing clipping in
	// scroll containers and clipped surfaces.
	Inset bool
	// Visible overrides the default e.FocusVisible() check when non-nil
	// (for example, roving-focus rows that also reflect Focused()).
	Visible *bool
	// Disabled suppresses the focus ring when the control is disabled.
	Disabled bool
}

// ApplyFocusRing attaches a paint-only monochrome coss focus ring to e without
// altering layout geometry. When Inset is false it reuses deco.setRing and
// paints an outer shadow matching coss.Button; when Inset is true it paints an
// inset DrawOver stroke using design.FocusRing and design.RingWidth so clipped
// scroll containers never hide the indicator.
func ApplyFocusRing(c *ui.Context, e ui.Element, o FocusRingOptions) ui.Element {
	if !e.Valid() {
		return e
	}
	t := tok(c)
	on := false
	if !o.Disabled && !e.IsDisabled() {
		if o.Visible != nil {
			on = *o.Visible
		} else {
			on = e.FocusVisible()
		}
		if forced.Has(StateFocusVisible) && !forced.Has(StateDisabled) {
			on = true
		}
	}
	ringColor := t.Ring
	if ringColor.A == 0 {
		ringColor = design.FocusRing(t.Scheme)
	}
	var d deco
	d.radius = o.Radius
	d.setRing(c, e, t, on, ringColor)
	if !d.active() {
		return e
	}
	dd := d
	if o.Inset {
		e.DrawOver(func(p *ui.Painter, r ui.Rect) {
			amt := dd.ringAmount(p)
			if amt <= 0 {
				return
			}
			if r.W <= design.RingWidth || r.H <= design.RingWidth {
				return
			}
			half := design.RingWidth / 2
			inset := ui.Rect{
				X: r.X + half,
				Y: r.Y + half,
				W: r.W - design.RingWidth,
				H: r.H - design.RingWidth,
			}
			radius := max(dd.radius-half, 0)
			p.Stroke(inset, dd.ringColor.Alpha(amt), radius, design.RingWidth)
		})
		return e
	}
	e.Draw(dd.paint)
	return e
}
