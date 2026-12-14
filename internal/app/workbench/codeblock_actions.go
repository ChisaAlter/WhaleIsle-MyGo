package workbench

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"whaleisle/internal/desktop/workspacefs"
	"whaleisle/internal/store/hostterminal"
)

const (
	BracketedPasteStart      = "\x1b[200~"
	BracketedPasteEnd        = "\x1b[201~"
	codeTerminalReadyTimeout = 20 * time.Second
	codeTerminalPollInterval = 20 * time.Millisecond
)

type codeBlockErr struct {
	code string
	msg  string
}

func (e *codeBlockErr) Error() string       { return e.msg }
func (e *codeBlockErr) ErrCopyCode() string { return e.code }

var (
	ErrHostTerminalInputTooLarge error = &codeBlockErr{
		code: "HOST_TERMINAL_INPUT_TOO_LARGE",
		msg:  "host terminal input exceeds maxInputBytes",
	}
	ErrHostTerminalUnavailable error = &codeBlockErr{
		code: "HOST_TERMINAL_UNAVAILABLE",
		msg:  "host terminal is not ready or disconnected",
	}
)

// PreparedTerminalCode holds a sanitized code snippet ready for Host terminal
// prefill along with metadata deciding whether explicit confirmation is needed.
type PreparedTerminalCode struct {
	Payload       string
	Preview       string
	LineCount     int
	NeedsConfirm  bool
	HasControlSeq bool
}

func containsDangerousTerminalControl(s string) bool {
	for _, r := range s {
		if r == '\t' || r == '\r' || r == '\n' {
			continue
		}
		if r < 0x20 || r == 0x7f || (r >= 0x80 && r <= 0x9f) {
			return true
		}
	}
	return false
}

func formatCodePreview(s string) (preview string, lineCount int) {
	normalized := strings.ReplaceAll(strings.ReplaceAll(s, "\r\n", "\n"), "\r", "\n")
	lines := strings.Split(normalized, "\n")
	lineCount = len(lines)
	const maxLines = 6
	const maxRunes = 240
	shown := lines
	truncated := false
	if len(shown) > maxLines {
		shown = shown[:maxLines]
		truncated = true
	}
	var b strings.Builder
	runeCount := 0
	for i, line := range shown {
		if i > 0 {
			b.WriteByte('\n')
			runeCount++
		}
		for _, r := range line {
			if runeCount >= maxRunes {
				truncated = true
				break
			}
			if r == '\t' {
				b.WriteString("    ")
				runeCount += 4
				continue
			}
			if r < 0x20 || r == 0x7f || (r >= 0x80 && r <= 0x9f) {
				rep := fmt.Sprintf("\\x%02x", r)
				b.WriteString(rep)
				runeCount += len(rep)
				continue
			}
			b.WriteRune(r)
			runeCount++
		}
		if truncated {
			break
		}
	}
	if truncated {
		b.WriteString("\n…")
	}
	return b.String(), lineCount
}

// PrepareCodeBlockTerminalPayload strips trailing CR/LF so code is never
// auto-executed, preserves tabs, and marks multi-line or control-sequence
// snippets for explicit confirmation with bracketed paste wrapping.
func PrepareCodeBlockTerminalPayload(code string) (PreparedTerminalCode, bool) {
	trimmed := strings.TrimRight(code, "\r\n")
	if trimmed == "" {
		return PreparedTerminalCode{}, false
	}
	multiline := strings.ContainsAny(trimmed, "\r\n")
	hasControl := containsDangerousTerminalControl(trimmed)
	needsConfirm := multiline || hasControl
	payload := trimmed
	if needsConfirm {
		safe := strings.ReplaceAll(trimmed, BracketedPasteEnd, "")
		safe = strings.ReplaceAll(safe, BracketedPasteStart, "")
		payload = BracketedPasteStart + safe + BracketedPasteEnd
	}
	preview, lineCount := formatCodePreview(trimmed)
	return PreparedTerminalCode{
		Payload:       payload,
		Preview:       preview,
		LineCount:     lineCount,
		NeedsConfirm:  needsConfirm,
		HasControlSeq: hasControl,
	}, true
}

