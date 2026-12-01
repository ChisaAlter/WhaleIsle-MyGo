package assistant

import (
	"testing"

	"github.com/egoist/mygo/ui"
	"whaleisle/internal/desktop/pluginrpc"
	dshbotstore "whaleisle/internal/store/dshbot"
	"whaleisle/internal/ui/i18n"
)

type contactMark struct {
	id         string
	throughSeq int
}

func contactUnreadFixture(activity dshbotstore.ContactActivity) (Model, *[]contactMark, *int, *int) {
	row := pluginrpc.DshbotBotItem{DshbotCatalogItem: pluginrpc.DshbotCatalogItem{ID: "bot-contact", Kind: "bot", SessionID: "session-contact", Name: "fixture-contact"}}
	catalog := pluginrpc.DshbotContactCatalog{DshbotBotCatalog: pluginrpc.DshbotBotCatalog{Revision: 1, Items: []pluginrpc.DshbotBotItem{row}}}
	marks := []contactMark{}
	selected, opened := 0, 0
	m := Model{
		HarnessReady:  true,
		DshbotEnabled: true,
		Contacts: ContactsModel{
			State:    dshbotstore.ContactSnapshot{Loaded: true, Writable: true, Catalog: catalog},
			Activity: map[string]dshbotstore.ContactActivity{row.ID: activity},
			OnMarkRead: func(id string, throughSeq int) {
				marks = append(marks, contactMark{id: id, throughSeq: throughSeq})
			},
		},
		OnDshbotSelect: func(id string) {
			if id == row.ID {
				selected++
			}
		},
		OnDshbotOpenRosterSession: func(id string) {
			if id == row.ID {
				opened++
			}
		},
	}
	return m, &marks, &selected, &opened
}

func renderContactsFixture(m Model) *ui.Tester {
	return ui.NewTester(func(c *ui.Context) {
		contactsView(c, m, ui.RGB(255, 255, 255), ui.RGB(150, 150, 150), ui.RGB(20, 20, 20), ui.RGB(90, 90, 90), ui.RGB(60, 130, 240))
	}, 1000, 1800)
}

func TestContactSelectAndOpenConversationMarkUnreadRead(t *testing.T) {
	m, marks, selected, opened := contactUnreadFixture(dshbotstore.ContactActivity{ReadInitialized: true, ActivitySeq: 7, LastSeenSeq: 3})
	tt := renderContactsFixture(m)
	if len(*marks) != 0 {
		t.Fatal("render marked the contact read")
	}
	if err := tt.Click(i18n.T(i18n.KeyW4AssistantSelect)); err != nil {
		t.Fatal(err)
	}
	if len(*marks) != 1 || (*marks)[0] != (contactMark{id: "bot-contact", throughSeq: 7}) || *selected != 1 {
		t.Fatalf("Select mark-read marks=%v selected=%d", *marks, *selected)
	}
	if err := tt.Click(i18n.T(i18n.KeyW4AssistantOpenConversation)); err != nil {
		t.Fatal(err)
	}
	if len(*marks) != 2 || (*marks)[1] != (contactMark{id: "bot-contact", throughSeq: 7}) || *opened != 1 {
		t.Fatalf("Open Conversation mark-read marks=%v opened=%d", *marks, *opened)
	}
	if err := tt.Click(i18n.T(i18n.KeyMiscAssistantMarkRead)); err != nil {
		t.Fatal(err)
	}
	if len(*marks) != 3 || (*marks)[2] != (contactMark{id: "bot-contact", throughSeq: 7}) {
		t.Fatalf("explicit Mark Read broken: %v", *marks)
	}
}

func TestContactSelectReadRowDoesNotMarkAgain(t *testing.T) {
	m, marks, selected, _ := contactUnreadFixture(dshbotstore.ContactActivity{ReadInitialized: true, ActivitySeq: 7, LastSeenSeq: 7})
	tt := renderContactsFixture(m)
	if tt.HasText(i18n.T(i18n.KeyMiscAssistantUnreadCompletedResult)) {
		t.Fatal("read row rendered an unread badge")
	}
	if err := tt.Click(i18n.T(i18n.KeyW4AssistantSelect)); err != nil {
		t.Fatal(err)
	}
	if len(*marks) != 0 || *selected != 1 {
		t.Fatalf("read row Select marks=%v selected=%d", *marks, *selected)
	}
}
