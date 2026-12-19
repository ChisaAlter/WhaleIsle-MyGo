package git

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// ConflictChoice names how a conflict hunk or conflicted file should be resolved.
type ConflictChoice string

const (
	ConflictOurs   ConflictChoice = "ours"
	ConflictTheirs ConflictChoice = "theirs"
	ConflictBoth   ConflictChoice = "both"
	ConflictDelete ConflictChoice = "delete"
)

var (
	// ErrConflictStale is returned when a conflicted file or index entry changed
	// after the caller's review token was computed.
	ErrConflictStale = errors.New("conflict file changed on disk; refresh before resolving")
	// ErrInvalidConflictHunk is returned when a hunk index is out of bounds.
	ErrInvalidConflictHunk = errors.New("conflict block is no longer present; refresh before resolving")
	// ErrInvalidConflictChoice is returned when an unsupported resolution choice is given.
	ErrInvalidConflictChoice = errors.New("invalid conflict resolution choice")
	// ErrNoInProgressOperation is returned when ContinueOperation or AbortOperation
	// is invoked with no merge, rebase, cherry-pick, or revert in progress.
	ErrNoInProgressOperation = errors.New("no merge, rebase, cherry-pick, or revert operation is in progress")
)

// ConflictHunk describes one 2-way or diff3 3-way conflict block in a text file.
// Line numbers are 1-based inclusive.
type ConflictHunk struct {
	Index       int
	StartLine   int
	BaseLine    int // 0 when not diff3
	SepLine     int
	EndLine     int
	OursLabel   string
	BaseLabel   string
	TheirsLabel string
	OursLines   []string
	BaseLines   []string
	TheirsLines []string
}

// ConflictFile holds the parsed conflict blocks and concurrency token for one
// workspace-relative conflicted file.
type ConflictFile struct {
	Path     string
	Token    string
	Hunks    []ConflictHunk
	HasDiff3 bool
	Missing  bool
}

// ParseConflictHunks scans content for standard 2-way (<<<<<<< / ======= / >>>>>>>)
// and diff3 3-way (<<<<<<< / ||||||| / ======= / >>>>>>>) conflict blocks.
func ParseConflictHunks(content string) []ConflictHunk {
	rawLines := splitConflictLines(content)
	var hunks []ConflictHunk
	for i := 0; i < len(rawLines); {
		line := trimLineEnding(rawLines[i])
		if !isConflictStart(line) {
			i++
			continue
		}
		startIdx := i
		oursLabel := strings.TrimSpace(strings.TrimPrefix(line, "<<<<<<<"))
		baseIdx := -1
		baseLabel := ""
		sepIdx := -1
		endIdx := -1
		theirsLabel := ""
		for j := i + 1; j < len(rawLines); j++ {
			cur := trimLineEnding(rawLines[j])
			switch {
			case isConflictStart(cur):
				// Nested/unterminated conflict marker; restart from j.
				j = len(rawLines)
			case isConflictBase(cur) && sepIdx < 0 && baseIdx < 0:
				baseIdx = j
				baseLabel = strings.TrimSpace(strings.TrimPrefix(cur, "|||||||"))
			case isConflictSep(cur) && sepIdx < 0:
				sepIdx = j
			case isConflictEnd(cur) && sepIdx >= 0:
				endIdx = j
				theirsLabel = strings.TrimSpace(strings.TrimPrefix(cur, ">>>>>>>"))
				j = len(rawLines)
			}
		}
		if sepIdx < 0 || endIdx < 0 {
			i++
			continue
		}
		oursEnd := sepIdx
		if baseIdx >= 0 {
			oursEnd = baseIdx
		}
		hunk := ConflictHunk{
			Index:       len(hunks),
			StartLine:   startIdx + 1,
			SepLine:     sepIdx + 1,
			EndLine:     endIdx + 1,
			OursLabel:   oursLabel,
			BaseLabel:   baseLabel,
			TheirsLabel: theirsLabel,
			OursLines:   stripLineEndings(rawLines[startIdx+1 : oursEnd]),
			TheirsLines: stripLineEndings(rawLines[sepIdx+1 : endIdx]),
		}
		if baseIdx >= 0 {
			hunk.BaseLine = baseIdx + 1
			hunk.BaseLines = stripLineEndings(rawLines[baseIdx+1 : sepIdx])
		}
		hunks = append(hunks, hunk)
		i = endIdx + 1
	}
	return hunks
}

