package agents

import (
	"testing"

	"whaleisle/internal/store/session"
	"whaleisle/internal/ui/composer"
)

func TestChildStopModelIsolatesSubagentMessages(t *testing.T) {
	draft := composer.NewDraftState("")
	parentMsgs := []session.Message{
		{Kind: session.MessageKindText, Role: "user", Body: "parent prompt"},
	}
	childMsgs := []session.Message{
		{Kind: session.MessageKindText, Role: "user", Body: "child prompt"},
	}
	m := Model{
		Snapshot: session.ViewState{
			SelectedID: "parent-session",
			Messages:   parentMsgs,
		},
	}
	v := session.AgentNavigationView{
		Address:  session.AgentSessionAddress{ChildSessionID: "child-session"},
		Messages: childMsgs,
	}

	got := childStopModel(m, v, draft)
	if len(got.Snapshot.Messages) != 1 || got.Snapshot.Messages[0].Body != "child prompt" {
		t.Fatalf("childStopModel messages = %+v, want isolated child prompt", got.Snapshot.Messages)
	}
}
