package shortcuts

import (
	"slices"
	"strings"
	"testing"

	"whaleisle/internal/shortcutprefs"
)

func TestCommandPaletteRegisteredAndConflictFree(t *testing.T) {
	var found *Command
	for _, cmd := range Commands() {
		if cmd.ID == "commandPalette.open" {
			c := cmd
			found = &c
			break
		}
	}
	if found == nil {
		t.Fatal("commandPalette.open is missing from Commands()")
	}
	if found.ZH != "打开命令面板" || found.EN != "Open command palette" || found.Default != "Mod+Shift+P" {
		t.Fatalf("unexpected commandPalette.open entry: %+v", *found)
	}
	if got := CanonicalID("commandPalette.open"); got != "commandPalette.open" {
		t.Fatalf("CanonicalID(commandPalette.open) = %q, want commandPalette.open", got)
	}
	if got := NativeCommandScope("commandPalette.open"); got != "command-palette" {
		t.Fatalf("NativeCommandScope(commandPalette.open) = %q, want command-palette", got)
	}
	if issues := Validate(nil); len(issues) != 0 {
		t.Fatalf("default catalog has validation issues: %+v", issues)
	}
	for _, profile := range []string{"desktop:windows", "desktop:macos", "desktop:linux"} {
		store := shortcutprefs.New(profile, func() ([]byte, error) { return nil, nil }, nil)
		snap := store.SetDefinitions("native", SharedDefinitions(profile))
		if snap.Status != "ready" || snap.Error != nil {
			t.Fatalf("%s: SetDefinitions failed: %+v", profile, snap)
		}
		var paletteRow *shortcutprefs.EffectiveShortcut
		for _, row := range store.Effective("native") {
			if row.Issue != nil || len(row.Conflicts) > 0 {
				t.Fatalf("%s: row %s has issue=%v conflicts=%v", profile, row.ID, row.Issue, row.Conflicts)
			}
			if row.ID == "commandPalette.open" {
				r := row
				paletteRow = &r
			}
		}
		if paletteRow == nil || paletteRow.Binding == nil || paletteRow.Binding.Code != "KeyP" {
			t.Fatalf("%s: commandPalette.open binding missing or unexpected: %+v", profile, paletteRow)
		}
	}
}

func TestAllCommandsHaveGroupAndBilingualKeywords(t *testing.T) {
	cmds := Commands()
	if len(cmds) < 42 {
		t.Fatalf("expected at least 42 commands (41 existing + commandPalette.open), got %d", len(cmds))
	}
	for _, cmd := range cmds {
		meta := CommandMetadata(cmd.ID)
		if !slices.Contains(CommandGroupOrder, meta.Group) {
			t.Errorf("command %q has unknown group %q", cmd.ID, meta.Group)
		}
		if strings.TrimSpace(meta.Keywords) == "" {
			t.Errorf("command %q is missing bilingual search keywords", cmd.ID)
		}
	}
}
