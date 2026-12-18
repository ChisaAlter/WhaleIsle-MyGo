package bots

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
)

// Per-bot durable memory ported from vendor/dshbot/lib/memory.js and
// routine-notepad.js. Files keep the exact on-disk layout so no migration is
// needed: $HOME/dshbot-memory/<safeId>.md, <safeId>.user.md, and
// $HOME/dshbot-routine/<safeRoutineId>.md — entries are `- ` lines.

const (
	// MaxBotMemoryChars is the hard per-file cap (memory.js:11).
	MaxBotMemoryChars = 64_000
	// DefaultBotMemoryLimit / DefaultUserMemoryLimit are the configured caps
	// (memory.js:12-13).
	DefaultBotMemoryLimit  = 8_000
	DefaultUserMemoryLimit = 4_000
	// RoutineNotepadMaxChars caps one notepad (routine-notepad.js:16).
	RoutineNotepadMaxChars = 4_000
)

// MemoryError carries the plugin's stable error codes.
type MemoryError struct {
	Code string
	Msg  string
}

func (e *MemoryError) Error() string { return e.Msg }

// Memory error codes (memory.js MemoryError usages).
const (
	MemoryErrFull             = "MEMORY_FULL"
	MemoryErrRevisionMismatch = "MEMORY_REVISION_MISMATCH"
	MemoryErrOpInvalid        = "MEMORY_OP_INVALID"
	MemoryErrMatchNotFound    = "MEMORY_MATCH_NOT_FOUND"
	MemoryErrMatchAmbiguous   = "MEMORY_MATCH_AMBIGUOUS"
)

// ErrMemoryInactive refuses memory writes while the service is inactive. In
// phase 6a the legacy plugin owns the memory files; nothing outside tests may
// flip the gate.
var ErrMemoryInactive = errors.New("bots: memory service is inactive")

func memoryErrorf(code, format string, args ...any) *MemoryError {
	return &MemoryError{Code: code, Msg: fmt.Sprintf(format, args...)}
}

var safeIDPattern = regexp.MustCompile(`[^a-zA-Z0-9._-]`)

func safeID(id string) string {
	safe := safeIDPattern.ReplaceAllString(id, "_")
	if safe == "" {
		return "unknown"
	}
	return safe
}

// MemoryFilePath mirrors memoryFilePath (memory.js:136).
func MemoryFilePath(homeDir, botID, track string) string {
	suffix := ".md"
	if track == "user" {
		suffix = ".user.md"
	}
	return filepath.Join(homeDir, "dshbot-memory", safeID(botID)+suffix)
}

// NotepadFilePath mirrors notepadFilePath (routine-notepad.js:28).
func NotepadFilePath(homeDir, routineID string) string {
	return filepath.Join(homeDir, "dshbot-routine", safeID(routineID)+".md")
}

func memoryRevision(text string) string {
	sum := sha256.Sum256([]byte(text))
	return hex.EncodeToString(sum[:])
}

// MemoryTrackState is one track's raw text, parsed entries, and CAS revision
// (memory.js readMemoryTrack).
type MemoryTrackState struct {
	Entries  []string `json:"entries"`
	Text     string   `json:"text"`
	Revision string   `json:"revision"`
}

func readTrackByPath(file string) (MemoryTrackState, error) {
	body, err := os.ReadFile(file)
	if err != nil {
		if os.IsNotExist(err) {
			return MemoryTrackState{Text: "", Revision: memoryRevision("")}, nil
		}
		return MemoryTrackState{}, err
	}
	text := string(body)
	return MemoryTrackState{Entries: ParseMemoryEntries(text), Text: text, Revision: memoryRevision(text)}, nil
}

