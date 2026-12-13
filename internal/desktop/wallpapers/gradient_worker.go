package wallpapers

import (
	"context"
	"image"

	"whaleisle/internal/renderpolicy"
)

// StartGradientRender executes an ambient gradient raster pass off the UI
// thread and delivers the rendered RGBA image (or nil if canceled/failed) to
// onDone so UI caches can clear in-flight flags deterministically.
func StartGradientRender(ctx context.Context, render func(context.Context) *image.RGBA, onDone func(*image.RGBA)) {
	renderpolicy.StartGradientRender(ctx, render, onDone)
}
