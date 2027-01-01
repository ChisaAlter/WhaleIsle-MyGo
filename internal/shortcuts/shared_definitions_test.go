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
			if fixed != 8 {
				t.Fatalf("fixed ownership count = %d, want 8", fixed)
			}

			for _, tc := range []struct {
				chord  string
				wantID string
			}{
				{"Mod+S", "file.save"},
				{"Mod+F", "file.find"},
				{"Mod+H", "file.replace"},
				{"Mod+G", "file.jumpToLine"},
				{"Mod+L", "browser.focusAddressBar"},
				{"Alt+D", "browser.focusAddressBar"},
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
				res := store.Apply("native", snapshot.Revision, []shortcutprefs.Edit{
					{Type: "set", ID: CanonicalID("settings.open"), Binding: b},
				})
				if res.Status != "conflict" {
					t.Fatalf("%s: Apply(settings.open, %s) status = %q, want conflict", profile, tc.chord, res.Status)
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

func TestSharedDefinitionsZeroConflictsAndResetAcrossPlatforms(t *testing.T) {
	for _, profile := range []string{"desktop:macos", "desktop:windows", "desktop:linux"} {
		t.Run(profile, func(t *testing.T) {
			var persisted []byte
			store := shortcutprefs.New(
				profile,
				func() ([]byte, error) {
					if persisted == nil {
						return nil, nil
					}
					return append([]byte(nil), persisted...), nil
				},
				func(v []byte) error {
					persisted = append([]byte(nil), v...)
					return nil
				},
			)
			defs := SharedDefinitions(profile)
			snap := store.SetDefinitions("native", defs)
			if snap.Status != "ready" || snap.Error != nil {
				t.Fatalf("%s: SetDefinitions failed: %+v", profile, snap)
			}

			rows := store.Effective("native")
			if len(rows) == 0 {
				t.Fatalf("%s: Effective returned no rows", profile)
			}
			var termFind *shortcutprefs.EffectiveShortcut
			for i := range rows {
				row := &rows[i]
				if row.Issue != nil || len(row.Conflicts) > 0 {
					t.Fatalf("%s: default row %s has issue=%v conflicts=%v", profile, row.ID, row.Issue, row.Conflicts)
				}
				if row.ID == CanonicalID("terminal.find") {
					termFind = row
				}
			}
			if termFind == nil || termFind.Binding == nil {
				t.Fatalf("%s: %s missing or unbound in Effective", profile, CanonicalID("terminal.find"))
			}
			wantMods := []string{"control", "shift"}
			if profile == "desktop:macos" {
				wantMods = []string{"shift", "meta"}
			}
			wantBinding := &shortcutprefs.Binding{Code: "KeyF", Modifiers: wantMods}
			if !reflect.DeepEqual(termFind.Binding, wantBinding) {
				t.Fatalf("%s: terminal.find effective binding = %+v, want %+v", profile, termFind.Binding, wantBinding)
			}

			// Modify terminal.find, then verify single reset saves cleanly.
			setRes := store.Apply("native", snap.Revision, []shortcutprefs.Edit{
				{Type: "set", ID: CanonicalID("terminal.find"), Binding: &shortcutprefs.Binding{Code: "KeyU", Modifiers: []string{"primary", "alt"}}},
			})
			if setRes.Status != "saved" {
				t.Fatalf("%s: set terminal.find failed: %+v", profile, setRes)
			}
			resetRes := store.Apply("native", setRes.Snapshot.Revision, []shortcutprefs.Edit{
				{Type: "reset", ID: CanonicalID("terminal.find")},
			})
			if resetRes.Status != "saved" {
				t.Fatalf("%s: reset terminal.find failed: %+v", profile, resetRes)
			}
			if _, ok := resetRes.Snapshot.Document.Profiles[profile][CanonicalID("terminal.find")]; ok {
				t.Fatalf("%s: reset left override for terminal.find", profile)
			}

			// Modify multiple bindings, then verify reset-all saves cleanly.
			setMulti := store.Apply("native", resetRes.Snapshot.Revision, []shortcutprefs.Edit{
				{Type: "set", ID: CanonicalID("terminal.find"), Binding: nil},
				{Type: "set", ID: CanonicalID("settings.open"), Binding: &shortcutprefs.Binding{Code: "KeyU", Modifiers: []string{"primary", "alt"}}},
			})
			if setMulti.Status != "saved" {
				t.Fatalf("%s: multi-set failed: %+v", profile, setMulti)
			}
			resetAll := store.Apply("native", setMulti.Snapshot.Revision, []shortcutprefs.Edit{
				{Type: "reset-all"},
			})
			if resetAll.Status != "saved" {
				t.Fatalf("%s: reset-all failed: %+v", profile, resetAll)
			}
			if len(resetAll.Snapshot.Document.Profiles[profile]) != 0 {
				t.Fatalf("%s: reset-all left overrides: %+v", profile, resetAll.Snapshot.Document.Profiles[profile])
			}
			if len(persisted) == 0 {
				t.Fatalf("%s: reset-all did not persist document", profile)
			}
		})
	}
}

func TestSharedDefinitionsTerminalFocusLeaveRebindAndUnbind(t *testing.T) {
	for _, profile := range []string{"desktop:macos", "desktop:windows", "desktop:linux"} {
		t.Run(profile, func(t *testing.T) {
			var persisted []byte
			store := shortcutprefs.New(profile, func() ([]byte, error) {
				if persisted == nil {
					return nil, nil
				}
				return append([]byte(nil), persisted...), nil
			}, func(v []byte) error {
				persisted = append([]byte(nil), v...)
				return nil
			})
			snap := store.SetDefinitions("native", SharedDefinitions(profile))
			if snap.Status != "ready" || snap.Error != nil {
				t.Fatalf("SetDefinitions failed: %+v", snap)
			}
			id := CanonicalID("terminal.focusLeave")
			row := func() *shortcutprefs.EffectiveShortcut {
				rows := store.Effective("native")
				for i := range rows {
					if rows[i].ID == id {
						return &rows[i]
					}
				}
				return nil
			}
			initial := row()
			if initial == nil || initial.Binding == nil || initial.Binding.Code != "F6" || len(initial.Binding.Modifiers) != 0 {
				t.Fatalf("terminal.focusLeave default = %+v, want unmodified F6", initial)
			}
			setRes := store.Apply("native", snap.Revision, []shortcutprefs.Edit{
				{Type: "set", ID: id, Binding: &shortcutprefs.Binding{Code: "F7"}},
			})
			if setRes.Status != "saved" {
				t.Fatalf("rebind terminal.focusLeave failed: %+v", setRes)
			}
			rebound := row()
			if rebound == nil || rebound.Binding == nil || rebound.Binding.Code != "F7" || len(rebound.Binding.Modifiers) != 0 {
				t.Fatalf("terminal.focusLeave rebound binding = %+v, want F7", rebound)
			}
			unbindRes := store.Apply("native", setRes.Snapshot.Revision, []shortcutprefs.Edit{
				{Type: "set", ID: id, Binding: nil},
			})
			if unbindRes.Status != "saved" {
				t.Fatalf("unbind terminal.focusLeave failed: %+v", unbindRes)
			}
			unbound := row()
			if unbound == nil || unbound.Binding != nil {
				t.Fatalf("terminal.focusLeave after unbind = %+v, want present and unbound", unbound)
			}
		})
	}
}

func TestSharedDefinitionsTerminalPromptNavigationRebindAndUnbind(t *testing.T) {
	for _, profile := range []string{"desktop:macos", "desktop:windows", "desktop:linux"} {
		t.Run(profile, func(t *testing.T) {
			var persisted []byte
			store := shortcutprefs.New(profile, func() ([]byte, error) {
				if persisted == nil {
					return nil, nil
				}
				return append([]byte(nil), persisted...), nil
			}, func(v []byte) error {
				persisted = append([]byte(nil), v...)
				return nil
			})
			snap := store.SetDefinitions("native", SharedDefinitions(profile))
			if snap.Status != "ready" || snap.Error != nil {
				t.Fatalf("SetDefinitions failed: %+v", snap)
			}
			revision := snap.Revision
			for _, tc := range []struct{ id, code string }{
				{"terminal.promptPrevious", "F7"},
				{"terminal.promptNext", "F8"},
			} {
				id := CanonicalID(tc.id)
				row := func() *shortcutprefs.EffectiveShortcut {
					rows := store.Effective("native")
					for i := range rows {
						if rows[i].ID == id {
							return &rows[i]
						}
					}
					return nil
				}
				if initial := row(); initial == nil || initial.Binding == nil || len(initial.Binding.Modifiers) == 0 {
					t.Fatalf("%s default = %+v, want a modified binding", tc.id, initial)
				}
				setRes := store.Apply("native", revision, []shortcutprefs.Edit{{Type: "set", ID: id, Binding: &shortcutprefs.Binding{Code: tc.code}}})
				if setRes.Status != "saved" {
					t.Fatalf("rebind %s failed: %+v", tc.id, setRes)
				}
				revision = setRes.Snapshot.Revision
				if rebound := row(); rebound == nil || rebound.Binding == nil || rebound.Binding.Code != tc.code {
					t.Fatalf("%s rebound binding = %+v, want %s", tc.id, rebound, tc.code)
				}
				unbindRes := store.Apply("native", revision, []shortcutprefs.Edit{{Type: "set", ID: id, Binding: nil}})
				if unbindRes.Status != "saved" {
					t.Fatalf("unbind %s failed: %+v", tc.id, unbindRes)
				}
				revision = unbindRes.Snapshot.Revision
				if unbound := row(); unbound == nil || unbound.Binding != nil {
					t.Fatalf("%s after unbind = %+v, want present and unbound", tc.id, unbound)
				}
			}
		})
	}
}
