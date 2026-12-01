package theme

import (
	"encoding/json"
	"testing"

	"whaleisle/internal/desktop/wallpapers"
)

func TestHostGlassOpacityFreshDefault(t *testing.T) {
	for _, raw := range []json.RawMessage{
		json.RawMessage(`{"preference":"dark"}`),
		json.RawMessage(`{"skinWallpaperEnabled":true}`),
	} {
		settings, err := ReadHostSettings(raw)
		if err != nil {
			t.Fatal(err)
		}
		if got := settings.Background().Glass; got != wallpapers.DefaultGlassOpacity {
			t.Fatalf("fresh Host glass = %v, want %v for %s", got, wallpapers.DefaultGlassOpacity, raw)
		}
	}
}

func TestHostGlassOpacityKeepsStoredValues(t *testing.T) {
	for _, tc := range []struct {
		raw  json.RawMessage
		want float64
	}{
		{json.RawMessage(`{"glassOpacity":80}`), 80},
		{json.RawMessage(`{"glassOpacity":55}`), 55},
	} {
		settings, err := ReadHostSettings(tc.raw)
		if err != nil {
			t.Fatal(err)
		}
		if got := settings.Background().Glass; got != tc.want {
			t.Fatalf("stored Host glass = %v, want %v for %s", got, tc.want, tc.raw)
		}
	}
}

func TestHostGlassOpacityFirstShownAfterEnablingWallpaper(t *testing.T) {
	for _, tc := range []struct {
		name string
		raw  json.RawMessage
	}{
		{"preference only", json.RawMessage(`{"preference":"dark"}`)},
		{"already enabled", json.RawMessage(`{"skinWallpaperEnabled":true}`)},
		{"enabled after read", json.RawMessage(`{"preference":"dark","skinWallpaperEnabled":false}`)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			settings, err := ReadHostSettings(tc.raw)
			if err != nil {
				t.Fatal(err)
			}
			settings.SkinWallpaperEnabled = true
			background := settings.Background()
			if !background.SkinWallpaperEnabled {
				t.Fatal("wallpaper/glass enablement was not applied")
			}
			if got := background.Glass; got != wallpapers.DefaultGlassOpacity {
				t.Fatalf("first-shown glass = %v, want %v for %s", got, wallpapers.DefaultGlassOpacity, tc.raw)
			}
		})
	}
}
