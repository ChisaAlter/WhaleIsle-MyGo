package renderpolicy

import "testing"

func TestDefaultPreviewPalette(t *testing.T) {
	light := DefaultPreviewPalette("light")
	if light != DefaultLightPalette {
		t.Fatalf("light palette = %+v, want %+v", light, DefaultLightPalette)
	}
	dark := DefaultPreviewPalette("dark")
	if dark != DefaultDarkPalette {
		t.Fatalf("dark palette = %+v, want %+v", dark, DefaultDarkPalette)
	}
	fallback := DefaultPreviewPalette("")
	if fallback != DefaultDarkPalette {
		t.Fatalf("default palette = %+v, want dark %+v", fallback, DefaultDarkPalette)
	}
}
