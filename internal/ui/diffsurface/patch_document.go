package diffsurface

import (
	"path"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"
)

type patchHunk struct {
	Index     int
	Header    string
	OldStart  int
	NewStart  int
	StartLine int
	EndLine   int
}

type patchFile struct {
	Path, Source string
	HeaderLines  []string
	Hunks        []patchHunk
	Binary       bool
	Deleted      bool
	Rows         []patchRow
	metricsReady bool
	splitColW    float32
	uniMinW      float32
	uniLines     []diffLine
}
type patchRow struct {
	Old, New, Meta       string
	OldNumber, NewNumber int
	JumpLine             int
}
type patchViewState struct {
	Split, Wrap bool
	Closed      map[string]bool
	// Folded marks a file's collapsed hunks by hunk index; a missing entry is an
	// expanded hunk, which is the default every patch opens with.
	Folded         map[string]map[int]bool
	source         string
	files          []patchFile
	list           *ui.ListState
	viewportW      float32
	layoutSeq      uint64
	cachedSeq      uint64
	cachedSig      uint64
	cachedSrc      string
	cachedSplit    bool
	cachedWrap     bool
	cachedItems    []patchListItem
	cachedMaxW     float32
	uiParseCalls   int
	uiMeasureCalls int
	uiBuildCalls   int
}

func (s *patchViewState) ensureList() *ui.ListState {
	if s.list == nil {
		s.list = &ui.ListState{}
	}
	return s.list
}

func (s *patchViewState) bumpLayout() {
	s.layoutSeq++
}

func (s *patchViewState) layoutSignature() uint64 {
	var sig uint64 = 14695981039346656037
	mix := func(v uint64) {
		sig ^= v
		sig *= 1099511628211
	}
	for i, f := range s.files {
		if s.Closed[f.Path] {
			mix(uint64(i+1)<<16 | 1)
		}
		for hunk, folded := range s.Folded[f.Path] {
			if folded {
				mix(uint64(i+1)<<32 | uint64(uint32(hunk))<<1 | 1)
			}
		}
	}
	return sig
}

func hasAnyClosedFile(m map[string]bool) bool {
	for _, v := range m {
		if v {
			return true
		}
	}
	return false
}

func hasAnyFoldedHunk(m map[string]map[int]bool) bool {
	for _, hunks := range m {
		for _, v := range hunks {
			if v {
				return true
			}
		}
	}
	return false
}

func (s *patchViewState) applyPrepared(pre *preparedPatchDoc) {
	if s == nil || pre == nil {
		return
	}
	if s.Closed == nil {
		s.Closed = map[string]bool{}
	}
	if s.Folded == nil {
		s.Folded = map[string]map[int]bool{}
	}
	if s.source != pre.source {
		s.source = pre.source
		s.files = pre.files
		keep := map[string]bool{}
		keepFolded := map[string]map[int]bool{}
		for _, file := range s.files {
			if s.Closed[file.Path] {
				keep[file.Path] = true
			}
			if hunks := s.Folded[file.Path]; len(hunks) > 0 {
				keepFolded[file.Path] = hunks
			}
		}
		s.Closed = keep
		s.Folded = keepFolded
		s.bumpLayout()
	}
	if !hasAnyClosedFile(s.Closed) && !hasAnyFoldedHunk(s.Folded) && pre.split == s.Split && pre.wrap == s.Wrap && pre.items != nil {
		s.cachedItems = pre.items
		s.cachedMaxW = pre.maxRowW
		s.cachedSrc = s.source
		s.cachedSplit = pre.split
		s.cachedWrap = pre.wrap
		s.cachedSeq = s.layoutSeq
		s.cachedSig = s.layoutSignature()
	}
}

func (s *patchViewState) update(source string) []patchFile {
	if s.Closed == nil {
		s.Closed = map[string]bool{}
	}
	if s.Folded == nil {
		s.Folded = map[string]map[int]bool{}
	}
	if s.source != source {
		if pre := lookupPrebuiltPatchDoc(source, s.Split, s.Wrap); pre != nil {
			s.applyPrepared(pre)
			return s.files
		}
		if pre := lookupPrebuiltPatchFiles(source); pre != nil {
			s.source = source
			s.files = pre.files
		} else {
			s.source = source
			s.uiParseCalls++
			files := parsePatchFiles(source)
			measurePatchFilesMetrics(files, &s.uiMeasureCalls)
			s.files = files
		}
		keep := map[string]bool{}
		keepFolded := map[string]map[int]bool{}
		for _, file := range s.files {
			keep[file.Path] = s.Closed[file.Path]
			if hunks := s.Folded[file.Path]; len(hunks) > 0 {
				keepFolded[file.Path] = hunks
			}
		}
		s.Closed = keep
		s.Folded = keepFolded
		s.bumpLayout()
	}
	return s.files
}

