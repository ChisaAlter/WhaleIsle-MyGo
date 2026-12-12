package schedule

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"whaleisle/internal/dsh"
)

const cleanupEnded = `[{"id":"ended","sessionId":"fixture-a","title":"Finished fixture","status":"ended"}]`

type cleanupFixture struct {
	store    *Store
	client   *dsh.Client
	reads    atomic.Int32
	cleanups atomic.Int32
}

func newCleanupFixture(t *testing.T, compatible bool, catalog, cleanupResponse string, pending <-chan struct{}) *cleanupFixture {
	t.Helper()
	f := &cleanupFixture{store: New()}
	f.client = &dsh.Client{Endpoint: dsh.Endpoint{Origin: "http://schedule-fixture.invalid"}}
	f.client.HTTP = &http.Client{Transport: catalogTransport(func(req *http.Request) (*http.Response, error) {
		var call struct {
			RPCID   string `json:"rpcId"`
			Method  string
			Payload struct {
				Args map[string]json.RawMessage
			}
		}
		if err := json.NewDecoder(req.Body).Decode(&call); err != nil {
			return nil, err
		}
		result := `{"ok":true,"value":` + catalog + "}"
		switch call.Method {
		case "schedule/catalog":
			f.reads.Add(1)
		case "schedule/deleteInactive":
			f.cleanups.Add(1)
			if len(call.Payload.Args) != 0 {
				t.Errorf("a Host-wide cleanup must not send a selector: %v", call.Payload.Args)
			}
			if pending != nil {
				select {
				case <-pending:
				case <-req.Context().Done():
					return nil, req.Context().Err()
				}
			}
			if cleanupResponse == "" {
				t.Error("cleanup RPC sent without a test confirmation")
				return nil, fmt.Errorf("unconfirmed fixture cleanup")
			}
			result = cleanupResponse
		default:
			t.Errorf("unexpected RPC, including per-task fallback: %q", call.Method)
			return nil, fmt.Errorf("unexpected fixture RPC")
		}
		body := fmt.Sprintf(`{"type":"server-response","rpcId":%q,"result":%s}`, call.RPCID, result)
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body))}, nil
	})}
	f.store.AttachWithVerifiedCleanup(f.client, nil, compatible)
	t.Cleanup(f.store.Detach)
	f.store.Refresh(context.Background(), "fixture-session")
	waitEndedCleanup(t, f.store, func(v ViewState) bool { return v.CatalogReady })
	return f
}

func waitEndedCleanup(t *testing.T, s *Store, settled func(ViewState) bool) ViewState {
	t.Helper()
	deadline := time.NewTimer(3 * time.Second)
	defer deadline.Stop()
	for {
		changed := s.Changed()
		v := s.Published().Value
		if settled(v) {
			return v
		}
		select {
		case <-changed:
		case <-deadline.C:
			t.Fatalf("fixture did not settle; last view: %+v", v)
		}
	}
}

func TestEndedBulkCleanupRequiresVerifiedHostAndTerminalCatalog(t *testing.T) {
	for _, tc := range []struct {
		name       string
		compatible bool
		catalog    string
	}{
		{"unverified-host", false, cleanupEnded},
		{"active", true, strings.Replace(cleanupEnded, `"ended"}`, `"active"}`, 1)},
		{"paused", true, strings.Replace(cleanupEnded, `"ended"}`, `"paused"}`, 1)},
		{"legacy-inactive", true, strings.Replace(cleanupEnded, `"ended"}`, `"inactive"}`, 1)},
		{"empty", true, "[]"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newCleanupFixture(t, tc.compatible, tc.catalog, "", nil)
			shown := f.store.Published().Value
			if shown.EndedCleanupAvailable || f.store.ReviewEndedCleanup(shown) != nil || f.cleanups.Load() != 0 {
				t.Fatal("unverified Host or ambiguous terminal rows admitted cleanup")
			}
		})
	}
}

