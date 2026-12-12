package main

import (
	"testing"

	"github.com/egoist/mygo/ui"
	"whaleisle/internal/store/session"
	"whaleisle/internal/ui/composer"
)

func TestScheduleDraftPrefillOnlySettlesInTheOwnedConversation(t *testing.T) {
	for _, outcome := range []string{"selected", "destination-has-draft", "newer-gesture", "switched-host"} {
		t.Run(outcome, func(t *testing.T) {
			op, target, source := workspaceSessionOpenFixture()
			op.draftPrompt = "Workspace summary, weekdays at 09:00."
			s := op.state
			switch outcome {
			case "destination-has-draft":
				s.composerDrafts["created"] = composer.NewDraftState("other unsent draft")
			case "newer-gesture":
				s.workspaceSessionOpen.generation++
			case "switched-host":
				s.bootStatus.Generation++
			}
			selected := op.finish("created", nil)
			if source.Text != "original draft" || s.composerDrafts["source"] != source {
				t.Fatal("source draft lost or changed")
			}
			switch outcome {
			case "selected":
				d := s.composerDrafts["created"]
				if !selected || target.selected != "created" || d == nil || d.Text != op.draftPrompt || d.Sending {
					t.Fatalf("wrong destination draft after selection: %q %+v", target.selected, d)
				}
			case "destination-has-draft":
				if selected || s.composerDrafts["created"].Text != "other unsent draft" {
					t.Fatal("an existing destination draft was overwritten or selected")
				}
			default:
				if selected || s.composerDrafts["created"] != nil {
					t.Fatal("superseded operation seeded a draft")
				}
			}
		})
	}
}

func TestScheduleDraftPrefillAppendsToTheUnsentHomeDraft(t *testing.T) {
	store := session.New()
	store.Select("old-session")
	home := composer.NewDraftState("留用 🚀")
	home.Attachments = []session.ComposerAttachment{{Path: "retained.txt"}}
	home.Client.SetSelectionUTF16(0, 0)
	previous := composer.NewDraftState("previous conversation stays intact")
	s := &mainState{sessions: store, composerDrafts: map[string]*composer.DraftState{"": home, "old-session": previous}}
	const prompt = "A weekly review."
	if !s.stageWorkspaceHomePrompt(nil, store, prompt) || store.SelectedSessionID() != "" {
		t.Fatal("prefill did not reveal the local home draft")
	}
	if got := home.Text; got != "留用 🚀\n\n"+prompt || len(home.Attachments) != 1 || previous.Text != "previous conversation stays intact" {
		t.Fatalf("home or previous draft was overwritten: %q / %+v", got, previous)
	}
	if !home.Client.Undo() || home.Text != "留用 🚀" {
		t.Fatalf("template prefill is not a single undoable draft edit: %q", home.Text)
	}

	home.Client.SetMarkedText(&ui.TextInputRange{Start: 0, End: 0}, "拼", ui.TextInputRange{})
	before := home.Text
	if s.stageWorkspaceHomePrompt(nil, store, prompt) || home.Text != before {
		t.Fatal("prefill interrupted the existing IME composition")
	}
}