// foldedHunks is the collapse state of one file's hunks, created on demand.
func (s *patchViewState) foldedHunks(path string) map[int]bool {
	if s.Folded == nil {
		s.Folded = map[string]map[int]bool{}
	}
	hunks := s.Folded[path]
	if hunks == nil {
		hunks = map[int]bool{}
		s.Folded[path] = hunks
	}
	return hunks
}

// toggleHunk folds or unfolds one hunk of one file.
func (s *patchViewState) toggleHunk(path string, index int) {
	hunks := s.foldedHunks(path)
	hunks[index] = !hunks[index]
	s.bumpLayout()
}

// setAllHunks folds or unfolds every hunk of every visible file, the per-hunk
// counterpart of setAll.
func (s *patchViewState) setAllHunks(folded bool) {
	for _, file := range s.files {
		if !folded {
			delete(s.Folded, file.Path)
			continue
		}
		hunks := s.foldedHunks(file.Path)
		index := 0
		for _, row := range file.Rows {
			if !strings.HasPrefix(row.Meta, "@@") {
				continue
			}
			hunks[index] = true
			index++
		}
	}
	s.bumpLayout()
}
func (s *patchViewState) setAllClosed(closed bool) {
	for _, file := range s.files {
		if !closed {
			delete(s.Closed, file.Path)
			continue
		}
		s.Closed[file.Path] = true
	}
	s.bumpLayout()
}
func safePatchPath(p string) bool {
	if p == "" || p == "." || strings.HasPrefix(p, "/") || strings.ContainsAny(p, "\\\x00:") || path.Clean(p) != p || p == ".." || strings.HasPrefix(p, "../") {
		return false
	}
	for _, part := range strings.Split(p, "/") {
		if strings.EqualFold(part, ".git") {
			return false
		}
	}
	return true
}
func patchPath(raw string) string {
	if strings.HasPrefix(raw, "\"") {
		if decoded, err := strconv.Unquote(raw); err == nil {
			raw = decoded
		}
	} else if at := strings.IndexByte(raw, '\t'); at >= 0 {
		raw = raw[:at]
	}
	if raw == "/dev/null" {
		return ""
	}
	if strings.HasPrefix(raw, "a/") || strings.HasPrefix(raw, "b/") {
		return raw[2:]
	}
	return raw
}
func headerPath(line string) string {
	raw := strings.TrimPrefix(line, "diff --git ")
	if strings.HasPrefix(raw, "\"") {
		// Git C-quotes each path independently. Skip the first quoted token.
		escaped := false
		for i := 1; i < len(raw); i++ {
			if !escaped && raw[i] == '"' {
				return patchPath(strings.TrimSpace(raw[i+1:]))
			}
			if raw[i] == '\\' && !escaped {
				escaped = true
			} else {
				escaped = false
			}
		}
	}
	if at := strings.LastIndex(raw, " b/"); at >= 0 {
		return patchPath(raw[at+1:])
	}
	return ""
}
func parseHunkHeaderStarts(line string) (oldStart, newStart int, ok bool) {
	if !strings.HasPrefix(line, "@@ ") {
		return 0, 0, false
	}
	fields := strings.Fields(line)
	if len(fields) < 3 {
		return 0, 0, false
	}
	oldPart := strings.Split(strings.TrimPrefix(fields[1], "-"), ",")[0]
	newPart := strings.Split(strings.TrimPrefix(fields[2], "+"), ",")[0]
	oldStart, errOld := strconv.Atoi(oldPart)
	newStart, errNew := strconv.Atoi(newPart)
	if errOld != nil || errNew != nil {
		return 0, 0, false
	}
	return oldStart, newStart, true
}

// ExtractHunkPatch reconstructs a standalone unified diff patch containing
// file.HeaderLines and only the requested hunk so it can be applied via stdin.
func ExtractHunkPatch(file patchFile, hunkIndex int) (string, bool) {
	if file.Binary || hunkIndex < 0 || hunkIndex >= len(file.Hunks) || len(file.HeaderLines) == 0 {
		return "", false
	}
	hasOldHeader, hasNewHeader := false, false
	for _, line := range file.HeaderLines {
		if strings.HasPrefix(line, "--- ") {
			hasOldHeader = true
		} else if strings.HasPrefix(line, "+++ ") {
			hasNewHeader = true
		}
	}
	if !hasOldHeader || !hasNewHeader {
		return "", false
	}
	h := file.Hunks[hunkIndex]
	rawLines := strings.Split(strings.TrimSuffix(file.Source, "\n"), "\n")
	if h.StartLine < 0 || h.EndLine > len(rawLines) || h.StartLine >= h.EndLine {
		return "", false
	}
	out := make([]string, 0, len(file.HeaderLines)+(h.EndLine-h.StartLine))
	out = append(out, file.HeaderLines...)
	out = append(out, rawLines[h.StartLine:h.EndLine]...)
	return strings.Join(out, "\n") + "\n", true
}

