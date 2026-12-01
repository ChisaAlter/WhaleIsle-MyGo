package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"whaleisle/internal/dsh"
	usagestore "whaleisle/internal/store/usage"
)

func writeAccountMenuTestRPC(w http.ResponseWriter, rpcID any, value any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"type":  "server-response",
		"rpcId": rpcID,
		"result": map[string]any{
			"ok":    true,
			"value": value,
		},
	})
}

func TestSidebarAccountProjectionUsesRealSessionStatus(t *testing.T) {
	t.Parallel()
	s := &mainState{}
	for _, tc := range []struct {
		name   string
		view   usagestore.ViewState
		signed bool
	}{
		{name: "credential stored", view: usagestore.ViewState{AccountStatus: "credential-stored"}, signed: true},
		{name: "signed out", view: usagestore.ViewState{AccountStatus: "signed-out"}},
		{name: "empty", view: usagestore.ViewState{}},
		{name: "profile without credential", view: usagestore.ViewState{Name: "Ada", Email: "ada@example.invalid"}},
		{name: "provider key only leaves usage empty", view: usagestore.ViewState{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			account := s.sidebarAccount(tc.view, nil)
			if account.SignedIn != tc.signed {
				t.Fatalf("SignedIn=%v, want %v", account.SignedIn, tc.signed)
			}
			if account.OnMenuOpen == nil {
				t.Fatal("sidebar account does not refresh its session when the menu opens")
			}
		})
	}
}

func TestSidebarAccountMenuOpenRefreshesStaleSession(t *testing.T) {
	var (
		getStateCalls    atomic.Int32
		statsCalls       atomic.Int32
		runningTaskCalls atomic.Int32
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		rpcID := body["rpcId"]
		switch {
		case strings.HasSuffix(r.URL.Path, "/usage-stats/overview"):
			statsCalls.Add(1)
			writeAccountMenuTestRPC(w, rpcID, json.RawMessage(`{"days":[],"totals":{"input":0,"output":0,"total":0},"sessionCount":0,"byModel":[],"allTime":{"totals":{"input":0,"output":0,"total":0},"sessionCount":0,"byModel":[]},"topSessions":[],"updatedAt":0}`))
		case strings.HasSuffix(r.URL.Path, "/api/account/getState"):
			getStateCalls.Add(1)
			writeAccountMenuTestRPC(w, rpcID, map[string]any{
				"status":  "credential-stored",
				"links":   map[string]any{"usageUrl": "https://usage.example.invalid", "topUpUrl": "https://topup.example.invalid"},
				"attempt": map[string]any{"id": "attempt-1", "phase": "succeeded"},
			})
		case strings.HasSuffix(r.URL.Path, "/api/account/getProfile"):
			writeAccountMenuTestRPC(w, rpcID, map[string]any{"status": "ready", "value": map[string]any{"id": "u1", "name": "Ada", "contact": "ada@example.invalid"}})
		case strings.HasSuffix(r.URL.Path, "/api/account/getBalance"):
			writeAccountMenuTestRPC(w, rpcID, map[string]any{"status": "ready", "value": []any{}, "bonusWallets": []any{}})
		case strings.HasSuffix(r.URL.Path, "/api/account/hasRunningAccountTasks"):
			runningTaskCalls.Add(1)
			writeAccountMenuTestRPC(w, rpcID, false)
		default:
			writeAccountMenuTestRPC(w, rpcID, map[string]any{})
		}
	}))
	defer srv.Close()

	store := usagestore.New()
	store.Attach(&dsh.Client{Endpoint: dsh.Endpoint{Origin: srv.URL}}, nil)
	defer store.Detach()
	s := &mainState{usage: store}
	account := s.sidebarAccount(usagestore.ViewState{}, nil)
	if account.SignedIn {
		t.Fatal("fixture began signed in")
	}
	account.OnMenuOpen()

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		v := store.Snapshot().Value
		if v.AccountStatus == "credential-stored" && v.Name == "Ada" {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	got := store.Snapshot().Value
	if got.AccountStatus != "credential-stored" || got.Name != "Ada" {
		t.Fatalf("menu-open refresh state=%+v, want credential-stored with Ada", got)
	}
	if getStateCalls.Load() == 0 {
		t.Fatal("menu-open refresh did not re-read account/getState")
	}
	if statsCalls.Load() != 0 || runningTaskCalls.Load() != 0 {
		t.Fatalf("menu-open refresh fired unrelated RPCs: stats=%d tasks=%d", statsCalls.Load(), runningTaskCalls.Load())
	}
	if !usagestore.AccountSignedIn(got) {
		t.Fatalf("refreshed snapshot is not signed in: %+v", got)
	}
}
