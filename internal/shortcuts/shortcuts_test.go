package shortcuts

import (
	"errors"
	"reflect"
	"runtime"
	"testing"

	"whaleisle/internal/shortcutprefs"
)

func TestDSK10RegistryValidationAndSearch(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("binding validation uses the desktop keymap; the fallback grammar rejects the Mod+B/Mod+W defaults")
	}
	if len(Commands()) < 7 {
		t.Fatal("expected the native registry plus the tools alternate")
	}
	foundAlternate := false
	for _, command := range Commands() {
		if command.ID == "tools.toggle.alternate" {
			foundAlternate = true
			break
		}
	}
	if !foundAlternate {
		t.Fatal("missing tools alternate binding")
	}
	for _, raw := range []string{"B", "Alt+F4", "Win+B", "Mod+Space", "Mod+S", "Mod+Q", "Mod+Shift+V", "Mod+Mod+B", "Mod++B", "Mod+Banana"} {
		if _, err := parseForPlatform(raw, "linux"); err == nil {
			t.Errorf("unsafe/invalid binding accepted: %s", raw)
		}
	}
	chord, err := parseForPlatform(" control + shift + j ", "linux")
	if err != nil || chord.String() != "Mod+Shift+J" {
		t.Fatalf("parse: %+v %v", chord, err)
	}
	if len(Validate(map[string]string{"settings.open": "Mod+B"})) != 2 {
		t.Fatal("both conflicting rows must be marked")
	}
	e := NewEditor(nil, nil, func(map[string]string) error { return nil })
	terminalLabel := ""
	for _, command := range Commands() {
		if command.ID == "terminal.toggle" {
			terminalLabel = command.ZH
			break
		}
	}
	if terminalLabel == "" || len(e.Search(terminalLabel)) != 1 || len(e.Search("Mod+Alt+B")) != 1 {
		t.Fatal("search did not include label or binding")
	}
}

func TestDSK10EditorDraftCommitFailureAndReset(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("binding validation uses the desktop keymap; the fallback grammar rejects the Mod+B/Mod+W defaults")
	}
	fail := true
	writes := 0
	e := NewEditor(nil, nil, func(v map[string]string) error {
		writes++
		if fail {
			return errors.New("disk full")
		}
		if v["settings.open"] == "" {
			t.Fatal("save dropped a binding")
		}
		return nil
	})
	*e.Draft("settings.open") = "Mod+Shift+T"
	if e.Save() || e.Active()["settings.open"] != "Mod+," || *e.Draft("settings.open") != "Mod+Shift+T" {
		t.Fatal("failed save must retain draft and previous active binding")
	}
	fail = false
	if !e.Save() || e.Active()["settings.open"] != "Mod+Shift+T" {
		t.Fatal("rebind not published after persistence")
	}
	*e.Draft("tools.toggle") = ""
	if !e.Save() || e.Active()["tools.toggle"] != "" {
		t.Fatal("explicit unbind not committed")
	}
	*e.Draft("settings.open") = "Mod+B"
	if e.Save() || writes != 3 {
		t.Fatal("conflict must not write")
	}
	e.RequestReset()
	e.CancelReset()
	if e.ConfirmReset() || writes != 3 {
		t.Fatal("cancelled reset wrote")
	}
	e.RequestReset()
	if !e.ConfirmReset() || e.Active()["settings.open"] != "Mod+," || e.Active()["tools.toggle"] != "Mod+\\" {
		t.Fatal("confirmed reset not committed")
	}
}

func TestDSK10InvalidSavedBindingsFailClosed(t *testing.T) {
	e := NewEditor(map[string]string{"settings.open": "Mod+B", "terminal.toggle": "Mod+UnknownKey"}, nil, nil)
	live := Resolve(e.Active())
	if _, ok := live["settings.open"]; ok {
		t.Fatal("conflicting settings key remains active")
	}
	if _, ok := live["sidebar.toggle"]; ok {
		t.Fatal("conflicting sidebar remains active")
	}
	if _, ok := live["terminal.toggle"]; ok {
		t.Fatal("unsafe saved key remains active")
	}
	e = NewEditor(nil, errors.New("malformed preferences"), nil)
	if len(Resolve(e.Active())) != 0 || e.Save() {
		t.Fatal("unreadable configuration must not silently use defaults or save")
	}
}

