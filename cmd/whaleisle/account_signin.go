package main

import (
	"whaleisle/internal/accountlogin"
	"whaleisle/internal/app/workbench"
)

func (s *mainState) startAccountSignIn() {
	s.dshMu.Lock()
	client := s.dshClient
	s.dshMu.Unlock()
	workbench.StartAccountSignInAsync(
		client,
		&s.accountLogin,
		buildVersion,
		func() bool {
			s.dshMu.Lock()
			defer s.dshMu.Unlock()
			return s.dshClient == client
		},
		s.openAccountAuthorizationBrowser,
		func() {
			s.refreshReturnedAccount()
			s.updateProviderProfilesUI()
		},
	)
}

func (s *mainState) retryAccountSignIn() {
	s.mu.Lock()
	store := s.usage
	s.mu.Unlock()
	if store == nil {
		return
	}
	v := store.Published().Value
	if !accountlogin.Active(v.AttemptPhase) || v.AttemptID == "" {
		s.startAccountSignIn()
		return
	}
	s.dshMu.Lock()
	client := s.dshClient
	s.dshMu.Unlock()
	workbench.CancelAccountSignInForRetryAsync(
		client,
		&s.accountLogin,
		v.AttemptID,
		func() bool {
			s.dshMu.Lock()
			defer s.dshMu.Unlock()
			return s.dshClient == client
		},
		s.reportAccountAction,
		s.startAccountSignIn,
	)
}
