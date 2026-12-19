package composer

import (
	"fmt"
	"testing"

	"github.com/egoist/mygo/ui"
	"whaleisle/internal/store/session"
	"whaleisle/internal/ui/i18n"
)

func TestRequiresWorkspaceFollowsSelectedSessionOwnership(t *testing.T) {
	for _, tc := range []struct {
		name       string
		snap       session.ViewState
		hero, want bool
	}{
		{"no session", session.ViewState{}, true, true},
		{"unowned empty", session.ViewState{SelectedID: "s", WorkspaceReady: true, SelectedCwd: "C:/removed"}, true, true},
		{"loading cwd bridge", session.ViewState{SelectedID: "s", SelectedCwd: "C:/work"}, true, false},
		{"loading no cwd", session.ViewState{SelectedID: "s"}, true, true},
		{"member", session.ViewState{SelectedID: "s", WorkspaceReady: true, Workspaces: []session.WorkspaceRow{{SessionIDs: []string{"s"}}}}, true, false},
		{"foreign membership", session.ViewState{SelectedID: "s", WorkspaceReady: true, Workspaces: []session.WorkspaceRow{{SessionIDs: []string{"other"}}}}, true, true},
		{"scratch", session.ViewState{SelectedID: "s", WorkspaceReady: true, ScratchCwd: "C:/scratch", SelectedCwd: "C:/scratch"}, true, false},
		{"active transcript", session.ViewState{SelectedID: "s", WorkspaceReady: true}, false, false},
		// A just-created workspace Session reaches submit before the roster
		// refresh lists its id; its resolved cwd still proves ownership.
		{"roster lag", session.ViewState{SelectedID: "s", WorkspaceReady: true, SelectedCwd: `C:\AI\work`, Workspaces: []session.WorkspaceRow{{Path: "c:/ai/work/", SessionIDs: []string{"other"}}}}, true, false},
		{"deleted cwd", session.ViewState{SelectedID: "s", WorkspaceReady: true, SelectedCwd: "C:/removed", Workspaces: []session.WorkspaceRow{{Path: "C:/work", SessionIDs: []string{"other"}}}}, true, true},
		// Catalog-managed home sessions bind their cwd at creation time
		// (workspace or scratch); they never pass through workspace
		// admission, exactly like the whale assistant session.
		{"bot scratch home", session.ViewState{SelectedID: "s", WorkspaceReady: true, SelectedCwd: "C:/bots-scratch", ScratchCwd: "C:/no-workspace", Items: []session.Item{{SessionID: "s", Presentation: &session.SessionPresentation{Owner: "dshbot:bot-1"}}}}, true, false},
		{"room home", session.ViewState{SelectedID: "s", WorkspaceReady: true, SelectedCwd: "C:/room-scratch", Items: []session.Item{{SessionID: "s", Presentation: &session.SessionPresentation{Owner: "dshbot:room:r"}}}}, true, false},
		{"group member home", session.ViewState{SelectedID: "s", WorkspaceReady: true, SelectedCwd: "C:/group-scratch", Items: []session.Item{{SessionID: "s", Presentation: &session.SessionPresentation{Owner: "dshbot-group:r:b"}}}}, true, false},
		{"whale assistant", session.ViewState{SelectedID: "s", WorkspaceReady: true, Items: []session.Item{{SessionID: "s", Presentation: &session.SessionPresentation{Owner: "dsh-whale:assistant"}}}}, true, false},
		{"unowned foreign cwd stays gated", session.ViewState{SelectedID: "s", WorkspaceReady: true, SelectedCwd: "C:/foreign", Items: []session.Item{{SessionID: "s", Presentation: &session.SessionPresentation{Owner: "other-plugin:x"}}}}, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := RequiresWorkspace(tc.snap, tc.hero); got != tc.want {
				t.Fatalf("inert=%v want %v", got, tc.want)
			}
		})
	}
}