func TestDSK10DesktopCustomizationAndSystemSafeDefaults(t *testing.T) {
	for _, raw := range []string{"Mod+`", "Mod+Shift+`", "Mod+Shift+3", "Mod+Shift+4", "Mod+Shift+5", "Mod+Shift+6", "Mod+Alt+D"} {
		if _, err := parseForPlatform(raw, "darwin"); err != nil {
			t.Errorf("explicit macOS physical customization lost: %s", raw)
		}
	}
	if _, err := parseForPlatform("Mod+`", "windows"); err != nil {
		t.Fatal("Windows terminal default changed")
	}
	for _, command := range commandsForPlatform("darwin") {
		if command.ID == "terminal.toggle" && command.Default != "" {
			t.Fatal("macOS default captures window switching")
		}
	}
}

func TestTerminalFindShortcutDefaultsAndScope(t *testing.T) {
	var darwinCmd, windowsCmd, linuxCmd Command
	for _, c := range commandsForPlatform("darwin") {
		if c.ID == "terminal.find" {
			darwinCmd = c
		}
	}
	for _, c := range commandsForPlatform("windows") {
		if c.ID == "terminal.find" {
			windowsCmd = c
		}
	}
	for _, c := range commandsForPlatform("linux") {
		if c.ID == "terminal.find" {
			linuxCmd = c
		}
	}
	if darwinCmd.ID == "" || darwinCmd.Default != "Mod+Shift+F" {
		t.Fatalf("darwin terminal.find = %+v, want Default=Mod+Shift+F", darwinCmd)
	}
	if windowsCmd.ID == "" || windowsCmd.Default != "Mod+Shift+F" {
		t.Fatalf("windows terminal.find = %+v, want Default=Mod+Shift+F", windowsCmd)
	}
	if linuxCmd.ID == "" || linuxCmd.Default != "Mod+Shift+F" {
		t.Fatalf("linux terminal.find = %+v, want Default=Mod+Shift+F", linuxCmd)
	}
	if darwinCmd.ZH != "查找终端输出" || darwinCmd.EN != "Find in terminal" {
		t.Fatalf("unexpected bilingual labels: %+v", darwinCmd)
	}
	if got := NativeCommandScope("terminal.find"); got != "terminal" {
		t.Fatalf("NativeCommandScope(terminal.find) = %q, want terminal", got)
	}
	// Fallback grammar (Linux) must accept Mod+Shift+F while keeping Mod+F reserved.
	if chord, err := parseForPlatform("Mod+Shift+F", "linux"); err != nil || chord.String() != "Mod+Shift+F" {
		t.Fatalf("linux fallback rejected Mod+Shift+F: chord=%+v err=%v", chord, err)
	}
	if _, err := parseForPlatform("Mod+F", "linux"); err == nil {
		t.Fatal("linux fallback unexpectedly accepted reserved Mod+F")
	}
	// Desktop grammar (macOS/Windows) must accept the unified Mod+Shift+F default.
	if _, err := parseForPlatform("Mod+Shift+F", "darwin"); err != nil {
		t.Fatalf("darwin rejected Mod+Shift+F: %v", err)
	}
	if _, err := parseForPlatform("Mod+Shift+F", "windows"); err != nil {
		t.Fatalf("windows rejected Mod+Shift+F: %v", err)
	}
}

