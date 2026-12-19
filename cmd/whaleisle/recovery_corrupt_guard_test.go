package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"whaleisle/internal/dsh"
	"whaleisle/internal/store/interaction"
	"whaleisle/internal/store/session"
	"whaleisle/internal/ui/frame"
	"whaleisle/internal/ui/i18n"
)

func TestCorruptResumeSubfieldsCommitAtomicallyAndNeverOverwriteDisk(t *testing.T) {
	t.Cleanup(func() { i18n.SetLocale(i18n.DefaultLocale) })

	validDrafts := `"drafts":{"s1":{"Text":"saved draft","SendSequence":1}}`
	validFiles := `"files":{"workspaces":{"/proj":{"active":"main.go","open":[{"path":"main.go","draft":"unsaved"}]}}}`
	validLayoutBase := `"transcriptWidth":720,"sidebar":300,"sidebarExpanded":320,"right":520,"bottom":240,"terminalOpen":true,"rightTree":220,"rightOpen":true,"rightTab":"files","chatTab":"trajectory","planOpen":true,"todoCollapsed":true`
	validPanes := `"workspacePanes":{"version":1,"bySession":{"[\"host\",\"/proj\",\"s1\"]":{"panes":null,"open":true,"tab":"files","right":520,"tree":220}}}`

	cases := []struct {
		name string
		raw  string
	}{
		{
			name: "corrupt-drafts",
			raw:  `{"version":1,"workspace":"/proj","selectedSession":"s1","drafts":{"s1":"not-an-object"},` + validFiles + `,"layout":{` + validLayoutBase + `,` + validPanes + `}}`,
		},
		{
			name: "corrupt-files",
			raw:  `{"version":1,"workspace":"/proj","selectedSession":"s1",` + validDrafts + `,"files":{"workspaces":{"/proj":{"open":[null]}}},"layout":{` + validLayoutBase + `,` + validPanes + `}}`,
		},
		{
			name: "corrupt-workspacePanes",
			raw:  `{"version":1,"workspace":"/proj","selectedSession":"s1",` + validDrafts + `,` + validFiles + `,"layout":{` + validLayoutBase + `,"workspacePanes":{"version":2,"bySession":{}}}}`,
		},
	}

	continuedQuestion := json.RawMessage(`{"active":[{"callId":"call-1","state":"continued","questions":[{"id":"q","question":"Proceed?"}]}],"settled":[]}`)
	emptyInbox := json.RawMessage(`{"next-step":[],"next-turn":[]}`)

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			resumePath := filepath.Join(dir, "go-resume.json")
			original := []byte(tc.raw)
			if err := os.WriteFile(resumePath, original, 0o600); err != nil {
				t.Fatal(err)
			}

			defaultLayout := frame.DefaultLayout()
			s := &mainState{
				layout:              defaultLayout,
				terminalSavedBottom: 280,
				rightPaneTab:        "guide",
				chatPaneTab:         "chat",
			}
			s.openResume(dir)

			s.mu.Lock()
			resumeErr := s.resumeError
			resumeStore := s.resumeStore
			pendingSession := s.resumePendingSession
			workspace := s.resumeWorkspace
			draftCount := len(s.composerDrafts)
			fileWorkspaceCount := len(s.fileTabs.Workspaces)
			gotLayout := s.layout
			termVisible := s.terminalVisible
			termPending := s.terminalResumePending
			termBottom := s.terminalSavedBottom
			filesOpen := s.filesPaneOpen
			rightTab := s.rightPaneTab
			chatTab := s.chatPaneTab
			planOpen := s.planBoardOpen
			todoCollapsed := s.todoPanelCollapsed
			wsSessionCount := len(s.workspaceSessions.BySession)
			s.mu.Unlock()

			if resumeErr == "" {
				t.Fatal("expected resumeError for corrupt snapshot")
			}
			if strings.Contains(resumeErr, "cannot unmarshal") || strings.Contains(resumeErr, "go-resume.json") {
				t.Fatalf("resumeError leaked raw details: %q", resumeErr)
			}
			if resumeStore != nil {
				t.Fatal("expected s.resumeStore to remain nil when subfield validation fails")
			}
			if pendingSession != "" || workspace != "" || draftCount != 0 || fileWorkspaceCount != 0 || wsSessionCount != 0 {
				t.Fatalf("partial recovery state leaked into mainState: pending=%q workspace=%q drafts=%d files=%d wsSessions=%d",
					pendingSession, workspace, draftCount, fileWorkspaceCount, wsSessionCount)
			}
			if gotLayout != defaultLayout || termVisible || termPending || termBottom != 280 || filesOpen || rightTab != "guide" || chatTab != "chat" || planOpen || todoCollapsed {
				t.Fatalf("layout/UI defaults were mutated on failed recovery: layout=%+v visible=%v pending=%v bottom=%v filesOpen=%v rightTab=%q chatTab=%q plan=%v todo=%v",
					gotLayout, termVisible, termPending, termBottom, filesOpen, rightTab, chatTab, planOpen, todoCollapsed)
			}

			// Host-ready bindings must refuse writes and keep the corrupt file untouched.
			var rpcHits atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				rpcHits.Add(1)
				http.Error(w, "unexpected RPC dispatch", http.StatusInternalServerError)
			}))
			defer srv.Close()

			sessions := session.New()
			sessions.Attach(&dsh.Client{Endpoint: dsh.Endpoint{Origin: srv.URL}}, nil)
			s.bindSubmissionRecovery(context.Background(), sessions)
			owner, err := sessions.CaptureComposerTarget("s1")
			if err != nil {
				t.Fatalf("CaptureComposerTarget: %v", err)
			}
			reqID := owner.BeginSubmission("do not overwrite", nil)
			if reqID == "" {
				t.Fatal("expected non-empty requestID from BeginSubmission")
			}
			if err := owner.StageSubmissionDraft(reqID, "do not overwrite", "s1", json.RawMessage(`{"Text":"","SendSequence":1}`)); err == nil {
				t.Fatal("expected StageSubmissionDraft to fail when resumeError is set")
			}
			if err := owner.Submit(context.Background(), "do not overwrite", nil, 0, reqID); err == nil {
				t.Fatal("expected Submit to fail when resumeError is set")
			}
			if rpcHits.Load() != 0 {
				t.Fatalf("expected no RPC dispatch when submission recovery is blocked, got %d", rpcHits.Load())
			}

			inter := interaction.New()
			s.mu.Lock()
			s.interactions = inter
			s.mu.Unlock()
			s.bindQuestionDraftRecovery(inter)
			inter.SyncProjectedQuestions("A", continuedQuestion, emptyInbox)
			pending := inter.SnapshotForAgent("A").Pending
			if len(pending) != 1 {
				t.Fatalf("expected 1 pending question, got %d", len(pending))
			}
			inter.SetQuestionCustom(pending[0].EventID, "q", "edited while corrupt")
			if err := inter.FlushQuestionDraftPersistence(); err == nil {
				t.Fatal("expected FlushQuestionDraftPersistence to fail when resumeError is set")
			}
			if inter.SnapshotForAgent("A").QuestionDraftError == nil {
				t.Fatal("expected QuestionDraftError to be recorded on flush failure")
			}

			if err := s.saveResume(); err == nil {
				t.Fatal("expected saveResume to return error when resumeError is set")
			}

			after, err := os.ReadFile(resumePath)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(after, original) {
				t.Fatalf("corrupt go-resume.json was modified on disk:\ngot:  %s\nwant: %s", after, original)
			}
		})
	}
}