// writeTrackFile is the shared atomic write. Track/notepad limits are enforced
// by the callers before this point — mirroring the plugin, where the cap check
// lives next to the operation that knows the limit.
func writeTrackFile(file, body, expectedRevision string, current *MemoryTrackState) (MemoryTrackState, error) {
	state, err := func() (MemoryTrackState, error) {
		if current != nil {
			return *current, nil
		}
		return readTrackByPath(file)
	}()
	if err != nil {
		return MemoryTrackState{}, err
	}
	if expectedRevision != "" && expectedRevision != state.Revision {
		return MemoryTrackState{}, memoryErrorf(MemoryErrRevisionMismatch, "Bot memory changed. Refresh and try again.")
	}
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		return MemoryTrackState{}, err
	}
	if strings.TrimSpace(body) == "" {
		if err := os.Remove(file); err != nil && !os.IsNotExist(err) {
			return MemoryTrackState{}, err
		}
		return MemoryTrackState{Text: "", Revision: memoryRevision("")}, nil
	}
	tmp, err := os.CreateTemp(filepath.Dir(file), ".mem-*.tmp")
	if err != nil {
		return MemoryTrackState{}, err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if _, err := tmp.WriteString(body); err != nil {
		_ = tmp.Close()
		return MemoryTrackState{}, err
	}
	if err := tmp.Close(); err != nil {
		return MemoryTrackState{}, err
	}
	if err := os.Rename(tmpName, file); err != nil {
		return MemoryTrackState{}, err
	}
	return MemoryTrackState{Entries: ParseMemoryEntries(body), Text: body, Revision: memoryRevision(body)}, nil
}

// memoryMutationLocks serializes per-file mutation in-process, mirroring the
// plugin's memoryMutationLocks/notepadMutationLocks. The service mutex already
// serializes callers of the Service methods; this guard covers direct users.
var memoryMutationLocks sync.Map

func normalizeOpText(value string) string {
	text := strings.TrimSpace(value)
	fields := strings.Fields(text)
	return strings.Join(fields, " ")
}

func matchEntryIndex(entries []string, match, noun string) (int, error) {
	var hits []int
	for i, entry := range entries {
		if strings.Contains(entry, match) {
			hits = append(hits, i)
		}
	}
	if len(hits) == 0 {
		return 0, memoryErrorf(MemoryErrMatchNotFound, "No %s entry contains %q.", noun, match)
	}
	if len(hits) > 1 {
		return 0, memoryErrorf(MemoryErrMatchAmbiguous, "The match %q hits %d %s entries; provide a longer match.", match, len(hits), noun)
	}
	return hits[0], nil
}

// MemoryOp is one structured memory operation (memory.js applyMemoryOps).
type MemoryOp struct {
	Op    string `json:"op"` // add|replace|remove
	Track string `json:"track,omitempty"`
	Text  string `json:"text,omitempty"`
	Match string `json:"match,omitempty"`
}

// MemoryResult is the outcome of ApplyMemoryOps: applied count, skipped
// duplicates/threats, and the post-write snapshot of both tracks.
type MemoryResult struct {
	Applied  int                         `json:"applied"`
	Skipped  []string                    `json:"skipped"`
	Snapshot map[string]MemoryTrackState `json:"snapshot"`
}

func limitForTrack(limits map[string]int, track string) int {
	configured := limits[track]
	fallback := DefaultBotMemoryLimit
	if track == "user" {
		fallback = DefaultUserMemoryLimit
	}
	limit := fallback
	if configured > 0 {
		limit = configured
	}
	if limit > MaxBotMemoryChars {
		limit = MaxBotMemoryChars
	}
	return limit
}