func hunkJumpLine(file patchFile, hunkIndex int) int {
	if file.Binary || file.Deleted || hunkIndex < 0 || hunkIndex >= len(file.Hunks) {
		return 0
	}
	h := file.Hunks[hunkIndex]
	if h.NewStart > 0 {
		return h.NewStart
	}
	return 1
}

func parsePatchFiles(source string) []patchFile {
	var files []patchFile
	var lines []string
	flush := func() {
		if len(lines) == 0 {
			return
		}
		file := patchFile{Path: headerPath(lines[0]), Source: strings.Join(lines, "\n")}
		inHunk := false
		for i, line := range lines {
			if strings.HasPrefix(line, "@@") {
				if inHunk && len(file.Hunks) > 0 {
					file.Hunks[len(file.Hunks)-1].EndLine = i
				}
				inHunk = true
				oldStart, newStart, _ := parseHunkHeaderStarts(line)
				file.Hunks = append(file.Hunks, patchHunk{
					Index:     len(file.Hunks),
					Header:    line,
					OldStart:  oldStart,
					NewStart:  newStart,
					StartLine: i,
					EndLine:   len(lines),
				})
				continue
			}
			if inHunk {
				continue
			}
			file.HeaderLines = append(file.HeaderLines, line)
			switch {
			case strings.HasPrefix(line, "GIT binary patch"), strings.HasPrefix(line, "Binary files "):
				file.Binary = true
			case strings.HasPrefix(line, "--- "):
				if p := patchPath(line[4:]); p != "" {
					file.Path = p
				}
			case strings.HasPrefix(line, "+++ "):
				rawTarget := strings.TrimSpace(line[4:])
				if rawTarget == "/dev/null" {
					file.Deleted = true
				}
				if p := patchPath(line[4:]); p != "" {
					file.Path = p
				}
			case strings.HasPrefix(line, "rename to "):
				file.Path = literalPatchPath(strings.TrimPrefix(line, "rename to "))
			case strings.HasPrefix(line, "copy to "):
				file.Path = literalPatchPath(strings.TrimPrefix(line, "copy to "))
			}
		}
		file.Rows = splitPatchRows(file.Source)
		files = append(files, file)
	}
	for _, line := range strings.Split(strings.TrimSuffix(source, "\n"), "\n") {
		if strings.HasPrefix(line, "diff --git ") && len(lines) > 0 {
			flush()
			lines = nil
		}
		lines = append(lines, line)
	}
	if source != "" {
		flush()
	}
	return files
}
func splitPatchRows(source string) []patchRow {
	var rows []patchRow
	var removed, added []patchRow
	oldLine, newLine, hunkNewStart := 0, 0, 0
	inHunk := false
	flush := func() {
		n := len(removed)
		if len(added) > n {
			n = len(added)
		}
		for i := 0; i < n; i++ {
			var r patchRow
			if i < len(removed) {
				r.Old = removed[i].Old
				r.OldNumber = removed[i].OldNumber
				r.JumpLine = removed[i].JumpLine
			}
			if i < len(added) {
				r.New = added[i].New
				r.NewNumber = added[i].NewNumber
				r.JumpLine = added[i].NewNumber
			} else if len(added) > 0 {
				r.JumpLine = added[len(added)-1].NewNumber
			}
			rows = append(rows, r)
		}
		removed = nil
		added = nil
	}
	for _, line := range strings.Split(strings.TrimSuffix(source, "\n"), "\n") {
		if strings.HasPrefix(line, "@@ ") {
			flush()
			if os, ns, ok := parseHunkHeaderStarts(line); ok {
				oldLine, newLine, hunkNewStart = os, ns, ns
				inHunk = true
			}
			rows = append(rows, patchRow{Meta: line})
			continue
		}
		if !inHunk || line == "" || line[0] == '\\' {
			flush()
			rows = append(rows, patchRow{Meta: line})
			continue
		}
		switch line[0] {
		case '-':
			if len(added) > 0 {
				flush()
			}
			jump := newLine
			if jump <= 0 {
				jump = hunkNewStart
			}
			if jump <= 0 {
				jump = 1
			}
			removed = append(removed, patchRow{Old: line, OldNumber: oldLine, JumpLine: jump})
			oldLine++
		case '+':
			added = append(added, patchRow{New: line, NewNumber: newLine, JumpLine: newLine})
			newLine++
		case ' ':
			flush()
			rows = append(rows, patchRow{Old: line, New: line, OldNumber: oldLine, NewNumber: newLine, JumpLine: newLine})
			oldLine++
			newLine++
		default:
			flush()
			rows = append(rows, patchRow{Meta: line})
		}
	}
	flush()
	return rows
}

func literalPatchPath(raw string) string {
	if strings.HasPrefix(raw, "\"") {
		if decoded, err := strconv.Unquote(raw); err == nil {
			return decoded
		}
	}
	return raw
}