func TestSaveResumeReturnsResumeErrorBeforeFlushingQuestionDrafts(t *testing.T) {
	inter := interaction.New()
	firstFlushDone := make(chan struct{}, 1)
	inter.SetQuestionDraftPersistence("setup-owner", func(json.RawMessage) error {
		select {
		case firstFlushDone <- struct{}{}:
		default:
		}
		return nil
	})
	continuedQuestion := json.RawMessage(`{"active":[{"callId":"call-1","state":"continued","questions":[{"id":"q","question":"Proceed?"}]}],"settled":[]}`)
	inter.SyncProjectedQuestions("A", continuedQuestion, json.RawMessage(`{"next-step":[],"next-turn":[]}`))
	pending := inter.SnapshotForAgent("A").Pending
	if len(pending) != 1 {
		t.Fatalf("expected 1 pending question, got %d", len(pending))
	}
	inter.SetQuestionCustom(pending[0].EventID, "q", "unsaved answer")
	// Wait for the background flush triggered by SetQuestionCustom to finish
	// before switching owners and installing the spy writer.
	<-firstFlushDone

	var flushCalled atomic.Bool
	inter.SetQuestionDraftPersistence(questionDraftProfileOwner(), func(json.RawMessage) error {
		flushCalled.Store(true)
		return nil
	})

	s := &mainState{
		resumeError:  "localized resume error",
		interactions: inter,
	}
	if err := s.saveResume(); err == nil {
		t.Fatal("expected saveResume to return resumeError")
	}
	if flushCalled.Load() {
		t.Fatal("saveResume flushed question drafts before checking s.resumeError")
	}
	// Sanity-check that a direct flush would indeed have invoked the writer.
	if err := inter.FlushQuestionDraftPersistence(); err != nil {
		t.Fatalf("expected direct flush to succeed: %v", err)
	}
	if !flushCalled.Load() {
		t.Fatal("expected direct flush to invoke the question draft writer")
	}
}

