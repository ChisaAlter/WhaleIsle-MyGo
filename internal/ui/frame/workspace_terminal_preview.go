package frame

import (
	"errors"

	"whaleisle/internal/ui/browserpreview"
)

// QueueTerminalPreview opens an independent Browser tab in the initiating
// session's dock. A local drawer has no pane ID and uses the current seat;
// Host terminals name their exact occurrence. Delivery never selects a session.
func (w *WorkspacePanes) QueueTerminalPreview(sourceID, raw string, valid func() bool, create func() *browserpreview.Controller) error {
	raw = browserpreview.NormalizeURL(raw)
	if w == nil || valid == nil || !valid() || create == nil || raw == "" {
		return errors.New(paneLabel("此终端的浏览器预览不可用", "The browser preview for this terminal is unavailable"))
	}
	if sourceID == "" {
		if w.Root == nil {
			w.syncRoute("files")
		}
		sourceID = w.Active
	}
	source := w.Root.find(sourceID)
	if source == nil {
		return errors.New(paneLabel("此终端面板已关闭", "This terminal pane is closed"))
	}
	w.pending = func() {
		if !valid() || w.Root.find(sourceID) != source {
			return
		}
		target := w.selectKind(source, "browser")
		if target.Float != nil && target.Float.Minimized {
			w.MinimizeWorkspaceFloat(target.ID, false)
		}
		w.browserFor(target, create).NewTab(raw)
		w.focusPending = target.ID
	}
	return nil
}