// ApplyMemoryOps applies structured ops across both tracks
// (memory.js applyMemoryOps:279-341). Unlike the plugin — which scans memory
// entries only at prompt assembly — the notepad discipline of skipping
// threatening add/replace text on write is NOT applied to memory here either;
// the port keeps the plugin's exact asymmetry (scan-on-read for memory,
// scan-on-write for notepads).
func (s *Service) ApplyMemoryOps(homeDir, botID string, ops []MemoryOp, expectedRevisions map[string]string, limits map[string]int) (MemoryResult, error) {
	if homeDir == "" {
		return MemoryResult{}, fmt.Errorf("DSH_HOME is not set")
	}
	s.mu.Lock()
	active := s.active
	s.mu.Unlock()
	if !active {
		return MemoryResult{}, ErrMemoryInactive
	}
	key, err := filepath.Abs(MemoryFilePath(homeDir, botID, "bot"))
	if err != nil {
		return MemoryResult{}, err
	}
	if _, loaded := memoryMutationLocks.LoadOrStore(key, true); loaded {
		return MemoryResult{}, fmt.Errorf("memory mutation is already in progress; retry the operation")
	}
	defer memoryMutationLocks.Delete(key)

	result := MemoryResult{Snapshot: map[string]MemoryTrackState{}}
	grouped := map[string][]MemoryOp{"bot": nil, "user": nil}
	for _, op := range ops {
		track := "bot"
		if op.Track == "user" {
			track = "user"
		}
		switch op.Op {
		case "add", "replace", "remove":
		default:
			return MemoryResult{}, memoryErrorf(MemoryErrOpInvalid, "Unknown memory op %q.", op.Op)
		}
		grouped[track] = append(grouped[track], op)
	}
	for _, track := range []string{"bot", "user"} {
		file := MemoryFilePath(homeDir, botID, track)
		state, err := readTrackByPath(file)
		if err != nil {
			return MemoryResult{}, err
		}
		if expected := expectedRevisions[track]; expected != "" && expected != state.Revision {
			return MemoryResult{}, memoryErrorf(MemoryErrRevisionMismatch, "Bot memory changed. Refresh and try again.")
		}
		entries := append([]string(nil), state.Entries...)
		for _, op := range grouped[track] {
			if op.Op == "add" {
				text := normalizeOpText(op.Text)
				if text == "" {
					continue
				}
				if containsString(entries, text) {
					result.Skipped = append(result.Skipped, text)
					continue
				}
				entries = append(entries, text)
				result.Applied++
				continue
			}
			match := strings.TrimSpace(op.Match)
			if match == "" {
				return MemoryResult{}, memoryErrorf(MemoryErrMatchNotFound, "A match is required for replace and remove.")
			}
			index, err := matchEntryIndex(entries, match, "memory")
			if err != nil {
				return MemoryResult{}, err
			}
			if op.Op == "replace" {
				text := normalizeOpText(op.Text)
				if text == "" {
					return MemoryResult{}, memoryErrorf(MemoryErrOpInvalid, "Replacement text is empty.")
				}
				if containsString(entries, text) && entries[index] != text {
					result.Skipped = append(result.Skipped, text)
					continue
				}
				entries[index] = text
			} else {
				entries = append(entries[:index], entries[index+1:]...)
			}
			result.Applied++
		}
		if len(grouped[track]) == 0 {
			result.Snapshot[track] = state
			continue
		}
		body := serializeMemoryEntries(entries)
		limit := limitForTrack(limits, track)
		if len(body) > limit {
			return MemoryResult{}, memoryErrorf(MemoryErrFull,
				"Memory is full (%d/%d characters used). Remove or replace entries before adding more.", len(body), limit)
		}
		next, err := writeTrackFile(file, body, state.Revision, &state)
		if err != nil {
			return MemoryResult{}, err
		}
		result.Snapshot[track] = next
	}
	return result, nil
}

// ReadMemory reads both tracks of one bot. Reads are never gated: they do not
// conflict with the legacy writer.
func (s *Service) ReadMemory(homeDir, botID string) (map[string]MemoryTrackState, error) {
	if homeDir == "" {
		return nil, fmt.Errorf("DSH_HOME is not set")
	}
	out := map[string]MemoryTrackState{}
	for _, track := range []string{"bot", "user"} {
		state, err := readTrackByPath(MemoryFilePath(homeDir, botID, track))
		if err != nil {
			return nil, err
		}
		out[track] = state
	}
	return out, nil
}

