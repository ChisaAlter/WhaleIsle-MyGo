package settings

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"whaleisle/internal/dsh"
)

func TestRefreshDescribePublishesBeforePermissionDefaultsSettle(t *testing.T) {
	permStarted := make(chan struct{}, 2)
	releasePerm := make(chan struct{})
	var releaseOnce sync.Once
	closeRelease := func() { releaseOnce.Do(func() { close(releasePerm) }) }
	t.Cleanup(closeRelease)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		switch {
		case strings.HasSuffix(r.URL.Path, "/settings/describe"):
			rpcOK(w, body["rpcId"], map[string]any{
				"writable":    true,
				"hasDocument": true,
				"namespaces": []map[string]any{
					{
						"ns":       "permission",
						"schema":   json.RawMessage(permissionSchema),
						"value":    map[string]any{"defaultPreset": "read-only"},
						"revision": 1.0,
					},
					{
						"ns":       "ui-theme",
						"schema":   json.RawMessage(`{"type":"object"}`),
						"value":    map[string]any{"preference": "light", "backgroundEffect": "gradient"},
						"revision": 2.0,
					},
				},
			})
		case strings.HasSuffix(r.URL.Path, "/permissionPresets/catalog"):
			select {
			case permStarted <- struct{}{}:
			default:
			}
			select {
			case <-releasePerm:
			case <-r.Context().Done():
				return
			}
			rpcOK(w, body["rpcId"], map[string]any{
				"defaultPreset": "default",
				"defaultOptions": []map[string]any{
					{"value": "default", "name": "Default"},
					{"value": "read-only", "name": "Read Only"},
				},
			})
		default:
			rpcOK(w, body["rpcId"], map[string]any{})
		}
	}))
	defer srv.Close()

	st := New()
	var notifyCount atomic.Int32
	client := dsh.NewGenerationClient(dsh.Endpoint{Origin: srv.URL})
	t.Cleanup(client.Close)
	st.Attach(client, func() { notifyCount.Add(1) })
	t.Cleanup(st.Detach)

	st.RefreshDescribe(context.Background())

	deadline := time.Now().Add(3 * time.Second)
	for {
		snap := st.Snapshot().Value
		if snap.Described && !snap.Loading {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for Described while permissionPresets/catalog blocked: %+v", snap)
		}
		time.Sleep(5 * time.Millisecond)
	}

	snap := st.Snapshot().Value
	if !snap.Described || snap.Loading {
		t.Fatalf("expected Described=true, Loading=false before permissionPresets/catalog finished: %+v", snap)
	}
	if snap.PermissionDefaults.Loaded {
		t.Fatal("PermissionDefaults.Loaded should still be false before permissionPresets/catalog returns")
	}
	foundTheme := false
	for _, ns := range snap.Namespaces {
		if ns.NS == "ui-theme" {
			foundTheme = true
			break
		}
	}
	if !foundTheme {
		t.Fatal("ui-theme namespace missing from snapshot before permissionPresets/catalog completed")
	}

	select {
	case <-permStarted:
	case <-time.After(3 * time.Second):
		t.Fatal("permissionPresets/catalog was never requested")
	}

	closeRelease()

	deadline = time.Now().Add(3 * time.Second)
	for !st.Snapshot().Value.PermissionDefaults.Loaded {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for PermissionDefaults.Loaded: %+v", st.Snapshot().Value.PermissionDefaults)
		}
		time.Sleep(5 * time.Millisecond)
	}
	got := st.Snapshot().Value.PermissionDefaults
	if got.DefaultPreset != "default" || len(got.Options) != 2 {
		t.Fatalf("unexpected PermissionDefaults = %+v", got)
	}
}

func TestDetachCancelsInFlightPermissionDefaultsWithoutPollutingState(t *testing.T) {
	permStarted := make(chan struct{}, 2)
	permCanceled := make(chan struct{}, 2)
	permDone := make(chan struct{}, 2)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		switch {
		case strings.HasSuffix(r.URL.Path, "/settings/describe"):
			rpcOK(w, body["rpcId"], map[string]any{
				"writable":    true,
				"hasDocument": true,
				"namespaces": []map[string]any{{
					"ns":       "permission",
					"schema":   json.RawMessage(permissionSchema),
					"value":    map[string]any{},
					"revision": 1.0,
				}},
			})
		case strings.HasSuffix(r.URL.Path, "/permissionPresets/catalog"):
			select {
			case permStarted <- struct{}{}:
			default:
			}
			<-r.Context().Done()
			select {
			case permCanceled <- struct{}{}:
			default:
			}
			select {
			case permDone <- struct{}{}:
			default:
			}
		default:
			rpcOK(w, body["rpcId"], map[string]any{})
		}
	}))
	defer srv.Close()

	st := New()
	client := dsh.NewGenerationClient(dsh.Endpoint{Origin: srv.URL})
	t.Cleanup(client.Close)
	st.Attach(client, nil)
	st.RefreshDescribe(context.Background())

	select {
	case <-permStarted:
	case <-time.After(3 * time.Second):
		t.Fatal("permissionPresets/catalog did not start")
	}

	st.Detach()

	select {
	case <-permCanceled:
	case <-time.After(3 * time.Second):
		t.Fatal("Detach did not cancel in-flight permissionPresets/catalog request")
	}
	select {
	case <-permDone:
	case <-time.After(3 * time.Second):
		t.Fatal("permissionPresets/catalog handler did not unwind")
	}

	time.Sleep(30 * time.Millisecond)
	snap := st.Snapshot().Value
	if snap.ClientReady || snap.Described || snap.PermissionDefaults.Loaded || snap.PermissionDefaults.Err != "" {
		t.Fatalf("detached store retained or received stale permission defaults: %+v", snap)
	}
}
