package markdown

import (
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

func TestCodeBlockToolbarActionsSettledStreamingAndPlainBanner(t *testing.T) {
	source := "```sh\necho\t\"hello\"\n```"
	var sentLang, sentCode string
	var savedLang, savedCode string
	streaming := false
	plain := false

	base := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	tt := ui.NewTester(func(c *ui.Context) {
		ui.Column(c).FillWidth().Memo(1).Children(func() {
			View(c, source, Style{
				DocumentLayout:       true,
				PlainCodeBanner:      plain,
				Streaming:            streaming,
				FontSize:             14,
				CopyLabel:            "Copy source",
				CopiedLabel:          "Source copied",
				WrapLabel:            "Wrap source",
				NoWrapLabel:          "Keep columns",
				SendToTerminalLabel:  "Send terminal",
				SentToTerminalLabel:  "Sent terminal",
				SaveCodeLabel:        "Save snippet",
				SavedCodeLabel:       "Snippet saved",
				OnSendCodeToTerminal: func(lang, code string) { sentLang, sentCode = lang, code },
				OnSaveCodeBlock:      func(lang, code string) { savedLang, savedCode = lang, code },
			})
		})
	}, 420, 320)
	tt.SetTime(base)

	// Settled standard code card exposes all four fixed 24x24px toolbar buttons.
	for _, label := range []string{"Wrap source", "Copy source", "Send terminal", "Save snippet"} {
		rect, ok := tt.Find(label)
		if !ok {
			t.Fatalf("expected toolbar button %q to be rendered", label)
		}
		if rect.W != codeToolbarBtn || rect.H != codeToolbarBtn {
			t.Fatalf("toolbar button %q size = %gx%g, want %dx%d", label, rect.W, rect.H, codeToolbarBtn, codeToolbarBtn)
		}
	}

	// Clicking send passes raw unexpanded clipboardCode and shows 1s check feedback.
	if err := tt.Click("Send terminal"); err != nil {
		t.Fatal(err)
	}
	if sentLang != "sh" || sentCode != "echo\t\"hello\"\n" {
		t.Fatalf("send callback got (%q, %q)", sentLang, sentCode)
	}
	if _, ok := tt.Find("Sent terminal"); !ok {
		t.Fatal("send confirmation did not appear in-place")
	}
	if _, ok := tt.Find("Send terminal"); ok {
		t.Fatal("send action remained active during 1s confirmation")
	}

	// Clicking save passes raw unexpanded clipboardCode and shows 1s check feedback.
	if err := tt.Click("Save snippet"); err != nil {
		t.Fatal(err)
	}
	if savedLang != "sh" || savedCode != "echo\t\"hello\"\n" {
		t.Fatalf("save callback got (%q, %q)", savedLang, savedCode)
	}
	if _, ok := tt.Find("Snippet saved"); !ok {
		t.Fatal("save confirmation did not appear in-place")
	}

	// After 1s inside constant-version Memo, both buttons must recover.
	tt.SetTime(base.Add(codeCopiedDelay + 50*time.Millisecond))
	if _, ok := tt.Find("Send terminal"); !ok {
		t.Fatal("send button did not recover after 1s inside Memo")
	}
	if _, ok := tt.Find("Save snippet"); !ok {
		t.Fatal("save button did not recover after 1s inside Memo")
	}

	// Streaming hides send and save buttons while keeping wrap and copy.
	streaming = true
	tt.Frame()
	if _, ok := tt.Find("Send terminal"); ok {
		t.Fatal("send button must be hidden while streaming")
	}
	if _, ok := tt.Find("Save snippet"); ok {
		t.Fatal("save button must be hidden while streaming")
	}
	if _, ok := tt.Find("Copy source"); !ok {
		t.Fatal("copy button disappeared while streaming")
	}

	// PlainCodeBanner keeps existing rendering without terminal/save actions.
	streaming = false
	plain = true
	tt.Frame()
	if _, ok := tt.Find("Send terminal"); ok {
		t.Fatal("PlainCodeBanner must not render send button")
	}
	if _, ok := tt.Find("Save snippet"); ok {
		t.Fatal("PlainCodeBanner must not render save button")
	}
}

func TestCodeBlockToolbarOmitsActionsWhenCallbacksNil(t *testing.T) {
	tt := ui.NewTester(func(c *ui.Context) {
		ui.Column(c).FillWidth().Children(func() {
			View(c, "```go\nfmt.Println(1)\n```", Style{DocumentLayout: true, FontSize: 14})
		})
	}, 400, 260)
	if _, ok := tt.Find("Send to terminal"); ok {
		t.Fatal("nil OnSendCodeToTerminal must not render send button")
	}
	if _, ok := tt.Find("Save as file"); ok {
		t.Fatal("nil OnSaveCodeBlock must not render save button")
	}
}

func TestDefaultCodeBlockFilename(t *testing.T) {
	cases := []struct {
		lang string
		want string
	}{
		{"go", "snippet.go"},
		{"Go", "snippet.go"},
		{"sh", "script.sh"},
		{"bash", "script.sh"},
		{"zsh", "script.sh"},
		{"powershell", "script.ps1"},
		{"ps1", "script.ps1"},
		{"bat", "script.bat"},
		{"python", "snippet.py"},
		{"py", "snippet.py"},
		{"javascript", "snippet.js"},
		{"js", "snippet.js"},
		{"typescript", "snippet.ts"},
		{"tsx", "snippet.tsx"},
		{"json", "snippet.json"},
		{"yaml", "snippet.yaml"},
		{"makefile", "Makefile"},
		{"dockerfile", "Dockerfile"},
		{"", "snippet.txt"},
		{"unknown-lang-xyz", "snippet.txt"},
	}
	for _, tc := range cases {
		if got := DefaultCodeBlockFilename(tc.lang); got != tc.want {
			t.Errorf("DefaultCodeBlockFilename(%q) = %q, want %q", tc.lang, got, tc.want)
		}
	}
}
