package projectflow

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestNativeTeamAuthorityAndControls(t *testing.T) {
	var callsMu sync.Mutex
	calls := []string{}
	missing := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Type, Method, RPCID string
			Payload             map[string]any
		}
		json.NewDecoder(r.Body).Decode(&req)
		callsMu.Lock()
		calls = append(calls, r.URL.Path)
		callsMu.Unlock()
		var value any
		switch r.URL.Path {
		case "/dsh-project/detail":
			value = map[string]any{"project": map[string]any{"id": "p", "coordinatorSessionId": "lead", "lifecycle": "ready", "activity": map[string]any{"state": "idle"}}, "workstreams": []any{map[string]any{"id": "w", "workerSessionId": "member", "status": "running"}}, "workers": []any{map[string]any{"sessionId": "member", "phase": "idle"}}}
		case "/api/session/projections":
			args := req.Payload["args"].(map[string]any)
			request := args["request"].(map[string]any)
			if request["sessionId"] != "lead" && request["sessionId"] != "member" {
				t.Error("unexpected Team projection owner")
			}
			values := map[string]any{"modelSelection": map[string]any{"next": map[string]any{"model": map[string]any{"provider": "fixture", "model": "team-model"}}}}
			if !missing {
				values["agentTeam"] = map[string]any{"members": []any{map[string]any{"id": "lead", "role": "lead", "phase": "active"}, map[string]any{"id": "member", "name": "worker", "role": "teammate", "phase": "active"}}, "tasks": []any{map[string]any{"id": "w", "ownerName": "worker", "status": "in_progress", "subject": "Build"}}}
			}
			value = map[string]any{"values": values}
		case "/api/session/list":
			value = map[string]any{"items": []any{}}
		case "/dsh-project/stop":
			if req.Payload["projectId"] != "p" || req.Payload["workstreamId"] != "w" {
				t.Error("wrong stop target")
			}
			value = map[string]any{"state": "stopping"}
		case "/dsh-project/resume":
			value = map[string]any{"note": "Ready for a new user message; old requests are not automatically started."}
		default:
			t.Errorf("unexpected route %s", r.URL.Path)
		}
		json.NewEncoder(w).Encode(map[string]any{"type": "server-response", "rpcId": req.RPCID, "result": map[string]any{"ok": true, "value": value}})
	}))
	defer srv.Close()
	c := Client{Origin: srv.URL}
	ctx := context.Background()
	overview, err := c.TeamOverview(ctx, "p")
	if err != nil {
		t.Fatal(err)
	}
	if overview.MemberState(overview.Team.Members[0]) != "ready" {
		t.Fatal("Lead active phase was confused with running")
	}
	if overview.MemberState(overview.Team.Members[1]) != "assigned" {
		t.Fatal("idle member was confused with completed", overview.MemberState(overview.Team.Members[1]))
	}
	if _, err = c.Control(ctx, "p", "stop", "w"); err != nil {
		t.Fatal(err)
	}
	if _, err = c.Control(ctx, "p", "resume", ""); err != nil {
		t.Fatal(err)
	}
	callsMu.Lock()
	count := len(calls)
	callsMu.Unlock()
	if _, err = c.Control(ctx, "p", "complete", "w"); err == nil {
		t.Fatal("invented task CRUD permitted")
	}
	callsMu.Lock()
	afterCount := len(calls)
	callsMu.Unlock()
	if afterCount != count {
		t.Fatal("invented task CRUD permitted")
	}
	missing = true
	if _, err = c.TeamOverview(ctx, "p"); err == nil {
		t.Fatal("missing native Team projection was hidden")
	}
}

