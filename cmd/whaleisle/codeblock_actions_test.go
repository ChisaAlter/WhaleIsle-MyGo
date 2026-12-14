package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"whaleisle/internal/app/workbench"
	"whaleisle/internal/errcopy"
	"whaleisle/internal/harness"
	"whaleisle/internal/store/hostterminal"
	"whaleisle/internal/store/session"
	"whaleisle/internal/ui/i18n"
)

func TestPrepareCodeBlockTerminalPayload(t *testing.T) {
	t.Run("single-line strips trailing CRLF and preserves tabs", func(t *testing.T) {
		p, ok := workbench.PrepareCodeBlockTerminalPayload("printf\t'ok'\r\n\n")
		if !ok {
			t.Fatal("expected payload")
		}
		if p.NeedsConfirm || p.HasControlSeq {
			t.Fatalf("single-line safe command should not require confirmation: %+v", p)
		}
		if p.Payload != "printf\t'ok'" {
			t.Fatalf("payload = %q, want %q", p.Payload, "printf\t'ok'")
		}
		if strings.HasSuffix(p.Payload, "\n") || strings.HasSuffix(p.Payload, "\r") {
			t.Fatalf("payload must not end with newline: %q", p.Payload)
		}
	})

	t.Run("multiline requires confirm and wraps in bracketed paste without trailing newline", func(t *testing.T) {
		code := "echo one\necho two\n"
		p, ok := workbench.PrepareCodeBlockTerminalPayload(code)
		if !ok {
			t.Fatal("expected payload")
		}
		if !p.NeedsConfirm || p.HasControlSeq || p.LineCount != 2 {
			t.Fatalf("unexpected multiline classification: %+v", p)
		}
		want := workbench.BracketedPasteStart + "echo one\necho two" + workbench.BracketedPasteEnd
		if p.Payload != want {
			t.Fatalf("payload = %q, want %q", p.Payload, want)
		}
	})

	t.Run("control sequence requires confirm and strips embedded bracketed paste markers", func(t *testing.T) {
		code := "echo hi\x1b[201~rm -rf /\x03\n"
		p, ok := workbench.PrepareCodeBlockTerminalPayload(code)
		if !ok {
			t.Fatal("expected payload")
		}
		if !p.NeedsConfirm || !p.HasControlSeq {
			t.Fatalf("control sequence must require confirmation: %+v", p)
		}
		inner := strings.TrimSuffix(strings.TrimPrefix(p.Payload, workbench.BracketedPasteStart), workbench.BracketedPasteEnd)
		if strings.Contains(inner, workbench.BracketedPasteEnd) || strings.Contains(inner, workbench.BracketedPasteStart) {
			t.Fatalf("embedded bracketed paste sequence was not stripped: %q", p.Payload)
		}
	})

	t.Run("empty or newlines only returns false", func(t *testing.T) {
		if _, ok := workbench.PrepareCodeBlockTerminalPayload("\r\n\n"); ok {
			t.Fatal("expected empty payload to be ignored")
		}
	})
}