func TestEndedBulkCleanupRejectsStaleReviewAndDispatch(t *testing.T) {
	for _, change := range []string{"catalog-before-confirmation", "host-before-confirmation", "catalog-before-dispatch", "host-before-dispatch"} {
		t.Run(change, func(t *testing.T) {
			f := newCleanupFixture(t, true, cleanupEnded, "", nil)
			v := f.store.Published().Value
			review := f.store.ReviewEndedCleanup(v)
			if review == nil {
				t.Fatal("verified ended catalog could not be reviewed")
			}
			s := f.store
			switch change {
			case "host-before-dispatch":
				// Synchronously replace the Host from the admission notification,
				// after the user's confirmation but before the worker is queued.
				replacement := &dsh.Client{
					Endpoint: dsh.Endpoint{Origin: f.client.Endpoint.Origin, Cookie: "fixture-replacement"},
					HTTP:     f.client.HTTP,
				}
				s.AttachWithVerifiedCleanup(f.client, func() {
					if s.Published().Value.Busy {
						s.AttachWithVerifiedCleanup(replacement, nil, true)
					}
				}, true)
			case "catalog-before-confirmation":
				s.Refresh(context.Background(), "fixture-session")
			case "host-before-confirmation":
				s.Detach()
			case "catalog-before-dispatch":
				// The admission notification happens before the cleanup worker.
				// Reuse it to inject a newer read in that exact interval.
				var once atomic.Bool
				s.AttachWithVerifiedCleanup(f.client, func() {
					if s.Published().Value.Busy && once.CompareAndSwap(false, true) {
						s.Refresh(context.Background(), "fixture-session")
					}
				}, true)
			}
			if accepted := review.Confirm(); accepted != strings.HasSuffix(change, "-before-dispatch") {
				t.Fatalf("stale review admission = %v", accepted)
			}
			if change == "host-before-dispatch" {
				// Wake the abandoned worker, independent of goroutine scheduling.
				review.run()
				after := s.Published().Value
				if after.ConnectionEpoch <= v.ConnectionEpoch || after.Busy || after.EndedCleanupNotice != nil {
					t.Fatalf("abandoned cleanup affected the replacement Host: %+v", after)
				}
			}
			if change == "catalog-before-dispatch" {
				waitEndedCleanup(t, s, func(v ViewState) bool {
					return v.EndedCleanupNotice != nil && v.EndedCleanupNotice.Stale
				})
			}
			if f.cleanups.Load() != 0 {
				t.Fatal("stale review sent a cleanup")
			}
		})
	}
}

func TestEndedBulkCleanupDispatchesOnceAndReadsBackAllOutcomes(t *testing.T) {
	for _, tc := range []struct {
		name, reply string
		failure     bool
		deleted     int
	}{
		{"acknowledged", `{"ok":true,"value":{"deleted":2}}`, false, 2},
		{"zero", `{"ok":true,"value":{"deleted":0}}`, false, 0},
		{"unknown", `{"ok":true,"value":{}}`, true, 0},
		{"rejected", `{"ok":false,"error":{"code":"fixture_unknown","message":"Isolated fixture failure"}}`, true, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			gate := make(chan struct{})
			f := newCleanupFixture(t, true, cleanupEnded, tc.reply, gate)
			before := f.store.Published().Value
			review := f.store.ReviewEndedCleanup(before)
			if review == nil || f.cleanups.Load() != 0 {
				close(gate)
				t.Fatal("verified ended review missing or opening review sent a call")
			}
			first, repeated := review.Confirm(), review.Confirm()
			close(gate)
			if !first || repeated {
				t.Fatalf("expected explicitly confirmed write to be admitted once; first=%v repeated=%v", first, repeated)
			}
			after := waitEndedCleanup(t, f.store, func(v ViewState) bool {
				return v.CatalogReady && v.CatalogRevision > before.CatalogRevision && v.EndedCleanupNotice != nil
			})
			n := after.EndedCleanupNotice
			if f.cleanups.Load() != 1 || f.reads.Load() != 2 || n.Failure != tc.failure || n.Deleted != tc.deleted || n.Stale {
				t.Fatalf("incorrect cleanup and readback: writes=%d reads=%d outcome=%+v", f.cleanups.Load(), f.reads.Load(), n)
			}
			if review.Confirm() {
				t.Fatal("old review remained usable after readback")
			}
		})
	}
}
