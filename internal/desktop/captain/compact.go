package captain

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
)

// compact.go rewrites the append-only captain journal once it grows past the
// thresholds below. While item.event, receipt, decision, and unknown records
// (plus unknown fields on any record) are preserved verbatim, repeated
// execution and worktree.cleanup updates for the same dispatchId are
// deduplicated to their latest snapshot while preserving execOrder.

var (
	// compactBytesThreshold triggers compaction past 4 MiB of journal.
	compactBytesThreshold int64 = 4 << 20
	// compactRecordsThreshold triggers compaction past 10k records.
	compactRecordsThreshold = 10_000
)

type compactRecordProbe struct {
	Type      string `json:"type"`
	Execution *struct {
		DispatchID string `json:"dispatchId"`
	} `json:"execution"`
	Cleanup *struct {
		DispatchID string `json:"dispatchId"`
	} `json:"cleanup"`
}

// buildCompactedFile streams srcPath in two lightweight passes and writes a
// compacted NDJSON file to a same-directory temp file, fsyncs, and closes it.
// Pass 1 records the latest raw line per execution/cleanup dispatchId; Pass 2
// writes all item.event, receipt, decision, and unknown lines verbatim and
// emits each execution/cleanup once at its first-seen position with its latest
// raw line so execOrder and unknown fields survive identically.
func buildCompactedFile(srcPath string) (string, int, error) {
	latestExec := map[string][]byte{}
	latestCleanup := map[string][]byte{}

	if err := scanJournalLines(srcPath, func(trimmed []byte) error {
		var probe compactRecordProbe
		if err := json.Unmarshal(trimmed, &probe); err != nil {
			return err
		}
		switch probe.Type {
		case "execution":
			if probe.Execution != nil && probe.Execution.DispatchID != "" {
				latestExec[probe.Execution.DispatchID] = bytes.Clone(trimmed)
			}
		case "worktree.cleanup":
			if probe.Cleanup != nil && probe.Cleanup.DispatchID != "" {
				latestCleanup[probe.Cleanup.DispatchID] = bytes.Clone(trimmed)
			}
		}
		return nil
	}); err != nil {
		return "", 0, err
	}

	dir := filepath.Dir(srcPath)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", 0, err
	}
	tmpFile, err := os.CreateTemp(dir, ".captain-compact-*.tmp")
	if err != nil {
		return "", 0, err
	}
	tmpPath := tmpFile.Name()
	cleanupTmp := true
	defer func() {
		if cleanupTmp {
			_ = os.Remove(tmpPath)
		}
	}()

	bw := bufio.NewWriterSize(tmpFile, 64*1024)
	emittedExec := map[string]bool{}
	emittedCleanup := map[string]bool{}
	count := 0

	if err := scanJournalLines(srcPath, func(trimmed []byte) error {
		var probe compactRecordProbe
		if err := json.Unmarshal(trimmed, &probe); err != nil {
			return err
		}
		out := trimmed
		switch probe.Type {
		case "execution":
			if probe.Execution != nil && probe.Execution.DispatchID != "" {
				id := probe.Execution.DispatchID
				if emittedExec[id] {
					return nil
				}
				emittedExec[id] = true
				out = latestExec[id]
			}
		case "worktree.cleanup":
			if probe.Cleanup != nil && probe.Cleanup.DispatchID != "" {
				id := probe.Cleanup.DispatchID
				if emittedCleanup[id] {
					return nil
				}
				emittedCleanup[id] = true
				out = latestCleanup[id]
			}
		}
		if _, err := bw.Write(out); err != nil {
			return err
		}
		if err := bw.WriteByte('\n'); err != nil {
			return err
		}
		count++
		return nil
	}); err != nil {
		_ = tmpFile.Close()
		return "", 0, err
	}

	if err := bw.Flush(); err != nil {
		_ = tmpFile.Close()
		return "", 0, err
	}
	if err := tmpFile.Sync(); err != nil {
		_ = tmpFile.Close()
		return "", 0, err
	}
	if err := tmpFile.Close(); err != nil {
		return "", 0, err
	}
	cleanupTmp = false
	return tmpPath, count, nil
}

func scanJournalLines(path string, fn func(trimmed []byte) error) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	r := bufio.NewReaderSize(f, 64*1024)
	for {
		raw, readErr := r.ReadBytes('\n')
		trimmed := bytes.TrimSpace(raw)
		if len(trimmed) > 0 {
			if err := fn(trimmed); err != nil {
				return err
			}
		}
		if readErr == io.EOF {
			return nil
		}
		if readErr != nil {
			return readErr
		}
	}
}

// compactLocked runs compaction while the caller already holds s.mu.
func (s *Service) compactLocked() error {
	if err := s.verifyDiskLocked(); err != nil {
		return err
	}
	if !s.diskExists {
		s.needsCompact.Store(false)
		return nil
	}
	tmpPath, count, err := buildCompactedFile(s.path)
	if err != nil {
		return err
	}
	defer os.Remove(tmpPath)
	if err := s.verifyDiskLocked(); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, s.path); err != nil {
		return err
	}
	info, err := os.Stat(s.path)
	if err != nil {
		return err
	}
	s.recordDiskStateLocked(info)
	s.diskEndsNewline = true
	s.recordCount = count
	s.needsCompact.Store(false)
	return nil
}

// compactThreePhase performs compaction with serialization and temp-file I/O
// outside s.mu so concurrent readers are not stalled. If another commit lands
// mid-compaction, it returns (true, nil) so callers can either retry or defer.
func (s *Service) compactThreePhase() (raced bool, err error) {
	s.mu.Lock()
	if err := s.verifyDiskLocked(); err != nil {
		s.mu.Unlock()
		return false, err
	}
	if !s.diskExists {
		s.needsCompact.Store(false)
		s.mu.Unlock()
		return false, nil
	}
	snapSeq := s.commitSeq
	srcPath := s.path
	s.mu.Unlock()

	tmpPath, count, err := buildCompactedFile(srcPath)
	if err != nil {
		return false, err
	}
	defer os.Remove(tmpPath)

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.commitSeq != snapSeq {
		return true, nil
	}
	if err := s.verifyDiskLocked(); err != nil {
		return false, err
	}
	if err := os.Rename(tmpPath, s.path); err != nil {
		return false, err
	}
	info, err := os.Stat(s.path)
	if err != nil {
		return false, err
	}
	s.recordDiskStateLocked(info)
	s.diskEndsNewline = true
	s.recordCount = count
	s.needsCompact.Store(false)
	return false, nil
}

// maybeCompact runs compaction outside s.mu when a threshold was exceeded.
// Compaction failure is non-fatal by design: the journal stays correct
// append-only, and a future mutation retries.
func (s *Service) maybeCompact() {
	if !s.needsCompact.Load() {
		return
	}
	if !s.compacting.CompareAndSwap(false, true) {
		return
	}
	defer s.compacting.Store(false)

	s.mu.Lock()
	overThreshold := s.diskExists && (s.diskSize >= compactBytesThreshold || s.recordCount >= compactRecordsThreshold)
	if !overThreshold {
		s.needsCompact.Store(false)
		s.mu.Unlock()
		return
	}
	s.mu.Unlock()

	_, _ = s.compactThreePhase()
}

// Compact forces one compaction pass; exported for tests and ops.
func (s *Service) Compact() error {
	raced, err := s.compactThreePhase()
	if err != nil {
		return err
	}
	if !raced {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.compactLocked()
}
