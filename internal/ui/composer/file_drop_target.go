package composer

// NativeFileDropTarget is implemented by a MyGo element. Its native file event
// channel is distinct from application-local, typed Dock drag payloads.
type NativeFileDropTarget interface {
	DroppedFiles() []string
	FileDragOver() bool
}

// FileDropInput carries the minimal state needed to accept dropped files
// without constructing a full composer.Model on every frame.
type FileDropInput struct {
	Draft         *string
	State         *DraftState
	WorkspaceRoot string
	OnAttachFiles func(paths []string)
}

// FileDropTarget extends the same paste/drop intake beyond the input field.
// The caller owns the target's session identity and modal hit-test scope.
func FileDropTarget(target NativeFileDropTarget, m Model) bool {
	in := FileDropInput{
		Draft:         m.Draft,
		State:         m.State,
		WorkspaceRoot: m.WorkspaceRoot,
		OnAttachFiles: m.OnAttachFiles,
	}
	return FileDropTargetPtr(target, &in)
}

// FileDropTargetPtr extends paste/drop intake using a lightweight pointer input.
func FileDropTargetPtr[T NativeFileDropTarget](target T, m *FileDropInput) bool {
	if m == nil || m.Draft == nil {
		return false
	}
	if paths := target.DroppedFiles(); len(paths) > 0 {
		intakeTransferredFilesInput(m, paths)
	}
	return target.FileDragOver()
}
