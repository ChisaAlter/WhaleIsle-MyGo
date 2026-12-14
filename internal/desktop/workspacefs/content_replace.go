package workspacefs

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"unicode/utf8"
)

var (
	// ErrBatchReplaceEmpty is returned when a batch replace finds no eligible matches.
	ErrBatchReplaceEmpty = errors.New("workspacefs: no replacements to apply")
	// ErrBatchReplaceConflict is returned when a file changed on disk since the batch replace.
	ErrBatchReplaceConflict = errors.New("workspacefs: file changed since batch replace")
)

// ContentMatchKey returns the stable identity key ("rel:line:column") for one
// content search match occurrence.
func ContentMatchKey(rel string, line, col int) string {
	if col < 1 {
		col = 1
	}
	return fmt.Sprintf("%s:%d:%d", rel, line, col)
}

// TextReplacementSpan describes one replacement within a document, carrying
// both byte and rune offsets so callers can apply edits to strings or editors.
type TextReplacementSpan struct {
	ByteStart   int
	ByteEnd     int
	RuneStart   int
	RuneEnd     int
	Line        int
	Column      int
	Replacement string
}

// ComputeTextReplacements computes all non-overlapping replacements on text
// using the same line-oriented matcher semantics as content search.
// In regex mode, replacement templates expand capture groups ($1, ${name})
// via regexp.ExpandString.
func ComputeTextReplacements(text, query, replacement string, opts ContentSearchOptions, rel string, excludedHits map[string]bool) (string, []TextReplacementSpan, error) {
	if query == "" {
		return text, nil, nil
	}
	matcher, err := compileContentMatcher(query, opts.CaseSensitive, opts.WholeWord, opts.Regex)
	if err != nil {
		return text, nil, err
	}

	var out strings.Builder
	var spans []TextReplacementSpan
	lineNo := 0
	byteOffset := 0
	runeOffset := 0
	pos := 0
	n := len(text)

	for pos < n {
		lineNo++
		nl := strings.IndexByte(text[pos:], '\n')
		var rawLine, lineEnd string
		if nl < 0 {
			rawLine = text[pos:]
			lineEnd = ""
			pos = n
		} else {
			rawLine = text[pos : pos+nl]
			lineEnd = "\n"
			pos += nl + 1
		}
		if strings.HasSuffix(rawLine, "\r") {
			rawLine = rawLine[:len(rawLine)-1]
			lineEnd = "\r" + lineEnd
		}

		subs := matcher.findAllSubmatches(rawLine)
		if len(subs) == 0 {
			if out.Len() > 0 {
				out.WriteString(rawLine)
				out.WriteString(lineEnd)
			}
			byteOffset += len(rawLine) + len(lineEnd)
			runeOffset += utf8.RuneCountInString(rawLine) + utf8.RuneCountInString(lineEnd)
			continue
		}

		last := 0
		lineChanged := false
		for _, sub := range subs {
			start, end := sub[0], sub[1]
			col := utf8.RuneCountInString(rawLine[:start]) + 1
			if excludedHits != nil && excludedHits[ContentMatchKey(rel, lineNo, col)] {
				continue
			}
			rep := replacement
			if opts.Regex && matcher.re != nil {
				rep = string(matcher.re.ExpandString(nil, replacement, rawLine, sub))
			}
			if !lineChanged && out.Len() == 0 {
				out.Grow(len(text))
				out.WriteString(text[:byteOffset])
			}
			lineChanged = true
			out.WriteString(rawLine[last:start])
			out.WriteString(rep)
			last = end

			rStart := runeOffset + col - 1
			rEnd := runeOffset + utf8.RuneCountInString(rawLine[:end])
			spans = append(spans, TextReplacementSpan{
				ByteStart:   byteOffset + start,
				ByteEnd:     byteOffset + end,
				RuneStart:   rStart,
				RuneEnd:     rEnd,
				Line:        lineNo,
				Column:      col,
				Replacement: rep,
			})
		}
		if lineChanged {
			out.WriteString(rawLine[last:])
			out.WriteString(lineEnd)
		} else if out.Len() > 0 {
			out.WriteString(rawLine)
			out.WriteString(lineEnd)
		}

		byteOffset += len(rawLine) + len(lineEnd)
		runeOffset += utf8.RuneCountInString(rawLine) + utf8.RuneCountInString(lineEnd)
	}

	if len(spans) == 0 {
		return text, nil, nil
	}
	return out.String(), spans, nil
}

