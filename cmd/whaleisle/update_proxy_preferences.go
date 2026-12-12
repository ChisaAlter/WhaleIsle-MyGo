package main

import (
	"errors"

	"whaleisle/internal/config"
	desktopupdate "whaleisle/internal/desktop/update"
	"whaleisle/internal/ui/launcher"
)

func (s *mainState) updateProxyModel(store *config.Store) launcher.UpdateProxyModel {
	if store == nil {
		return launcher.UpdateProxyModel{}
	}
	before := store.Get().UpdateProxy
	return launcher.UpdateProxyModel{Saved: before, Save: func(value string) error {
		next, err := desktopupdate.UpdateProxyPreference(value != "", value)
		if err != nil {
			return err
		}
		s.mu.Lock()
		current := !s.quitting && s.cfgStore == store
		s.mu.Unlock()
		if !current {
			return errors.New("update preferences no longer own this profile")
		}
		return store.UpdateChecked(func(cfg *config.Config) error {
			if cfg.UpdateProxy != before {
				return errors.New("update proxy changed before saving")
			}
			cfg.UpdateProxy = next
			return nil
		})
	}}
}