// WriteMemoryTrack replaces one track's raw body atomically; empty removes the
// file (memory.js writeMemoryTrack).
func (s *Service) WriteMemoryTrack(homeDir, botID, track, text, expectedRevision string, limits map[string]int) (MemoryTrackState, error) {
	if homeDir == "" {
		return MemoryTrackState{}, fmt.Errorf("DSH_HOME is not set")
	}
	if track != "user" {
		track = "bot"
	}
	s.mu.Lock()
	active := s.active
	s.mu.Unlock()
	if !active {
		return MemoryTrackState{}, ErrMemoryInactive
	}
	limit := limitForTrack(limits, track)
	if len(text) > limit {
		return MemoryTrackState{}, memoryErrorf(MemoryErrFull,
			"Memory is full (%d/%d characters used). Remove or replace entries before adding more.", len(text), limit)
	}
	file := MemoryFilePath(homeDir, botID, track)
	key, err := filepath.Abs(file)
	if err != nil {
		return MemoryTrackState{}, err
	}
	if _, loaded := memoryMutationLocks.LoadOrStore(key, true); loaded {
		return MemoryTrackState{}, fmt.Errorf("memory mutation is already in progress; retry the operation")
	}
	defer memoryMutationLocks.Delete(key)
	return writeTrackFile(file, text, expectedRevision, nil)
}

// MemoryHit is one search result row, matching the pluginrpc wire shape.
type MemoryHit struct {
	Track string `json:"track,omitempty"`
	Text  string `json:"text"`
}

// SearchMemory is the native implementation of what MyGo already does as a
// local fallback (internal/desktop/pluginrpc/memory_search.go FilterLoadedMemory):
// case-insensitive substring over parsed entries of both tracks. The plugin's
// memory/search endpoint never existed in the carried version, so this IS the
// de-facto implementation, now first-class.
func SearchMemory(tracks map[string]MemoryTrackState, query string) []MemoryHit {
	needle := strings.ToLower(strings.TrimSpace(query))
	if needle == "" {
		return nil
	}
	var out []MemoryHit
	for _, track := range []string{"bot", "user"} {
		for _, entry := range tracks[track].Entries {
			if strings.TrimSpace(entry) == "" {
				continue
			}
			if strings.Contains(strings.ToLower(entry), needle) {
				out = append(out, MemoryHit{Track: track, Text: entry})
			}
		}
	}
	return out
}

// SanitizedMemorySnapshot is the frozen dual-track prompt snapshot
// (memory.js readMemorySnapshot): sanitized per entry for prompt assembly
// while the revision still identifies the raw file for editor CAS.
type SanitizedMemorySnapshot struct {
	Bot  MemoryTrackState `json:"bot"`
	User MemoryTrackState `json:"user"`
}

// ReadMemorySnapshot reads both tracks with per-entry sanitization.
func ReadMemorySnapshot(homeDir, botID string) (SanitizedMemorySnapshot, error) {
	var out SanitizedMemorySnapshot
	for _, track := range []string{"bot", "user"} {
		state, err := readTrackByPath(MemoryFilePath(homeDir, botID, track))
		if err != nil {
			return out, err
		}
		state.Text = SanitizeMemoryForPrompt(state.Text)
		state.Entries = nil
		if track == "user" {
			out.User = state
		} else {
			out.Bot = state
		}
	}
	return out, nil
}

// Notepad ops (routine-notepad.js). Threatening add/replace text is skipped on
// write, never stored — the asymmetry with memory is deliberate in the plugin.

