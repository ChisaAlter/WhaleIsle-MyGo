package main

import (
	"strings"

	"github.com/egoist/mygo"
	usagestore "whaleisle/internal/store/usage"
	"whaleisle/internal/ui/sidebar"
)

// sidebarAccount projects the usage store's account-service state onto the
// sidebar seat. Provider/model API keys are credentials configuration, not a
// DeepSeek account session, so they are deliberately not inputs here.
func (s *mainState) sidebarAccount(v usagestore.ViewState, win *mygo.Window) sidebar.Account {
	avatarURL := ""
	if v.Details.Profile.Value.AvatarURL != nil {
		avatarURL = strings.TrimSpace(*v.Details.Profile.Value.AvatarURL)
	}
	return sidebar.Account{
		Name:       strings.TrimSpace(v.Name),
		Detail:     strings.TrimSpace(v.Email),
		AvatarURL:  avatarURL,
		SignedIn:   usagestore.AccountSignedIn(v),
		OnSignOut:  func() { s.runAccountSignOut(win, s.accountSignOut.Request) },
		OnOpen:     s.openAccountSettings,
		OnSignIn:   s.startAccountSignIn,
		OnContact:  s.contactAccountSupport,
		OnMenuOpen: s.refreshAccountSession,
	}
}
