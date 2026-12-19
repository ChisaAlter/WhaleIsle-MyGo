package composer

import (
	"fmt"
	"strings"
	"testing"
	"whaleisle/internal/dsh"
	"whaleisle/internal/store/session"
	"whaleisle/internal/ui/i18n"
)

func TestReferenceCanonicalIdentity(t *testing.T) {
	one, two := `@[same title](dsh-session:ImEi)`, `@[same title](dsh-session:ImIi)`
	m := Model{OnSearchReferences: func(q string, quoted bool) []session.ReferenceCandidate {
		return []session.ReferenceCandidate{
			{Kind: "session", Label: "same title", SessionID: "a", Mention: one}, {Kind: "session", Label: "same title", SessionID: "b", Mention: two},
			{Kind: "file", Path: "my file.txt"}, {Kind: "directory", Path: "my folder"},
		}
	}}
	got := buildSuggestItems(&m, SuggestMention, "")
	if len(got) != 4 || got[0].insert != one+" " || got[1].insert != two+" " || got[0].sub == got[1].sub || got[2].insert != `@"my file.txt" ` || got[3].insert != `@"my folder/" ` || got[3].drill != `@"my folder/` {
		t.Fatalf("%+v", got)
	}
	tags := ParseDraftMentions("read " + one + ` and @"my file.txt" now`)
	if len(tags) != 2 || tags[0].Text != one || tags[0].Kind != DraftMentionSession || tags[1].Text != `@"my file.txt"` {
		t.Fatalf("%+v", tags)
	}
	if ChipLabel(tags[0]) != "session @same title" {
		t.Fatal(ChipLabel(tags[0]))
	}
	if RemoveDraftMention("read "+one+` and @"my file.txt" now`, tags[1]) != "read "+one+" and now" {
		t.Fatal("partial quoted removal")
	}
}

// A scrollable candidate list must not discard session rows after file hits.
func TestReferenceCandidatesRemainReachableAfterFiles(t *testing.T) {
	candidates := make([]session.ReferenceCandidate, 0, 10)
	for i := 0; i < 9; i++ {
		candidates = append(candidates, session.ReferenceCandidate{Kind: "file", Path: fmt.Sprintf("file-%d.txt", i)})
	}
	mention := "@[same title](dsh-session:ImEi)"
	candidates = append(candidates, session.ReferenceCandidate{Kind: "session", Label: "same title", SessionID: "a", Mention: mention})
	m := Model{OnSearchReferences: func(string, bool) []session.ReferenceCandidate { return candidates }}
	got := buildSuggestItems(&m, SuggestMention, "")
	if len(got) != 10 || got[9].insert != mention+" " {
		t.Fatalf("session candidate truncated: %+v", got)
	}
}

func TestReferenceMentionScrubsRawSessionIDsAndFileCommandHasDescription(t *testing.T) {
	prev := i18n.Locale()
	t.Cleanup(func() { i18n.SetLocale(prev) })
	i18n.SetLocale(i18n.LocaleZH)

	m := Model{OnSearchReferences: func(string, bool) []session.ReferenceCandidate {
		return []session.ReferenceCandidate{
			{
				Kind:      "session",
				Label:     "session-whale-57ae1234",
				SessionID: "session-whale-57ae1234",
				Cwd:       `C:\Users\tester\AppData\Local\Temp\qa\dsh-home`,
				Mention:   "@[鲸鱼娘](dsh-session:whale)",
			},
			{
				Kind:      "session",
				Label:     "session-6457abcd",
				SessionID: "session-6457abcd",
				Cwd:       `C:\AI\WhaleIsle-QA-Project`,
				Mention:   "@[新会话](dsh-session:6457)",
			},
		}
	}}
	got := buildSuggestItems(&m, SuggestMention, "")
	if len(got) != 2 {
		t.Fatalf("got=%+v", got)
	}
	if got[0].label != "鲸鱼娘" || strings.Contains(got[0].sub, "session-whale-") || strings.Contains(got[0].sub, "Temp") || strings.Contains(got[0].sub, "dsh-home") {
		t.Fatalf("whale mention leaked raw internals: %+v", got[0])
	}
	if got[1].label != "新会话" || !strings.Contains(got[1].sub, "WhaleIsle-QA-Project") || strings.Contains(got[1].sub, "session-6457") {
		t.Fatalf("session mention formatting unexpected: %+v", got[1])
	}

	slashRows, err := nativeSlashCatalog(&Model{
		Snapshot: session.ViewState{
			ClientReady:        true,
			SelectedID:         "s1",
			SlashCommandsKnown: true,
			NativeContributions: dsh.NativeContributions{
				Known:       true,
				FileCommand: true,
			},
		},
		OnNativeCommandAction: func(NativeCommandOwner, string) bool { return true },
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(slashRows) != 1 || slashRows[0].Line != "/file" || strings.TrimSpace(slashRows[0].Description) == "" {
		t.Fatalf("/file slash command missing description: %+v", slashRows)
	}
}
