package main

import (
	"context"

	"github.com/egoist/mygo"
	"whaleisle/internal/accountlogout"
	"whaleisle/internal/app/workbench"
	"whaleisle/internal/store/session"
	usagestore "whaleisle/internal/store/usage"
)

// Only account-page clicks call this flow. It has no application shutdown,
// Host-stop, task-cancellation, settings-save, or credential-file side effects.
func (s *mainState) runAccountSignOut(win *mygo.Window, action func(context.Context, any)) {
	workbench.RunAccountSignOutAsync(
		buildVersion,
		&s.accountSignOut,
		action,
		func() (*usagestore.Store, *session.Store) {
			s.mu.Lock()
			defer s.mu.Unlock()
			return s.usage, s.sessions
		},
		func() {
			if win != nil {
				win.Invalidate()
			}
		},
	)
}

func (s *mainState) accountSignOutAccess() accountlogout.State { return s.accountSignOut.Published() }