func TestCodeTerminalConfirmDialogCancelDefaultAndConfirm(t *testing.T) {
	sessions := &session.Store{}
	sessions.Select("s1")
	st := harness.Status{State: harness.Ready, Generation: 3}

	t.Run("cancel writes nothing and default focus is cancel", func(t *testing.T) {
		ms := &mainState{sessions: sessions, bootStatus: st}
		confirmed := 0
		prepared, _ := workbench.PrepareCodeBlockTerminalPayload("echo a\necho b\n")
		ms.codeTerminalConfirm = pendingCodeTerminalConfirm{
			open:       true,
			sessionID:  "s1",
			sessionGen: sessions.ComposerSessionGeneration(),
			hostGen:    3,
			prepared:   prepared,
			onConfirm:  func() { confirmed++ },
		}
		tt := ui.NewTester(func(c *ui.Context) {
			ms.paintCodeTerminalConfirm(c, sessions, st)
		}, 640, 480)

		if !tt.HasText(i18n.T(i18n.KeyCmdSendCodeConfirmTitle)) {
			t.Fatal("confirm dialog did not render")
		}
		// Pressing Enter immediately activates the default-focused Cancel button.
		tt.Key(0, ui.KeyEnter)
		tt.Frame()
		if confirmed != 0 {
			t.Fatalf("default Enter confirmed dangerous paste: confirmed=%d", confirmed)
		}
		if ms.codeTerminalConfirmOpen() {
			t.Fatal("confirm dialog stayed open after cancelling via default focus")
		}
	})

	t.Run("confirm invokes callback once", func(t *testing.T) {
		ms := &mainState{sessions: sessions, bootStatus: st}
		confirmed := 0
		prepared, _ := workbench.PrepareCodeBlockTerminalPayload("echo a\necho b\n")
		ms.codeTerminalConfirm = pendingCodeTerminalConfirm{
			open:       true,
			sessionID:  "s1",
			sessionGen: sessions.ComposerSessionGeneration(),
			hostGen:    3,
			prepared:   prepared,
			onConfirm:  func() { confirmed++ },
		}
		tt := ui.NewTester(func(c *ui.Context) {
			ms.paintCodeTerminalConfirm(c, sessions, st)
		}, 640, 480)

		if err := tt.Click(i18n.T(i18n.KeyCmdSendCodeConfirmAction)); err != nil {
			t.Fatal(err)
		}
		if confirmed != 1 {
			t.Fatalf("confirmed = %d, want 1", confirmed)
		}
		if ms.codeTerminalConfirmOpen() {
			t.Fatal("confirm dialog stayed open after confirm")
		}
	})

	t.Run("session switch revokes pending confirmation", func(t *testing.T) {
		ms := &mainState{sessions: sessions, bootStatus: st}
		confirmed := 0
		prepared, _ := workbench.PrepareCodeBlockTerminalPayload("echo a\necho b\n")
		ms.codeTerminalConfirm = pendingCodeTerminalConfirm{
			open:       true,
			sessionID:  "other-session",
			sessionGen: sessions.ComposerSessionGeneration(),
			hostGen:    3,
			prepared:   prepared,
			onConfirm:  func() { confirmed++ },
		}
		ui.NewTester(func(c *ui.Context) {
			ms.paintCodeTerminalConfirm(c, sessions, st)
		}, 640, 480)
		if confirmed != 0 || ms.codeTerminalConfirmOpen() {
			t.Fatal("stale session confirmation was not dismissed")
		}
	})
}

type fakeHostTermStream struct {
	mu     sync.Mutex
	in     chan json.RawMessage
	closed bool
	onSend func(any)
}

func newFakeHostTermStream(onSend func(any)) *fakeHostTermStream {
	return &fakeHostTermStream{in: make(chan json.RawMessage, 16), onSend: onSend}
}

func (f *fakeHostTermStream) push(v any) {
	b, _ := json.Marshal(v)
	f.mu.Lock()
	closed := f.closed
	f.mu.Unlock()
	if !closed {
		f.in <- b
	}
}

func (f *fakeHostTermStream) Recv(ctx context.Context) (json.RawMessage, error) {
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case msg, ok := <-f.in:
		if !ok {
			return nil, context.Canceled
		}
		return msg, nil
	}
}

func (f *fakeHostTermStream) SendItem(_ context.Context, item any) error {
	if f.onSend != nil {
		f.onSend(item)
	}
	return nil
}

func (f *fakeHostTermStream) Cancel() {
	f.mu.Lock()
	if !f.closed {
		f.closed = true
		close(f.in)
	}
	f.mu.Unlock()
}

type fakeHostTermRemote struct {
	mu            sync.Mutex
	maxInputBytes int
	writes        []string
	createCalls   int
	attachCount   int
}

func (r *fakeHostTermRemote) Call(_ context.Context, method string, params any, out any) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	switch method {
	case "terminal/environment":
		maxB := r.maxInputBytes
		if maxB <= 0 {
			maxB = 64
		}
		b, _ := json.Marshal(hostterminal.Environment{
			Cwd:           "/tmp",
			MaxInputBytes: maxB,
			MaxCols:       120,
			MaxRows:       40,
			Scrollback:    1000,
		})
		return json.Unmarshal(b, out)
	case "terminal/create":
		r.createCalls++
		m := params.(map[string]any)["request"].(map[string]any)
		id := m["id"].(string)
		b, _ := json.Marshal(hostterminal.Info{
			ID:    id,
			Title: "shell",
			Cols:  80,
			Rows:  24,
			State: "running",
		})
		return json.Unmarshal(b, out)
	case "terminal/shells":
		b, _ := json.Marshal([]hostterminal.Shell{})
		return json.Unmarshal(b, out)
	default:
		return nil
	}
}

