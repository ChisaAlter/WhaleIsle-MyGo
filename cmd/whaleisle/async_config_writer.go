package main

import (
	"log"
	"time"

	"whaleisle/internal/app/workbench"
	"whaleisle/internal/config"
)

const asyncConfigDebounce = workbench.DefaultAsyncConfigDebounce

type asyncConfigWriter = workbench.AsyncConfigWriter

func newAsyncConfigWriter(store *config.Store, debounce time.Duration, onError func(error)) *asyncConfigWriter {
	return workbench.NewAsyncConfigWriter(store, debounce, onError)
}

func (s *mainState) configWriterFor(store *config.Store) *asyncConfigWriter {
	if store == nil {
		return nil
	}
	s.configWriterMu.Lock()
	var replaced *asyncConfigWriter
	if s.configWriter == nil || s.configWriter.Store() != store {
		replaced = s.configWriter
		s.configWriter = newAsyncConfigWriter(store, asyncConfigDebounce, func(err error) {
			log.Printf("config: async save failed: %v", err)
		})
		s.configWriter.SetOnSettled(s.invalidateMainWindow)
	}
	w := s.configWriter
	s.configWriterMu.Unlock()
	if replaced != nil {
		if err := replaced.Close(); err != nil {
			log.Printf("config: flush replaced writer failed: %v", err)
		}
	}
	return w
}

func (s *mainState) effectiveConfigFor(store *config.Store) config.Config {
	if store == nil {
		return config.Defaults()
	}
	s.configWriterMu.Lock()
	w := s.configWriter
	s.configWriterMu.Unlock()
	if w != nil && w.Store() == store {
		return w.Effective(store)
	}
	return store.Get()
}

func (s *mainState) enqueueConfigUpdate(store *config.Store, fn func(*config.Config)) {
	if store == nil || fn == nil {
		return
	}
	s.configWriterFor(store).EnqueueUpdate(fn)
}

func (s *mainState) enqueueConfigMerge(store *config.Store, fn func(*config.Config)) {
	if store == nil || fn == nil {
		return
	}
	s.configWriterFor(store).EnqueueMerge(fn)
}

// flushExistingConfigWriter flushes pending debounced edits for store only if
// an async writer already exists for it, preserving CAS conflict behavior when
// no async writes were queued.
func (s *mainState) flushExistingConfigWriter(store *config.Store) error {
	if store == nil {
		return nil
	}
	s.configWriterMu.Lock()
	w := s.configWriter
	s.configWriterMu.Unlock()
	if w != nil && w.Store() == store {
		return w.Flush()
	}
	return nil
}

// flushPendingConfigWrites drains all debounced async persistence layers
// (session workspace preferences, workspace view preferences, general async
// config writer, and config.Store async writes) in dependency order before
// quit, relaunch, data-location switch, or Host restart.
func (s *mainState) flushPendingConfigWrites() error {
	s.configWriterMu.Lock()
	w := s.configWriter
	s.configWriterMu.Unlock()
	s.mu.Lock()
	sessions := s.sessions
	vp := s.viewPreferences
	cfgStore := s.cfgStore
	s.mu.Unlock()
	var firstErr error
	recordErr := func(err error) {
		if err != nil && firstErr == nil {
			firstErr = err
		}
	}
	if sessions != nil {
		recordErr(sessions.FlushWorkspacePreferences())
	}
	if vp != nil {
		recordErr(vp.Flush())
	}
	s.flushHostBackgroundMirror()
	if w != nil {
		recordErr(w.Flush())
	}
	if cfgStore != nil {
		recordErr(cfgStore.Flush())
	}
	return firstErr
}