func TestLinuxModWAndPlatformSharedDefaults(t *testing.T) {
	chord, err := parseForPlatform("Mod+W", "linux")
	if err != nil {
		t.Fatalf("parseForPlatform(Mod+W, linux) failed: %v", err)
	}
	if chord.String() != "Mod+W" {
		t.Fatalf("parseForPlatform(Mod+W, linux) = %q, want Mod+W", chord.String())
	}
	resolved := Resolve(nil)
	if got, ok := resolved["page.close"]; !ok || got.String() != "Mod+W" {
		t.Fatalf("Resolve(nil)[page.close] = (%q, %v), want (Mod+W, true)", got.String(), ok)
	}

	if got := sharedDefaultsForPlatform("darwin")["terminal.toggle"]; got != "" {
		t.Fatalf("darwin shared default for terminal.toggle = %q, want empty", got)
	}
	for _, platform := range []string{"windows", "linux"} {
		if got := sharedDefaultsForPlatform(platform)["terminal.toggle"]; got != "Mod+`" {
			t.Fatalf("%s shared default for terminal.toggle = %q, want Mod+`", platform, got)
		}
	}
	if runtime.GOOS == "darwin" {
		if got := SharedDefaults()["terminal.toggle"]; got != "" {
			t.Fatalf("SharedDefaults()[terminal.toggle] on darwin = %q, want empty", got)
		}
	} else {
		if got := SharedDefaults()["terminal.toggle"]; got != "Mod+`" {
			t.Fatalf("SharedDefaults()[terminal.toggle] on %s = %q, want Mod+`", runtime.GOOS, got)
		}
	}
}

func TestSharedDisplayTitleCasesSecondaryModifiersAndFormatDisplay(t *testing.T) {
	// Secondary modifier on macOS is Control; primary (meta) becomes Mod.
	macBinding := &shortcutprefs.Binding{Code: "KeyK", Modifiers: []string{"control", "shift", "alt"}}
	if got := SharedDisplay(macBinding, "macos"); got != "Control+Shift+Alt+K" {
		t.Fatalf("SharedDisplay macOS secondary control = %q, want Control+Shift+Alt+K", got)
	}
	// Secondary modifier on Windows/Linux is Meta; primary (control) becomes Mod.
	for _, platform := range []string{"windows", "linux"} {
		winBinding := &shortcutprefs.Binding{Code: "KeyK", Modifiers: []string{"meta", "shift", "alt"}}
		if got := SharedDisplay(winBinding, platform); got != "Meta+Shift+Alt+K" {
			t.Fatalf("SharedDisplay %s secondary meta = %q, want Meta+Shift+Alt+K", platform, got)
		}
	}

	if got := formatDisplayForPlatform("Mod+Shift+K", "darwin"); got != "Cmd+Shift+K" {
		t.Fatalf("formatDisplayForPlatform darwin = %q, want Cmd+Shift+K", got)
	}
	for _, platform := range []string{"windows", "linux"} {
		if got := formatDisplayForPlatform("Mod+Shift+K", platform); got != "Ctrl+Shift+K" {
			t.Fatalf("formatDisplayForPlatform %s = %q, want Ctrl+Shift+K", platform, got)
		}
	}
}