func TestTeamOverviewPageRetainsHostCursorAndWaitingReason(t *testing.T) {
	reset := false
	foreign := false
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		var req struct {
			RPCID   string
			Payload map[string]any
		}
		json.NewDecoder(r.Body).Decode(&req)
		var value any
		switch r.URL.Path {
		case "/dsh-project/detail":
			if req.Payload["projectId"] != "p" || req.Payload["currentCursor"] != "anchor" {
				t.Error("refresh must retain the selected detail page", req.Payload)
			}
			var cursor any = "anchor"
			if reset {
				cursor = nil
			}
			if foreign {
				cursor = "unrequested"
			}
			value = map[string]any{
				"project":  map[string]any{"id": "p", "coordinatorSessionId": "lead"},
				"workPage": map[string]any{"currentCursor": cursor, "currentTotal": 23},
				"workstreams": []any{map[string]any{"id": "w", "workerSessionId": "member", "title": "Build",
					"delegation": map[string]any{"phase": "queued", "waitingReason": map[string]any{"kind": "directory", "workTitles": []string{"Other work"}}}}},
				"workers": []any{map[string]any{"sessionId": "member", "phase": "idle"}},
			}
		case "/api/session/list":
			value = map[string]any{"items": []any{}}
		case "/api/session/projections":
			value = map[string]any{"values": map[string]any{"agentTeam": map[string]any{"members": []any{map[string]any{"id": "lead", "role": "lead"}}, "tasks": []any{}}}}
		default:
			t.Errorf("unexpected route %s", r.URL.Path)
		}
		json.NewEncoder(w).Encode(map[string]any{"type": "server-response", "rpcId": req.RPCID, "result": map[string]any{"ok": true, "value": value}})
	}))
	defer srv.Close()
	c := Client{Origin: srv.URL}
	overview, err := c.TeamOverviewPage(context.Background(), "p", "anchor")
	if err != nil {
		t.Fatal(err)
	}
	if len(overview.CurrentCursors) != 2 || overview.CurrentCursors[1] != "anchor" {
		t.Fatal("selected page lost", overview.CurrentCursors)
	}
	waiting := overview.Workstreams[0].Delegation.WaitingReason
	if waiting == nil || waiting.Kind != "directory" || len(waiting.WorkTitles) != 1 || waiting.WorkTitles[0] != "Other work" {
		t.Fatal("Host queue reason lost", waiting)
	}
	members := overview.Members()
	if len(members) != 2 || members[1].ID != "member" || members[1].Description != "Build" || overview.MemberState(members[1]) != "queued" {
		t.Fatal("unprojected original Host worker lost", members)
	}
	overview.Team.Members = append(overview.Team.Members, members[1])
	if len(overview.Members()) != 2 {
		t.Fatal("Host worker duplicated an existing roster member")
	}
	reset = true
	overview, err = c.TeamOverviewPage(context.Background(), "p", "anchor")
	if err != nil || len(overview.CurrentCursors) != 1 || overview.CurrentCursors[0] != "" {
		t.Fatal("retired Host anchor did not return to the first page", overview, err)
	}
	foreign = true
	before := calls
	if _, err := c.TeamOverviewPage(context.Background(), "p", "anchor"); err == nil || calls != before+1 {
		t.Fatal("unrequested page was accepted or followed")
	}
}

func TestSessionTeamDecodesStringModelSelection(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			RPCID   string
			Payload map[string]any
		}
		json.NewDecoder(r.Body).Decode(&req)
		var value any
		switch r.URL.Path {
		case "/api/session/list":
			value = map[string]any{"items": []any{map[string]any{"sessionId": "lead", "running": false}}}
		case "/api/session/projections":
			value = map[string]any{
				"values": map[string]any{
					"agentTeam": map[string]any{
						"members": []any{map[string]any{"id": "lead", "name": "lead", "role": "lead", "phase": "active"}},
						"tasks":   []any{},
					},
					"modelSelection": map[string]any{
						"next": map[string]any{
							"provider": "anthropic",
							"model":    "claude-sonnet-4-6",
						},
					},
				},
			}
		default:
			t.Errorf("unexpected route %s", r.URL.Path)
		}
		json.NewEncoder(w).Encode(map[string]any{"type": "server-response", "rpcId": req.RPCID, "result": map[string]any{"ok": true, "value": value}})
	}))
	defer srv.Close()
	c := Client{Origin: srv.URL}
	team, err := c.SessionTeam(context.Background(), "lead")
	if err != nil {
		t.Fatal(err)
	}
	if len(team.Members) != 1 || team.Members[0].ModelError != "" || team.Members[0].ModelLabel != "claude-sonnet-4-6" {
		t.Fatalf("unexpected member model decoding: %+v", team.Members)
	}
}

