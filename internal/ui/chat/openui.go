package chat

import (
	"context"
	"errors"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"whaleisle/internal/desktop/previewprocess"
	"whaleisle/internal/store/session"
	"whaleisle/internal/ui/i18n"
	"whaleisle/internal/ui/theme"
)

// The A2 compatibility workbench for generative UI. The daily chat path
// renders Whale UI natively (openui_native.go); the web viewer runs only here,
// in its own helper window, after the user clicks "open in compatibility
// workbench" on a card or one of its placeholders (HtmlView, YouTube, a
// component without a native view). One workbench window is alive at a time;
// lifecycle and helper process I/O live in internal/desktop/previewprocess.

type openUIBlock = previewprocess.OpenUIWorkbenchBlock

// openUICompatFor returns the live workbench of a card, if it is open.
func openUICompatFor(instanceID string) *openUIBlock {
	return previewprocess.DefaultOpenUIWorkbench.For(instanceID)
}

// openUICompatRequest is everything a workbench needs from the card that
// asked for it.
type openUICompatRequest struct {
	instanceID, storeKey      string
	language, program, locale string
	appearance                string
	variables                 map[string]string
	panel                     bool
	panelStore                *whalePanelState
	sourceID                  string
	sourceOrder               [3]float64
	parent                    *mygo.Window
	capture                   func() (*session.ComposerTarget, func() bool, error)
	invalidate                func()
}

// openOpenUICompat opens the workbench for a card after a click. It replaces
// any other workbench window; a second click on the same card keeps its window.
func openOpenUICompat(req openUICompatRequest) {
	capture := req.capture
	previewprocess.DefaultOpenUIWorkbench.Open(previewprocess.OpenUIWorkbenchRequest{
		InstanceID:  req.instanceID,
		StoreKey:    req.storeKey,
		Language:    req.language,
		Program:     req.program,
		Locale:      req.locale,
		Appearance:  req.appearance,
		Variables:   req.variables,
		Panel:       req.panel,
		PanelStore:  req.panelStore,
		SourceID:    req.sourceID,
		SourceOrder: req.sourceOrder,
		Parent:      req.parent,
		Capture: func() (func(context.Context, string) error, func() bool, error) {
			if capture == nil {
				return nil, nil, errors.New("OpenUI block owner is no longer active")
			}
			target, valid, err := capture()
			if err != nil {
				return nil, nil, err
			}
			var submit func(context.Context, string) error
			if target != nil {
				submit = func(ctx context.Context, text string) error {
					return target.Submit(ctx, text, nil, 0, "")
				}
			}
			return submit, valid, nil
		},
		ExecuteNativeAction: executeOpenUINativeAction,
		Invalidate:          req.invalidate,
	})
}

// closeOpenUICompat closes the workbench of a card.
func closeOpenUICompat(instanceID string) {
	previewprocess.DefaultOpenUIWorkbench.Close(instanceID)
}

// openUICompatStatus paints the workbench state of a card: its failure,
// a pending action from an unowned viewer, and a close button while open.
func openUICompatStatus(c *ui.Context, m Model, instanceID string) {
	b := openUICompatFor(instanceID)
	if b == nil {
		return
	}
	st := b.Status()
	palette := theme.Resolve(m.ThemeID).ActiveFor(c, m.SystemDark)
	if st.Err != "" {
		ui.Text(c, st.Err).Selectable().FontSize(11)
	}
	if st.Open && stdButton(c, palette, i18n.T(i18n.KeyChatOpenUIClose), buttonGhost, false).Clicked() {
		closeOpenUICompat(instanceID)
	}
	if st.Action == nil {
		return
	}
	ui.Text(c, i18n.T(i18n.KeyChatIsolatedGesture)).FontSize(11)
	ui.Text(c, st.Action.ActionText()).Selectable().FontSize(12)
	if stdButton(c, palette, i18n.T(i18n.KeyChatIsolatedSend), buttonPrimary, false).Clicked() {
		b.SendPendingAction(c.Services().Invalidate)
	}
	if stdButton(c, palette, i18n.T(i18n.KeyChatIsolatedIgnore), buttonGhost, false).Clicked() {
		b.DismissPendingAction()
	}
}