// ApplyNotepadOps applies structured ops to one routine notepad.
func (s *Service) ApplyNotepadOps(homeDir, routineID string, ops []MemoryOp, expectedRevision string) (MemoryResult, error) {
	if homeDir == "" {
		return MemoryResult{}, fmt.Errorf("DSH_HOME is not set")
	}
	s.mu.Lock()
	active := s.active
	s.mu.Unlock()
	if !active {
		return MemoryResult{}, ErrMemoryInactive
	}
	file := NotepadFilePath(homeDir, routineID)
	key, err := filepath.Abs(file)
	if err != nil {
		return MemoryResult{}, err
	}
	if _, loaded := memoryMutationLocks.LoadOrStore(key, true); loaded {
		return MemoryResult{}, fmt.Errorf("notepad mutation is already in progress; retry the operation")
	}
	defer memoryMutationLocks.Delete(key)

	for _, op := range ops {
		switch op.Op {
		case "add", "replace", "remove":
		default:
			return MemoryResult{}, memoryErrorf(MemoryErrOpInvalid, "Unknown notepad op %q.", op.Op)
		}
	}
	state, err := readTrackByPath(file)
	if err != nil {
		return MemoryResult{}, err
	}
	if expectedRevision != "" && expectedRevision != state.Revision {
		return MemoryResult{}, memoryErrorf(MemoryErrRevisionMismatch, "Routine notepad changed. Refresh and try again.")
	}
	entries := append([]string(nil), state.Entries...)
	result := MemoryResult{Snapshot: map[string]MemoryTrackState{}}
	for _, op := range ops {
		if op.Op == "add" {
			text := normalizeOpText(op.Text)
			if text == "" {
				continue
			}
			if ScanMemoryEntryThreats(text) != "" || containsString(entries, text) {
				result.Skipped = append(result.Skipped, text)
				continue
			}
			entries = append(entries, text)
			result.Applied++
			continue
		}
		match := strings.TrimSpace(op.Match)
		if match == "" {
			return MemoryResult{}, memoryErrorf(MemoryErrMatchNotFound, "A match is required for replace and remove.")
		}
		index, err := matchEntryIndex(entries, match, "notepad")
		if err != nil {
			return MemoryResult{}, err
		}
		if op.Op == "replace" {
			text := normalizeOpText(op.Text)
			if text == "" {
				return MemoryResult{}, memoryErrorf(MemoryErrOpInvalid, "Replacement text is empty.")
			}
			if ScanMemoryEntryThreats(text) != "" || (containsString(entries, text) && entries[index] != text) {
				result.Skipped = append(result.Skipped, text)
				continue
			}
			entries[index] = text
		} else {
			entries = append(entries[:index], entries[index+1:]...)
		}
		result.Applied++
	}
	if len(ops) == 0 {
		result.Snapshot["notepad"] = state
		return result, nil
	}
	body := serializeMemoryEntries(entries)
	if len(body) > RoutineNotepadMaxChars {
		return MemoryResult{}, memoryErrorf(MemoryErrFull,
			"Routine notepad exceeds the %d-character limit. Remove or replace entries to free space.", RoutineNotepadMaxChars)
	}
	next, err := writeTrackFile(file, body, state.Revision, &state)
	if err != nil {
		return MemoryResult{}, err
	}
	result.Snapshot["notepad"] = next
	return result, nil
}

// ReadNotepad reads one routine notepad.
func (s *Service) ReadNotepad(homeDir, routineID string) (MemoryTrackState, error) {
	if homeDir == "" {
		return MemoryTrackState{}, fmt.Errorf("DSH_HOME is not set")
	}
	return readTrackByPath(NotepadFilePath(homeDir, routineID))
}

// DeleteNotepad removes a routine's notepad file (routine delete cascade,
// routine-notepad.js deleteRoutineNotepad).
func (s *Service) DeleteNotepad(homeDir, routineID string) error {
	if homeDir == "" {
		return nil
	}
	s.mu.Lock()
	active := s.active
	s.mu.Unlock()
	if !active {
		return ErrMemoryInactive
	}
	if err := os.Remove(NotepadFilePath(homeDir, routineID)); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}