func TestTeamOverviewPageAndSessionTeamReuseLeadProjection(t *testing.T) {
	var mu sync.Mutex
	projCounts := map[string]int{}
	leadHasModel := true

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			RPCID   string
			Payload map[string]any
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		var value any
		switch r.URL.Path {
		case "/dsh-project/detail":
			value = map[string]any{
				"project": map[string]any{"id": "p1", "coordinatorSessionId": "lead-1", "lifecycle": "ready"},
			}
		case "/api/session/list":
			value = map[string]any{"items": []any{map[string]any{"sessionId": "lead-1", "running": false}, map[string]any{"sessionId": "m-1", "running": true}}}
		case "/api/session/projections":
			args := req.Payload["args"].(map[string]any)
			request := args["request"].(map[string]any)
			sid := request["sessionId"].(string)
			mu.Lock()
			projCounts[sid]++
			includeLeadModel := leadHasModel
			mu.Unlock()
			values := map[string]any{}
			if sid == "lead-1" {
				values["agentTeam"] = map[string]any{
					"members": []any{
						map[string]any{"id": "lead-1", "name": "lead", "role": "lead", "phase": "active"},
						map[string]any{"id": "m-1", "name": "worker", "role": "teammate", "phase": "active"},
					},
					"tasks": []any{},
				}
				if includeLeadModel {
					values["modelSelection"] = map[string]any{
						"next": map[string]any{"model": map[string]any{"provider": "anthropic", "model": "claude-opus-4-6"}},
					}
				}
			} else {
				values["modelSelection"] = map[string]any{
					"next": map[string]any{"model": "worker-model"},
				}
			}
			value = map[string]any{"values": values}
		default:
			t.Errorf("unexpected route %s", r.URL.Path)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"type": "server-response", "rpcId": req.RPCID, "result": map[string]any{"ok": true, "value": value}})
	}))
	defer srv.Close()

	c := Client{Origin: srv.URL, HTTP: srv.Client()}

	// 1. TeamOverviewPage with Lead modelSelection present.
	overview, err := c.TeamOverviewPage(context.Background(), "p1", "")
	if err != nil {
		t.Fatal(err)
	}
	if projCounts["lead-1"] != 1 || projCounts["m-1"] != 1 {
		t.Fatalf("expected exactly 1 projection call for lead-1 and m-1, got %+v", projCounts)
	}
	if overview.Team.Members[0].ModelLabel != "anthropic / claude-opus-4-6" || overview.Team.Members[1].ModelLabel != "worker-model" {
		t.Fatalf("unexpected model labels: %+v", overview.Team.Members)
	}

	// 2. SessionTeam with Lead modelSelection present.
	mu.Lock()
	projCounts = map[string]int{}
	mu.Unlock()
	team, err := c.SessionTeam(context.Background(), "lead-1")
	if err != nil {
		t.Fatal(err)
	}
	if projCounts["lead-1"] != 1 || projCounts["m-1"] != 1 {
		t.Fatalf("SessionTeam fetched lead twice or missed member: %+v", projCounts)
	}
	if team.Members[0].ModelLabel != "anthropic / claude-opus-4-6" || team.Members[1].ModelLabel != "worker-model" {
		t.Fatalf("unexpected SessionTeam model labels: %+v", team.Members)
	}

	// 3. Lead with empty modelSelection must still not be fetched a second time.
	mu.Lock()
	leadHasModel = false
	projCounts = map[string]int{}
	mu.Unlock()
	team, err = c.SessionTeam(context.Background(), "lead-1")
	if err != nil {
		t.Fatal(err)
	}
	if projCounts["lead-1"] != 1 {
		t.Fatalf("expected lead-1 projection fetched once even with empty modelSelection, got %d", projCounts["lead-1"])
	}
	if team.Members[0].ModelLabel != "" || team.Members[0].ModelError != "" {
		t.Fatalf("unexpected empty lead model result: %+v", team.Members[0])
	}
}

