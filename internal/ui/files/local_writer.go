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

// LocalWorkspaceFS shares one pinned BoundWorkspaceFS identity for this UI
// binding. Call only on the UI thread.
func (t *Tabs) LocalWorkspaceFS(binding, root string) *workspacefs.BoundWorkspaceFS {
	if t == nil {
		return workspacefs.BindWorkspaceFS(root, nil)
	}
	if t.workspaceFS == nil || t.workspaceFSRoot != root || t.workspaceFSBinding != binding {
		t.workspaceFS = workspacefs.BindWorkspaceFS(root, nil)
		t.workspaceFSRoot, t.workspaceFSBinding = root, binding
	}
	return t.workspaceFS
}
