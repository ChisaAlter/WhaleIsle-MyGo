package ui

import (
	"bytes"
	"image"
	"image/color"
	"sync"
	"testing"
)

func fillRGBA(img *image.RGBA, c color.RGBA) {
	b := img.Bounds()
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			img.SetRGBA(x, y, c)
		}
	}
}

func TestDecorativeRasterPaintHandlesNilAndNonPositivePixels(t *testing.T) {
	var r DecorativeRaster
	cases := []*image.RGBA{
		nil,
		image.NewRGBA(image.Rect(0, 0, 0, 4)),
		image.NewRGBA(image.Rect(0, 0, 4, 0)),
		image.NewRGBA(image.Rect(0, 0, 0, 0)),
		{Rect: image.Rectangle{Min: image.Pt(4, 4), Max: image.Pt(2, 2)}},
	}
	var current *image.RGBA
	tt := NewTester(func(c *Context) {
		Box(c).Width(16).Height(16).Draw(func(p *Painter, box Rect) {
			r.Paint(p, current, box)
		})
	}, 24, 24)
	for _, tc := range cases {
		current = tc
		tt.Frame()
		if r.bitmap != nil {
			t.Fatalf("expected nil bitmap for invalid pixels %v, got %dx%d", tc, r.bitmap.w, r.bitmap.h)
		}
	}
}

func TestDecorativeRasterPaintOwnsPixelsAcrossFirstPaintUpdateAndResize(t *testing.T) {
	var r DecorativeRaster
	src := image.NewRGBA(image.Rect(0, 0, 4, 3))
	fillRGBA(src, color.RGBA{R: 10, G: 20, B: 30, A: 255})
	current := src

	tt := NewTester(func(c *Context) {
		Box(c).Width(16).Height(16).Draw(func(p *Painter, box Rect) {
			r.Paint(p, current, box)
		})
	}, 24, 24)

	// First paint: must copy into an owned buffer, not alias src.Pix.
	tt.Frame()
	if r.bitmap == nil || r.bitmap.img == nil {
		t.Fatal("expected DecorativeRaster to allocate bitmap on first paint")
	}
	firstBitmap := r.bitmap
	firstVersion := r.bitmap.img.Version()
	wantFirst := append([]byte(nil), src.Pix...)
	if !bytes.Equal(r.bitmap.img.Pix, wantFirst) {
		t.Fatalf("first paint pixels mismatch")
	}

	// Mutating caller buffer after Paint must not alter r.bitmap.img.Pix.
	fillRGBA(src, color.RGBA{R: 200, G: 100, B: 50, A: 255})
	if !bytes.Equal(r.bitmap.img.Pix, wantFirst) {
		t.Fatal("mutating caller *image.RGBA after first Paint altered DecorativeRaster bitmap pixels")
	}

	// Same-size update: reuses bitmap, bumps version, clears mip levels, copies new pixels.
	_ = r.bitmap.smaller(4)
	if len(r.bitmap.levels) == 0 {
		t.Fatal("expected mipmap levels to be populated before update")
	}
	wantSecond := append([]byte(nil), src.Pix...)
	tt.Frame()
	if r.bitmap != firstBitmap {
		t.Fatal("expected same-size paint to reuse existing bitmap")
	}
	if r.bitmap.img.Version() <= firstVersion {
		t.Fatalf("expected bitmap version to advance: got %d, want > %d", r.bitmap.img.Version(), firstVersion)
	}
	if r.bitmap.levels != nil {
		t.Fatal("expected bitmap levels to be cleared after pixel update")
	}
	if !bytes.Equal(r.bitmap.img.Pix, wantSecond) {
		t.Fatal("same-size update pixels mismatch")
	}

	// Size change (using a sub-image with non-tight stride): allocates a fresh owned bitmap.
	backing := image.NewRGBA(image.Rect(0, 0, 10, 8))
	resized := backing.SubImage(image.Rect(2, 1, 8, 6)).(*image.RGBA)
	fillRGBA(resized, color.RGBA{R: 7, G: 88, B: 199, A: 255})
	current = resized
	tt.Frame()
	if r.bitmap == firstBitmap {
		t.Fatal("expected resize to allocate a new bitmap")
	}
	if r.bitmap.w != 6 || r.bitmap.h != 5 {
		t.Fatalf("resized bitmap dimensions = %dx%d, want 6x5", r.bitmap.w, r.bitmap.h)
	}
	snapshotAfterResize := append([]byte(nil), r.bitmap.img.Pix...)
	for i := 0; i < len(snapshotAfterResize); i += 4 {
		if snapshotAfterResize[i] != 7 || snapshotAfterResize[i+1] != 88 || snapshotAfterResize[i+2] != 199 || snapshotAfterResize[i+3] != 255 {
			t.Fatalf("resized pixel %d = %v, want [7 88 199 255]", i/4, snapshotAfterResize[i:i+4])
		}
	}

	// Mutating caller buffer after resize must not alter r.bitmap.img.Pix.
	fillRGBA(resized, color.RGBA{R: 1, G: 2, B: 3, A: 255})
	if !bytes.Equal(r.bitmap.img.Pix, snapshotAfterResize) {
		t.Fatal("mutating caller *image.RGBA after resize altered DecorativeRaster bitmap pixels")
	}
}

func TestDecorativeRasterPaintConcurrentCallerMutationRaceFree(t *testing.T) {
	var r DecorativeRaster
	front := image.NewRGBA(image.Rect(0, 0, 16, 12))
	spare := image.NewRGBA(image.Rect(0, 0, 16, 12))
	fillRGBA(front, color.RGBA{R: 255, G: 40, B: 80, A: 255})
	fillRGBA(spare, color.RGBA{R: 40, G: 120, B: 255, A: 255})

	current := front
	tt := NewTester(func(c *Context) {
		Box(c).Width(32).Height(24).Draw(func(p *Painter, box Rect) {
			r.Paint(p, current, box)
		})
	}, 40, 32)

	// Paint front once, then hand front to a background writer while painting spare.
	tt.Frame()

	for iter := 0; iter < 12; iter++ {
		oldFront := front
		front, spare = spare, oldFront
		current = front

		var wg sync.WaitGroup
		wg.Add(1)
		go func(buf *image.RGBA, v uint8) {
			defer wg.Done()
			fillRGBA(buf, color.RGBA{R: v, G: 255 - v, B: v / 2, A: 255})
		}(oldFront, uint8(iter*17))

		tt.Frame()
		wg.Wait()
	}
}
