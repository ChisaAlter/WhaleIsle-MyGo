package main

import (
	"log"
	"path/filepath"
	"strings"

	"github.com/egoist/mygo"

	"whaleisle/internal/app/workbench"
	"whaleisle/internal/errcopy"
	"whaleisle/internal/harness"
	"whaleisle/internal/store/session"
	"whaleisle/internal/ui/frame"
	"whaleisle/internal/ui/i18n"
	"whaleisle/internal/ui/widgets/markdown"
)

type pendingCodeTerminalConfirm struct {
	open       bool
	sessionID  string
	sessionGen uint64
	hostGen    uint64
	prepared   workbench.PreparedTerminalCode
	onConfirm  func()
}

func (s *mainState) codeTerminalConfirmOpen() bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	open := s.codeTerminalConfirm.open
	s.mu.Unlock()
	return open
}

func (s *mainState) requestSendCodeBlockToTerminal(win *mygo.Window, sessions *session.Store, layout *frame.LayoutSizes, st harness.Status, sessionID string, sessionGen uint64, code string) bool {
	if s == nil || sessions == nil || st.State != harness.Ready || sessionID == "" {
		s.notifyUser(win, hostNotReadyToast())
		return false
	}
	prepared, ok := workbench.PrepareCodeBlockTerminalPayload(code)
	if !ok {
		return false
	}
	dispatch := func() {
		s.dispatchCodeBlockToHostTerminal(win, sessions, layout, st, sessionID, sessionGen, prepared.Payload)
	}
	if !prepared.NeedsConfirm {
		dispatch()
		return true
	}
	s.mu.Lock()
	s.codeTerminalConfirm = pendingCodeTerminalConfirm{
		open:       true,
		sessionID:  sessionID,
		sessionGen: sessionGen,
		hostGen:    uint64(st.Generation),
		prepared:   prepared,
		onConfirm:  dispatch,
	}
	s.mu.Unlock()
	if win != nil {
		win.Invalidate()
	}
	return false
}

func (s *mainState) dispatchCodeBlockToHostTerminal(win *mygo.Window, sessions *session.Store, layout *frame.LayoutSizes, st harness.Status, sessionID string, sessionGen uint64, payload string) {
	if s == nil || sessions == nil || st.State != harness.Ready || sessionID == "" || payload == "" {
		return
	}
	var paneID string
	if layout != nil {
		if layout.Workspace == nil {
			layout.Workspace = &frame.WorkspacePanes{}
		}
		paneID = layout.Workspace.EnsureHostTerminal()
	}
	s.mu.Lock()
	s.filesPaneOpen = true
	s.rightPaneTab = "host-terminal"
	s.codeTerminalSendSeq++
	sendSeq := s.codeTerminalSendSeq
	var workspace *frame.WorkspacePanes
	if layout != nil {
		workspace = layout.Workspace
	}
	s.mu.Unlock()
	s.syncHostTerminalVisible(workspace, true, "host-terminal")
	if win != nil {
		win.Invalidate()
	}

	targetStore := &s.hostTerminals
	if paneID != "" {
		targetStore = s.hostTerminals.Occurrence(paneID, "", sessionID)
	}
	stillValid := func() bool {
		s.mu.Lock()
		ok := !s.quitting &&
			s.sessions == sessions &&
			s.bootStatus.State == harness.Ready &&
			s.bootStatus.Generation == st.Generation &&
			s.codeTerminalSendSeq == sendSeq
		s.mu.Unlock()
		if !ok {
			return false
		}
		return sessions.SelectedSessionID() == sessionID &&
			sessions.ComposerSessionGeneration() == sessionGen
	}
	workbench.DispatchCodeToHostTerminalAsync(s.lifecycleContext(), targetStore, sessionID, payload, stillValid, func(err error) {
		log.Printf("codeblock: send to host terminal failed: %v", err)
		s.notifyUser(win, errcopy.Sentence(err))
	})
}

func (s *mainState) saveCodeBlockWithDialog(win *mygo.Window, sessions *session.Store, sessionID string, sessionGen uint64, workspaceRoot, language, code string) {
	if s == nil {
		return
	}
	defaultName := markdown.DefaultCodeBlockFilename(language)
	defaultPath := defaultName
	cleanRoot := strings.TrimSpace(workspaceRoot)
	if cleanRoot != "" && filepath.IsAbs(cleanRoot) {
		defaultPath = filepath.Join(filepath.Clean(cleanRoot), defaultName)
	}
	target, err := mygo.Dialog.Save(mygo.SaveDialogOptions{
		Parent:      win,
		Title:       i18n.T(i18n.KeyCmdSaveCodeBlock),
		DefaultPath: defaultPath,
	})
	if err != nil {
		log.Printf("codeblock: save dialog failed: %v", err)
		s.notifyUser(win, errcopy.Sentence(err))
		return
	}
	if target == "" {
		return
	}
	stillValid := func() bool {
		s.mu.Lock()
		ok := !s.quitting && s.sessions == sessions
		s.mu.Unlock()
		if !ok || sessions == nil {
			return false
		}
		return sessions.SelectedSessionID() == sessionID &&
			sessions.ComposerSessionGeneration() == sessionGen
	}
	if err := workbench.WriteCodeBlockTarget(cleanRoot, target, code, stillValid); err != nil {
		if !stillValid() {
			return
		}
		log.Printf("codeblock: save failed: %v", err)
		s.notifyUser(win, errcopy.Sentence(err))
	}
}