func TestEnrichTeamMembersBoundedParallelOrderAndErrors(t *testing.T) {
	const memberCount = 12
	var inFlight, maxInFlight atomic.Int32
	members := make([]any, 0, memberCount+1)
	members = append(members, map[string]any{"id": "lead", "name": "lead", "role": "lead", "phase": "active"})
	for i := 0; i < memberCount; i++ {
		members = append(members, map[string]any{
			"id":    fmt.Sprintf("m-%02d", i),
			"name":  fmt.Sprintf("worker-%02d", i),
			"role":  "teammate",
			"phase": "active",
		})
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			RPCID   string
			Payload map[string]any
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		if r.URL.Path == "/api/session/list" {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"type":   "server-response",
				"rpcId":  req.RPCID,
				"result": map[string]any{"ok": true, "value": map[string]any{"items": []any{}}},
			})
			return
		}
		args := req.Payload["args"].(map[string]any)
		request := args["request"].(map[string]any)
		sid := request["sessionId"].(string)
		if sid == "lead" {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"type":  "server-response",
				"rpcId": req.RPCID,
				"result": map[string]any{
					"ok": true,
					"value": map[string]any{
						"values": map[string]any{
							"agentTeam":      map[string]any{"members": members, "tasks": []any{}},
							"modelSelection": map[string]any{"next": map[string]any{"model": "lead-model"}},
						},
					},
				},
			})
			return
		}

		cur := inFlight.Add(1)
		for {
			prev := maxInFlight.Load()
			if cur <= prev || maxInFlight.CompareAndSwap(prev, cur) {
				break
			}
		}
		time.Sleep(25 * time.Millisecond)
		inFlight.Add(-1)

		if sid == "m-03" || sid == "m-08" {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"type":   "server-response",
				"rpcId":  req.RPCID,
				"result": map[string]any{"ok": false, "error": map[string]any{"message": "boom-" + sid}},
			})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"type":  "server-response",
			"rpcId": req.RPCID,
			"result": map[string]any{
				"ok": true,
				"value": map[string]any{
					"values": map[string]any{
						"modelSelection": map[string]any{"next": map[string]any{"model": "model-" + sid}},
					},
				},
			},
		})
	}))
	defer srv.Close()

	c := Client{Origin: srv.URL, HTTP: srv.Client()}
	team, err := c.SessionTeamWithOptions(context.Background(), "lead", TeamEnrichOptions{
		RunningBySession: map[string]bool{"m-01": true},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !team.StatusKnown {
		t.Fatal("expected StatusKnown=true when RunningBySession is supplied")
	}
	if max := maxInFlight.Load(); max < 2 || max > teamEnrichMaxConcurrency {
		t.Fatalf("expected bounded parallelism in [2, %d], got maxInFlight=%d", teamEnrichMaxConcurrency, max)
	}
	if len(team.Members) != memberCount+1 {
		t.Fatalf("expected %d members, got %d", memberCount+1, len(team.Members))
	}
	if team.Members[0].ID != "lead" || team.Members[0].ModelLabel != "lead-model" || team.Members[0].ModelError != "" {
		t.Fatalf("unexpected lead member: %+v", team.Members[0])
	}
	for i := 0; i < memberCount; i++ {
		wantID := fmt.Sprintf("m-%02d", i)
		got := team.Members[i+1]
		if got.ID != wantID {
			t.Fatalf("member order changed at index %d: got %q want %q", i+1, got.ID, wantID)
		}
		if wantID == "m-03" || wantID == "m-08" {
			if got.ModelLabel != "" || !strings.Contains(got.ModelError, "boom-"+wantID) {
				t.Fatalf("expected error for %s, got %+v", wantID, got)
			}
		} else {
			if got.ModelError != "" || got.ModelLabel != "model-"+wantID {
				t.Fatalf("unexpected result for %s: %+v", wantID, got)
			}
		}
	}
	if !team.Members[2].Running || team.Members[1].Running {
		t.Fatalf("unexpected running flags: m-00=%v m-01=%v", team.Members[1].Running, team.Members[2].Running)
	}
}

func TestEnrichTeamMembersRespectsContextCancellation(t *testing.T) {
	started := make(chan struct{}, 20)
	release := make(chan struct{})
	defer close(release)

	members := []any{map[string]any{"id": "lead", "name": "lead", "role": "lead", "phase": "active"}}
	for i := 0; i < 10; i++ {
		members = append(members, map[string]any{"id": fmt.Sprintf("m-%02d", i), "name": fmt.Sprintf("w-%02d", i), "role": "teammate", "phase": "active"})
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			RPCID   string
			Payload map[string]any
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		args := req.Payload["args"].(map[string]any)
		request := args["request"].(map[string]any)
		sid := request["sessionId"].(string)
		if sid == "lead" {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"type":  "server-response",
				"rpcId": req.RPCID,
				"result": map[string]any{
					"ok":    true,
					"value": map[string]any{"values": map[string]any{"agentTeam": map[string]any{"members": members, "tasks": []any{}}}},
				},
			})
			return
		}
		started <- struct{}{}
		select {
		case <-r.Context().Done():
		case <-release:
		}
	}))
	defer srv.Close()

	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		<-started
		cancel()
	}()

	c := Client{Origin: srv.URL, HTTP: srv.Client()}
	team, err := c.SessionTeamWithOptions(ctx, "lead", TeamEnrichOptions{RunningBySession: map[string]bool{}})
	if err != nil {
		t.Fatalf("unexpected error after lead succeeded: %v", err)
	}
	errorCount := 0
	for _, m := range team.Members[1:] {
		if m.ModelError != "" {
			errorCount++
		}
	}
	if errorCount == 0 {
		t.Fatal("expected canceled member enrichments to record context error")
	}
}