func isConflictStart(line string) bool {
	return line == "<<<<<<<" || strings.HasPrefix(line, "<<<<<<< ")
}

func isConflictBase(line string) bool {
	return line == "|||||||" || strings.HasPrefix(line, "||||||| ")
}

func isConflictSep(line string) bool {
	return line == "======="
}

func isConflictEnd(line string) bool {
	return line == ">>>>>>>" || strings.HasPrefix(line, ">>>>>>> ")
}

func splitConflictLines(content string) []string {
	if content == "" {
		return nil
	}
	parts := strings.SplitAfter(content, "\n")
	if len(parts) > 0 && parts[len(parts)-1] == "" {
		parts = parts[:len(parts)-1]
	}
	return parts
}

func trimLineEnding(s string) string {
	s = strings.TrimSuffix(s, "\n")
	return strings.TrimSuffix(s, "\r")
}

func stripLineEndings(lines []string) []string {
	if len(lines) == 0 {
		return nil
	}
	out := make([]string, len(lines))
	for i, l := range lines {
		out[i] = trimLineEnding(l)
	}
	return out
}

// conflictPath replicates discardPath and literalPath boundary validation for
// conflict resolution writes: it rejects absolute paths, parent traversal,
// backslashes/colons, .git metadata segments, symlinks along any component,
// directories, and non-regular files (such as submodules).
func conflictPath(root, path string) (string, string, error) {
	if cleanWorkspaceRoot(root) == "" {
		return "", "", ErrNotRepo
	}
	if err := literalPath(path); err != nil {
		return "", "", err
	}
	rel := filepath.FromSlash(path)
	if filepath.Clean(rel) != rel || strings.Contains(path, "\\") || strings.Contains(path, ":") {
		return "", "", errors.New("select a literal workspace-relative file")
	}
	for _, part := range strings.Split(filepath.ToSlash(rel), "/") {
		if strings.EqualFold(part, ".git") {
			return "", "", errors.New("Git metadata cannot be modified")
		}
	}
	canonical, err := filepath.Abs(root)
	if err != nil {
		return "", "", err
	}
	canonical, err = filepath.EvalSymlinks(canonical)
	if err != nil {
		return "", "", err
	}
	current := canonical
	parts := strings.Split(filepath.ToSlash(rel), "/")
	for i, part := range parts {
		current = filepath.Join(current, part)
		info, err := os.Lstat(current)
		if os.IsNotExist(err) && i == len(parts)-1 {
			break
		}
		if err != nil {
			return "", "", err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return "", "", errors.New("linked paths cannot be resolved automatically")
		}
		if i < len(parts)-1 && !info.IsDir() {
			return "", "", errors.New("invalid parent directory")
		}
		if i == len(parts)-1 && !info.Mode().IsRegular() {
			return "", "", errors.New("select one regular file; directories and submodules cannot be resolved automatically")
		}
	}
	return canonical, filepath.Join(canonical, rel), nil
}

