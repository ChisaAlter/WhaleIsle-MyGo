package shortcuts

import (
	"reflect"
	"runtime"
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

func TestSharedDefinitionsExposeTerminalNewDefaultAndPreserveOverrides(t *testing.T) {
	if got := CanonicalID("terminal.new"); got != "mygo.terminal.new" {
		t.Fatalf("CanonicalID(terminal.new) = %q, want %q", got, "mygo.terminal.new")
	}
	wantRaw := "Mod+Shift+`"
	if runtime.GOOS == "darwin" {
		wantRaw = "Control+Shift+`"
	}
	if got := SharedDefaults()["terminal.new"]; got != wantRaw {
		t.Fatalf("SharedDefaults()[terminal.new] = %q, want %q", got, wantRaw)
	}
	for _, profile := range []string{"desktop:windows", "desktop:macos", "desktop:linux"} {
		t.Run(profile, func(t *testing.T) {
			wantMods := []string{"primary", "shift"}
			if profile == "desktop:macos" {
				wantMods = []string{"control", "shift"}
			}
			wantBinding := shortcutprefs.Binding{Code: "Backquote", Modifiers: wantMods}
			defs := SharedDefinitions(profile)
			var found *shortcutprefs.Definition
			for i := range defs {
				if defs[i].ID == "mygo.terminal.new" {
					found = &defs[i]
					break
				}
			}
			if found == nil {
				t.Fatalf("mygo.terminal.new missing from SharedDefinitions(%q)", profile)
			}
			gotBinding, ok := found.Defaults[profile]
			if !ok {
				t.Fatalf("mygo.terminal.new missing default for profile %q", profile)
			}
			if !reflect.DeepEqual(gotBinding, wantBinding) {
				t.Fatalf("mygo.terminal.new default = %+v, want %+v", gotBinding, wantBinding)
			}

			// Explicit unbind (null) in saved preferences must be preserved.
			unbindDoc := []byte(`{"schemaVersion":2,"profiles":{"` + profile + `":{"mygo.terminal.new":null}}}`)
			unbindStore := shortcutprefs.New(profile, func() ([]byte, error) { return unbindDoc, nil }, nil)
			if snap := unbindStore.SetDefinitions("native", defs); snap.Status != "ready" || snap.Error != nil {
				t.Fatalf("unbind catalog rejected: %+v", snap)
			}
			foundUnbind := false
			for _, eff := range unbindStore.Effective("native") {
				if eff.ID == "mygo.terminal.new" {
					foundUnbind = true
					if eff.Binding != nil {
						t.Fatalf("explicit unbind not preserved: %+v", eff.Binding)
					}
				}
			}
			if !foundUnbind {
				t.Fatal("mygo.terminal.new missing from Effective after unbind")
			}

			// Custom user override in saved preferences must be preserved.
			overrideDoc := []byte(`{"schemaVersion":2,"profiles":{"` + profile + `":{"mygo.terminal.new":{"code":"KeyU","modifiers":["primary","alt"]}}}}`)
			overrideStore := shortcutprefs.New(profile, func() ([]byte, error) { return overrideDoc, nil }, nil)
			if snap := overrideStore.SetDefinitions("native", defs); snap.Status != "ready" || snap.Error != nil {
				t.Fatalf("override catalog rejected: %+v", snap)
			}
			wantOverrideMods := []string{"control", "alt"}
			if profile == "desktop:macos" {
				wantOverrideMods = []string{"alt", "meta"}
			}
			wantOverride := &shortcutprefs.Binding{Code: "KeyU", Modifiers: wantOverrideMods}
			foundOverride := false
			for _, eff := range overrideStore.Effective("native") {
				if eff.ID == "mygo.terminal.new" {
					foundOverride = true
					if !reflect.DeepEqual(eff.Binding, wantOverride) {
						t.Fatalf("user override not preserved: got %+v, want %+v", eff.Binding, wantOverride)
					}
				}
			}
			if !foundOverride {
				t.Fatal("mygo.terminal.new missing from Effective after override")
			}
		})
	}
}