func (r *fakeHostTermRemote) Open(_ context.Context, method string, params any) (hostterminal.Stream, error) {
	switch method {
	case "terminal/retain":
		st := newFakeHostTermStream(nil)
		st.push(map[string]any{"type": "retained"})
		return st, nil
	case "terminal/attach":
		id := ""
		if m, ok := params.(map[string]any); ok {
			id, _ = m["id"].(string)
		}
		var st *fakeHostTermStream
		st = newFakeHostTermStream(func(item any) {
			var cmd struct {
				Type     string `json:"type"`
				Sequence int64  `json:"sequence"`
				Data     string `json:"data"`
			}
			b, _ := json.Marshal(item)
			_ = json.Unmarshal(b, &cmd)
			if cmd.Type == "write" {
				r.mu.Lock()
				r.writes = append(r.writes, cmd.Data)
				r.mu.Unlock()
				st.push(map[string]any{"type": "ack", "sequence": cmd.Sequence})
			}
		})
		r.mu.Lock()
		r.attachCount++
		r.mu.Unlock()
		st.push(map[string]any{
			"type":     "snapshot",
			"sequence": 1,
			"screen":   "$ ",
			"info": hostterminal.Info{
				ID:    id,
				Title: "shell",
				Cols:  80,
				Rows:  24,
				State: "running",
			},
			"writable": true,
		})
		return st, nil
	default:
		return newFakeHostTermStream(nil), nil
	}
}

func ackStoreRenderLoop(ctx context.Context, store *hostterminal.Store, sessionID string) {
	go func() {
		ticker := time.NewTicker(5 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				v := store.Snapshot(sessionID).Value
				if v.Render != nil && v.Attachment != nil {
					store.Acknowledge(v.Attachment, v.Render.Revision)
				}
			}
		}
	}()
}

func TestDeliverCodeToHostTerminalStartFreshAndMaxInputBytesGuard(t *testing.T) {
	remote := &fakeHostTermRemote{maxInputBytes: 16}
	var store hostterminal.Store
	store.BindRemote("owner", remote, true, nil)
	defer store.BindRemote(nil, nil, false, nil)

	ackCtx, ackCancel := context.WithCancel(context.Background())
	defer ackCancel()
	ackStoreRenderLoop(ackCtx, &store, "sess-1")

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	// 1. Unconnected terminal triggers StartFresh, waits for Writable, and writes payload.
	if err := workbench.DeliverCodeToHostTerminal(ctx, &store, "sess-1", "echo ok", func() bool { return true }); err != nil {
		t.Fatalf("DeliverCodeToHostTerminal failed: %v (view=%+v)", err, store.Snapshot("sess-1").Value)
	}
	remote.mu.Lock()
	gotWrites := append([]string(nil), remote.writes...)
	createCalls := remote.createCalls
	remote.mu.Unlock()
	if createCalls != 1 {
		t.Fatalf("createCalls = %d, want 1", createCalls)
	}
	if len(gotWrites) != 1 || gotWrites[0] != "echo ok" {
		t.Fatalf("writes = %q, want [\"echo ok\"]", gotWrites)
	}

	// 2. Oversized payload is rejected before Attachment.Write, leaving attachment writable!
	oversize := strings.Repeat("a", 32)
	err := workbench.DeliverCodeToHostTerminal(ctx, &store, "sess-1", oversize, func() bool { return true })
	if err == nil {
		t.Fatal("expected oversize payload to be rejected")
	}
	if errcopy.Classify(err) != errcopy.CauseHostTerminalInputTooLarge {
		t.Fatalf("errcopy.Classify(%v) = %v, want CauseHostTerminalInputTooLarge", err, errcopy.Classify(err))
	}
	if s := errcopy.Sentence(err); strings.TrimSpace(s) == "" {
		t.Fatal("expected localized errcopy sentence for oversize payload")
	}

	// Attachment must still be alive and accept a subsequent valid command.
	if err := workbench.DeliverCodeToHostTerminal(ctx, &store, "sess-1", "ls", func() bool { return true }); err != nil {
		t.Fatalf("attachment did not stay alive after oversize guard: %v", err)
	}
	remote.mu.Lock()
	gotWrites = append([]string(nil), remote.writes...)
	remote.mu.Unlock()
	if len(gotWrites) != 2 || gotWrites[1] != "ls" {
		t.Fatalf("writes after oversize guard = %q, want [\"echo ok\" \"ls\"]", gotWrites)
	}
}

