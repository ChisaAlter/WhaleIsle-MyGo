package workspacefs

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

var (
	// ErrImageUnavailable reports a local workspace image that could not be
	// resolved via symlink evaluation.
	ErrImageUnavailable = errors.New("local image unavailable")
	// ErrImageOutsideWorkspace reports a symlink or path escaping the workspace root.
	ErrImageOutsideWorkspace = errors.New("image path is outside this workspace")
	// ErrImageNotRegular reports a non-regular file target for image preview.
	ErrImageNotRegular = errors.New("image path is not a regular file")
	// ErrImageTooLarge reports an image exceeding the safe preview byte limit.
	ErrImageTooLarge = errors.New("image exceeds the preview size limit")
)

// ReadWorkspaceImage reads one local workspace image within the authorized root
// up to limit bytes, enforcing symlink containment and regular-file checks.
func ReadWorkspaceImage(ctx context.Context, root, rel string, limit int64) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	full, err := JoinRoot(root, rel)
	if err != nil {
		return nil, err
	}
	realRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return nil, err
	}
	realFile, err := filepath.EvalSymlinks(full)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrImageUnavailable, err)
	}
	within, err := filepath.Rel(realRoot, realFile)
	if err != nil || isOutsideRoot(within) {
		return nil, ErrImageOutsideWorkspace
	}
	file, err := os.Open(realFile)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, ErrImageNotRegular
	}
	if info.Size() > limit {
		return nil, ErrImageTooLarge
	}
	data, err := io.ReadAll(io.LimitReader(file, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, ErrImageTooLarge
	}
	return data, nil
}
