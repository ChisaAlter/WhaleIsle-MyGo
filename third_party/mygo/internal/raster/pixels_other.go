//go:build !darwin && !linux

package raster

// pixels is the memory of a Renderer's image (allocPixels).
type pixels struct {
	b []byte
}

func allocPixels(n int) *pixels { return &pixels{b: make([]byte, n)} }

func (p *pixels) free() {
	if p != nil {
		p.b = nil
	}
}
