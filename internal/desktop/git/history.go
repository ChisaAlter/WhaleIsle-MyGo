package git

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// DefaultCommitLogLimit is the default page size for ListCommits.
const DefaultCommitLogLimit = 30

// CommitEntry represents one commit in the current branch's history.
type CommitEntry struct {
	Hash         string
	ShortHash    string
	Subject      string
	Author       string
	RelativeTime string
}

// validateCommitRef strictly enforces a hexadecimal commit hash (4–64 chars)
// to prevent flag or arbitrary revision injection.
func validateCommitRef(hash string) error {
	if len(hash) < 4 || len(hash) > 64 {
		return errors.New("invalid commit hash")
	}
	for i := 0; i < len(hash); i++ {
		c := hash[i]
		isHex := (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')
		if !isHex {
			return errors.New("invalid commit hash")
		}
	}
	return nil
}

// ListCommits returns up to limit commits starting at skip in reverse
// chronological order, along with hasMore indicating whether additional commits
// exist beyond this page. An unborn HEAD returns an empty slice with nil error.
func ListCommits(ctx context.Context, root string, limit, skip int) ([]CommitEntry, bool, error) {
	root = cleanWorkspaceRoot(root)
	if root == "" {
		return nil, false, ErrNotRepo
	}
	if limit <= 0 {
		limit = DefaultCommitLogLimit
	}
	if skip < 0 {
		skip = 0
	}
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	args := []string{
		"log",
		"--no-color",
		"-n", strconv.Itoa(limit + 1),
		"--skip", strconv.Itoa(skip),
		"--format=%H%x1f%h%x1f%s%x1f%an%x1f%cr%x1e",
	}
	out, err := stdoutReadExecRunner(ctx, root, "git", args...)
	if err != nil {
		if ctx.Err() != nil {
			return nil, false, ctx.Err()
		}
		if strings.Contains(err.Error(), "does not have any commits yet") {
			return nil, false, nil
		}
		return nil, false, fmt.Errorf("git log: %w", err)
	}
	entries := parseCommitLog(string(out))
	hasMore := false
	if len(entries) > limit {
		hasMore = true
		entries = entries[:limit]
	}
	return entries, hasMore, nil
}

func parseCommitLog(raw string) []CommitEntry {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	records := strings.Split(raw, "\x1e")
	entries := make([]CommitEntry, 0, len(records))
	for _, rec := range records {
		rec = strings.TrimSpace(rec)
		if rec == "" {
			continue
		}
		fields := strings.Split(rec, "\x1f")
		if len(fields) < 5 {
			continue
		}
		hash := strings.TrimSpace(fields[0])
		if err := validateCommitRef(hash); err != nil {
			continue
		}
		entries = append(entries, CommitEntry{
			Hash:         hash,
			ShortHash:    strings.TrimSpace(fields[1]),
			Subject:      strings.TrimSpace(fields[2]),
			Author:       strings.TrimSpace(fields[3]),
			RelativeTime: strings.TrimSpace(fields[4]),
		})
	}
	return entries
}

// ShowCommitDiff returns the unified patch introduced by a single commit,
// optionally restricted to a workspace-relative path.
func ShowCommitDiff(ctx context.Context, root, hash, path string) (string, error) {
	root = cleanWorkspaceRoot(root)
	if root == "" {
		return "", ErrNotRepo
	}
	if err := validateCommitRef(hash); err != nil {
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

	args := []string{
		"--literal-pathspecs",
		"show",
		"--format=",
		"--patch",
		"--no-color",
		"--no-ext-diff",
		"--no-textconv",
		"--find-renames",
		"--end-of-options",
		hash,
	}
	if path != "" {
		args = append(args, "--", path)
	}
	out, err := stdoutReadExecRunner(ctx, root, "git", args...)
	if err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		return "", fmt.Errorf("git show: %w", err)
	}
	return strings.TrimRight(string(out), "\r\n"), nil
}

// CommitDetail holds full commit metadata and body loaded on demand.
type CommitDetail struct {
	Hash        string
	ShortHash   string
	Subject     string
	Body        string
	AuthorName  string
	AuthorEmail string
	AuthorDate  string
	Parents     []string
}

// ErrMergeCommitUnsupported is returned when cherry-picking or reverting a
// multi-parent merge commit without an explicit mainline selection.
var ErrMergeCommitUnsupported = errors.New("git: merge commits with multiple parents are not supported")

// GetCommitDetail loads full metadata and message body for a single commit.
func GetCommitDetail(root, hash string) (CommitDetail, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return GetCommitDetailContext(ctx, root, hash)
}

func GetCommitDetailContext(ctx context.Context, root, hash string) (CommitDetail, error) {
	root = cleanWorkspaceRoot(root)
	if root == "" {
		return CommitDetail{}, ErrNotRepo
	}
	if err := validateCommitRef(hash); err != nil {
		return CommitDetail{}, err
	}
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	args := []string{
		"show",
		"-s",
		"--no-color",
		"--format=%H%x1f%h%x1f%s%x1f%an%x1f%ae%x1f%ai%x1f%P%x1f%b",
		hash,
	}
	out, err := stdoutReadExecRunner(ctx, root, "git", args...)
	if err != nil {
		if ctx.Err() != nil {
			return CommitDetail{}, ctx.Err()
		}
		return CommitDetail{}, fmt.Errorf("git show: %w", err)
	}
	return parseCommitDetail(string(out))
}

func parseCommitDetail(raw string) (CommitDetail, error) {
	fields := strings.SplitN(raw, "\x1f", 8)
	if len(fields) < 8 {
		return CommitDetail{}, errors.New("unexpected git show output")
	}
	hash := strings.TrimSpace(fields[0])
	if err := validateCommitRef(hash); err != nil {
		return CommitDetail{}, err
	}
	parents := strings.Fields(strings.TrimSpace(fields[6]))
	return CommitDetail{
		Hash:        hash,
		ShortHash:   strings.TrimSpace(fields[1]),
		Subject:     strings.TrimSpace(fields[2]),
		AuthorName:  strings.TrimSpace(fields[3]),
		AuthorEmail: strings.TrimSpace(fields[4]),
		AuthorDate:  strings.TrimSpace(fields[5]),
		Parents:     parents,
		Body:        strings.TrimSpace(fields[7]),
	}, nil
}

// CherryPick applies the changes introduced by a single non-merge commit onto
// the current branch.
func CherryPick(root, hash string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), DefaultCommandTimeout)
	defer cancel()
	return CherryPickContext(ctx, root, hash)
}

