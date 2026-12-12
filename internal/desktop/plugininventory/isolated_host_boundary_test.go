package plugininventory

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

func writeInventoryTestRPC(w http.ResponseWriter, rpcID string, ok bool, value any, errCode, errMsg string) {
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

// TestIsolatedHostPluginInventoryEnablementRuntimeAndHostSwap verifies UI boundary #3
// over a real loopback Typert Remote Host transport:
//  1. configured enabled plugins without a running fiber keep Enabled="enabled" and Phase="";
//  2. same-Host refresh failure keeps the previous inventory snapshot with an explicit fault;
//  3. attaching a replacement Host immediately clears prior rows and drops late in-flight replies.
func TestIsolatedHostPluginInventoryEnablementRuntimeAndHostSwap(t *testing.T) {
	var (
		mu          sync.Mutex
		failNext    bool
		blockCall   chan struct{}
		enteredCall chan struct{}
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
		if rpc.Method != api.PluginInventoryListMethod {
			writeInventoryTestRPC(w, rpc.RPCID, true, map[string]any{}, "", "")
			return
		}
		mu.Lock()
		fail := failNext
		blk := blockCall
		ent := enteredCall
		mu.Unlock()
		if blk != nil {
			if ent != nil {
				close(ent)
			}
			<-blk
		}
		if fail {
			writeInventoryTestRPC(w, rpc.RPCID, false, nil, "unavailable", "inventory read unavailable")
			return
		}
		result := api.PluginInventorySnapshot{
			Entries: []api.PluginInventorySnapshotEntriesItem{
				{EntryId: "cfg-only", ModuleName: "@scope/cfg-only", Enabled: true, FiberPhase: ""},
				{EntryId: "running-ok", ModuleName: "@scope/running-ok", Enabled: true, FiberPhase: "active"},
				{EntryId: "broken-run", ModuleName: "@scope/broken-run", Enabled: true, FiberPhase: "failed"},
			},
		}
		writeInventoryTestRPC(w, rpc.RPCID, true, result, "", "")
	}))
	defer srv.Close()

	clientA := &dsh.Client{Endpoint: dsh.Endpoint{Origin: srv.URL, Cookie: "session=host-a"}}
	clientB := &dsh.Client{Endpoint: dsh.Endpoint{Origin: srv.URL, Cookie: "session=host-b"}}

	var c Controller
	c.Attach(clientA)
	c.Refresh(context.Background())

	snap := c.Snapshot().Value
	if !snap.Ready || len(snap.Global) != 3 || snap.Err != nil {
		t.Fatalf("initial inventory refresh failed: ready=%v rows=%d err=%v", snap.Ready, len(snap.Global), snap.Err)
	}
	if snap.Global[0].Enabled != "enabled" || snap.Global[0].Phase != "" {
		t.Fatalf("configured-only plugin should keep Enabled=enabled and empty runtime Phase: %+v", snap.Global[0])
	}
	if snap.Global[1].Phase != "active" || snap.Global[2].Phase != "failed" {
		t.Fatalf("runtime phases mismatch: %+v", snap.Global)
	}

	// Same-Host refresh failure preserves prior inventory while surfacing the error.
	mu.Lock()
	failNext = true
	mu.Unlock()
	c.Refresh(context.Background())
	failedSnap := c.Snapshot().Value
	if !failedSnap.Ready || len(failedSnap.Global) != 3 || failedSnap.Err == nil {
		t.Fatalf("same-Host refresh failure lost prior inventory or fault: ready=%v rows=%d err=%v", failedSnap.Ready, len(failedSnap.Global), failedSnap.Err)
	}

	// Host replacement clears prior rows immediately and ignores late replies from Host A.
	mu.Lock()
	failNext = false
	blockCall = make(chan struct{})
	enteredCall = make(chan struct{})
	blk := blockCall
	ent := enteredCall
	mu.Unlock()

	done := make(chan struct{})
	go func() {
		defer close(done)
		c.Refresh(context.Background())
	}()
	<-ent

	c.Attach(clientB)
	swapped := c.Snapshot().Value
	if swapped.Ready || len(swapped.Global) != 0 || swapped.Err != nil {
		t.Fatalf("Attach(clientB) did not clear Host A snapshot: ready=%v rows=%d err=%v", swapped.Ready, len(swapped.Global), swapped.Err)
	}

	close(blk)
	<-done
	afterLate := c.Snapshot().Value
	if afterLate.Ready || len(afterLate.Global) != 0 {
		t.Fatalf("late reply from retired Host A leaked into Host B snapshot: %+v", afterLate)
	}
}
