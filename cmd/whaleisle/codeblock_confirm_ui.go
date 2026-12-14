package main

import (
	"fmt"

	"github.com/egoist/mygo/ui"

	"whaleisle/internal/harness"
	"whaleisle/internal/store/session"
	"whaleisle/internal/ui/i18n"
	"whaleisle/internal/ui/widgets"
)

func (s *mainState) paintCodeTerminalConfirm(c *ui.Context, sessions *session.Store, st harness.Status) {
	if s == nil {
		return
	}
	s.mu.Lock()
	req := s.codeTerminalConfirm
	quitting := s.quitting
	sameSessions := s.sessions == sessions
	s.mu.Unlock()
	if !req.open {
		return
	}
	valid := !quitting && sameSessions && sessions != nil &&
		st.State == harness.Ready &&
		uint64(st.Generation) == req.hostGen &&
		sessions.SelectedSessionID() == req.sessionID &&
		sessions.ComposerSessionGeneration() == req.sessionGen
	if !valid {
		s.mu.Lock()
		s.codeTerminalConfirm = pendingCodeTerminalConfirm{}
		s.mu.Unlock()
		return
	}
	msg := fmt.Sprintf(i18n.T(i18n.KeyCmdSendCodeConfirmMultiline), req.prepared.LineCount, req.prepared.Preview)
	if req.prepared.HasControlSeq {
		msg = fmt.Sprintf(i18n.T(i18n.KeyCmdSendCodeConfirmControl), req.prepared.Preview)
	}
	open := true
	confirmed := widgets.ConfirmDialog(c, widgets.ConfirmDialogOptions{
		Open:         &open,
		Title:        i18n.T(i18n.KeyCmdSendCodeConfirmTitle),
		Message:      msg,
		ConfirmLabel: i18n.T(i18n.KeyCmdSendCodeConfirmAction),
		CancelLabel:  i18n.T(i18n.KeyCmdCancel),
		Danger:       req.prepared.HasControlSeq,
	})
	if confirmed {
		s.mu.Lock()
		s.codeTerminalConfirm = pendingCodeTerminalConfirm{}
		s.mu.Unlock()
		if req.onConfirm != nil {
			req.onConfirm()
		}
		return
	}
	if !open {
		s.mu.Lock()
		s.codeTerminalConfirm = pendingCodeTerminalConfirm{}
		s.mu.Unlock()
	}
}
