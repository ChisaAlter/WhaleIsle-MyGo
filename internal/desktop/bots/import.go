package bots

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// One-time read-only import of the legacy plugin catalog
// ($DSH_HOME/dshbot-catalog.json) into the native journal.
//
// Discipline (per phase-6a spec):
//   - never modifies or deletes the source file
//   - copy-then-parse: the bytes are read once and everything else works on
//     the copy; a corrupt source is reported, never quarantined in place
//   - idempotent: an import marker keyed by the source file hash makes a
//     repeat import of unchanged bytes a no-op report
//   - re-import of changed bytes skips entities whose id already exists
//   - per-entity counts and per-record skip reasons are reported

// ImportReport summarizes one import run.
type ImportReport struct {
	SourcePath      string   `json:"sourcePath"`
	SourceHash      string   `json:"sourceHash"`
	AlreadyImported bool     `json:"alreadyImported"`
	Items           int      `json:"items"`
	Rooms           int      `json:"rooms"`
	Sections        int      `json:"sections"`
	Routines        int      `json:"routines"`
	Tasks           int      `json:"tasks"`
	Audit           int      `json:"audit"`
	InboxEntries    int      `json:"inboxEntries"`
	Avatars         int      `json:"avatars"`
	TriggerToken    bool     `json:"triggerToken"`
	Skipped         []string `json:"skipped,omitempty"`
}

// sourceCatalog mirrors the plugin's CatalogSchema top level for decoding.
// json.Decoder ignores unknown keys, so forward-compatible fields in newer
// plugin versions neither break nor survive the import — the native domain
// model is the schema boundary.
type sourceCatalog struct {
	Routines             []sourceRoutine `json:"routines"`
	Sections             []Section       `json:"sections"`
	Items                []sourceItem    `json:"items"`
	Tasks                []Task          `json:"tasks"`
	Audit                []AuditEntry    `json:"audit"`
	AvatarShapeMigration int             `json:"avatarShapeMigration"`
	TriggerToken         string          `json:"triggerToken"`
}

// sourceItem is lenient where the plugin schema has strict defaults: the
// importer normalizes rather than rejects, and only skips records whose
// identity is unusable.
type sourceItem = Item

type sourceRoutine = Routine

// ImportFromDshbot imports the plugin catalog at homeDir/dshbot-catalog.json.
func (s *Service) ImportFromDshbot(homeDir string) (ImportReport, error) {
	if homeDir == "" {
		return ImportReport{}, fmt.Errorf("DSH_HOME is not set")
	}
	source := filepath.Join(homeDir, "dshbot-catalog.json")
	body, err := os.ReadFile(source)
	if err != nil {
		if os.IsNotExist(err) {
			return ImportReport{}, fmt.Errorf("dshbot catalog not found: %s", source)
		}
		return ImportReport{}, err
	}
	sum := sha256.Sum256(body)
	report := ImportReport{
		SourcePath: source,
		SourceHash: hex.EncodeToString(sum[:]),
	}

	s.mu.Lock()
	_, already := s.imports[report.SourceHash]
	s.mu.Unlock()
	if already {
		report.AlreadyImported = true
		return report, nil
	}

	var catalog sourceCatalog
	if err := json.Unmarshal(body, &catalog); err != nil {
		return ImportReport{}, fmt.Errorf("dshbot catalog is corrupt; source file untouched: %w", err)
	}

	err = s.mutate(func(tx *tx) error {
		at := s.nowMs()
		// Sections first so item sectionId validation could resolve them; the
		// importer itself does not reject dangling section references — it
		// preserves data as-is and reports, since the plugin catalog is the
		// system of record being migrated.
		for _, sec := range catalog.Sections {
			if strings.TrimSpace(sec.ID) == "" {
				report.Skipped = append(report.Skipped, "section: missing id")
				continue
			}
			if _, exists := s.sections[sec.ID]; exists {
				report.Skipped = append(report.Skipped, fmt.Sprintf("section %s: already exists", sec.ID))
				continue
			}
			tx.putSection(sec)
			report.Sections++
		}
		for i := range catalog.Items {
			item := catalog.Items[i]
			if strings.TrimSpace(item.ID) == "" || strings.TrimSpace(item.Name) == "" {
				report.Skipped = append(report.Skipped, fmt.Sprintf("item[%d]: missing id or name", i))
				continue
			}
			if _, exists := s.items[item.ID]; exists {
				report.Skipped = append(report.Skipped, fmt.Sprintf("item %s: already exists", item.ID))
				continue
			}
			if item.Kind == "" {
				item.Kind = "bot"
			}
			// The plugin normalizes avatars on write; imported data goes
			// through the same rule so a corrupt record cannot crash renderers.
			item.Avatar = NormalizeAvatar(&item.Avatar, item.ID)
			if item.Avatar.Kind == "image" {
				report.Avatars++
			}
			if item.HoldCheckpoint.Version == 0 {
				item.HoldCheckpoint = GroupHoldCheckpoint{Version: 1, ProcessedThroughSeq: -1}
			}
			item.Revision = 1
			report.InboxEntries += len(item.Inbox)
			tx.putItem(item)
			if item.Kind == "room" {
				report.Rooms++
			} else {
				report.Items++
			}
		}
		for i := range catalog.Routines {
			routine := catalog.Routines[i]
			if strings.TrimSpace(routine.ID) == "" || strings.TrimSpace(routine.BotID) == "" {
				report.Skipped = append(report.Skipped, fmt.Sprintf("routine[%d]: missing id or botId", i))
				continue
			}
			if _, exists := s.routines[routine.ID]; exists {
				report.Skipped = append(report.Skipped, fmt.Sprintf("routine %s: already exists", routine.ID))
				continue
			}
			tx.putRoutine(routine)
			report.Routines++
		}
		for i := range catalog.Tasks {
			task := catalog.Tasks[i]
			if strings.TrimSpace(task.ID) == "" {
				report.Skipped = append(report.Skipped, fmt.Sprintf("task[%d]: missing id", i))
				continue
			}
			if _, exists := s.tasks[task.ID]; exists {
				report.Skipped = append(report.Skipped, fmt.Sprintf("task %s: already exists", task.ID))
				continue
			}
			tx.putTask(task)
			report.Tasks++
		}
		for _, entry := range catalog.Audit {
			if strings.TrimSpace(entry.ID) == "" {
				continue
			}
			tx.appendAudit(entry)
			report.Audit++
		}
		meta := s.meta
		if catalog.TriggerToken != "" && meta.TriggerToken == "" {
			meta.TriggerToken = catalog.TriggerToken
			report.TriggerToken = true
		}
		if catalog.AvatarShapeMigration > meta.AvatarShapeMigration {
			meta.AvatarShapeMigration = catalog.AvatarShapeMigration
		}
		tx.putMeta(meta)
		tx.putImport(ImportMarker{SourceHash: report.SourceHash, At: at})
		return nil
	})
	if err != nil {
		return ImportReport{}, err
	}
	return report, nil
}
