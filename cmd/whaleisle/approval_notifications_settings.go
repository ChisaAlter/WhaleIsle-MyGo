package main

import (
	"errors"

	"whaleisle/internal/config"
	"whaleisle/internal/ui/i18n"
	"whaleisle/internal/ui/settings"
)

func (s *mainState) bindApprovalNotificationSettings(d *settings.DesktopAccess) {
	if s.cfgStore == nil || isolatedDesktopRun() {
		return
	}
	enabled := !s.approvalNotices.revoked && s.cfgStore.ApprovalNotificationsEnabled()
	d.ApprovalNotifications = &enabled
	d.OnSetApprovalNotifications = s.setApprovalNotifications
}

func (s *mainState) setApprovalNotifications(next bool) (bool, error) {
	s.mu.Lock()
	store, win := s.cfgStore, s.win
	s.mu.Unlock()
	if !next {
		// Revocation takes effect even if this device cannot save the change.
		s.approvalNotices.revoked = true
		s.approvalNotices.dismiss()
	}
	accepted := func() bool { return !s.approvalNotices.revoked && store.ApprovalNotificationsEnabled() }
	if store == nil || isolatedDesktopRun() {
		return false, errors.New(i18n.T(i18n.KeyCmdConfigStoreNotReady))
	}
	if err := s.flushExistingConfigWriter(store); err != nil {
		return accepted(), err
	}
	if err := store.Update(func(c *config.Config) { c.GoApprovalNotifications = next }); err != nil {
		return accepted(), err
	}
	s.approvalNotices.revoked = !next
	if win != nil {
		win.Invalidate()
	}
	return accepted(), nil
}
