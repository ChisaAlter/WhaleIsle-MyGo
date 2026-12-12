package files

import "whaleisle/internal/desktop/workspacefs"

// LocalTextWriter shares one pinned workspace identity for this UI binding.
// Call only on the UI thread; the returned function is immutable and may run
// on a background save queue.
func (t *Tabs) LocalTextWriter(binding, root string) func(string, string) error {
	if t == nil {
		return workspacefs.BindTextWriter(root, nil)
	}
	if t.saveWriter == nil || t.saveWriterRoot != root || t.saveWriterBinding != binding {
		t.saveWriter = workspacefs.BindTextWriter(root, nil)
		t.saveWriterRoot, t.saveWriterBinding = root, binding
	}
	return t.saveWriter
}
