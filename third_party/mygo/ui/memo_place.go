package ui

// memoLayoutOf returns what of e the layout of its children depends on.
func memoLayoutOf(e *node) memoLayout {
	return memoLayout{row: e.row, wrap: e.wrap, reverse: e.reverse, wrapReverse: e.wrapReverse, grid: e.grid,
		scrollOverflowX: e.scrollOverflowX, justify: e.justify, align: e.align, alignContent: e.alignContent,
		justifyItems: e.justifyItems, gapX: e.gapX, gapY: e.gapY, pad: e.pad, border: e.border,
		flags: e.flags & (flagScrollX | flagScrollY | flagInvisible), ts: e.resolvedText()}
}

// keptLayout lays out the children of e, a region kept in the last pass,
// as the last frame did, when e has the size and the properties it had:
// they go back where the layout put them, relative to their parents, for
// place. It reports false when they need laying out.
func keptLayout(e *node, w, h float32) bool {
	rt := e.c.rt
	r := rt.memos[e.id]
	if r == nil || !r.reused || !r.laid || r.seen != rt.frame || r.first != e.first || e.grid && len(e.cols)+len(e.rows) > 0 {
		return false
	}
	if p := memoLayoutOf(e); r.lw != w || r.lh != h || r.lprops != p {
		// Laid out anew: what its elements measured at the old size goes.
		tsChanged := p.ts != r.lprops.ts
		hasInner := r.hasInnerMemo
		r.placed, r.visValid = false, false
		for _, n := range r.nodes {
			n.nmeasure = 0
			if tsChanged {
				n.intrinsOK = 0
				n.leafOK = 0
			}
			if hasInner && n.memoOn {
				if in := rt.memos[n.id]; in != nil {
					in.placed, in.visValid = false, false
				}
			}
		}
		return false
	}
	if e.scrolls() {
		e.contentW, e.contentH = r.contentW, r.contentH
	}
	if !(r.placed && r.steadyLayout(e) && !e.scrolls()) {
		r.unplace(rt)
	}
	rt.memoLaid++
	return true
}

func (r *memoRegion) steadyLayout(e *node) bool {
	return !r.scrollables && !r.observers && !r.hasGhosts && len(r.transitions) == 0 && !e.ghosts && e.followX == nil && e.flags&flagInvisible == 0
}

func (r *memoRegion) unplace(rt *engine) {
	hasInner := r.hasInnerMemo
	for _, n := range r.nodes {
		n.x, n.y = n.rx, n.ry
		if hasInner && n.memoOn {
			if in := rt.memos[n.id]; in != nil {
				in.placed, in.visValid = false, false
			}
		}
	}
	r.placed, r.visValid = false, false
}

func unplaceAncestors(e *node) {
	rt := e.c.rt
	for p := e; p != nil; p = p.parent {
		if p.memoOn {
			if r := rt.memos[p.id]; r != nil && r.seen == rt.frame && r.placed {
				r.unplace(rt)
			}
		}
	}
}

func shiftMemoPlaced(rt *engine, r *memoRegion, dx, dy float32) {
	hasInner := r.hasInnerMemo
	for _, n := range r.nodes {
		n.x += dx
		n.y += dy
		if n.hasVisRect {
			n.visRect.X += dx
			n.visRect.Y += dy
		}
		for i := range n.frags {
			n.frags[i].X += dx
			n.frags[i].Y += dy
		}
		if hasInner && n.memoOn {
			if in := rt.memos[n.id]; in != nil && in.placed {
				in.shiftPlacedCoords(dx, dy)
			}
		}
	}
	r.shiftPlacedCoords(dx, dy)
}

func (r *memoRegion) shiftPlacedCoords(dx, dy float32) {
	r.px += dx
	r.py += dy
	r.ex += dx
	r.ey += dy
	if r.visValid {
		if r.visAxisClip {
			r.visBox.X += dx
			r.visBox.Y += dy
		}
		if r.childVis.W > 0 && r.childVis.H > 0 {
			r.childVis.X += dx
			r.childVis.Y += dy
		}
	}
}

// noteLayout notes the layout of the children of e, a memo region, which
// the next frame may keep.
func noteLayout(e *node, w, h float32) {
	rt := e.c.rt
	r := rt.memos[e.id]
	if r == nil || r.seen != rt.frame || r.first != e.first {
		return
	}
	r.laid, r.lw, r.lh, r.lprops = true, w, h, memoLayoutOf(e)
	r.contentW, r.contentH = e.contentW, e.contentH
	r.placed, r.visValid = false, false
	r.snapGen++
}
