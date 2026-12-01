package main

import (
	"context"

	skillsctl "whaleisle/internal/app/skills"
	"whaleisle/internal/dsh"
	"whaleisle/internal/store/session"
)

func (s *mainState) skillsController() *skillsctl.Controller {
	if s == nil {
		return skillsctl.NewController(skillsctl.HostDeps{})
	}
	s.initCtrlMu.Lock()
	if s.skillsCtl == nil {
		s.skillsCtl = skillsctl.NewController(mainSkillsDeps{s: s}.hostDeps())
	}
	ctl := s.skillsCtl
	s.initCtrlMu.Unlock()
	return ctl
}

type mainSkillsDeps struct{ s *mainState }

func (d mainSkillsDeps) hostDeps() skillsctl.HostDeps {
	return skillsctl.HostDeps{
		LifecycleContext: func() context.Context {
			return d.s.lifecycleContext()
		},
		Sessions: func() *session.Store {
			d.s.mu.Lock()
			defer d.s.mu.Unlock()
			return d.s.sessions
		},
		Client: func() *dsh.Client {
			d.s.dshMu.Lock()
			defer d.s.dshMu.Unlock()
			return d.s.dshClient
		},
		RefreshUI: func() {
			d.s.mu.Lock()
			win := d.s.win
			d.s.mu.Unlock()
			if win != nil && !win.IsDestroyed() {
				win.Update(func() {})
			}
		},
	}
}
