package workspacefs

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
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
// up to limit bytes, enforcing *os.Root symlink containment and regular-file checks.
func ReadWorkspaceImage(ctx context.Context, root, rel string, limit int64) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	opened, err := openWorkspaceRegularReadOnly(root, rel)
	if err != nil {
		switch {
		case errors.Is(err, os.ErrNotExist):
			return nil, fmt.Errorf("%w: %w", ErrImageUnavailable, err)
		case errors.Is(err, ErrSymlinkEscape):
			return nil, ErrImageOutsideWorkspace
		case errors.Is(err, ErrNotFile):
			return nil, ErrImageNotRegular
		default:
			return nil, err
		}
	}
	defer opened.Close()
	if opened.info.Size() > limit {
		return nil, ErrImageTooLarge
	}
	data, err := io.ReadAll(io.LimitReader(opened.file, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, ErrImageTooLarge
	}
	return data, nil
}
