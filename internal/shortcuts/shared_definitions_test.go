package shortcuts

import (
	"reflect"
	"runtime"
	"testing"

	"whaleisle/internal/shortcutprefs"
)

func TestSharedDefinitionsKeepFixedFontsAndEditableCatalogReady(t *testing.T) {
	for _, profile := range []string{"desktop:windows", "desktop:macos"} {
		t.Run(profile, func(t *testing.T) {
			store := shortcutprefs.New(profile, func() ([]byte, error) { return nil, nil }, nil)
			snapshot := store.SetDefinitions("native", SharedDefinitions(profile))
			if snapshot.Status != "ready" || snapshot.Error != nil {
				t.Fatalf("native catalog rejected: %+v", snapshot)
			}
			fixed := 0
			for _, definition := range SharedDefinitions(profile) {
				if definition.Fixed != nil {
					fixed++
					if definition.Defaults == nil || len(definition.Defaults) != 0 {
						t.Fatal("fixed font command has an invalid defaults object")
					}
				}
			}
			if fixed != 2 {
				t.Fatal("fixed font ownership lost", fixed)
			}
		})
	}
}

func TestSharedDefinitionsExposeTerminalNewDefaultAndPreserveOverrides(t *testing.T) {
	if got := CanonicalID("terminal.new"); got != "mygo.terminal.new" {
		t.Fatalf("CanonicalID(terminal.new) = %q, want %q", got, "mygo.terminal.new")
	}
	wantRaw := "Mod+Shift+`"
	wantMods := []string{"primary", "shift"}
	if runtime.GOOS == "darwin" {
		wantRaw = "Control+Shift+`"
		wantMods = []string{"control", "shift"}
	}
	if got := SharedDefaults()["terminal.new"]; got != wantRaw {
		t.Fatalf("SharedDefaults()[terminal.new] = %q, want %q", got, wantRaw)
	}
	wantBinding := shortcutprefs.Binding{Code: "Backquote", Modifiers: wantMods}
	for _, profile := range []string{"desktop:windows", "desktop:macos"} {
		t.Run(profile, func(t *testing.T) {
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
