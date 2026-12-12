package ui

import "image"

// DecorativeRaster retains one native texture for a paint-owned animated
// decoration. Updates run on the painter's thread; no mutable image is shared
// with a renderer or a background worker.
type DecorativeRaster struct{ bitmap *Bitmap }

func (r *DecorativeRaster) Paint(p *Painter, pixels *image.RGBA, box Rect) {
	if pixels == nil {
		return
	}
	w, h := pixels.Rect.Dx(), pixels.Rect.Dy()
	if w <= 0 || h <= 0 {
		return
	}
	if r.bitmap == nil || r.bitmap.w != w || r.bitmap.h != h {
		r.bitmap = NewBitmap(image.NewRGBA(image.Rect(0, 0, w, h)))
	}
	rowBytes := w * 4
	for y := 0; y < h; y++ {
		copy(r.bitmap.img.Pix[y*rowBytes:(y+1)*rowBytes], pixels.Pix[y*pixels.Stride:y*pixels.Stride+rowBytes])
	}
	r.bitmap.img.Changed()
	r.bitmap.levels = nil
	p.Image(r.bitmap, box, FillBox)
}