// ContentReplaceRequest configures a two-phase local cross-file batch replace.
type ContentReplaceRequest struct {
	Query        string
	Replacement  string
	Options      ContentSearchOptions
	OnlyPath     string          // optional: restrict replace to one relative file
	ExcludedHits map[string]bool // optional: ContentMatchKey(rel, line, col) entries to skip
	SkipPaths    map[string]bool // optional: relative paths to skip on disk (e.g. dirty tabs)
}

// ContentReplaceFilePlan holds the validated Phase 1 snapshot for one file.
type ContentReplaceFilePlan struct {
	Path         string
	OriginalText string
	NewText      string
	OriginalHash [32]byte
	NewHash      [32]byte
	MatchCount   int
}

// ContentReplacePlan is the Phase 1 output ready for atomic Phase 2 writes.
type ContentReplacePlan struct {
	Files           []ContentReplaceFilePlan
	TotalFiles      int
	TotalMatches    int
	SkippedPaths    []string
	SkippedReadOnly []string
}

// ContentReplaceFileRecord captures one file's pre/post hashes for single-step undo.
type ContentReplaceFileRecord struct {
	Path         string
	OriginalText string
	NewText      string
	OriginalHash [32]byte
	NewHash      [32]byte
	MatchCount   int
}

// ContentReplaceRecord is the session-level undo log for the most recent batch replace.
type ContentReplaceRecord struct {
	Root         string
	Files        []ContentReplaceFileRecord
	TotalMatches int
}

// ContentReplaceFileError records a per-file failure during replace or undo.
type ContentReplaceFileError struct {
	Path string
	Err  error
}

// ContentReplaceResult summarizes Phase 2 atomic writes and provides an undo record.
type ContentReplaceResult struct {
	ReplacedFiles   []ContentReplaceFileRecord
	SkippedPaths    []string
	SkippedReadOnly []string
	FailedFiles     []ContentReplaceFileError
	TotalMatches    int
	Record          *ContentReplaceRecord
}

// ContentUndoResult summarizes a single-step batch replace undo attempt.
type ContentUndoResult struct {
	RestoredFiles []ContentReplaceFileRecord
	ConflictPaths []string
	FailedFiles   []ContentReplaceFileError
}

