package chat

import (
	"testing"

	"github.com/egoist/mygo/ui"

	"whaleisle/internal/store/session"
	"whaleisle/internal/ui/i18n"
)

func TestChatCodeBlockToolbarPlumbingAndStreamingGate(t *testing.T) {
	var sentLang, sentCode string
	var savedLang, savedCode string
	streaming := false
	list := &ui.ListState{}

	tt := ui.NewTester(func(c *ui.Context) {
		snap := session.ViewState{
			SelectedID: "s1",
			Messages: []session.Message{
				{
					ID:        "m1",
					Seq:       1,
					Role:      "assistant",
					Body:      "Run this:\n\n```bash\ngo test ./...\n```",
					Streaming: streaming,
				},
			},
		}
		View(c, Model{
			Snapshot:                  snap,
			List:                      list,
			ContentWidth:              640,
			OnSendCodeBlockToTerminal: func(lang, code string) { sentLang, sentCode = lang, code },
			OnSaveCodeBlock:           func(lang, code string) { savedLang, savedCode = lang, code },
		})
	}, 720, 480)

	sendLabel := i18n.T(i18n.KeyMarkdownSendToTerminal)
	saveLabel := i18n.T(i18n.KeyMarkdownSaveCode)

	if _, ok := tt.Find(sendLabel); !ok {
		t.Fatalf("settled chat codeblock missing %q button", sendLabel)
	}
	if _, ok := tt.Find(saveLabel); !ok {
		t.Fatalf("settled chat codeblock missing %q button", saveLabel)
	}
	if err := tt.Click(sendLabel); err != nil {
		t.Fatal(err)
	}
	if sentLang != "bash" || sentCode != "go test ./...\n" {
		t.Fatalf("OnSendCodeBlockToTerminal got (%q, %q)", sentLang, sentCode)
	}
	if err := tt.Click(saveLabel); err != nil {
		t.Fatal(err)
	}
	if savedLang != "bash" || savedCode != "go test ./...\n" {
		t.Fatalf("OnSaveCodeBlock got (%q, %q)", savedLang, savedCode)
	}

	streaming = true
	tt.Frame()
	if _, ok := tt.Find(sendLabel); ok {
		t.Fatalf("streaming chat codeblock must hide %q button", sendLabel)
	}
	if _, ok := tt.Find(saveLabel); ok {
		t.Fatalf("streaming chat codeblock must hide %q button", saveLabel)
	}
}