func TestTerminalNewDefaultBindingsAcrossPlatforms(t *testing.T) {
	cases := []struct {
		platform string
		wantRaw  string
		wantMods []string
	}{
		{platform: "windows", wantRaw: "Mod+Shift+`", wantMods: []string{"primary", "shift"}},
		{platform: "linux", wantRaw: "Mod+Shift+`", wantMods: []string{"primary", "shift"}},
		{platform: "darwin", wantRaw: "Control+Shift+`", wantMods: []string{"control", "shift"}},
	}

	platformOverlapKey := func(c Chord, platform string) (uint8, string, string) {
		if c.Key == "" {
			return 0, "", ""
		}
		primaryBit := modBitControl
		if platform == "darwin" {
			primaryBit = modBitMeta
		}
		var mask uint8
		if c.Modifiers == nil {
			mask = primaryBit
			if c.Shift {
				mask |= modBitShift
			}
			if c.Alt {
				mask |= modBitAlt
			}
		} else {
			for _, m := range c.Modifiers {
				switch m {
				case "Mod":
					mask |= primaryBit
				case "Control":
					mask |= modBitControl
				case "Alt":
					mask |= modBitAlt
				case "Shift":
					mask |= modBitShift
				case "Meta":
					mask |= modBitMeta
				}
			}
		}
		return mask, PhysicalCode(c.Key), PhysicalCode(c.SecondKey)
	}

	for _, tc := range cases {
		t.Run(tc.platform, func(t *testing.T) {
			cmds := commandsForPlatform(tc.platform)
			var gotRaw string
			found := false
			for _, cmd := range cmds {
				if cmd.ID == "terminal.new" {
					gotRaw = cmd.Default
					found = true
					break
				}
			}
			if !found {
				t.Fatal("terminal.new missing from commandsForPlatform")
			}
			if gotRaw != tc.wantRaw {
				t.Fatalf("commandsForPlatform(%q)[terminal.new] = %q, want %q", tc.platform, gotRaw, tc.wantRaw)
			}

			chord, err := parseForPlatform(gotRaw, tc.platform)
			if err != nil {
				t.Fatalf("parseForPlatform(%q, %q) failed: %v", gotRaw, tc.platform, err)
			}
			binding := chord.PhysicalBinding()
			if binding == nil || binding.Code != "Backquote" || !reflect.DeepEqual(binding.Modifiers, tc.wantMods) {
				t.Fatalf("PhysicalBinding(%q, %q) = %+v, want Backquote with %v", gotRaw, tc.platform, binding, tc.wantMods)
			}

			newMask, newCode, newSecond := platformOverlapKey(chord, tc.platform)
			for _, other := range append(cmds, FixedCommands()...) {
				if other.ID == "terminal.new" || other.Default == "" {
					continue
				}
				otherChord, err := parseDesktopChord(other.Default)
				if err != nil {
					t.Fatalf("parseDesktopChord(%q) for %s failed: %v", other.Default, other.ID, err)
				}
				otherMask, otherCode, otherSecond := platformOverlapKey(otherChord, tc.platform)
				if overlapKeysCollide(newMask, newCode, newSecond, otherMask, otherCode, otherSecond) {
					t.Fatalf("terminal.new (%q) collides with %s (%q) on %s", gotRaw, other.ID, other.Default, tc.platform)
				}
			}
		})
	}
}

func TestTerminalNewDefaultOverridesUnbindAndConflicts(t *testing.T) {
	wantDefault := "Mod+Shift+`"
	if runtime.GOOS == "darwin" {
		wantDefault = "Control+Shift+`"
	}
	if got := DefaultFor("terminal.new"); got != wantDefault {
		t.Fatalf("DefaultFor(terminal.new) = %q, want %q", got, wantDefault)
	}
	if got := Defaults()["terminal.new"]; got != wantDefault {
		t.Fatalf("Defaults()[terminal.new] = %q, want %q", got, wantDefault)
	}

	resolved := Resolve(nil)
	if _, ok := resolved["terminal.new"]; !ok {
		t.Fatal("Resolve(nil) omitted terminal.new default")
	}

	// User override must be preserved.
	customValues := map[string]string{"terminal.new": "Mod+Alt+U"}
	if got := effective(customValues)["terminal.new"]; got != "Mod+Alt+U" {
		t.Fatalf("effective override = %q, want %q", got, "Mod+Alt+U")
	}
	customResolved := Resolve(customValues)
	if got := customResolved["terminal.new"].String(); got != "Mod+Alt+U" {
		t.Fatalf("Resolve override = %q, want %q", got, "Mod+Alt+U")
	}

	// Explicit unbind ("") must be preserved.
	unbindValues := map[string]string{"terminal.new": ""}
	if got := effective(unbindValues)["terminal.new"]; got != "" {
		t.Fatalf("effective unbind = %q, want empty", got)
	}
	if _, ok := Resolve(unbindValues)["terminal.new"]; ok {
		t.Fatal("Resolve must omit explicitly unbound terminal.new")
	}

	// Another command bound to terminal.new's default must report conflict and fail closed.
	conflictValues := map[string]string{"settings.open": wantDefault}
	issues := Validate(conflictValues)
	if issues["terminal.new"] == "" || issues["settings.open"] == "" {
		t.Fatalf("expected conflict issues for terminal.new and settings.open, got %+v", issues)
	}
	conflictResolved := Resolve(conflictValues)
	if _, ok := conflictResolved["terminal.new"]; ok {
		t.Fatal("conflicting terminal.new remained active in Resolve")
	}
	if _, ok := conflictResolved["settings.open"]; ok {
		t.Fatal("conflicting settings.open remained active in Resolve")
	}
}