func readConflictState(ctx context.Context, canonical, full, path string) (ConflictFile, []byte, os.FileMode, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return ConflictFile{}, nil, 0, err
	}
	indexStage, err := localReadCommandContext(ctx, canonical, "--literal-pathspecs", "ls-files", "--stage", "--", path)
	if err != nil {
		return ConflictFile{}, nil, 0, err
	}
	h := sha256.New()
	fmt.Fprintf(h, "%s\x00%s\x00%s\x00", canonical, filepath.ToSlash(path), indexStage)

	info, err := os.Lstat(full)
	if os.IsNotExist(err) {
		io.WriteString(h, "missing")
		return ConflictFile{
			Path:    filepath.ToSlash(path),
			Token:   hex.EncodeToString(h.Sum(nil)),
			Missing: true,
		}, nil, 0, nil
	}
	if err != nil {
		return ConflictFile{}, nil, 0, err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return ConflictFile{}, nil, 0, errors.New("select one regular file; directories, links, and submodules cannot be resolved automatically")
	}
	file, err := os.Open(full)
	if err != nil {
		return ConflictFile{}, nil, 0, err
	}
	opened, statErr := file.Stat()
	if statErr != nil || !os.SameFile(info, opened) {
		file.Close()
		return ConflictFile{}, nil, 0, ErrConflictStale
	}
	data, readErr := io.ReadAll(file)
	file.Close()
	if readErr != nil {
		return ConflictFile{}, nil, 0, readErr
	}
	fmt.Fprintf(h, "%d\x00", info.Mode())
	h.Write(data)

	hunks := ParseConflictHunks(string(data))
	hasDiff3 := false
	for _, hk := range hunks {
		if hk.BaseLine > 0 {
			hasDiff3 = true
			break
		}
	}
	return ConflictFile{
		Path:     filepath.ToSlash(path),
		Token:    hex.EncodeToString(h.Sum(nil)),
		Hunks:    hunks,
		HasDiff3: hasDiff3,
	}, data, info.Mode(), nil
}

// ReadConflictFile inspects one conflicted file, validates its path boundary,
// parses its conflict hunks, and computes a concurrency-guard token.
func ReadConflictFile(ctx context.Context, root, path string) (ConflictFile, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	canonical, full, err := conflictPath(root, path)
	if err != nil {
		return ConflictFile{}, err
	}
	cf, _, _, err := readConflictState(ctx, canonical, full, path)
	return cf, err
}

// ResolveConflictHunk resolves a single conflict block (ours, theirs, or both)
// inside path under WorktreeWrite, verifying token to prevent concurrent
// overwrites and atomically writing the updated content to disk. When the last
// conflict block in the file is resolved, the file is staged automatically.
func ResolveConflictHunk(ctx context.Context, root, path string, hunkIndex int, choice ConflictChoice, token string) (ConflictFile, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if choice != ConflictOurs && choice != ConflictTheirs && choice != ConflictBoth {
		return ConflictFile{}, ErrInvalidConflictChoice
	}
	if token == "" {
		return ConflictFile{}, ErrConflictStale
	}
	canonical, full, err := conflictPath(root, path)
	if err != nil {
		return ConflictFile{}, err
	}
	ctx, release, err := AcquireWrite(ctx, canonical, WorktreeWrite)
	if err != nil {
		return ConflictFile{}, fmt.Errorf("Git write admission: %w", err)
	}
	defer release()

	// Re-validate path after acquiring write lock.
	canonical, full, err = conflictPath(root, path)
	if err != nil {
		return ConflictFile{}, err
	}
	current, data, mode, err := readConflictState(ctx, canonical, full, path)
	if err != nil {
		return ConflictFile{}, err
	}
	if current.Missing || current.Token != token {
		return ConflictFile{}, ErrConflictStale
	}
	if hunkIndex < 0 || hunkIndex >= len(current.Hunks) {
		return ConflictFile{}, ErrInvalidConflictHunk
	}

	updated, err := applyConflictHunkChoice(string(data), current.Hunks[hunkIndex], choice)
	if err != nil {
		return ConflictFile{}, err
	}
	if err := writeConflictFileAtomic(ctx, canonical, full, path, token, []byte(updated), mode); err != nil {
		return ConflictFile{}, err
	}
	after, _, _, err := readConflictState(ctx, canonical, full, path)
	if err != nil {
		return ConflictFile{}, err
	}
	if len(after.Hunks) == 0 {
		if _, err := localCommandContext(ctx, canonical, "--literal-pathspecs", "add", "--", path); err != nil {
			return after, err
		}
		after, _, _, err = readConflictState(ctx, canonical, full, path)
		if err != nil {
			return ConflictFile{}, err
		}
	}
	return after, nil
}

