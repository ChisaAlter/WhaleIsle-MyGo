package wallpapers

import (
	"context"
	"image"
)

// StartGradientRender executes an ambient gradient raster pass off the UI
// thread and delivers the rendered RGBA image (or nil if canceled/failed) to
// onDone so UI caches can clear in-flight flags deterministically.
func StartGradientRender(ctx context.Context, render func(context.Context) *image.RGBA, onDone func(*image.RGBA)) {
	go func() {
		var pixels *image.RGBA
		if render != nil && (ctx == nil || ctx.Err() == nil) {
			pixels = render(ctx)
		}
		if onDone != nil {
			onDone(pixels)
		}
	}()
}
