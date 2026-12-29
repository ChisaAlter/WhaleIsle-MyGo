package session

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"strings"
	"testing"

	"whaleisle/internal/config"
	"whaleisle/internal/dsh"
)

func TestWorkspaceFileSearchReceiptFencesHostAndPersistsOnlyItsWorkspace(t *testing.T) {
	base := &fixtureWorkspacePreferences{values: map[string]config.WorkspaceNavigationPreferences{}}
	s := workspaceSessionTabsFixture(t, base, "host-a", "alpha")
	path := t.TempDir()
	cfg, err := config.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	requests := 0
	client := &dsh.Client{Endpoint: dsh.Endpoint{Origin: "http://workspace-search-fixture.invalid"}, HTTP: &http.Client{
		Transport: lifecycleAdmissionTransport(func(r *http.Request) (*http.Response, error) {
			if r.URL.Path != "/api/workspaceFiles/search" {
				return nil, errors.New("unexpected synthetic RPC")
			}
			var req struct {
				RPCID   string `json:"rpcId"`
				Payload struct {
					Args struct {
						Scope    string                `json:"workspaceFileScopeId"`
						Location struct{ Path string } `json:"location"`
						Request  json.RawMessage       `json:"request"`
					}
				}
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				return nil, err
			}
			requests++
			if req.Payload.Args.Scope != "alpha" || req.Payload.Args.Location.Path != "/one" || !strings.Contains(string(req.Payload.Args.Request), `"respectGitignore":true`) {
				t.Errorf("wrong scope/search input: %+v", req.Payload.Args)
			}
			answer := `{"type":"server-response","rpcId":` + string(mustSearchFixtureJSON(req.RPCID)) + `,"result":{"ok":true,"value":{"matches":[{"path":"note.txt","type":"file"}],"truncated":false,"incomplete":false}}}`
			return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(answer))}, nil
		}),
	}}
	s.mu.Lock()
	s.client = client
	s.mu.Unlock()
	s.BindWorkspacePreferences(client, "host-a", cfg)
	v := s.CaptureWorkspaceFileSearch("alpha", "/one", s.WorkspaceHostGeneration())
	if v == nil || !v.CanSavePreferences() {
		t.Fatal("no file-search receipt for the active registered workspace")
	}
	if s.CaptureWorkspaceFileSearch("alpha", "/two", s.WorkspaceHostGeneration()) != nil {
		t.Fatal("a different path obtained the active workspace receipt")
	}
	flags := config.WorkspaceFileSearchPreferences{IncludeHidden: true, Rules: []config.WorkspaceSearchRule{{Path: "cache", Enabled: true}}}
	if !v.SavePreferences(flags) {
		t.Fatal("could not save search preferences")
	}
	result, err := v.Search(context.Background(), WorkspaceFileSearchRequest("note", v.Preferences()))
	if err != nil || requests != 1 || len(result.Matches) != 1 || result.Matches[0].Path != "note.txt" {
		t.Fatalf("wrong synthetic read-back: %+v / %d / %v", result, requests, err)
	}
	if err := s.FlushWorkspacePreferences(); err != nil {
		t.Fatal(err)
	}
	disk, err := config.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	roundTrip, err := disk.WorkspaceNavigationPreferences(v.scope)
	if saved := roundTrip.FileSearch[v.prefsKey]; err != nil || !saved.IncludeHidden || len(saved.Rules) != 1 || saved.Rules[0].Path != "cache" {
		t.Fatalf("search preferences not persisted in the exact workspace: %+v / %v", saved, err)
	}
	initialGen := v.Generation()
	s.mu.Lock()
	s.followGeneration++ // away/back to same ID while a previously rendered control still exists
	s.mu.Unlock()
	if _, err := v.Search(context.Background(), WorkspaceFileSearchRequest("note", flags)); !errors.Is(err, context.Canceled) ||
		v.SavePreferences(config.WorkspaceFileSearchPreferences{}) || requests != 1 {
		t.Fatal("stale receipt searched or edited the new owner")
	}
	next := s.CaptureWorkspaceFileSearch("alpha", "/one", s.WorkspaceHostGeneration())
	if next == nil || next.Generation() <= initialGen {
		t.Fatalf("recaptured receipt did not advance Generation: initial=%d next=%v", initialGen, next)
	}
}

func mustSearchFixtureJSON(x string) []byte {
	encoded, _ := json.Marshal(x)
	return encoded
}