// PlanLocalContentReplace runs Phase 1 of transactional batch replace: it scans
// eligible workspace files, validates path boundaries, UTF-8, non-binary, size
// limit, and write permissions, and builds immutable pre/post snapshots.
func PlanLocalContentReplace(ctx context.Context, root string, req ContentReplaceRequest) (*ContentReplacePlan, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if req.Query == "" {
		return &ContentReplacePlan{}, nil
	}
	if _, err := compileContentMatcher(req.Query, req.Options.CaseSensitive, req.Options.WholeWord, req.Options.Regex); err != nil {
		return nil, err
	}
	globFilter, err := CompileGlobFilter(req.Options.IncludeGlobs, req.Options.ExcludeGlobs)
	if err != nil {
		return nil, err
	}

	var candidates []string
	if req.OnlyPath != "" {
		if err := ValidateRelativePath(req.OnlyPath); err != nil {
			return nil, err
		}
		candidates = []string{req.OnlyPath}
	} else {
		candidates, err = walkLocalFilesForContent(ctx, root, req.Options, globFilter)
		if err != nil {
			return nil, err
		}
	}

	plan := &ContentReplacePlan{}
	for _, rel := range candidates {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if req.SkipPaths != nil && req.SkipPaths[rel] {
			plan.SkippedPaths = append(plan.SkippedPaths, rel)
			continue
		}
		if err := ValidateRelativePath(rel); err != nil {
			continue
		}
		full, err := JoinRoot(root, rel)
		if err != nil {
			continue
		}
		st, err := os.Stat(full)
		if err != nil || !st.Mode().IsRegular() || st.Size() <= 0 || st.Size() > ContentSearchMaxFileBytes {
			continue
		}
		if st.Mode().Perm()&0o200 == 0 {
			plan.SkippedReadOnly = append(plan.SkippedReadOnly, rel)
			continue
		}
		data, ok := readBoundedUTF8File(full, ContentSearchMaxFileBytes)
		if !ok {
			continue
		}
		original := string(data)
		newText, spans, err := ComputeTextReplacements(original, req.Query, req.Replacement, req.Options, rel, req.ExcludedHits)
		if err != nil {
			return nil, err
		}
		if len(spans) == 0 || newText == original {
			continue
		}
		plan.Files = append(plan.Files, ContentReplaceFilePlan{
			Path:         rel,
			OriginalText: original,
			NewText:      newText,
			OriginalHash: sha256.Sum256([]byte(original)),
			NewHash:      sha256.Sum256([]byte(newText)),
			MatchCount:   len(spans),
		})
		plan.TotalMatches += len(spans)
	}
	plan.TotalFiles = len(plan.Files)
	return plan, nil
}

// ApplyLocalContentReplace runs Phase 2 of transactional batch replace, writing
// each planned file atomically via BindTextWriter and SaveTextChecked.
func ApplyLocalContentReplace(ctx context.Context, root string, plan *ContentReplacePlan, write func(string, string) error) (ContentReplaceResult, error) {
	res := ContentReplaceResult{}
	if plan == nil {
		return res, nil
	}
	res.SkippedPaths = append(res.SkippedPaths, plan.SkippedPaths...)
	res.SkippedReadOnly = append(res.SkippedReadOnly, plan.SkippedReadOnly...)
	if len(plan.Files) == 0 {
		return res, nil
	}
	if write == nil {
		write = BindTextWriter(root, nil)
	}
	for _, f := range plan.Files {
		if err := ctx.Err(); err != nil {
			if len(res.ReplacedFiles) > 0 {
				res.Record = &ContentReplaceRecord{
					Root:         root,
					Files:        append([]ContentReplaceFileRecord(nil), res.ReplacedFiles...),
					TotalMatches: res.TotalMatches,
				}
			}
			return res, err
		}
		if err := SaveTextChecked(ctx, root, f.Path, f.OriginalText, f.NewText, write); err != nil {
			if ctx.Err() != nil {
				if len(res.ReplacedFiles) > 0 {
					res.Record = &ContentReplaceRecord{
						Root:         root,
						Files:        append([]ContentReplaceFileRecord(nil), res.ReplacedFiles...),
						TotalMatches: res.TotalMatches,
					}
				}
				return res, ctx.Err()
			}
			res.FailedFiles = append(res.FailedFiles, ContentReplaceFileError{Path: f.Path, Err: err})
			continue
		}
		rec := ContentReplaceFileRecord{
			Path:         f.Path,
			OriginalText: f.OriginalText,
			NewText:      f.NewText,
			OriginalHash: f.OriginalHash,
			NewHash:      f.NewHash,
			MatchCount:   f.MatchCount,
		}
		res.ReplacedFiles = append(res.ReplacedFiles, rec)
		res.TotalMatches += f.MatchCount
	}
	if len(res.ReplacedFiles) > 0 {
		res.Record = &ContentReplaceRecord{
			Root:         root,
			Files:        append([]ContentReplaceFileRecord(nil), res.ReplacedFiles...),
			TotalMatches: res.TotalMatches,
		}
	}
	return res, nil
}

