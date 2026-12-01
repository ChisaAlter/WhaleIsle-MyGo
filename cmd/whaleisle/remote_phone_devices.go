package main

import (
	"context"
	"log"

	"whaleisle/internal/store/phonedevices"
)

// openSharedPhoneDevices reads the local leftover records once for the cold
// store owner. Even when the read fails, the store is returned so the remote
// surface can show the classified failure instead of pretending there are no
// records.
func openSharedPhoneDevices(userData string) (*phonedevices.Store, error) {
	store := phonedevices.NewShared(userData)
	return store, store.Reload()
}

func (s *mainState) commitDeferredPhoneDevices(ctx context.Context, userData string, openFn func(string) (*phonedevices.Store, error)) {
	if ctx.Err() != nil || openFn == nil {
		return
	}
	store, err := openFn(userData)
	if err != nil {
		log.Println("phone-devices:", err) // raw-ok: the failure is logged here; the store snapshot carries classified copy to the view.
	}
	if ctx.Err() != nil || store == nil {
		return
	}
	s.mu.Lock()
	if s.remotePhoneDevices == nil {
		s.remotePhoneDevices = store
	}
	s.mu.Unlock()
}

// forgetPhoneRecordLocally is the narrow command boundary for the only phone
// record mutation MyGo can perform. It edits local credentials and never calls
// a pairing daemon or claims a wire revoke.
func (s *mainState) forgetPhoneRecordLocally(store *phonedevices.Store, id string) {
	if store == nil {
		return
	}
	if err := store.ForgetLocal(id); err != nil {
		log.Println("phone-devices forget:", err) // raw-ok: the view renders the store's classified Fault instead.
	}
	s.mu.Lock()
	win := s.win
	s.mu.Unlock()
	if win != nil {
		win.Invalidate()
	}
}
