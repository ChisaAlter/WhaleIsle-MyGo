package session

// Used only by explicit child-editor operations and their availability view.
// It never upgrades the lease or enables legacy/background submission paths.
func (s *Store) retainedAgentExplicitGestureAllowedLocked(token uint64, address AgentSessionAddress) bool {
	return s.retainedAgentPromptAllowedLocked(token, address)
}