// ExecuteLocalContentReplace runs Phase 1 planning followed by Phase 2 atomic writes.
func ExecuteLocalContentReplace(ctx context.Context, root string, req ContentReplaceRequest, write func(string, string) error) (ContentReplaceResult, error) {
	plan, err := PlanLocalContentReplace(ctx, root, req)
	if err != nil {
		return ContentReplaceResult{}, err
	}
	return ApplyLocalContentReplace(ctx, root, plan, write)
}

// UndoLocalContentReplace reverts the most recent local batch replace. Before
// restoring each file, it verifies that the current disk content hash still
// matches the post-replace snapshot; externally modified files are skipped and
// reported in ConflictPaths.
func UndoLocalContentReplace(ctx context.Context, record *ContentReplaceRecord, write func(string, string) error) (ContentUndoResult, error) {
	res := ContentUndoResult{}
	if record == nil || len(record.Files) == 0 {
		return res, nil
	}
	if write == nil {
		write = BindTextWriter(record.Root, nil)
	}
	for _, f := range record.Files {
		if err := ctx.Err(); err != nil {
			return res, err
		}
		full, err := JoinRoot(record.Root, f.Path)
		if err != nil {
			res.FailedFiles = append(res.FailedFiles, ContentReplaceFileError{Path: f.Path, Err: err})
			continue
		}
		current, err := ReadFileText(full, ContentSearchMaxFileBytes)
		if err != nil {
			res.FailedFiles = append(res.FailedFiles, ContentReplaceFileError{Path: f.Path, Err: err})
			continue
		}
		if sha256.Sum256([]byte(current.Text)) != f.NewHash || current.Text != f.NewText {
			res.ConflictPaths = append(res.ConflictPaths, f.Path)
			continue
		}
		if err := SaveTextChecked(ctx, record.Root, f.Path, f.NewText, f.OriginalText, write); err != nil {
			var conflict *SaveConflictError
			if errors.As(err, &conflict) {
				res.ConflictPaths = append(res.ConflictPaths, f.Path)
				continue
			}
			if ctx.Err() != nil {
				return res, ctx.Err()
			}
			res.FailedFiles = append(res.FailedFiles, ContentReplaceFileError{Path: f.Path, Err: err})
			continue
		}
		res.RestoredFiles = append(res.RestoredFiles, f)
	}
	return res, nil
}

func readBoundedUTF8File(full string, limit int64) ([]byte, bool) {
	f, err := os.Open(full)
	if err != nil {
		return nil, false
	}
	defer f.Close()
	fst, err := f.Stat()
	if err != nil || !fst.Mode().IsRegular() || fst.Size() <= 0 || fst.Size() > limit {
		return nil, false
	}
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil || int64(len(data)) > limit {
		return nil, false
	}
	if bytesContainsNUL(data) || !utf8.Valid(data) {
		return nil, false
	}
	return data, true
}

// ContentReplaceOpKind identifies the type of background batch replace operation.
type ContentReplaceOpKind uint8

const (
	ContentReplaceOpNone ContentReplaceOpKind = iota
	ContentReplaceOpApply
	ContentReplaceOpUndo
)

// ContentReplaceSnapshot is an immutable, lock-free view published by ContentReplaceRunner.
type ContentReplaceSnapshot struct {
	Generation        uint64
	Kind              ContentReplaceOpKind
	Busy              bool
	Done              bool
	ReplaceRes        ContentReplaceResult
	UndoRes           ContentUndoResult
	DirtyDraftApplied int
	Err               error
}

// ContentReplaceRunner executes local batch replace and undo operations on a
// background goroutine and publishes immutable snapshots via atomic.Pointer.
type ContentReplaceRunner struct {
	mu         sync.Mutex
	published  atomic.Pointer[ContentReplaceSnapshot]
	cancel     context.CancelFunc
	generation uint64
	consumed   uint64
}

