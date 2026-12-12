package session

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
)

type restoredAgentReader interface {
	RestoreRetainedAgentChat(string, string, AgentSessionAddress, string) bool
}

func TestRestoredAgentReaderRejectsUnboundTargets(t *testing.T) {
	root, _, address := retainedOwnerFixture()
	pane := root.NewRetainedAgentNavigationPane("restore")
	restore, ok := any(pane).(restoredAgentReader)
	if !ok {
		t.Fatal("missing verified restored-reader entrypoint")
	}
	for _, scope := range []string{"", "legacy", "wrong-host"} {
		if restore.RestoreRetainedAgentChat(scope, "root", address, "child") {
			t.Fatal("unbound restore admitted", scope)
		}
	}
	if pane.HasRetainedAgentRead() {
		t.Fatal("unverified restore acquired lease")
	}
}

func TestRestoredAgentReaderProjectionRequiresExactCatalog(t *testing.T) {
	address := AgentSessionAddress{Kind: "subagent", ParentSessionID: "root", ChildSessionID: "child", Mode: "continuable"}
	for _, raw := range []string{`{}`, `{"subagentCatalog":[]}`, `{"subagentCatalog":[{"id":"child","mode":"one-shot"}]}`, `{"subagentCatalog":[{"id":"other","mode":"continuable"}]}`} {
		if restoredAgentProjectionContains("root", address, agentNavigationProjection{Values: []byte(raw)}) {
			t.Fatal("unproven relation", raw)
		}
	}
	if !restoredAgentProjectionContains("root", address, agentNavigationProjection{Values: []byte(`{"subagentCatalog":[{"id":"child","mode":"continuable"}]}`)}) {
		t.Fatal("exact live catalog rejected")
	}
}
func TestRestoredAgentReaderNeverGrantsActions(t *testing.T) {
	root, pane, direct := retainedOwnerFixture()
	t.Cleanup(func() { root.ReleaseAgentNavigationOccurrence(pane) })
	l := pane.agentRetainedRead
	l.restoredReadOnly, l.restoredScope = true, "fixture-host"
	root.workspaceReady, root.workspacePreferences.scope = true, l.restoredScope
	address := AgentSessionAddress{Kind: "subagent", ParentSessionID: direct.ChildSessionID, ChildSessionID: "grandchild", Mode: "continuable"}
	l.address, l.lineage = address, []AgentSessionAddress{direct, address}
	l.restoredFollow, l.restoredHost = root.followGeneration, root.eventsGeneration
	pane.agentNavigation.view.Address, pane.agentNavigation.view.SessionID = address, address.ChildSessionID
	if !pane.RetainedAgentReadValid() {
		t.Fatal("read capability lost")
	}
	actionAllowed := func(token uint64, target AgentSessionAddress, prompt, explicit bool) bool {
		pane.mu.Lock()
		defer pane.mu.Unlock()
		return pane.addressedAgentActionAllowedLocked(token, target, prompt, explicit)
	}
	begin := func() *restoredAgentPromptCheck {
		pane.mu.Lock()
		defer pane.mu.Unlock()
		_, a := pane.beginRestoredAgentPromptCheckLocked(7, address)
		return a
	}
	if begin() != nil || actionAllowed(7, address, true, true) {
		t.Fatal("automatic history restore alone granted an action")
	}
	// A transport-free Host double answers only the two current sequenced
	// catalog reads. The intermediate creator is absent from the live roster.
	queries := []string{}
	l.client.Endpoint.Origin = "http://restored-lineage-fixture.invalid"
	l.mux.Endpoint = l.client.Endpoint
	l.client.HTTP = &http.Client{Transport: lifecycleAdmissionTransport(func(r *http.Request) (*http.Response, error) {
		var input struct {
			RPCID   string `json:"rpcId"`
			Payload struct {
				Args struct {
					Request struct {
						SessionID string `json:"sessionId"`
					}
				}
			}
		}
		if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
			return nil, err
		}
		parent := input.Payload.Args.Request.SessionID
		queries = append(queries, parent)
		child := ""
		switch parent {
		case "root":
			child = direct.ChildSessionID
		case direct.ChildSessionID:
			child = address.ChildSessionID
		}
		if r.URL.Path != "/api/session/projections" || child == "" {
			return nil, fmt.Errorf("unexpected nonobserving or misaddressed call")
		}
		response := fmt.Sprintf(`{"type":"server-response","rpcId":%q,"result":{"ok":true,"value":{"kind":"sequenced","asOfSeq":1,"values":{"subagentCatalog":[{"id":%q,"mode":"continuable"}]}}}}`, input.RPCID, child)
		return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(response))}, nil
	})}
	if err := verifyRestoredAgentLineage(context.Background(), l, true); err != nil || strings.Join(queries, ",") != "root,child" {
		t.Fatalf("current nested lineage did not come from the Host: %v; %v", queries, err)
	}
	l.restoreVerified = true
	a := begin()
	if a == nil || !pane.RestoredAgentContinuationView().Checking || actionAllowed(7, address, true, true) {
		t.Fatal("a pending grant enabled the editor")
	}
	for _, raw := range []string{
		`{"type":"baseline"}`,
		`{"type":"baseline","owner":false,"grants":[{"resource":{"kind":"session","id":"child"},"actions":["subagents/prompt"]}]}`,
		`{"type":"baseline","owner":false,"grants":[{"resource":{"kind":"global"},"actions":["subagents/prompt"]}]}`,
	} {
		if restoredPromptBaselineAllows([]byte(raw), address.ChildSessionID) {
			t.Fatal("missing owner or wrong grant admitted")
		}
	}
	if !restoredPromptBaselineAllows([]byte(`{"type":"baseline","owner":true}`), address.ChildSessionID) {
		t.Fatal("verified Host owner baseline was rejected")
	}
	raw := []byte(`{"type":"baseline","owner":false,"grants":[{"resource":{"kind":"session","id":"grandchild"},"actions":["subagents/prompt"]}]}`)
	if !restoredPromptBaselineAllows(raw, address.ChildSessionID) || !pane.publishRestoredAgentPromptCheck(l, a, true) ||
		!pane.RestoredAgentContinuationView().Allowed || !actionAllowed(7, address, true, true) {
		t.Fatal("fresh target grant did not enable the exact follow-up")
	}
	if _, _, _, ok := pane.RetainedAgentInteractionViewScope(7, address); ok ||
		actionAllowed(7, address, false, true) || actionAllowed(7, address, true, false) ||
		actionAllowed(8, address, true, true) || actionAllowed(7, direct, true, true) {
		t.Fatal("text grant leaked to approval, interrupt, legacy, stale or sibling actions")
	}
	root.followGeneration++
	if actionAllowed(7, address, true, true) {
		t.Fatal("a newer parent session generation inherited the previous authority")
	}
	root.followGeneration--
	root.items[0].AgentAvailable = false
	if actionAllowed(7, address, true, true) {
		t.Fatal("an unavailable tree root inherited permission")
	}
	pane.SyncAgentNavigationPane()
	root.items[0].AgentAvailable = true
	if a.ctx.Err() == nil || pane.RestoredAgentContinuationView().Allowed || actionAllowed(7, address, true, true) {
		t.Fatal("an unavailable-and-returned root revived its old proof")
	}
	a = begin()
	if a == nil || !pane.publishRestoredAgentPromptCheck(l, a, true) {
		t.Fatal("new explicit verification could not recover under the original owner")
	}
	removed := []byte(`{"type":"remove","resource":{"kind":"session","id":"grandchild"}}`)
	if restoredPromptGrantStillAllowed(removed, address.ChildSessionID) {
		t.Fatal("explicit Host revocation was ignored")
	}
	pane.publishRestoredAgentPromptCheck(l, a, false)
	if a.ctx.Err() == nil || pane.RestoredAgentContinuationView().Allowed || actionAllowed(7, address, true, true) {
		t.Fatal("revocation did not cancel the old proof and all gestures")
	}
	retry := begin()
	if retry == nil || retry == a || pane.publishRestoredAgentPromptCheck(l, a, true) || !pane.RestoredAgentContinuationView().Checking {
		t.Fatal("retry reused old authorization or allowed a late reply to supersede it")
	}
}