// DispatchCodeToHostTerminalAsync runs DeliverCodeToHostTerminal in a bounded
// background goroutine and reports failures via onError only while stillValid.
func DispatchCodeToHostTerminalAsync(parent context.Context, store *hostterminal.Store, sessionID, payload string, stillValid func() bool, onError func(error)) {
	if parent == nil {
		parent = context.Background()
	}
	go func() {
		ctx, cancel := context.WithTimeout(parent, codeTerminalReadyTimeout)
		defer cancel()
		if err := DeliverCodeToHostTerminal(ctx, store, sessionID, payload, stillValid); err != nil {
			if stillValid != nil && !stillValid() {
				return
			}
			if onError != nil {
				onError(err)
			}
		}
	}()
}

// DeliverCodeToHostTerminal connects or creates a Host terminal for sessionID
// when needed, waits until View.Writable is ready, enforces MaxInputBytes
// before Attachment.Write (keeping the attachment alive on oversize inputs),
// and aborts cleanly if stillValid becomes false.
func DeliverCodeToHostTerminal(ctx context.Context, store *hostterminal.Store, sessionID, payload string, stillValid func() bool) error {
	if store == nil || sessionID == "" || payload == "" {
		return nil
	}
	valid := func() bool {
		return stillValid == nil || stillValid()
	}
	if !valid() {
		return nil
	}
	store.Show(sessionID, true)
	tryWrite := func(v hostterminal.View) (bool, error) {
		if !v.Writable || v.Attachment == nil {
			return false, nil
		}
		if v.Environment.MaxInputBytes > 0 && len(payload) > v.Environment.MaxInputBytes {
			return true, ErrHostTerminalInputTooLarge
		}
		if !valid() {
			return true, nil
		}
		_, err := v.Attachment.Write([]byte(payload))
		return true, err
	}

	v := store.Snapshot(sessionID).Value
	if done, err := tryWrite(v); done {
		return err
	}
	if !v.ClientReady {
		return ErrHostTerminalUnavailable
	}
	if !v.Busy && v.Phase != "connecting" && v.Phase != "retaining" && v.Phase != "creating" {
		switch {
		case v.ActiveID != "":
			store.Connect(v.Owner, sessionID, v.ActiveID)
		case len(v.Items) > 0:
			store.Connect(v.Owner, sessionID, v.Items[0].ID)
		default:
			store.StartFresh(v.Owner, sessionID)
		}
	}

	ticker := time.NewTicker(codeTerminalPollInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			if !valid() {
				return nil
			}
			return ErrHostTerminalUnavailable
		case <-ticker.C:
			if !valid() {
				return nil
			}
			v = store.Snapshot(sessionID).Value
			if done, err := tryWrite(v); done {
				return err
			}
			if !v.ClientReady {
				return ErrHostTerminalUnavailable
			}
			if !v.Busy && v.Phase != "connecting" && v.Phase != "retaining" && v.Phase != "creating" {
				if v.Error != nil || v.Phase == "failed" || v.Phase == "closed" || v.Phase == "disconnected" {
					return ErrHostTerminalUnavailable
				}
			}
		}
	}
}

// WriteCodeBlockTarget routes paths inside workspaceRoot through
// workspacefs.BindTextWriter (enforcing os.OpenRoot, .git blocking, symlink
// escape prevention, and live session authorization). Paths explicitly chosen
// outside workspaceRoot via the native save dialog write directly to target.
func WriteCodeBlockTarget(workspaceRoot, target, code string, stillValid func() bool) error {
	if target == "" {
		return nil
	}
	if stillValid != nil && !stillValid() {
		return nil
	}
	if boundRoot, rel, inWorkspace := resolveWorkspaceSaveTarget(workspaceRoot, target); inWorkspace {
		write := workspacefs.BindTextWriter(boundRoot, func(string) error {
			if stillValid != nil && !stillValid() {
				return context.Canceled
			}
			return nil
		})
		return write(rel, code)
	}
	if stillValid != nil && !stillValid() {
		return nil
	}
	return os.WriteFile(target, []byte(code), 0o600)
}

func resolveWorkspaceSaveTarget(workspaceRoot, target string) (boundRoot, rel string, inWorkspace bool) {
	root := strings.TrimSpace(workspaceRoot)
	if root == "" || !filepath.IsAbs(root) || !filepath.IsAbs(target) {
		return "", "", false
	}
	root = filepath.Clean(root)
	cleanTarget := filepath.Clean(target)
	if r, err := workspacefs.RelPath(root, cleanTarget); err == nil {
		return root, r, true
	}
	if realRoot, err := filepath.EvalSymlinks(root); err == nil {
		if r, relErr := workspacefs.RelPath(realRoot, cleanTarget); relErr == nil {
			return realRoot, r, true
		}
	}
	return "", "", false
}
