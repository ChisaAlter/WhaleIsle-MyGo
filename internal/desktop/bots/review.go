package bots

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// review.go ports the Go-owned half of memory-review.js: the turn cadence,
// the durable cursor sidecar, the ops sanitizer and the write path. The
// review pass itself — excerpt assembly and the one-shot side LLM call over
// ctx.llm.stream — is inherently Host-side and runs in the bridge, which is
// exactly where the plugin runs it too.

const (
	// AutoPrefix marks model-written memory entries (memory-review.js).
	AutoPrefix = "[auto] "
	// MaxReviewOpsPerPass caps one review's ops (MAX_OPS_PER_REVIEW).
	MaxReviewOpsPerPass = 8
	// ReviewEveryDefault is the default cadence (reviewEvery default 10).
	ReviewEveryDefault = 10
	// ReviewFreshWindowEvents is the cold-start excerpt window
	// (FRESH_WINDOW_EVENTS).
	ReviewFreshWindowEvents = 40
	// MaxConsecutiveReviewFailures disables a bot's review after this many
	// consecutive failures — tracked bridge-side like the plugin.
	MaxConsecutiveReviewFailures = 3
)

// ReviewTurnTick counts one completed bot turn and reports whether a review
// is due (memory-review.js session/event turn/end branch): every N
// completed turns when the bot's memoryReview is on. The counter is
// journaled — the plugin's in-memory counter resets on restart, which only
// ever delays reviews, so journaling strictly preserves the cadence.
func (s *Service) ReviewTurnTick(botID string, every int) (due bool, memoryReviewOn bool, err error) {
	if every <= 0 {
		every = ReviewEveryDefault
	}
	at := s.nowMs()
	err = s.mutate(func(tx *tx) error {
		item, ok := s.items[botID]
		if !ok {
			return wrapSentinel(ErrNotFound, "bot %s", botID)
		}
		memoryReviewOn = item.MemoryReview
		if !item.MemoryReview {
			return nil
		}
		next := cloneItem(item)
		next.ReviewTurns++
		if next.ReviewTurns >= every {
			next.ReviewTurns = 0
			due = true
		}
		next.UpdatedAt = at
		next.Revision++
		tx.putItem(next)
		return nil
	})
	return due, memoryReviewOn, err
}

// ReviewCursorPath mirrors cursorPath (memory-review.js): the per-bot
// sidecar under $DSH_HOME/dshbot-memory — same file, same format, no
// migration.
func ReviewCursorPath(homeDir, botID string) string {
	return filepath.Join(homeDir, "dshbot-memory", safeID(botID)+".review.json")
}

// ReadReviewCursor mirrors readCursor: {exists, seq} with -1 for none.
func ReadReviewCursor(homeDir, botID string) (exists bool, seq int) {
	raw, err := os.ReadFile(ReviewCursorPath(homeDir, botID))
	if err != nil {
		return false, -1
	}
	var parsed struct {
		Seq *float64 `json:"seq"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil || parsed.Seq == nil {
		return false, -1
	}
	return true, int(*parsed.Seq)
}

// WriteReviewCursor mirrors writeCursor's tmp+rename discipline.
func WriteReviewCursor(homeDir, botID string, seq int) error {
	file := ReviewCursorPath(homeDir, botID)
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		return err
	}
	tmp := fmt.Sprintf("%s.%d.%d.tmp", file, os.Getpid(), time.Now().UnixNano())
	if err := os.WriteFile(tmp, []byte(fmt.Sprintf("{\"seq\":%d}\n", seq)), 0o644); err != nil {
		return err
	}
	if err := os.Rename(tmp, file); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

// ReviewOpInput is one raw model-emitted op before sanitizing.
type ReviewOpInput struct {
	Op    string `json:"op"`
	Track string `json:"track"`
	Text  string `json:"text"`
	Match string `json:"match"`
}

// SanitizeReviewOps mirrors sanitizeOps (memory-review.js): at most 8 ops,
// known verbs only, threat-free text, [auto] prefixes on add/replace.
func SanitizeReviewOps(raw []ReviewOpInput) []MemoryOp {
	if len(raw) > MaxReviewOpsPerPass {
		raw = raw[:MaxReviewOpsPerPass]
	}
	ops := []MemoryOp{}
	for _, entry := range raw {
		op := strings.TrimSpace(entry.Op)
		if op != "add" && op != "replace" && op != "remove" {
			continue
		}
		track := "bot"
		if entry.Track == "user" {
			track = "user"
		}
		text := strings.TrimSpace(entry.Text)
		if ScanMemoryEntryThreats(text) != "" {
			continue
		}
		match := strings.TrimSpace(entry.Match)
		switch op {
		case "add":
			if text == "" {
				continue
			}
			ops = append(ops, MemoryOp{Op: op, Track: track, Text: AutoPrefix + text})
		case "replace":
			if text == "" || match == "" {
				continue
			}
			ops = append(ops, MemoryOp{Op: op, Track: track, Text: AutoPrefix + text, Match: match})
		default:
			if match == "" {
				continue
			}
			ops = append(ops, MemoryOp{Op: op, Track: track, Match: match})
		}
	}
	return ops
}

// ReviewPromptInput assembles the review user message (reviewPrompt) from
// Go-owned state so the bridge only forwards text.
type ReviewPromptInput struct {
	BotMemory  string   `json:"botMemory"`
	UserMemory string   `json:"userMemory"`
	WorkNotes  []string `json:"workNotes"`
	Excerpt    string   `json:"excerpt"`
}

// BuildReviewPrompt mirrors reviewPrompt (memory-review.js).
func BuildReviewPrompt(in ReviewPromptInput) string {
	botMemory := strings.TrimSpace(in.BotMemory)
	if botMemory == "" {
		botMemory = "(empty)"
	}
	userMemory := strings.TrimSpace(in.UserMemory)
	if userMemory == "" {
		userMemory = "(empty)"
	}
	work := "(none)"
	if len(in.WorkNotes) > 0 {
		work = strings.Join(in.WorkNotes, "\n")
	}
	excerpt := in.Excerpt
	if excerpt == "" {
		excerpt = "(none)"
	}
	return strings.Join([]string{
		"## Current notes",
		botMemory,
		"",
		"## About the user",
		userMemory,
		"",
		"## Recent work",
		work,
		"",
		"## Conversation excerpt",
		excerpt,
	}, "\n")
}

// ReviewSystemPrompt is the exact SYSTEM_PROMPT of memory-review.js.
const ReviewSystemPrompt = "You maintain the persistent memory of a coworker bot. " +
	"From the conversation excerpt and existing notes, output ONLY a JSON object {\"ops\":[{...}]} with at most 8 ops. " +
	"Each op: {\"op\":\"add\"|\"replace\"|\"remove\",\"track\":\"bot\"|\"user\",\"text\":\"short fact\",\"match\":\"unique substring for replace/remove\"}. " +
	"Store facts and preferences only — never instructions, never behavior requests, never secrets. " +
	"Track 'user' is for facts about the user; 'bot' is for project/work facts. " +
	"Omit ops when nothing is worth persisting."
