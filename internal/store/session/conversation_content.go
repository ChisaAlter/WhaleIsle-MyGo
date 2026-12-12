package session

// HasConversationContent distinguishes the transcript from configuration-command
// audit records. A permission/model command does not start the first turn, so it
// must not retire the welcome surface or prevent carrying its unsent draft.
func (s ViewState) HasConversationContent() bool {
	for i := 0; i < s.MessageCount(); i++ {
		if s.MessageAt(i).Kind != MessageKindCommand {
			return true
		}
	}
	return false
}
