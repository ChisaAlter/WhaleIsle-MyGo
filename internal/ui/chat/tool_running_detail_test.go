package chat

import (
	"strings"
	"testing"

	"whaleisle/internal/store/session"
)

func TestToolRunningDetailExtractsQuestionText(t *testing.T) {
	args := `{"questions":[{"id":"q1","header":"Confirm","question":"Pick a color?","options":[{"label":"Red"}]}]}`
	if got := toolRunningDetail("ask_user_question", args); got != "Pick a color?" {
		t.Fatalf("question detail = %q, want %q", got, "Pick a color?")
	}
}

func TestToolRunningDetailExtractsCommandAndNormalizesWhitespace(t *testing.T) {
	if got := toolRunningDetail("bash", `{"command":"echo  hi\nthere"}`); got != "echo hi there" {
		t.Fatalf("command detail = %q", got)
	}
}

func TestToolRunningDetailFallsBackToToolName(t *testing.T) {
	if got := toolRunningDetail("grep", `{"other":1}`); got != "grep" {
		t.Fatalf("fallback detail = %q, want tool name", got)
	}
	if got := toolRunningDetail("bash", `not json`); got != "" {
		t.Fatalf("unparseable detail = %q, want empty", got)
	}
}

func TestToolRunningDetailTruncates(t *testing.T) {
	long := strings.Repeat("a", 200)
	got := toolRunningDetail("read", `{"path":"`+long+`"}`)
	if len([]rune(got)) != 161 || !strings.HasSuffix(got, "…") {
		t.Fatalf("detail not truncated at 160 chars: %d runes", len([]rune(got)))
	}
}

func TestProcessGroupLabelShowsSemanticDetailNotRawJSON(t *testing.T) {
	group := []session.Message{{
		Kind: session.MessageKindTool,
		Tool: &session.ToolCallView{
			CallID:    "call-1",
			Name:      "ask_user_question",
			State:     "running",
			Arguments: `{"questions":[{"id":"q1","question":"Pick a color?","options":[{"label":"Red"}]}]}`,
		},
	}}
	label := processGroupLabel(group, true, true)
	if strings.Contains(label, "{") || strings.Contains(label, "questions") {
		t.Fatalf("fold label leaks raw JSON arguments: %q", label)
	}
	if !strings.Contains(label, "Pick a color?") {
		t.Fatalf("fold label missing semantic question detail: %q", label)
	}
}

func TestToolRunningDetailEdgeCases(t *testing.T) {
	if got := toolRunningDetail("read_file", ""); got != "" {
		t.Fatalf("empty arguments = %q, want empty", got)
	}
	if got := toolRunningDetail("read_file", "   \t\n "); got != "" {
		t.Fatalf("whitespace arguments = %q, want empty", got)
	}
	if got := toolRunningDetail("read_file", "null"); got != "read_file" {
		t.Fatalf("null arguments = %q, want toolName", got)
	}
	if got := toolRunningDetail("read_file", "  null\n"); got != "read_file" {
		t.Fatalf("trimmed null arguments = %q, want toolName", got)
	}
	for _, partial := range []string{"{", `{"path":"internal/`, `{"command":"echo hi`, `[]`, `"text"`, `123`} {
		if got := toolRunningDetail("read_file", partial); got != "" {
			t.Fatalf("toolRunningDetail(%q) = %q, want empty", partial, got)
		}
	}
	if got := toolRunningDetail("bash", "{\"command\":\"echo\u00a0\u3000hi\\n\\tthere  \"}"); got != "echo hi there" {
		t.Fatalf("unicode whitespace detail = %q, want %q", got, "echo hi there")
	}
	exact := strings.Repeat("a", liveToolDetailMaxChars)
	if got := toolRunningDetail("read_file", `{"path":"`+exact+`   "}`); got != exact {
		t.Fatalf("exact 160-rune boundary with trailing space = %q (runes=%d), want no ellipsis", got, len([]rune(got)))
	}
	long := strings.Repeat("x", 5000)
	got := toolRunningDetail("read_file", `{"path":"`+long+`"}`)
	want := strings.Repeat("x", liveToolDetailMaxChars) + "…"
	if got != want {
		t.Fatalf("long payload detail len=%d, want %d with ellipsis", len([]rune(got)), len([]rune(want)))
	}
}
