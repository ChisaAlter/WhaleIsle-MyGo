package main

import (
	"encoding/json"
	"errors"
	"path/filepath"
	"whaleisle/internal/ui/i18n"

	"whaleisle/internal/paths"
	"whaleisle/internal/recovery"
	"whaleisle/internal/store/interaction"
)

// syncDialogue only attaches the supervised local web profile. Its persistent
// identity survives restarts without storing the ephemeral endpoint or cookie.
func questionDraftProfileOwner() string {
	profile, err := filepath.Abs(paths.WebProfileDir())
	if err != nil {
		return ""
	}
	return "local-profile:" + filepath.ToSlash(filepath.Clean(profile))
}

func (s *mainState) bindQuestionDraftRecovery(inter *interaction.Store) {
	if inter == nil {
		return
	}
	s.mu.Lock()
	store, resumeErr := s.resumeStore, s.resumeError
	s.mu.Unlock()
	owner := questionDraftProfileOwner()
	if resumeErr != "" {
		cause := errors.New(resumeErr)
		inter.SetQuestionDraftPersistence(owner, func(json.RawMessage) error {
			return cause
		})
		return
	}
	inter.SetQuestionDraftPersistence(owner, func(raw json.RawMessage) error {
		if store == nil {
			return errors.New(i18n.T(i18n.KeyCmdResumeStorageUnavailable))
		}
		return store.Update(func(state *recovery.State) {
			state.QuestionDrafts = append(json.RawMessage(nil), raw...)
		})
	})
	if store != nil {
		inter.RestoreQuestionDrafts(owner, store.Snapshot().QuestionDrafts)
	}
}
