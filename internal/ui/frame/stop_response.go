package frame

import (
	"context"
	"github.com/egoist/mygo/ui"
	"whaleisle/internal/store/session"
	"whaleisle/internal/ui/composer"
)

func cancelCapturedResponseKeys(store *session.Store, selectedID string, hostGen, stopGen uint64, stopTurnSeq float64) {
	if store == nil {
		return
	}
	live := store.Published().Value
	// Bind both keyboard regions and the button to their captured session. A
	// replacement turn, follow or Host must not inherit the previous gesture.
	if live.SelectedID != selectedID || live.ComposerHostGeneration != hostGen || live.StopGeneration != stopGen || live.StopTurnSeq != stopTurnSeq {
		return
	}
	store.CancelSession(context.Background(), selectedID)
}

func cancelCapturedResponseStore(store *session.Store, snap session.ViewState) {
	cancelCapturedResponseKeys(store, snap.SelectedID, snap.ComposerHostGeneration, snap.StopGeneration, snap.StopTurnSeq)
}

func bindChatStopRegion(area ui.Element, m *Model, snap session.ViewState) {
	client := m.ComposerTextInput
	if client == nil && m.ComposerState != nil {
		client = m.ComposerState.Client
	}
	if client == nil {
		return
	}
	store := m.Store
	interactions := m.Interactions
	selectedID := snap.SelectedID
	stopBlocked := hasPendingStopInteraction(interactions, selectedID)
	var onStop func()
	if snap.StopSequenceMS >= 1 && snap.ClientReady && selectedID != "" && snap.StopTurnSeq > 0 && !stopBlocked {
		hostGen, stopGen, stopTurnSeq := snap.ComposerHostGeneration, snap.StopGeneration, snap.StopTurnSeq
		onStop = func() {
			if !hasPendingStopInteraction(interactions, selectedID) {
				cancelCapturedResponseKeys(store, selectedID, hostGen, stopGen, stopTurnSeq)
			}
		}
	}
	composer.BindStopRegion(area, client, composer.Model{Snapshot: snap, StopBlocked: stopBlocked, OnStop: onStop}, true)
}