// View returns the latest published immutable snapshot without locking.
func (r *ContentReplaceRunner) View() ContentReplaceSnapshot {
	if r == nil {
		return ContentReplaceSnapshot{}
	}
	if snap := r.published.Load(); snap != nil {
		return *snap
	}
	return ContentReplaceSnapshot{}
}

// Cancel stops any in-flight batch replace or undo operation and clears pending state.
func (r *ContentReplaceRunner) Cancel() {
	if r == nil {
		return
	}
	r.mu.Lock()
	if r.cancel != nil {
		r.cancel()
		r.cancel = nil
	}
	r.generation++
	gen := r.generation
	r.consumed = gen
	snap := ContentReplaceSnapshot{Generation: gen}
	r.published.Store(&snap)
	r.mu.Unlock()
}

// StartReplace runs ExecuteLocalContentReplace on a background goroutine.
func (r *ContentReplaceRunner) StartReplace(root string, req ContentReplaceRequest, write func(string, string) error, dirtyDraftApplied int, notify func()) {
	r.mu.Lock()
	if r.cancel != nil {
		r.cancel()
	}
	r.generation++
	gen := r.generation
	ctx, cancel := context.WithCancel(context.Background())
	r.cancel = cancel
	busySnap := ContentReplaceSnapshot{
		Generation:        gen,
		Kind:              ContentReplaceOpApply,
		Busy:              true,
		DirtyDraftApplied: dirtyDraftApplied,
	}
	r.published.Store(&busySnap)
	r.mu.Unlock()

	go func() {
		defer cancel()
		res, err := ExecuteLocalContentReplace(ctx, root, req, write)
		r.mu.Lock()
		if r.generation != gen {
			r.mu.Unlock()
			return
		}
		r.cancel = nil
		doneSnap := ContentReplaceSnapshot{
			Generation:        gen,
			Kind:              ContentReplaceOpApply,
			Done:              true,
			ReplaceRes:        res,
			DirtyDraftApplied: dirtyDraftApplied,
			Err:               err,
		}
		r.published.Store(&doneSnap)
		r.mu.Unlock()
		if notify != nil {
			notify()
		}
	}()
}

// StartUndo runs UndoLocalContentReplace on a background goroutine.
func (r *ContentReplaceRunner) StartUndo(record *ContentReplaceRecord, write func(string, string) error, notify func()) {
	r.mu.Lock()
	if r.cancel != nil {
		r.cancel()
	}
	r.generation++
	gen := r.generation
	ctx, cancel := context.WithCancel(context.Background())
	r.cancel = cancel
	busySnap := ContentReplaceSnapshot{
		Generation: gen,
		Kind:       ContentReplaceOpUndo,
		Busy:       true,
	}
	r.published.Store(&busySnap)
	r.mu.Unlock()

	go func() {
		defer cancel()
		res, err := UndoLocalContentReplace(ctx, record, write)
		r.mu.Lock()
		if r.generation != gen {
			r.mu.Unlock()
			return
		}
		r.cancel = nil
		doneSnap := ContentReplaceSnapshot{
			Generation: gen,
			Kind:       ContentReplaceOpUndo,
			Done:       true,
			UndoRes:    res,
			Err:        err,
		}
		r.published.Store(&doneSnap)
		r.mu.Unlock()
		if notify != nil {
			notify()
		}
	}()
}

// ConsumeDone returns the completed snapshot once per generation.
func (r *ContentReplaceRunner) ConsumeDone() (ContentReplaceSnapshot, bool) {
	if r == nil {
		return ContentReplaceSnapshot{}, false
	}
	snap := r.View()
	if !snap.Done {
		return ContentReplaceSnapshot{}, false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if snap.Generation <= r.consumed {
		return ContentReplaceSnapshot{}, false
	}
	r.consumed = snap.Generation
	return snap, true
}