func TestOpenResumeValidSnapshotCommitsAtomically(t *testing.T) {
	dir := t.TempDir()
	raw := []byte(`{"version":1,"workspace":"/proj","selectedSession":"s1","drafts":{"s1":{"Text":"hello","SendSequence":2}},"files":{"workspaces":{"/proj":{"active":"main.go","open":[{"path":"main.go","draft":"unsaved"}]}}},"layout":{"transcriptWidth":720,"sidebar":300,"sidebarExpanded":320,"right":520,"bottom":240,"terminalOpen":true,"rightTree":220,"rightOpen":true,"rightTab":"files","chatTab":"trajectory","planOpen":true,"todoCollapsed":true,"workspacePanes":{"version":1,"bySession":{"[\"host\",\"/proj\",\"s1\"]":{"panes":null,"open":true,"tab":"files","right":520,"tree":220}}}}}`)
	if err := os.WriteFile(filepath.Join(dir, "go-resume.json"), raw, 0o600); err != nil {
		t.Fatal(err)
	}

	s := &mainState{
		layout:              frame.DefaultLayout(),
		terminalSavedBottom: 280,
		rightPaneTab:        "guide",
		chatPaneTab:         "chat",
	}
	s.openResume(dir)

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.resumeError != "" {
		t.Fatalf("unexpected resumeError: %q", s.resumeError)
	}
	if s.resumeStore == nil {
		t.Fatal("expected s.resumeStore to be bound on valid snapshot")
	}
	if s.resumePendingSession != "s1" || s.resumeWorkspace != "/proj" {
		t.Fatalf("unexpected session/workspace: %q / %q", s.resumePendingSession, s.resumeWorkspace)
	}
	if s.composerDrafts["s1"] == nil {
		t.Fatal("expected composer draft s1 to be restored")
	}
	if s.fileTabs.Workspaces["/proj"] == nil || len(s.fileTabs.Workspaces["/proj"].Open) != 1 {
		t.Fatal("expected fileTabs to be restored")
	}
	if s.layout.TranscriptWidth != 720 || !s.filesPaneOpen || s.rightPaneTab != "files" || s.chatPaneTab != "trajectory" || !s.terminalVisible || !s.planBoardOpen || !s.todoPanelCollapsed {
		t.Fatalf("expected layout fields to be committed: layout=%+v filesOpen=%v rightTab=%q chatTab=%q term=%v plan=%v todo=%v",
			s.layout, s.filesPaneOpen, s.rightPaneTab, s.chatPaneTab, s.terminalVisible, s.planBoardOpen, s.todoPanelCollapsed)
	}
	if len(s.workspaceSessions.BySession) != 1 {
		t.Fatalf("expected 1 workspace session layout, got %d", len(s.workspaceSessions.BySession))
	}
}
