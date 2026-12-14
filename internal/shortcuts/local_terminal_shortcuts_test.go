package shortcuts

import (
	"testing"

	"whaleisle/internal/shortcutprefs"
)

func TestLocalTerminalShortcutsRegistryScopeAndZeroConflicts(t *testing.T) {
	want := []struct {
		id  string
		def string
		zh  string
		en  string
	}{
		{"terminal.pane.prev", "Mod+Alt+ArrowLeft", "上一个终端分屏", "Previous terminal pane"},
		{"terminal.pane.next", "Mod+Alt+ArrowRight", "下一个终端分屏", "Next terminal pane"},
		{"terminal.group.prev", "Mod+Shift+[", "上一个终端标签组", "Previous terminal group"},
		{"terminal.group.next", "Mod+Shift+]", "下一个终端标签组", "Next terminal group"},
		{"terminal.local.new", "Mod+Shift+T", "新建本地终端", "New local terminal"},
		{"terminal.local.splitRight", "Mod+Alt+S", "本地终端左右分屏", "Split local terminal right"},
		{"terminal.local.splitDown", "Mod+Alt+V", "本地终端上下分屏", "Split local terminal down"},
		{"terminal.local.clear", "Mod+Alt+K", "清空当前终端输出", "Clear active terminal"},
		{"terminal.local.maximize", "Mod+Alt+M", "最大化或还原终端面板", "Maximize or restore terminal"},
		{"terminal.local.close", "Mod+Shift+W", "关闭当前本地终端", "Close active local terminal"},
	}

	if issues := Validate(nil); len(issues) != 0 {
		t.Fatalf("Validate(nil) reported conflicts: %v", issues)
	}

	resolved := Resolve(nil)
	byID := map[string]Command{}
	for _, c := range Commands() {
		byID[c.ID] = c
	}

	for _, tc := range want {
		cmd, ok := byID[tc.id]
		if !ok {
			t.Fatalf("missing command %s from Commands()", tc.id)
		}
		if cmd.Default != tc.def || cmd.ZH != tc.zh || cmd.EN != tc.en {
			t.Fatalf("command %s = %+v, want Default=%q ZH=%q EN=%q", tc.id, cmd, tc.def, tc.zh, tc.en)
		}
		if scope := NativeCommandScope(tc.id); scope != "terminal" {
			t.Fatalf("NativeCommandScope(%q) = %q, want terminal", tc.id, scope)
		}
		chord, ok := resolved[tc.id]
		if !ok {
			t.Fatalf("Resolve(nil) missing %s", tc.id)
		}
		binding := chord.PhysicalBinding()
		if binding == nil || binding.Code == "" || len(binding.Modifiers) == 0 {
			t.Fatalf("command %s produced invalid physical binding: %+v", tc.id, binding)
		}
	}

	for _, profile := range []string{"desktop:windows", "desktop:macos", "desktop:linux"} {
		store := shortcutprefs.New(profile, func() ([]byte, error) { return nil, nil }, nil)
		snap := store.SetDefinitions("native", SharedDefinitions(profile))
		if snap.Status != "ready" || snap.Error != nil {
			t.Fatalf("%s: SetDefinitions failed: %+v", profile, snap)
		}
		for _, row := range store.Effective("native") {
			if row.Issue != nil || len(row.Conflicts) > 0 {
				t.Fatalf("%s: default row %s has issue=%v conflicts=%v", profile, row.ID, row.Issue, row.Conflicts)
			}
		}
	}

	editor := NewEditor(nil, nil, func(map[string]string) error { return nil })
	zhHits := map[string]bool{}
	for _, c := range editor.Search("终端") {
		zhHits[c.ID] = true
	}
	enHits := map[string]bool{}
	for _, c := range editor.Search("terminal") {
		enHits[c.ID] = true
	}
	for _, tc := range want {
		if !zhHits[tc.id] {
			t.Errorf("Search(\"终端\") missing %s", tc.id)
		}
		if !enHits[tc.id] {
			t.Errorf("Search(\"terminal\") missing %s", tc.id)
		}
	}
}