func applyConflictHunkChoice(content string, hunk ConflictHunk, choice ConflictChoice) (string, error) {
	rawLines := splitConflictLines(content)
	startIdx := hunk.StartLine - 1
	endIdx := hunk.EndLine - 1
	if startIdx < 0 || endIdx >= len(rawLines) || startIdx > endIdx {
		return "", ErrInvalidConflictHunk
	}
	oursEnd := hunk.SepLine - 1
	if hunk.BaseLine > 0 {
		oursEnd = hunk.BaseLine - 1
	}
	sepIdx := hunk.SepLine - 1
	if oursEnd < startIdx+1 || sepIdx < oursEnd || sepIdx >= endIdx {
		return "", ErrInvalidConflictHunk
	}
	var replacement []string
	switch choice {
	case ConflictOurs:
		replacement = rawLines[startIdx+1 : oursEnd]
	case ConflictTheirs:
		replacement = rawLines[sepIdx+1 : endIdx]
	case ConflictBoth:
		replacement = make([]string, 0, (oursEnd-(startIdx+1))+(endIdx-(sepIdx+1)))
		replacement = append(replacement, rawLines[startIdx+1:oursEnd]...)
		replacement = append(replacement, rawLines[sepIdx+1:endIdx]...)
	default:
		return "", ErrInvalidConflictChoice
	}
	var b strings.Builder
	b.Grow(len(content))
	for _, l := range rawLines[:startIdx] {
		b.WriteString(l)
	}
	for _, l := range replacement {
		b.WriteString(l)
	}
	for _, l := range rawLines[endIdx+1:] {
		b.WriteString(l)
	}
	return b.String(), nil
}

func writeConflictFileAtomic(ctx context.Context, canonical, full, path, expectedToken string, updated []byte, mode os.FileMode) error {
	stagedTemp, err := os.CreateTemp(filepath.Dir(full), ".mygo-conflict-resolve-*")
	if err != nil {
		return err
	}
	tempPath := stagedTemp.Name()
	published := false
	defer func() {
		_ = stagedTemp.Close()
		if !published {
			_ = os.Remove(tempPath)
		}
	}()
	if mode.Perm() != 0 {
		if err := stagedTemp.Chmod(mode.Perm()); err != nil {
			return err
		}
	}
	if _, err := stagedTemp.Write(updated); err != nil {
		return err
	}
	if err := stagedTemp.Sync(); err != nil {
		return err
	}
	if err := stagedTemp.Close(); err != nil {
		return err
	}
	latest, _, _, err := readConflictState(ctx, canonical, full, path)
	if err != nil || latest.Token != expectedToken {
		return ErrConflictStale
	}
	if err := os.Rename(tempPath, full); err != nil {
		return fmt.Errorf("could not write resolved conflict to working tree: %w", err)
	}
	published = true
	return nil
}

// ResolveConflictFile resolves an entire conflicted file by accepting ours,
// accepting theirs, or deleting the file, under WorktreeWrite and guarded by token.
func ResolveConflictFile(ctx context.Context, root, path string, choice ConflictChoice, token string) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if choice != ConflictOurs && choice != ConflictTheirs && choice != ConflictDelete {
		return ErrInvalidConflictChoice
	}
	if token == "" {
		return ErrConflictStale
	}
	canonical, full, err := conflictPath(root, path)
	if err != nil {
		return err
	}
	ctx, release, err := AcquireWrite(ctx, canonical, WorktreeWrite)
	if err != nil {
		return fmt.Errorf("Git write admission: %w", err)
	}
	defer release()

	canonical, full, err = conflictPath(root, path)
	if err != nil {
		return err
	}
	current, _, _, err := readConflictState(ctx, canonical, full, path)
	if err != nil {
		return err
	}
	if current.Token != token {
		return ErrConflictStale
	}

	if choice == ConflictDelete {
		_, err = localCommandContext(ctx, canonical, "--literal-pathspecs", "rm", "-f", "--", path)
		return err
	}

	stageNum := "2"
	checkoutFlag := "--ours"
	if choice == ConflictTheirs {
		stageNum = "3"
		checkoutFlag = "--theirs"
	}
	stages, err := localReadCommandContext(ctx, canonical, "--literal-pathspecs", "ls-files", "--stage", "--", path)
	if err != nil {
		return err
	}
	if !hasIndexStage(stages, stageNum) {
		_, err = localCommandContext(ctx, canonical, "--literal-pathspecs", "rm", "-f", "--", path)
		return err
	}
	if _, err := localCommandContext(ctx, canonical, "--literal-pathspecs", "checkout", checkoutFlag, "--", path); err != nil {
		return err
	}
	_, err = localCommandContext(ctx, canonical, "--literal-pathspecs", "add", "--", path)
	return err
}

