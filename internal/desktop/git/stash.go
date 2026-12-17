package git

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// StashEntry represents one item in the repository's stash stack.
type StashEntry struct {
	Ref          string
	Index        int
	Branch       string
	Message      string
	RelativeTime string
}

// validateStashRef strictly enforces the canonical "stash@{N}" format with a
// non-negative integer index to prevent flag or ref injection.
func validateStashRef(ref string) (int, error) {
	if !strings.HasPrefix(ref, "stash@{") || !strings.HasSuffix(ref, "}") {
		return 0, errors.New("invalid stash reference")
	}
	numStr := ref[len("stash@{") : len(ref)-1]
	if numStr == "" {
		return 0, errors.New("invalid stash reference")
	}
	for i := 0; i < len(numStr); i++ {
		if numStr[i] < '0' || numStr[i] > '9' {
			return 0, errors.New("invalid stash reference")
		}
	}
	idx, err := strconv.Atoi(numStr)
	if err != nil || idx < 0 {
		return 0, errors.New("invalid stash reference")
	}
	return idx, nil
}

// ListStashes returns the repository's stash entries in stack order (newest first).
func ListStashes(ctx context.Context, root string) ([]StashEntry, error) {
	root = cleanWorkspaceRoot(root)
	if root == "" {
		return nil, ErrNotRepo
	}
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	out, err := stdoutReadExecRunner(ctx, root, "git", "stash", "list", "--format=%gd%x1f%gs%x1f%cr%x1e")
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("git stash list: %w", err)
	}
	return parseStashList(string(out)), nil
}

func parseStashList(raw string) []StashEntry {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	records := strings.Split(raw, "\x1e")
	entries := make([]StashEntry, 0, len(records))
	for _, rec := range records {
		rec = strings.TrimSpace(rec)
		if rec == "" {
			continue
		}
		fields := strings.Split(rec, "\x1f")
		if len(fields) < 3 {
			continue
		}
		ref := strings.TrimSpace(fields[0])
		idx, err := validateStashRef(ref)
		if err != nil {
			continue
		}
		subject := strings.TrimSpace(fields[1])
		branch, message := splitStashSubject(subject)
		entries = append(entries, StashEntry{
			Ref:          ref,
			Index:        idx,
			Branch:       branch,
			Message:      message,
			RelativeTime: strings.TrimSpace(fields[2]),
		})
	}
	return entries
}

func splitStashSubject(subject string) (branch, message string) {
	for _, prefix := range []string{"WIP on ", "On "} {
		if strings.HasPrefix(subject, prefix) {
			rest := strings.TrimPrefix(subject, prefix)
			if b, msg, ok := strings.Cut(rest, ":"); ok {
				return strings.TrimSpace(b), strings.TrimSpace(msg)
			}
		}
	}
	return "", subject
}

// ShowStashDiff returns the unified patch for a stash entry, optionally limited
// to a single workspace-relative path.
func ShowStashDiff(ctx context.Context, root, ref, path string) (string, error) {
	root = cleanWorkspaceRoot(root)
	if root == "" {
		return "", ErrNotRepo
	}
	if _, err := validateStashRef(ref); err != nil {
		return "", err
	}
	if path != "" {
		if err := literalPath(path); err != nil {
			return "", err
		}
	}
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	args := []string{"--literal-pathspecs", "stash", "show", "--patch", "--include-untracked", "--no-color", "--no-ext-diff", "--no-textconv", ref}
	if path != "" {
		args = append(args, "--", path)
	}
	out, err := stdoutReadExecRunner(ctx, root, "git", args...)
	if err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		return "", fmt.Errorf("git stash show: %w", err)
	}
	return strings.TrimRight(string(out), "\r\n"), nil
}

// PushStash saves local working-tree modifications onto the stash stack.
func PushStash(ctx context.Context, root, message string, includeUntracked bool) (string, error) {
	root = cleanWorkspaceRoot(root)
	if root == "" {
		return "", ErrNotRepo
	}
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, release, err := AcquireWrite(ctx, root, ReferenceWrite)
	if err != nil {
		return "", err
	}
	defer release()

	args := []string{"stash", "push"}
	if includeUntracked {
		args = append(args, "--include-untracked")
	}
	if msg := strings.TrimSpace(message); msg != "" {
		args = append(args, "-m", msg)
	}
	out, err := combinedExecRunner(ctx, root, "git", args...)
	if err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		return strings.TrimSpace(string(out)), fmt.Errorf("git stash push: %w: %s", err, strings.TrimSpace(string(out)))
	}
	return strings.TrimSpace(string(out)), nil
}

// ApplyStash applies (or pops when pop is true) the given stash entry.
func ApplyStash(ctx context.Context, root, ref string, pop bool) (string, error) {
	root = cleanWorkspaceRoot(root)
	if root == "" {
		return "", ErrNotRepo
	}
	if _, err := validateStashRef(ref); err != nil {
		return "", err
	}
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, release, err := AcquireWrite(ctx, root, ReferenceWrite)
	if err != nil {
		return "", err
	}
	defer release()

	action := "apply"
	if pop {
		action = "pop"
	}
	out, err := combinedExecRunner(ctx, root, "git", "stash", action, "--end-of-options", ref)
	if err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		return strings.TrimSpace(string(out)), fmt.Errorf("git stash %s: %w: %s", action, err, strings.TrimSpace(string(out)))
	}
	return strings.TrimSpace(string(out)), nil
}

// DropStash permanently removes the given stash entry from the stash stack.
func DropStash(ctx context.Context, root, ref string) (string, error) {
	root = cleanWorkspaceRoot(root)
	if root == "" {
		return "", ErrNotRepo
	}
	if _, err := validateStashRef(ref); err != nil {
		return "", err
	}
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, release, err := AcquireWrite(ctx, root, ReferenceWrite)
	if err != nil {
		return "", err
	}
	defer release()

	out, err := combinedExecRunner(ctx, root, "git", "stash", "drop", "--end-of-options", ref)
	if err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		return strings.TrimSpace(string(out)), fmt.Errorf("git stash drop: %w: %s", err, strings.TrimSpace(string(out)))
	}
	return strings.TrimSpace(string(out)), nil
}
