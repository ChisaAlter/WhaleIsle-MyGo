//go:build windows && (amd64 || arm64)

package htmlpreview

import (
	"context"

	"github.com/egoist/mygo"
	"whaleisle/internal/renderpolicy"
)

// CaptureProcessDocument is only for the dedicated helper after its token/job
// handshake and blank-page initialization. The helper owns the window until
// the parent receives the result and closes the job; this grants no readiness.
func CaptureProcessDocument(ctx context.Context, w *mygo.Window, html string, width int, appearance string) (CaptureResult, error) {
	if _, err := ProcessDocumentShell(html, width, appearance); err != nil {
		return CaptureResult{}, err
	}
	colors := renderpolicy.DefaultPreviewPalette(appearance)
	palette := previewPalette{Background: colors.Background, Surface: colors.Surface, Text: colors.Text, Secondary: colors.Secondary, Border: colors.Border, Accent: colors.Accent}
	return captureInWindow(ctx, processCaptureWindow{&nativeCaptureWindow{w: w}}, request{HTML: html, Width: width, Appearance: appearance}, palette)
}

type processCaptureWindow struct{ *nativeCaptureWindow }

func (w processCaptureWindow) LoadBlank(context.Context) error { return nil }
func (w processCaptureWindow) Destroy()                        {} // Parent job owns cancellation and cleanup.
