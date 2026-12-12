package config

// ApprovalNotificationsEnabled reads only the committed desktop opt-in. This
// path does not clone the full configuration for every background refresh.
func (s *Store) ApprovalNotificationsEnabled() bool {
	if s == nil {
		return false
	}
	if snap := s.cfgSnap.Load(); snap != nil {
		return snap.GoApprovalNotifications
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cfg.GoApprovalNotifications
}
