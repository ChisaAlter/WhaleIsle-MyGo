package vec

import "testing"

func TestRasterizerResetReusesBufferAndClearsState(t *testing.T) {
	var z Rasterizer
	z.Reset(16, 16)
	z.MoveTo(2, 2)
	z.LineTo(14, 2)
	z.LineTo(14, 14)
	z.LineTo(2, 14)
	z.ClosePath()

	origCap := cap(z.acc)
	origPtr := &z.acc[0]

	z.Reset(8, 8)
	if cap(z.acc) != origCap || &z.acc[0] != origPtr {
		t.Fatal("Reset reallocated accumulator when existing capacity was sufficient")
	}
	for i, v := range z.acc {
		if v != 0 {
			t.Fatalf("Reset left non-zero accumulator at %d: %v", i, v)
		}
	}
	if z.open {
		t.Fatal("Reset left contour open")
	}
}

func TestRasterizerRectangleAndCurves(t *testing.T) {
	t.Run("filled rectangle", func(t *testing.T) {
		var z Rasterizer
		z.Reset(12, 12)
		z.MoveTo(2, 2)
		z.LineTo(10, 2)
		z.LineTo(10, 10)
		z.LineTo(2, 10)
		z.ClosePath()

		dst := make([]byte, 12*12)
		z.Mask(dst, 12)
		if got := dst[6*12+6]; got != 255 {
			t.Fatalf("interior pixel coverage = %d, want 255", got)
		}
		if got := dst[0]; got != 0 {
			t.Fatalf("exterior pixel coverage = %d, want 0", got)
		}
	})

	t.Run("quad and cube curves with clipped edges", func(t *testing.T) {
		var z Rasterizer
		z.Reset(24, 24)
		// Contour with QuadTo and CubeTo plus coordinates extending past mask bounds.
		z.MoveTo(-2, 4)
		z.QuadTo(12, -2, 26, 4)
		z.CubeTo(22, 12, 22, 18, 12, 20)
		z.LineTo(2, 20)
		z.ClosePath()

		dst := make([]byte, 24*24)
		z.Mask(dst, 24)
		if got := dst[12*24+12]; got != 255 {
			t.Fatalf("curve interior pixel coverage = %d, want 255", got)
		}
		if got := dst[23*24+23]; got != 0 {
			t.Fatalf("curve exterior pixel coverage = %d, want 0", got)
		}
	})
}

func TestMaskNonZeroVsEvenOddWinding(t *testing.T) {
	buildConcentric := func(z *Rasterizer) {
		z.Reset(20, 20)
		// Outer square (clockwise)
		z.MoveTo(2, 2)
		z.LineTo(18, 2)
		z.LineTo(18, 18)
		z.LineTo(2, 18)
		z.ClosePath()
		// Inner square (same winding direction -> winding number 2 at center)
		z.MoveTo(6, 6)
		z.LineTo(14, 6)
		z.LineTo(14, 14)
		z.LineTo(6, 14)
		z.ClosePath()
	}

	var zNonZero Rasterizer
	buildConcentric(&zNonZero)
	nz := make([]byte, 20*20)
	zNonZero.Mask(nz, 20)

	var zEvenOdd Rasterizer
	buildConcentric(&zEvenOdd)
	eo := make([]byte, 20*20)
	zEvenOdd.MaskEvenOdd(eo, 20)

	// Ring region (4, 10): covered once -> 255 in both rules.
	if nz[10*20+4] != 255 || eo[10*20+4] != 255 {
		t.Fatalf("ring pixel mismatch: nz=%d eo=%d, want 255/255", nz[10*20+4], eo[10*20+4])
	}
	// Center region (10, 10): covered twice with same winding -> 255 in non-zero, 0 in even-odd.
	if nz[10*20+10] != 255 {
		t.Fatalf("non-zero center pixel = %d, want 255", nz[10*20+10])
	}
	if eo[10*20+10] != 0 {
		t.Fatalf("even-odd center pixel = %d, want 0", eo[10*20+10])
	}
	// Outside (0, 0): 0 in both rules.
	if nz[0] != 0 || eo[0] != 0 {
		t.Fatalf("outside pixel mismatch: nz=%d eo=%d, want 0/0", nz[0], eo[0])
	}
}
