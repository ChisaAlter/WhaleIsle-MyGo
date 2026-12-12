package frame

// RevealApprovalReview returns the selected conversation's main seat to its
// parent and exits a fullscreen resource. Its native approval card remains
// subject to the current interaction snapshot and ordinary explicit gestures.
func (w *WorkspacePanes) RevealApprovalReview() {
	if w != nil {
		w.closeMainChild()
		w.Fullscreen = ""
	}
}
