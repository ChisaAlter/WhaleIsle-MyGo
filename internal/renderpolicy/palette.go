package renderpolicy

// PreviewPalette holds the six core semantic colors shared by the default theme
// tokens and standalone HTML preview renderers.
type PreviewPalette struct {
	Background string
	Surface    string
	Text       string
	Secondary  string
	Border     string
	Accent     string
}

// DefaultLightPalette and DefaultDarkPalette are the single source of truth for
// the default DeepSeek light/dark core tokens shared between internal/ui/theme
// and desktop preview renderers.
var (
	DefaultLightPalette = PreviewPalette{
		Background: "#ffffff",
		Surface:    "#f5f6f7",
		Text:       "#0f1115",
		Secondary:  "#666b73",
		Border:     "rgba(0, 0, 0, 0.10)",
		Accent:     "#2f63d4",
	}
	DefaultDarkPalette = PreviewPalette{
		Background: "#151517",
		Surface:    "#232324",
		Text:       "#f9fafb",
		Secondary:  "#adb2b8",
		Border:     "rgba(255, 255, 255, 0.12)",
		Accent:     "#7aaaff",
	}
)

// DefaultPreviewPalette returns the default preview palette for the requested
// appearance ("light" or dark fallback).
func DefaultPreviewPalette(appearance string) PreviewPalette {
	if appearance == "light" {
		return DefaultLightPalette
	}
	return DefaultDarkPalette
}
