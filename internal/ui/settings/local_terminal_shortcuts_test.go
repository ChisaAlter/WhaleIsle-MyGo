package settings

import (
	"testing"

	"whaleisle/internal/shortcuts"
)

func TestSettingsShortcutOrderIncludesLocalTerminalCommandsAfterFind(t *testing.T) {
	e := shortcuts.NewEditor(nil, nil, func(map[string]string) error { return nil })
	cache := &shortcutDialogCache{}
	cache.refresh(e)

	wantSeq := []string{
		"terminal.find",
		"terminal.pane.prev",
		"terminal.pane.next",
		"terminal.group.prev",
		"terminal.group.next",
		"terminal.local.new",
		"terminal.local.splitRight",
		"terminal.local.splitDown",
		"terminal.local.clear",
		"terminal.local.maximize",
		"terminal.local.close",
	}

	findIdx := -1
	for i, row := range cache.rows {
		if row.ID == "terminal.find" {
			findIdx = i
			break
		}
	}
	if findIdx < 0 {
		t.Fatal("terminal.find not found in shortcut dialog rows")
	}
	if findIdx+len(wantSeq) > len(cache.rows) {
		t.Fatalf("not enough rows after terminal.find: findIdx=%d total=%d", findIdx, len(cache.rows))
	}
	for offset, wantID := range wantSeq {
		if got := cache.rows[findIdx+offset].ID; got != wantID {
			t.Fatalf("row[%d] = %q, want %q", findIdx+offset, got, wantID)
		}
	}

	// Verify searching "终端" returns all 10 new local terminal commands.
	e.Query = "终端"
	cache.refresh(e)
	seen := map[string]bool{}
	for _, row := range cache.rows {
		seen[row.ID] = true
	}
	for _, id := range wantSeq[1:] {
		if !seen[id] {
			t.Errorf("settings shortcut search for \"终端\" missing %s", id)
		}
	}
}
