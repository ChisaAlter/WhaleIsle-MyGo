package projectlegacy

import (
	"fmt"

	"strings"

	"whaleisle/internal/desktop/bots"
)

// MemoryImportReport describes one project memory import into a bot's notes.
type MemoryImportReport struct {
	LinesAdded     int    `json:"linesAdded"`
	LinesDropped   int    `json:"linesDropped"`   // threat-scanner rejections
	LinesTruncated int    `json:"linesTruncated"` // cap enforcement on the imported block
	AlreadyPresent bool   `json:"alreadyPresent,omitempty"`
	BlockHeader    string `json:"blockHeader"`
}

// MemoryTrackStore is the minimal whole-track CAS surface both memory
// backends expose: native WriteMemoryTrack and the plugin's memory/replace
// share the shape (read revisioned track, replace with CAS).
type MemoryTrackStore interface {
	// ReadBotTrack returns the bot memory track body and its CAS revision.
	// A missing track is an empty body with an empty revision, never an error.
	ReadBotTrack(botID string) (text string, revision string, err error)
	// ReplaceBotTrack writes the whole track with optimistic concurrency.
	ReplaceBotTrack(botID, text, expectedRevision string) error
}

// projectBlockHeader is the exact import marker; presence means this project
// was already imported into this bot.
func projectBlockHeader(projectTitle string) string {
	return "## 项目：" + strings.TrimSpace(projectTitle)
}

// memoryImportOrder fixes the file import sequence so the composed block is
// stable across runs.
var memoryImportOrder = []string{"notes.md", "decisions.md", "preferences.md", "charter.md"}

// ComposeMemoryBlock renders the import block from project memory materials.
// Every non-empty content line becomes one `- ` entry with its source file
// prefixed; heading markers are flattened (the memory track is a flat entry
// list, not a document). Lines the 6a threat scanner flags are dropped and
// counted — import never bypasses scan-on-write.
func ComposeMemoryBlock(projectTitle string, materials map[string]string) (block string, dropped int) {
	header := projectBlockHeader(projectTitle)
	var entries []string
	for _, file := range memoryImportOrder {
		text, ok := materials[file]
		if !ok {
			continue
		}
		for _, line := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
			line = strings.TrimSpace(line)
			if line == "" {
				continue
			}
			line = strings.TrimSpace(strings.TrimPrefix(line, "- "))
			line = strings.TrimLeft(line, "#")
			line = strings.TrimSpace(line)
			if line == "" {
				continue
			}
			entry := "【" + strings.TrimSuffix(file, ".md") + "】" + line
			if bots.ScanMemoryEntryThreats(entry) != "" {
				dropped++
				continue
			}
			entries = append(entries, entry)
		}
	}
	// research-hosts.txt is deliberately not imported: it is an access-control
	// list, not knowledge, and memory lines cannot carry its semantics.
	if len(entries) == 0 {
		return "", dropped
	}
	var b strings.Builder
	b.WriteString(header)
	b.WriteByte('\n')
	for _, entry := range entries {
		b.WriteString("- ")
		b.WriteString(entry)
		b.WriteByte('\n')
	}
	return b.String(), dropped
}

// mergeBlock append the block at the end of the existing track body.
func mergeBlock(existing, block string) string {
	existing = strings.TrimRight(existing, "\n")
	if existing == "" {
		return block
	}
	return existing + "\n\n" + block
}

// enforceCap drops the oldest imported lines (the top of the block, directly
// under the header) until the merged text fits the bot track cap. The user's
// pre-existing memory is never truncated by an import.
func enforceCap(existing, block string, cap int) (merged string, truncated int) {
	merged = mergeBlock(existing, block)
	for len(merged) > cap {
		lines := strings.Split(block, "\n")
		// lines[0] is the header; entries follow. Drop the first remaining entry.
		idx := -1
		for i := 1; i < len(lines); i++ {
			if strings.HasPrefix(lines[i], "- ") {
				idx = i
				break
			}
		}
		if idx == -1 {
			// Nothing left to drop: the existing memory alone exceeds the cap,
			// which is the user's own state, not the import's problem.
			return "", -1
		}
		lines = append(lines[:idx], lines[idx+1:]...)
		block = strings.Join(lines, "\n")
		truncated++
		merged = mergeBlock(existing, block)
	}
	return merged, truncated
}

// ImportProjectMemory appends the project's memory materials to the bot's
// memory notes track once per project per bot. Caps use the bot track limit
// of whichever backend the caller wired (DefaultBotMemoryLimit unless the
// deployment configures otherwise).
func ImportProjectMemory(store MemoryTrackStore, botID string, project Project, materials map[string]string, cap int) (MemoryImportReport, error) {
	report := MemoryImportReport{BlockHeader: projectBlockHeader(project.Title)}
	if store == nil {
		return report, fmt.Errorf("projectlegacy: memory store is unavailable")
	}
	text, revision, err := store.ReadBotTrack(botID)
	if err != nil {
		return report, err
	}
	if strings.Contains(text, report.BlockHeader) {
		report.AlreadyPresent = true
		return report, nil
	}
	block, dropped := ComposeMemoryBlock(project.Title, materials)
	report.LinesDropped = dropped
	if block == "" {
		return report, nil
	}
	report.LinesAdded = strings.Count(block, "\n- ")
	merged, truncated := enforceCap(text, block, cap)
	if truncated == -1 {
		return report, fmt.Errorf("projectlegacy: bot memory is already over the %d-character cap; import would not fit", cap)
	}
	report.LinesTruncated = truncated
	if truncated > 0 {
		report.LinesAdded = strings.Count(strings.SplitN(merged, report.BlockHeader, 2)[1], "\n- ")
	}
	if err := store.ReplaceBotTrack(botID, merged, revision); err != nil {
		return report, err
	}
	return report, nil
}