func TestInertComposerCardOpensWorkspaceWithoutEditingOrSubmitting(t *testing.T) {
	for _, native := range []bool{false, true} {
		t.Run(fmt.Sprint("native=", native), func(t *testing.T) {
			draft := "retained draft"
			client := NewDraftClient(&draft)
			inert, picked, sent := true, 0, 0
			tt := ui.NewTester(func(c *ui.Context) {
				View(c, Model{Draft: &draft, TextInput: client, UseTextInputClient: native, Hero: true,
					WorkspaceRoot: "C:/global-default", Inert: inert, OnRequestWorkspace: func() { picked++ }, OnSubmit: func() { sent++ }})
			}, 700, 500)
			if tt.Focused(composerText("输入草稿", "Composer draft")) {
				t.Fatal("inert input received focus")
			}
			// The inert card offers the workspace entry but never presents the
			// global default path as the session's workspace.
			if tt.HasText("C:/global-default") || tt.HasText("global-default") {
				t.Fatalf("global default impersonated a selected workspace: %v", tt.Texts())
			}
			if !tt.HasText(i18n.T(i18n.KeyChatHeroChooseWorkspace)) {
				t.Fatalf("inert composer lost the workspace entry: %v", tt.Texts())
			}
			if err := tt.Click(composerText("输入草稿", "Composer draft")); err != nil {
				t.Fatal(err)
			}
			if picked != 1 {
				t.Fatalf("card picker calls=%d", picked)
			}
			tt.Type("ignored")
			tt.Key(0, ui.KeyEnter)
			if picked != 2 || draft != "retained draft" || sent != 0 {
				t.Fatalf("picked=%d draft=%q sent=%d", picked, draft, sent)
			}
			tt.Key(0, ui.KeySpace)
			if picked != 3 {
				t.Fatalf("Space did not open picker: %d", picked)
			}
			card, _ := tt.Find(composerText("输入卡片", "Composer card"))
			tt.ClickAt(card.X+card.W-20, card.Y+card.H-20)
			if picked != 4 || sent != 0 {
				t.Fatalf("toolbar escaped workspace target: picked=%d sent=%d", picked, sent)
			}
			if len(composerToolItems(Model{Inert: true, OnPickImage: func() { sent++ }}, "")) != 0 {
				t.Fatal("inert tools remained available")
			}
			inert = false
			tt.Frame()
			if err := tt.Click(composerText("输入草稿", "Composer draft")); err != nil {
				t.Fatal(err)
			}
			tt.Key(ui.Cmd, ui.KeyA)
			tt.Type("chosen workspace draft")
			if draft != "chosen workspace draft" {
				t.Fatalf("draft not editable after choosing workspace: %q", draft)
			}
			inert = true
			tt.Frame()
			tt.Type("stale native input")
			if draft != "chosen workspace draft" || tt.Focused(composerText("输入草稿", "Composer draft")) {
				t.Fatal("removed workspace retained input ownership")
			}
		})
	}
}

func TestHeroWorkspaceChipAcceptsRemotePOSIXPath(t *testing.T) {
	choose := i18n.T(i18n.KeyChatHeroChooseWorkspace)
	for _, tc := range []struct {
		name string
		root string
		want string
	}{
		{name: "posix repo", root: "/home/dev/remote-repo", want: "remote-repo"},
		{name: "posix root", root: "/", want: "/"},
		{name: "posix no-workspace folder", root: "/var/dsh-home/no-workspace", want: choose},
		{name: "sentinel relative", root: "no-workspace", want: choose},
		{name: "windows path", root: `C:\work\win-repo`, want: "win-repo"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			draft := ""
			tt := ui.NewTester(func(c *ui.Context) {
				View(c, Model{Draft: &draft, Hero: true, WorkspaceRoot: tc.root, OnPickHeroWorkspace: func() {}})
			}, 700, 500)
			if !tt.HasText(tc.want) {
				t.Fatalf("root=%q missing %q in texts %v", tc.root, tc.want, tt.Texts())
			}
		})
	}
}
