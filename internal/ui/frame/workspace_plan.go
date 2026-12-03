package frame

import (
	"whaleisle/internal/ui/files"
	"whaleisle/internal/ui/planpreview"
)

// OpenPlanResource keeps the authorized plan address in its own occurrence,
// shared by chat plan cards, child conversations and explicit file navigation.
func (w *WorkspacePanes) OpenPlanResource(sessionID, binding, root string, doc planpreview.Document) string {
	var target *WorkspacePane
	w.Root.eachResource(func(n *WorkspacePane) {
		if n.Kind == "plan" && n.Files != nil && n.Files.previewBinding == binding && n.Files.previewRoot == root && n.Files.Tabs.Plans.ActiveAddress(sessionID) == doc.Address {
			target = n
		}
	})
	added := target == nil
	if target == nil {
		target = w.leaf("plan")
		target.Files = &WorkspaceFileState{Mode: files.EditViewEdit, Expanded: map[string]bool{}, previewBinding: binding, previewRoot: root}
		target.Files.Tabs.Bind(binding, root)
	}
	if err := target.Files.Tabs.OpenPlanResource(sessionID, binding, doc); err != "" {
		return err
	}
	target.Files.ResourceTitle = doc.Title
	sourceID := w.Active
	w.pending = func() {
		source := w.Root.find(sourceID)
		if added {
			w.placeDockResource(target, source, false)
		}
		w.activateDockTab(target.ID)
		w.focusPending = target.ID
		if target.Float != nil {
			w.MinimizeWorkspaceFloat(target.ID, false)
		}
		if source != nil && source.Kind == "guide" {
			w.disposeWorkspaceResource(source.ID)
		}
	}
	return ""
}

func copyPlanPane(target, source *WorkspacePane) {
	if target.Kind != "plan" || source.Kind != "plan" || source.Files == nil {
		return
	}
	target.Files = &WorkspaceFileState{Tabs: source.Files.Tabs.CopyPlanPane(), ResourceTitle: source.Files.ResourceTitle}
}