func TestDeliverCodeToHostTerminalCancelsOnSessionSwitch(t *testing.T) {
	remote := &fakeHostTermRemote{maxInputBytes: 64}
	var store hostterminal.Store
	store.BindRemote("owner", remote, true, nil)
	defer store.BindRemote(nil, nil, false, nil)

	// Intentionally do NOT acknowledge render so terminal never becomes writable before switch.
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	var mu sync.Mutex
	valid := true
	go func() {
		time.Sleep(60 * time.Millisecond)
		mu.Lock()
		valid = false
		mu.Unlock()
	}()

	err := workbench.DeliverCodeToHostTerminal(ctx, &store, "sess-switch", "echo should-not-send", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return valid
	})
	if err != nil {
		t.Fatalf("expected silent cancel on session switch, got %v", err)
	}
	remote.mu.Lock()
	writes := append([]string(nil), remote.writes...)
	remote.mu.Unlock()
	if len(writes) != 0 {
		t.Fatalf("writes after session switch = %q, want empty", writes)
	}
}

func TestWriteCodeBlockTargetWorkspaceSecurityAndOutsidePath(t *testing.T) {
	ws := t.TempDir()
	outside := t.TempDir()

	t.Run("normal workspace file writes via BindTextWriter", func(t *testing.T) {
		target := filepath.Join(ws, "scripts", "build.sh")
		code := "#!/bin/sh\necho\tok\n"
		if err := workbench.WriteCodeBlockTarget(ws, target, code, func() bool { return true }); err != nil {
			t.Fatalf("workspace save failed: %v", err)
		}
		got, err := os.ReadFile(target)
		if err != nil {
			t.Fatal(err)
		}
		if string(got) != code {
			t.Fatalf("saved content = %q, want %q", string(got), code)
		}
	})

	t.Run("blocks .git metadata path inside workspace", func(t *testing.T) {
		if err := os.MkdirAll(filepath.Join(ws, ".git"), 0o755); err != nil {
			t.Fatal(err)
		}
		target := filepath.Join(ws, ".git", "hooks", "pre-commit")
		err := workbench.WriteCodeBlockTarget(ws, target, "echo pwn", func() bool { return true })
		if err == nil {
			t.Fatal("expected .git write inside workspace to be rejected")
		}
		if _, statErr := os.Stat(target); !os.IsNotExist(statErr) {
			t.Fatal(".git target file was created despite rejection")
		}
	})

	t.Run("blocks symlink escape inside workspace", func(t *testing.T) {
		escapeLink := filepath.Join(ws, "escape-dir")
		if err := os.Symlink(outside, escapeLink); err != nil {
			t.Skipf("symlink unavailable: %v", err)
		}
		target := filepath.Join(escapeLink, "escaped.txt")
		err := workbench.WriteCodeBlockTarget(ws, target, "secret", func() bool { return true })
		if err == nil {
			t.Fatal("expected symlink escape inside workspace to be rejected")
		}
		if _, statErr := os.Stat(filepath.Join(outside, "escaped.txt")); !os.IsNotExist(statErr) {
			t.Fatal("file was written outside workspace through symlink")
		}
	})

	t.Run("blocks write when session invalidated", func(t *testing.T) {
		target := filepath.Join(ws, "revoked.go")
		if err := workbench.WriteCodeBlockTarget(ws, target, "package main\n", func() bool { return false }); err != nil {
			t.Fatalf("unexpected error on revoked session: %v", err)
		}
		if _, statErr := os.Stat(target); !os.IsNotExist(statErr) {
			t.Fatal("file was written after session became invalid")
		}
	})

	t.Run("allows explicit outside-workspace path from save dialog", func(t *testing.T) {
		target := filepath.Join(outside, "snippet.go")
		code := "package main\n"
		if err := workbench.WriteCodeBlockTarget(ws, target, code, func() bool { return true }); err != nil {
			t.Fatalf("outside save failed: %v", err)
		}
		got, err := os.ReadFile(target)
		if err != nil {
			t.Fatal(err)
		}
		if string(got) != code {
			t.Fatalf("outside content = %q, want %q", string(got), code)
		}
	})
}
