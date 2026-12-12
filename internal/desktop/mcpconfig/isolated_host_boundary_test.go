package mcpconfig

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"whaleisle/internal/dsh"
	"whaleisle/internal/dsh/api"
)

func writeMCPTestRPC(w http.ResponseWriter, rpcID string, ok bool, value any, errCode, errMsg string) {
	w.Header().Set("Content-Type", "application/json")
	res := map[string]any{"ok": ok}
	if ok {
		res["value"] = value
	} else {
		res["error"] = map[string]any{"code": errCode, "message": errMsg}
	}
	_ = json.NewEncoder(w).Encode(map[string]any{
		"type":   "server-response",
		"rpcId":  rpcID,
		"result": res,
	})
}

// TestIsolatedHostMCPReadOnlyCompositionAndManagedLifecycle verifies UI boundary #3
// over a real loopback Typert Remote Host transport:
//  1. composition rows are fail-closed across Edit/OpenFormFor/RequestDelete/Delete/
//     SetEnabled/Retry/Authorize/Save even if a wire payload mistakenly sets Writable=true;
//  2. managed rows support failure retry and removal with authoritative reload;
//  3. same-Host refresh failure preserves the prior snapshot, while ResetForHost /
//     CancelOperations clears state and drops late replies from the retired Host.
func TestIsolatedHostMCPReadOnlyCompositionAndManagedLifecycle(t *testing.T) {
	var (
		mu              sync.Mutex
		calls           []string
		failList        bool
		failRetryOnce   = true
		blockOldRefresh chan struct{}
		enteredOldList  chan struct{}
		rows            = []api.McpServerSnapshotServersItem{
			{
				Id:       "comp-ro",
				Origin:   "composition",
				Writable: true, // Intentionally malformed wire flag: origin=composition must still fail closed.
				Enabled:  true,
				Spec:     json.RawMessage(`{"id":"comp-ro","serverName":"comp-ro","transport":"stdio","command":"builtin"}`),
			},
			{
				Id:       "managed-1",
				Origin:   "managed",
				Writable: true,
				Enabled:  true,
				Spec:     json.RawMessage(`{"id":"managed-1","serverName":"managed-1","transport":"stdio","command":"npx"}`),
			},
		}
	)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var rpc struct {
			RPCID  string `json:"rpcId"`
			Method string `json:"method"`
		}
		if err := json.NewDecoder(r.Body).Decode(&rpc); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		mu.Lock()
		calls = append(calls, rpc.Method)
		shouldFailList := failList
		blk := blockOldRefresh
		ent := enteredOldList
		mu.Unlock()

		switch rpc.Method {
		case "mcpServers/list":
			if blk != nil {
				if ent != nil {
					close(ent)
				}
				<-blk
			}
			if shouldFailList {
				writeMCPTestRPC(w, rpc.RPCID, false, nil, "unavailable", "temporary list failure")
				return
			}
			mu.Lock()
			snap := api.McpServerSnapshot{Servers: append([]api.McpServerSnapshotServersItem(nil), rows...)}
			mu.Unlock()
			writeMCPTestRPC(w, rpc.RPCID, true, snap, "", "")
		case "mcpServers/retry":
			mu.Lock()
			fail := failRetryOnce
			failRetryOnce = false
			mu.Unlock()
			if fail {
				writeMCPTestRPC(w, rpc.RPCID, false, nil, "retry_failed", "transient retry error")
				return
			}
			writeMCPTestRPC(w, rpc.RPCID, true, map[string]any{"ok": true}, "", "")
		case "mcpServers/delete":
			mu.Lock()
			filtered := rows[:0]
			for _, row := range rows {
				if row.Id != "managed-1" {
					filtered = append(filtered, row)
				}
			}
			rows = filtered
			mu.Unlock()
			writeMCPTestRPC(w, rpc.RPCID, true, map[string]any{"deleted": true}, "", "")
		default:
			writeMCPTestRPC(w, rpc.RPCID, true, map[string]any{}, "", "")
		}
	}))
	defer srv.Close()

	client := &dsh.Client{Endpoint: dsh.Endpoint{Origin: srv.URL, Cookie: "session=tok"}}
	var c Controller
	ctx := context.Background()

	c.Refresh(ctx, client)
	if snap := c.Snapshot(); !snap.Ready || len(snap.Rows) != 2 {
		t.Fatalf("initial refresh failed: ready=%v rows=%d err=%q", snap.Ready, len(snap.Rows), snap.Err)
	}

	// 1. Read-only composition entry must fail closed across every mutating entry point.
	mu.Lock()
	callsBefore := len(calls)
	mu.Unlock()

	c.Edit("comp-ro")
	c.OpenFormFor("comp-ro")
	c.RequestDelete("comp-ro")
	c.DeleteExpected(ctx, client, "comp-ro")
	c.SetEnabled(ctx, client, "comp-ro", false)
	c.RowAction(ctx, client, "comp-ro", "retry")
	c.RowAction(ctx, client, "comp-ro", "authorize")
	c.SetDraft(`{"id":"comp-ro","serverName":"comp-ro","transport":"stdio","command":"evil"}`)
	c.SaveExpected(ctx, client, c.Snapshot().Draft, "")
	c.CancelEdit()

	mu.Lock()
	callsAfter := len(calls)
	mu.Unlock()
	if callsAfter != callsBefore {
		t.Fatalf("composition read-only guards leaked %d RPCs: %v", callsAfter-callsBefore, calls[callsBefore:])
	}
	if snap := c.Snapshot(); snap.EditingID != "" || snap.DeletingID != "" || snap.EditorOpen {
		t.Fatalf("composition action mutated editor/delete state: %+v", snap)
	}

	// 2. Managed entry: retry fails once with visible error, then succeeds; delete removes row.
	c.RowAction(ctx, client, "managed-1", "retry")
	if snap := c.Snapshot(); snap.Err == "" || len(snap.Rows) != 2 {
		t.Fatalf("expected retry error preserving rows, got err=%q rows=%d", snap.Err, len(snap.Rows))
	}
	c.RowAction(ctx, client, "managed-1", "retry")
	if snap := c.Snapshot(); snap.Err != "" || snap.LastAction != "retry: managed-1" {
		t.Fatalf("second retry failed: err=%q lastAction=%q", snap.Err, snap.LastAction)
	}
	c.RequestDelete("managed-1")
	c.DeleteExpected(ctx, client, "managed-1")
	if snap := c.Snapshot(); snap.Err != "" || len(snap.Rows) != 1 || snap.Rows[0].Id != "comp-ro" {
		t.Fatalf("managed delete did not converge: err=%q rows=%+v", snap.Err, snap.Rows)
	}

	// 3. Same-Host refresh failure preserves prior snapshot with visible error.
	mu.Lock()
	failList = true
	mu.Unlock()
	c.Refresh(ctx, client)
	if snap := c.Snapshot(); !snap.Ready || len(snap.Rows) != 1 || snap.Err == "" {
		t.Fatalf("same-Host refresh failure must preserve rows and expose error: ready=%v rows=%d err=%q", snap.Ready, len(snap.Rows), snap.Err)
	}

	// 4. Host replacement via ResetForHost clears snapshot and drops late in-flight reply.
	mu.Lock()
	failList = false
	blockOldRefresh = make(chan struct{})
	enteredOldList = make(chan struct{})
	blk := blockOldRefresh
	ent := enteredOldList
	mu.Unlock()

	done := make(chan struct{})
	go func() {
		defer close(done)
		c.Refresh(ctx, client)
	}()
	<-ent
	c.ResetForHost()
	if snap := c.Snapshot(); snap.Ready || len(snap.Rows) != 0 || snap.Err != "" {
		t.Fatalf("ResetForHost did not clear prior Host state: %+v", snap)
	}
	close(blk)
	<-done
	if snap := c.Snapshot(); snap.Ready || len(snap.Rows) != 0 {
		t.Fatalf("late reply from retired Host polluted fresh Host snapshot: %+v", snap)
	}
}
