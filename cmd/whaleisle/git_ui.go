package main

import (
	"context"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"whaleisle/internal/app/gitwork"
	desktopgit "whaleisle/internal/desktop/git"
	"whaleisle/internal/ui/files"
)

func gitWindowRef(w *mygo.Window) any {
	if w == nil {
		return nil
	}
	return w
}

func (s *mainState) gitController() *gitwork.Controller {
	if s == nil {
		return gitwork.NewController(gitwork.HostDeps{})
	}
	s.initCtrlMu.Lock()
	if s.gitCtl == nil {
		s.gitCtl = gitwork.NewController(mainGitDeps{s: s}.hostDeps())
	}
	ctl := s.gitCtl
	s.initCtrlMu.Unlock()
	return ctl
}

func (s *mainState) projectFileGitStatus(repoStatus *desktopgit.RepositoryStatus, raw map[string]byte) *files.GitStatusMap {
	if s == nil || repoStatus == nil || len(raw) == 0 {
		return nil
	}
	s.initCtrlMu.Lock()
	defer s.initCtrlMu.Unlock()
	if s.gitFileStatusSrc == repoStatus {
		return s.gitFileStatusMap
	}
	projected := files.NewGitStatusMap(raw)
	s.gitFileStatusSrc = repoStatus
	s.gitFileStatusMap = projected
	return projected
}

type mainGitDeps struct{ s *mainState }

func (d mainGitDeps) hostDeps() gitwork.HostDeps {
	return gitwork.HostDeps{
		LocalWorkspace: d.s.localGitWorkspaceAllowed,
		LifecycleContext: func() context.Context {
			return d.s.lifecycleContext()
		},
		Quitting: func() bool {
			d.s.mu.Lock()
			defer d.s.mu.Unlock()
			return d.s.quitting
		},
		WorkbenchOperating: func() bool {
			d.s.mu.Lock()
			defer d.s.mu.Unlock()
			return d.s.gitWorkbench.Operation != nil
		},
		CapturePRViewOwner: func(root string) func() bool {
			return d.s.capturePRViewOwner(root)
		},
		AskConfirm: func(req gitwork.ConfirmRequest) {
			d.s.askConfirm(confirmAskRequest{
				Title:        req.Title,
				Body:         req.Body,
				ConfirmLabel: req.ConfirmLabel,
				CancelLabel:  req.CancelLabel,
				Run:          req.Run,
			})
		},
		RunOnMain:    mygo.RunOnMain,
		OpenExternal: mygo.Shell.OpenExternal,
		SetLastAction: func(msg string) {
			d.s.mu.Lock()
			sessions := d.s.sessions
			d.s.mu.Unlock()
			if sessions != nil {
				sessions.SetLastAction(msg)
			}
		},
		UpdateWindow: func(win any, fn func()) {
			w, ok := win.(*mygo.Window)
			if !ok || w == nil {
				d.s.mu.Lock()
				w = d.s.win
				d.s.mu.Unlock()
			}
			if w == nil || w.IsDestroyed() {
				return
			}
			if fn == nil {
				fn = func() {}
			}
			w.Update(fn)
		},
		InvalidateWindow: func() {
			d.s.mu.Lock()
			win := d.s.win
			d.s.mu.Unlock()
			if win != nil && !win.IsDestroyed() {
				win.Invalidate()
			}
		},
		InvalidateStatus: func() {
			d.s.mu.Lock()
			win := d.s.win
			d.s.mu.Unlock()
			if win != nil && !win.IsDestroyed() && !win.IsMinimized() {
				ui.FrameTraceCause("git-status")
				win.Invalidate()
			}
		},
	}
}
