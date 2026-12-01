package session

import (
	"whaleisle/internal/dsh"
	"whaleisle/internal/dsh/api"
)

// CachedModelCatalog returns Host metadata already loaded by the normal model
// picker. It does not resolve credentials, discover providers or send requests,
// and remains independent of whichever Session is currently selected.
func (s *Store) CachedModelCatalog(client *dsh.Client) ([]ModelOption, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if client == nil || s.client != client {
		return nil, false
	}
	options := append([]ModelOption(nil), s.modelOptions...)
	for i, o := range options {
		if o.Reasoning != nil {
			r := *o.Reasoning
			r.Efforts = append([]api.ModelCatalogGroupsItemModelsItemReasoningEffortsItem(nil), r.Efforts...)
			if r.DefaultEffort != nil {
				v := *r.DefaultEffort
				r.DefaultEffort = &v
			}
			options[i].Reasoning = &r
		}
	}
	return options, s.modelState.CatalogReady
}

// LatestModelCatalog returns the last raw api.ModelCatalog loaded for the
// currently attached client, or false when no catalog is ready yet.
func (s *Store) LatestModelCatalog() (api.ModelCatalog, bool) {
	if s == nil {
		return api.ModelCatalog{}, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.client == nil || !s.modelState.CatalogReady {
		return api.ModelCatalog{}, false
	}
	return s.modelCatalogRaw, true
}