func CherryPickContext(ctx context.Context, root, hash string) (string, error) {
	root = cleanWorkspaceRoot(root)
	if root == "" {
		return "", ErrNotRepo
	}
	if err := validateCommitRef(hash); err != nil {
		return "", err
	}
	ctx, release, err := AcquireWrite(ctx, root, ReferenceWrite)
	if err != nil {
		return "", err
	}
	defer release()
	if err := requireNoInProgressOperation(ctx, root); err != nil {
		return "", err
	}
	detail, err := GetCommitDetailContext(ctx, root, hash)
	if err != nil {
		return "", err
	}
	if len(detail.Parents) > 1 {
		return "", fmt.Errorf("%w: cherry-pick only supports single-parent commits", ErrMergeCommitUnsupported)
	}
	return selectedText(ctx, root, "", "cherry-pick", hash)
}

// RevertCommit creates a new commit reversing the changes of a single
// non-merge commit without launching an interactive editor.
func RevertCommit(root, hash string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), DefaultCommandTimeout)
	defer cancel()
	return RevertCommitContext(ctx, root, hash)
}

func RevertCommitContext(ctx context.Context, root, hash string) (string, error) {
	root = cleanWorkspaceRoot(root)
	if root == "" {
		return "", ErrNotRepo
	}
	if err := validateCommitRef(hash); err != nil {
		return "", err
	}
	ctx, release, err := AcquireWrite(ctx, root, ReferenceWrite)
	if err != nil {
		return "", err
	}
	defer release()
	if err := requireNoInProgressOperation(ctx, root); err != nil {
		return "", err
	}
	detail, err := GetCommitDetailContext(ctx, root, hash)
	if err != nil {
		return "", err
	}
	if len(detail.Parents) > 1 {
		return "", fmt.Errorf("%w: revert only supports single-parent commits", ErrMergeCommitUnsupported)
	}
	return selectedText(ctx, root, "", "revert", "--no-edit", hash)
}