func TestTeamEnrichmentLatencyAndRPCReduction(t *testing.T) {
	const totalMembers = 12 // 1 lead + 2 active + 9 inactive
	const rpcLatency = 20 * time.Millisecond

	var totalRPCs atomic.Int32
	members := make([]any, 0, totalMembers)
	members = append(members, map[string]any{"id": "lead", "name": "lead", "role": "lead", "phase": "active"})
	members = append(members, map[string]any{"id": "active-1", "name": "a1", "role": "teammate", "phase": "active"})
	members = append(members, map[string]any{"id": "active-2", "name": "a2", "role": "teammate", "phase": "provisioning"})
	for i := 0; i < totalMembers-3; i++ {
		members = append(members, map[string]any{
			"id":    fmt.Sprintf("inactive-%02d", i),
			"name":  fmt.Sprintf("idle-%02d", i),
			"role":  "teammate",
			"phase": "active",
		})
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		totalRPCs.Add(1)
		time.Sleep(rpcLatency)
		var req struct {
			RPCID   string
			Payload map[string]any
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		var value any
		switch r.URL.Path {
		case "/dsh-project/detail":
			value = map[string]any{
				"project": map[string]any{
					"id":                   "p1",
					"coordinatorSessionId": "lead",
					"lifecycle":            "ready",
					"activity":             map[string]any{"state": "running", "runningJobSessionIds": []string{"active-1"}},
				},
				"workers": []any{
					map[string]any{"sessionId": "active-1", "phase": "running", "activeRunId": "run-1"},
				},
			}
		case "/api/session/list":
			value = map[string]any{"items": []any{map[string]any{"sessionId": "active-1", "running": true}}}
		case "/api/session/projections":
			args := req.Payload["args"].(map[string]any)
			request := args["request"].(map[string]any)
			sid := request["sessionId"].(string)
			values := map[string]any{
				"modelSelection": map[string]any{"next": map[string]any{"model": "model-" + sid}},
			}
			if sid == "lead" {
				values["agentTeam"] = map[string]any{"members": members, "tasks": []any{}}
			}
			value = map[string]any{"values": values}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"type": "server-response", "rpcId": req.RPCID, "result": map[string]any{"ok": true, "value": value}})
	}))
	defer srv.Close()

	c := Client{Origin: srv.URL, HTTP: srv.Client()}

	// Sequential baseline for 12 members would require 15 RPCs (detail + lead + list + 12 members)
	// and at least 15 * 20ms = 300ms.
	totalRPCs.Store(0)
	startFull := time.Now()
	fullOverview, err := c.TeamOverview(context.Background(), "p1")
	fullDuration := time.Since(startFull)
	if err != nil {
		t.Fatal(err)
	}
	fullRPCs := totalRPCs.Load()
	// detail + lead + list + 11 non-lead members = 14 RPCs (lead is not double-fetched).
	if fullRPCs != 14 {
		t.Fatalf("expected 14 RPCs for full parallel TeamOverview, got %d", fullRPCs)
	}
	if fullDuration >= 240*time.Millisecond {
		t.Fatalf("expected bounded parallel TeamOverview to beat sequential latency (<240ms), took %v", fullDuration)
	}

	known := make(map[string]string, len(fullOverview.Team.Members))
	for _, m := range fullOverview.Team.Members {
		known[m.ID] = m.ModelLabel
	}

	// Background poll with ready local session status + known labels:
	// detail (1) + lead projection (1) + active-1 (1) + active-2 (1) = 4 RPCs.
	totalRPCs.Store(0)
	startScoped := time.Now()
	scopedOverview, err := c.TeamOverviewWithOptions(context.Background(), "p1", TeamEnrichOptions{
		RunningBySession:   map[string]bool{"active-1": true},
		KnownModelLabels:   known,
		SkipInactiveModels: true,
	})
	scopedDuration := time.Since(startScoped)
	if err != nil {
		t.Fatal(err)
	}
	scopedRPCs := totalRPCs.Load()
	if scopedRPCs != 4 {
		t.Fatalf("expected 4 RPCs for scoped background poll (detail + lead + 2 active), got %d", scopedRPCs)
	}
	if scopedDuration >= 180*time.Millisecond {
		t.Fatalf("expected scoped background poll to complete well below sequential latency (<180ms), took %v", scopedDuration)
	}
	for i, m := range scopedOverview.Team.Members {
		if m.ModelLabel != fullOverview.Team.Members[i].ModelLabel {
			t.Fatalf("member %s label mismatch: got %q want %q", m.ID, m.ModelLabel, fullOverview.Team.Members[i].ModelLabel)
		}
	}
}

