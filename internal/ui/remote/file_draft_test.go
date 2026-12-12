package remote

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"whaleisle/internal/dsh"
	remotestore "whaleisle/internal/store/remote"
)

func TestRemoteTextBufferCapturesCommittedNativeInputWithoutFrame(t *testing.T) {
	source := newFileTextBuffer("abcd").(*fileTextBuffer)
	frames := 0
	tt := ui.NewTester(func(c *ui.Context) { frames++; ui.TextAreaBuffer(c, source.buffer).Fill().AutoFocus() }, 320, 180)
	client := tt.NativeTextInputClient()
	if client == nil {
		t.Fatal("native input client missing")
	}
	before := frames
	end := ui.TextInputRange{Start: 4, End: 4}
	client.ReplaceText(&end, "!")
	if got := source.CommittedText(); got != "abcd!" || frames != before {
		t.Fatal("capture waited for another widget frame", got, frames, before)
	}
	selection := ui.TextInputRange{Start: 1, End: 3}
	client.SetMarkedText(&selection, "candidate", ui.TextInputRange{Start: 9, End: 9})
	if got := source.CommittedText(); got != "abcd!" {
		t.Fatal("marked IME replacement entered save capture", got)
	}
	tt.Frame()
	if got := source.CommittedText(); got != "abcd!" {
		t.Fatal("widget frame lost preedit origin", got)
	}
	client.ReplaceText(nil, "committed")
	if got := source.CommittedText(); got != "acommittedd!" {
		t.Fatal("real native commit not captured", got)
	}
}

func TestRemoteTextBufferExplicitReplacementRetiresOldPreedit(t *testing.T) {
	source := newFileTextBuffer("abcd").(*fileTextBuffer)
	tt := ui.NewTester(func(c *ui.Context) { ui.TextAreaBuffer(c, source.buffer).Fill().AutoFocus() }, 320, 180)
	client := tt.NativeTextInputClient()
	if client == nil {
		t.Fatal("native input client missing")
	}
	selection := ui.TextInputRange{Start: 1, End: 3}
	client.SetMarkedText(&selection, "candidate", ui.TextInputRange{Start: 9, End: 9})
	source.ReplaceText("discarded to server content")
	client.UnmarkText()
	if got := source.CommittedText(); got != "discarded to server content" {
		t.Fatal("old IME callback undid explicit discard", got)
	}
}

func TestRemoteFileSaveShortcutUsesPrimaryModifierOnly(t *testing.T) {
	var writes atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/dsh-remote/status":
			_ = json.NewEncoder(w).Encode(map[string]any{"sessionBound": true, "sessionMode": "remote"})
		case "/api/dsh-remote/ls":
			_ = json.NewEncoder(w).Encode(map[string]any{"bound": true, "path": "/work", "items": []any{map[string]any{"path": "/work/a.txt", "name": "a.txt", "type": "file"}}})
		case "/api/dsh-remote/read":
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "content": "original", "mtime": 10, "size": 8})
		case "/api/dsh-remote/write":
			writes.Add(1)
			_, _ = w.Write([]byte(`{"ok":true,"mtime":11}`))
		default:
			t.Errorf("unexpected route %s", r.URL.Path)
		}
	}))
	defer srv.Close()

	files := remotestore.NewFiles()
	files.Bind(&dsh.Client{Endpoint: dsh.Endpoint{Origin: srv.URL}}, "session-fixture", nil)
	wait := func() {
		t.Helper()
		deadline := time.Now().Add(time.Second)
		for files.Snapshot().Value.Busy && time.Now().Before(deadline) {
			time.Sleep(time.Millisecond)
		}
		if files.Snapshot().Value.Busy {
			t.Fatal("remote request did not settle")
		}
	}
	files.Browse("")
	wait()
	files.Open("/work/a.txt")
	wait()
	files.SetEditing(true)
	files.SetDraft("edited")

	editor := &FileEditor{Editing: true}
	m := Model{
		Files:                  files,
		FileEditor:             editor,
		HarnessReady:           true,
		RemoteWorkspaceEnabled: true,
	}
	tt := ui.NewTester(func(c *ui.Context) {
		ui.Column(c).Fill().Children(func() {
			fileResourceView(c, m, files.Published().Value)
		})
	}, 640, 480)
	// Focus the editor text area (at the bottom half of the panel).
	tt.ClickAt(320, 320)
	tt.Frame()

	otherMod := ui.Super
	if ui.Cmd == ui.Super {
		otherMod = ui.Ctrl
	}
	tt.Key(otherMod, ui.KeyS)
	wait()
	if writes.Load() != 0 {
		t.Fatalf("opposite OS modifier triggered remote save: writes=%d", writes.Load())
	}

	tt.Key(ui.Cmd, ui.KeyS)
	wait()
	if writes.Load() != 1 {
		t.Fatalf("ui.Cmd+S did not trigger remote save: writes=%d", writes.Load())
	}
}
