package sidebar

import (
	"testing"

	"github.com/egoist/mygo/ui"

	"whaleisle/internal/ui/i18n"
)

func TestSidebarTeammatesSectionRowsBadgeAndClick(t *testing.T) {
	var opened []Teammate
	m := Model{
		Teammates: []Teammate{
			{BotID: "bot-a", SessionID: "sess-a", Name: "审查鱼", NeedsYou: 2},
			{BotID: "bot-b", SessionID: "sess-b", Name: "文档鱼"},
		},
		OnOpenTeammate: func(tm Teammate) { opened = append(opened, tm) },
	}
	tt := ui.NewTester(func(c *ui.Context) {
		View(c, m)
	}, 320, 720)
	if _, ok := tt.Find("大肥鱼队友"); !ok {
		t.Fatal("expected teammates section heading")
	}
	if _, ok := tt.Find("审查鱼"); !ok {
		t.Fatal("expected first teammate row")
	}
	if _, ok := tt.Find("2"); !ok {
		t.Fatal("expected needs_you count badge on first teammate")
	}
	if err := tt.Click("文档鱼"); err != nil {
		t.Fatalf("click teammate row: %v", err)
	}
	if len(opened) != 1 || opened[0].BotID != "bot-b" || opened[0].SessionID != "sess-b" {
		t.Fatalf("expected OnOpenTeammate for bot-b, got %+v", opened)
	}
}

func TestSidebarTeammatesSectionHiddenWhenEmpty(t *testing.T) {
	m := Model{}
	tt := ui.NewTester(func(c *ui.Context) {
		View(c, m)
	}, 320, 720)
	if _, ok := tt.Find("大肥鱼队友"); ok {
		t.Fatal("expected no teammates section without rows")
	}
}

func TestSidebarTeammatesEnglishLabel(t *testing.T) {
	i18n.SetLocale("en")
	defer i18n.SetLocale(i18n.DefaultLocale)
	m := Model{
		Teammates: []Teammate{{BotID: "bot-a", SessionID: "sess-a", Name: "Review"}},
	}
	tt := ui.NewTester(func(c *ui.Context) {
		View(c, m)
	}, 320, 720)
	if _, ok := tt.Find("Teammates"); !ok {
		t.Fatal("expected english teammates heading")
	}
}

func TestSidebarTeammatesCreateEntryVisibleWithoutRows(t *testing.T) {
	created := 0
	m := Model{
		OnCreateTeammate: func() { created++ },
	}
	tt := ui.NewTester(func(c *ui.Context) {
		View(c, m)
	}, 320, 720)
	if _, ok := tt.Find("大肥鱼队友"); !ok {
		t.Fatal("expected section visible with create entry even without rows")
	}
	if err := tt.Click("创建助手"); err != nil {
		t.Fatalf("click create entry: %v", err)
	}
	if created != 1 {
		t.Fatalf("expected create callback once, got %d", created)
	}
}

func TestSidebarTeammatesCreateEntryHiddenWhenUnwired(t *testing.T) {
	m := Model{
		Teammates: []Teammate{{BotID: "bot-a", SessionID: "sess-a", Name: "审查鱼"}},
	}
	tt := ui.NewTester(func(c *ui.Context) {
		View(c, m)
	}, 320, 720)
	if _, ok := tt.Find("大肥鱼队友"); !ok {
		t.Fatal("expected section with rows")
	}
	if _, ok := tt.Find("创建助手"); ok {
		t.Fatal("expected no create entry when OnCreateTeammate is nil")
	}
}
