package shortcuts

import (
	"testing"

	"whaleisle/internal/shortcutprefs"
)

func TestSharedDefinitionsKeepFixedFontsAndEditableCatalogReady(t *testing.T) {
	for _, profile := range []string{"desktop:windows", "desktop:macos", "desktop:linux"} {
		t.Run(profile, func(t *testing.T) {
			store := shortcutprefs.New(profile, func() ([]byte, error) { return nil, nil }, nil)
			defs := SharedDefinitions(profile)
			snapshot := store.SetDefinitions("native", defs)
			if snapshot.Status != "ready" || snapshot.Error != nil {
				t.Fatalf("native catalog rejected: %+v", snapshot)
			}
			fixed := 0
			for _, definition := range defs {
				if definition.Fixed != nil {
					fixed++
					if definition.Defaults == nil || len(definition.Defaults) != 0 {
						t.Fatal("fixed command has an invalid defaults object")
					}
				}
				if definition.ID == "terminal.drawer.toggle" {
					if profile == "desktop:macos" {
						if len(definition.Defaults) != 0 {
							t.Fatalf("macos terminal.drawer.toggle should be unbound by default, got %+v", definition.Defaults)
						}
					} else if _, ok := definition.Defaults[profile]; !ok {
						t.Fatalf("%s terminal.drawer.toggle missing default", profile)
					}
				}
			}
			if fixed != 5 {
				t.Fatalf("fixed ownership count = %d, want 5", fixed)
			}

			for _, tc := range []struct {
				chord  string
				wantID string
			}{
				{"Mod+S", "file.save"},
				{"Mod+F", "file.find"},
				{"Mod+Enter", "composer.submitComplementary"},
			} {
				b, err := SharedBinding(tc.chord)
				if err != nil {
					t.Fatalf("SharedBinding(%q) failed: %v", tc.chord, err)
				}
				_, conflicts := store.Describe("native", CanonicalID("settings.open"), b)
				found := false
				for _, cid := range conflicts {
					if cid == tc.wantID {
						found = true
						break
					}
				}
				if !found {
					t.Fatalf("%s: Describe(settings.open, %s) conflicts = %v, want %s", profile, tc.chord, conflicts, tc.wantID)
				}
			}
		})
	}
}