func BenchmarkTeamOverviewEnrichment(b *testing.B) {
	members := make([]any, 0, 12)
	members = append(members, map[string]any{"id": "lead", "name": "lead", "role": "lead", "phase": "active"})
	members = append(members, map[string]any{"id": "active-1", "name": "a1", "role": "teammate", "phase": "active"})
	known := map[string]string{"lead": "model-lead", "active-1": "model-active-1"}
	for i := 0; i < 10; i++ {
		id := fmt.Sprintf("inactive-%02d", i)
		members = append(members, map[string]any{"id": id, "name": id, "role": "teammate", "phase": "active"})
		known[id] = "model-" + id
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			RPCID   string
			Payload map[string]any
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		var value any
		switch r.URL.Path {
		case "/dsh-project/detail":
			value = map[string]any{
				"project": map[string]any{
					"id":                   "p1",
					"coordinatorSessionId": "lead",
					"lifecycle":            "ready",
					"activity":             map[string]any{"state": "running", "runningJobSessionIds": []string{"active-1"}},
				},
			}
		case "/api/session/list":
			value = map[string]any{"items": []any{map[string]any{"sessionId": "active-1", "running": true}}}
		case "/api/session/projections":
			args := req.Payload["args"].(map[string]any)
			request := args["request"].(map[string]any)
			sid := request["sessionId"].(string)
			values := map[string]any{"modelSelection": map[string]any{"next": map[string]any{"model": "model-" + sid}}}
			if sid == "lead" {
				values["agentTeam"] = map[string]any{"members": members, "tasks": []any{}}
			}
			value = map[string]any{"values": values}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"type": "server-response", "rpcId": req.RPCID, "result": map[string]any{"ok": true, "value": value}})
	}))
	defer srv.Close()

	c := Client{Origin: srv.URL, HTTP: srv.Client()}
	opts := TeamEnrichOptions{
		RunningBySession:   map[string]bool{"active-1": true},
		KnownModelLabels:   known,
		SkipInactiveModels: true,
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := c.TeamOverviewWithOptions(context.Background(), "p1", opts); err != nil {
			b.Fatal(err)
		}
	}
}