func hasIndexStage(lsFilesStageOut, stage string) bool {
	for _, line := range strings.Split(lsFilesStageOut, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		meta := line
		if tab := strings.IndexByte(line, '\t'); tab >= 0 {
			meta = line[:tab]
		}
		fields := strings.Fields(meta)
		if len(fields) >= 3 && fields[2] == stage {
			return true
		}
	}
	return false
}

// MarkConflictResolved stages a manually resolved file (or removes it from the
// index if deleted on disk) under WorktreeWrite after path boundary validation.
func MarkConflictResolved(ctx context.Context, root, path string) error {
	if ctx == nil {
		ctx = context.Background()
	}
	canonical, full, err := conflictPath(root, path)
	if err != nil {
		return err
	}
	ctx, release, err := AcquireWrite(ctx, canonical, WorktreeWrite)
	if err != nil {
		return fmt.Errorf("Git write admission: %w", err)
	}
	defer release()

	canonical, full, err = conflictPath(root, path)
	if err != nil {
		return err
	}
	if _, statErr := os.Lstat(full); os.IsNotExist(statErr) {
		_, err = localCommandContext(ctx, canonical, "--literal-pathspecs", "rm", "-f", "--", path)
		return err
	}
	_, err = localCommandContext(ctx, canonical, "--literal-pathspecs", "add", "--", path)
	return err
}

// ContinueOperation continues the current in-progress merge, rebase,
// cherry-pick, or revert operation under ReferenceWrite with non-interactive
// editor environment variables and progress reporting.
func ContinueOperation(ctx context.Context, root string) (string, error) {
	return runSequencerAction(ctx, root, "--continue")
}

// AbortOperation aborts the current in-progress merge, rebase, cherry-pick, or
// revert operation under ReferenceWrite with progress reporting.
func AbortOperation(ctx context.Context, root string) (string, error) {
	return runSequencerAction(ctx, root, "--abort")
}

func runSequencerAction(ctx context.Context, root, flag string) (string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	cleanRoot := cleanWorkspaceRoot(root)
	if cleanRoot == "" {
		return "", ErrNotRepo
	}
	ctx, release, err := AcquireWrite(ctx, cleanRoot, ReferenceWrite)
	if err != nil {
		return "", fmt.Errorf("Git write admission: %w", err)
	}
	defer release()

	opPaths, err := statusStdoutText(ctx, cleanRoot, operationGitPathArgs()...)
	if err != nil {
		return "", err
	}
	op, _ := parseOperationStateFromPaths(opPaths)
	var subcmd string
	switch op {
	case OperationMerge:
		subcmd = "merge"
	case OperationRebase:
		subcmd = "rebase"
	case OperationCherryPick:
		subcmd = "cherry-pick"
	case OperationRevert:
		subcmd = "revert"
	default:
		return "", ErrNoInProgressOperation
	}

	emitPhase(ctx, fmt.Sprintf("Running git %s %s…", subcmd, flag))
	cmd := gitCommand(ctx, "git", subcmd, flag)
	cmd.Dir = cleanRoot
	cmd.Env = nonInteractiveGitEnv()
	out, runErr := observedCombinedOutput(ctx, cmd)
	text := strings.TrimSpace(string(bytes.TrimSpace(out)))
	if runErr != nil {
		if p := progressFrom(ctx); p != nil {
			p.RecordFailureDetails(text, runErr)
		}
		return text, runErr
	}
	return text, nil
}

func nonInteractiveGitEnv() []string {
	base := gitChildEnv()
	out := make([]string, 0, len(base)+4)
	for _, kv := range base {
		key := strings.ToUpper(strings.SplitN(kv, "=", 2)[0])
		switch key {
		case "GIT_EDITOR", "EDITOR", "VISUAL", "GIT_SEQUENCE_EDITOR":
			continue
		}
		out = append(out, kv)
	}
	return append(out, "GIT_EDITOR=:", "EDITOR=:", "VISUAL=:", "GIT_SEQUENCE_EDITOR=:")
}
