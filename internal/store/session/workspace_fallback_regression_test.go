package session

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"whaleisle/internal/dsh"
	"whaleisle/internal/dsh/api"
)

func writeSessionTestRPC(w http.ResponseWriter, rpcID string, value any) {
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

func TestCreateWorkspaceOrScratchSessionFallbackUsesWorkspaceIDOrScratch(t *testing.T) {
	t.Run("registered-workspace-sends-workspaceId", func(t *testing.T) {
		var (
			mu     sync.Mutex
			reqGot api.SessionCreateRequest
			done   = make(chan struct{}, 1)
		)
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var rpc struct {
				RPCID   string `json:"rpcId"`
				Method  string `json:"method"`
				Payload struct {
					Args struct {
						Request api.SessionCreateRequest `json:"request"`
					} `json:"args"`
				} `json:"payload"`
			}
			_ = json.NewDecoder(r.Body).Decode(&rpc)
			switch rpc.Method {
			case "session/create":
				mu.Lock()
				reqGot = rpc.Payload.Args.Request
				mu.Unlock()
				select {
				case done <- struct{}{}:
				default:
				}
				writeSessionTestRPC(w, rpc.RPCID, map[string]any{"sessionId": "session-ws-1"})
			default:
				writeSessionTestRPC(w, rpc.RPCID, map[string]any{"items": []any{}})
			}
		}))
		defer srv.Close()

		store := New()
		client := &dsh.Client{Endpoint: dsh.Endpoint{Origin: srv.URL, Cookie: "session=tok"}}
		store.mu.Lock()
		store.client = client
		store.eventsGeneration = 3
		store.workspaceReady = true
		store.cwd = "/repo/demo"
		store.workspaceID = "ws-demo"
		store.workspaceOrder = []string{"ws-demo"}
		store.workspaceMemberships = map[string]workspaceMembership{
			"ws-demo": {WorkspaceID: "ws-demo", Path: "/repo/demo"},
		}
		store.mu.Unlock()

		store.CreateWorkspaceOrScratchSession(context.Background(), 3)
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			t.Fatal("timed out waiting for session/create")
		}
		mu.Lock()
		defer mu.Unlock()
		if reqGot.WorkspaceId == nil || *reqGot.WorkspaceId != "ws-demo" {
			t.Fatalf("WorkspaceId = %v, want ws-demo", reqGot.WorkspaceId)
		}
		if reqGot.Cwd != nil {
			t.Fatalf("registered workspace create unexpectedly sent raw Cwd = %q", *reqGot.Cwd)
		}
	})

	t.Run("no-registered-workspace-falls-back-to-scratch", func(t *testing.T) {
		var (
			mu     sync.Mutex
			reqGot api.SessionCreateRequest
			done   = make(chan struct{}, 1)
		)
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var rpc struct {
				RPCID   string `json:"rpcId"`
				Method  string `json:"method"`
				Payload struct {
					Args struct {
						Request api.SessionCreateRequest `json:"request"`
					} `json:"args"`
				} `json:"payload"`
			}
			_ = json.NewDecoder(r.Body).Decode(&rpc)
			switch rpc.Method {
			case "session/create":
				mu.Lock()
				reqGot = rpc.Payload.Args.Request
				mu.Unlock()
				select {
				case done <- struct{}{}:
				default:
				}
				writeSessionTestRPC(w, rpc.RPCID, map[string]any{"sessionId": "session-scratch-1"})
			default:
				writeSessionTestRPC(w, rpc.RPCID, map[string]any{"items": []any{}})
			}
		}))
		defer srv.Close()

		store := New()
		client := &dsh.Client{Endpoint: dsh.Endpoint{Origin: srv.URL, Cookie: "session=tok"}}
		store.mu.Lock()
		store.client = client
		store.eventsGeneration = 4
		store.workspaceReady = true
		store.scratchCwd = "/user/no-workspace"
		store.cwd = "/unregistered"
		store.mu.Unlock()

		store.CreateWorkspaceOrScratchSession(context.Background(), 4)
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			t.Fatal("timed out waiting for scratch session/create")
		}
		mu.Lock()
		defer mu.Unlock()
		if reqGot.WorkspaceId != nil {
			t.Fatalf("scratch fallback unexpectedly sent WorkspaceId = %q", *reqGot.WorkspaceId)
		}
		if reqGot.Cwd == nil || *reqGot.Cwd != "/user/no-workspace" {
			t.Fatalf("scratch fallback Cwd = %v, want /user/no-workspace", reqGot.Cwd)
		}
	})

	t.Run("runCreateSessionOwned-attaches-registered-workspaceId", func(t *testing.T) {
		var reqGot api.SessionCreateRequest
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var rpc struct {
				RPCID   string `json:"rpcId"`
				Method  string `json:"method"`
				Payload struct {
					Args struct {
						Request api.SessionCreateRequest `json:"request"`
					} `json:"args"`
				} `json:"payload"`
			}
			_ = json.NewDecoder(r.Body).Decode(&rpc)
			if rpc.Method == "session/create" {
				reqGot = rpc.Payload.Args.Request
				writeSessionTestRPC(w, rpc.RPCID, map[string]any{"sessionId": "session-direct-ws"})
				return
			}
			writeSessionTestRPC(w, rpc.RPCID, map[string]any{"items": []any{}})
		}))
		defer srv.Close()

		store := New()
		client := &dsh.Client{Endpoint: dsh.Endpoint{Origin: srv.URL, Cookie: "session=tok"}}
		store.mu.Lock()
		store.client = client
		store.eventsGeneration = 5
		store.workspaceReady = true
		store.workspaceOrder = []string{"ws-owned"}
		store.workspaceMemberships = map[string]workspaceMembership{
			"ws-owned": {WorkspaceID: "ws-owned", Path: "/repo/owned"},
		}
		nav, follow, sel := store.workspaceNavigationToken, store.followGeneration, store.selectedID
		store.mu.Unlock()

		store.runCreateSessionOwned(context.Background(), client, 5, "/repo/owned", "", nav, follow, sel)
		if reqGot.WorkspaceId == nil || *reqGot.WorkspaceId != "ws-owned" {
			t.Fatalf("runCreateSessionOwned WorkspaceId = %v, want ws-owned", reqGot.WorkspaceId)
		}
		if reqGot.Cwd != nil {
			t.Fatalf("runCreateSessionOwned unexpectedly sent raw Cwd = %q", *reqGot.Cwd)
		}
	})
}
