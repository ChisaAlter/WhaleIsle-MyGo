package usage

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

	"whaleisle/internal/accountdetails"
	"whaleisle/internal/dsh"
)

func TestAccountSignedInRequiresARealAccountSession(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		view   ViewState
		signed bool
	}{
		{name: "stored credential", view: ViewState{AccountStatus: "credential-stored"}, signed: true},
		{name: "signed out", view: ViewState{AccountStatus: "signed-out"}},
		{name: "empty snapshot", view: ViewState{}},
		{name: "unknown status", view: ViewState{AccountStatus: "unknown", Name: "Ada", Email: "ada@example.invalid"}},
		{name: "profile without credential status", view: ViewState{Name: "Ada", Email: "ada@example.invalid"}},
		{name: "provider key only leaves account empty", view: ViewState{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := AccountSignedIn(tc.view); got != tc.signed {
				t.Fatalf("AccountSignedIn(%+v)=%v, want %v", tc.view, got, tc.signed)
			}
		})
	}
}

func writeSessionTestRPC(w http.ResponseWriter, rpcID any, value any) {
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

func waitUsageSnap(t *testing.T, st *Store, desc string, pred func(ViewState) bool) ViewState {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		v := st.Snapshot().Value
		if pred(v) {
			return v
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("%s did not settle; last=%+v", desc, st.Snapshot().Value)
	return ViewState{}
}

func TestRefreshAccountSessionPreservesSignedInDetailsAndHandlesTransientErrorAndSignOut(t *testing.T) {
	var (
		mu              sync.Mutex
		hostStatus      = AccountStatusCredentialStored
		failGetState    = false
		blockGetState   chan struct{}
		getStateEntered chan struct{}
		getStateDone    chan struct{}

		getStateCalls    atomic.Int32
		getProfileCalls  atomic.Int32
		getBalanceCalls  atomic.Int32
		statsCalls       atomic.Int32
		runningTaskCalls atomic.Int32
		jobListCalls     atomic.Int32
	)
	avatar := "https://cdn.example.invalid/ada.png"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		rpcID := body["rpcId"]
		switch {
		case strings.HasSuffix(r.URL.Path, "/usage-stats/overview"):
			statsCalls.Add(1)
			writeSessionTestRPC(w, rpcID, json.RawMessage(`{"days":[],"totals":{"input":0,"output":0,"total":0},"sessionCount":0,"byModel":[],"allTime":{"totals":{"input":0,"output":0,"total":0},"sessionCount":0,"byModel":[]},"topSessions":[],"updatedAt":0}`))
		case strings.HasSuffix(r.URL.Path, "/api/account/getState"):
			getStateCalls.Add(1)
			mu.Lock()
			block, entered, done := blockGetState, getStateEntered, getStateDone
			fail := failGetState
			status := hostStatus
			mu.Unlock()
			if entered != nil {
				close(entered)
			}
			if block != nil {
				<-block
			}
			if done != nil {
				defer close(done)
			}
			if fail {
				http.Error(w, "temporary outage", http.StatusServiceUnavailable)
				return
			}
			writeSessionTestRPC(w, rpcID, map[string]any{
				"status":  status,
				"links":   map[string]any{"usageUrl": "https://usage.example.invalid", "topUpUrl": "https://topup.example.invalid"},
				"attempt": map[string]any{"id": "att-1", "phase": "succeeded"},
			})
		case strings.HasSuffix(r.URL.Path, "/api/account/getProfile"):
			getProfileCalls.Add(1)
			writeSessionTestRPC(w, rpcID, map[string]any{
				"status": "ready",
				"value":  map[string]any{"id": "u1", "name": "Ada", "contact": "ada@example.invalid", "avatarUrl": avatar},
			})
		case strings.HasSuffix(r.URL.Path, "/api/account/getBalance"):
			getBalanceCalls.Add(1)
			writeSessionTestRPC(w, rpcID, map[string]any{
				"status":       "ready",
				"value":        []map[string]any{{"currency": "CNY", "balance": "12.50"}},
				"bonusWallets": []any{},
			})
		case strings.HasSuffix(r.URL.Path, "/api/account/hasRunningAccountTasks"):
			runningTaskCalls.Add(1)
			writeSessionTestRPC(w, rpcID, false)
		case strings.HasSuffix(r.URL.Path, "/api/job/list"):
			jobListCalls.Add(1)
			writeSessionTestRPC(w, rpcID, map[string]any{"jobs": []any{}})
		default:
			writeSessionTestRPC(w, rpcID, map[string]any{})
		}
	}))
	defer srv.Close()

	st := New()
	var credMu sync.Mutex
	var credEvents []string
	st.SetOnCredentialsChanged(func(status string) {
		credMu.Lock()
		credEvents = append(credEvents, status)
		credMu.Unlock()
	})
	st.Attach(&dsh.Client{Endpoint: dsh.Endpoint{Origin: srv.URL}}, nil)
	defer st.Detach()

	// Seed a fully loaded signed-in account state.
	st.RefreshAccountSession(context.Background())
	v := waitUsageSnap(t, st, "initial signed-in load", func(v ViewState) bool {
		return AccountSignedIn(v) &&
			v.Details.Profile.Status == accountdetails.Ready &&
			v.Details.Balance.Status == accountdetails.Ready
	})
	if v.Name != "Ada" || v.Email != "ada@example.invalid" || v.Details.Profile.Value.AvatarURL == nil || *v.Details.Profile.Value.AvatarURL != avatar {
		t.Fatalf("initial signed-in details incomplete: %+v", v)
	}
	if statsCalls.Load() != 0 || runningTaskCalls.Load() != 0 || jobListCalls.Load() != 0 {
		t.Fatalf("RefreshAccountSession triggered unrelated RPCs: stats=%d tasks=%d jobs=%d",
			statsCalls.Load(), runningTaskCalls.Load(), jobListCalls.Load())
	}

	// 1. Opening the menu while already signed in must keep Name/Email/AvatarURL
	// intact both in flight and after completion, and must not re-query details.
	prevProfile := getProfileCalls.Load()
	prevBalance := getBalanceCalls.Load()
	entered := make(chan struct{})
	release := make(chan struct{})
	done := make(chan struct{})
	mu.Lock()
	getStateEntered, blockGetState, getStateDone = entered, release, done
	mu.Unlock()

	st.RefreshAccountSession(context.Background())
	<-entered
	inFlight := st.Snapshot().Value
	if !AccountSignedIn(inFlight) || inFlight.Name != "Ada" || inFlight.Email != "ada@example.invalid" ||
		inFlight.Details.Profile.Value.AvatarURL == nil || *inFlight.Details.Profile.Value.AvatarURL != avatar {
		t.Fatalf("in-flight RefreshAccountSession wiped signed-in details: %+v", inFlight)
	}
	close(release)
	<-done
	time.Sleep(25 * time.Millisecond)

	afterSame := st.Snapshot().Value
	if !AccountSignedIn(afterSame) || afterSame.Name != "Ada" || afterSame.Email != "ada@example.invalid" ||
		afterSame.Details.Profile.Value.AvatarURL == nil || *afterSame.Details.Profile.Value.AvatarURL != avatar {
		t.Fatalf("completed RefreshAccountSession altered signed-in details: %+v", afterSame)
	}
	if getProfileCalls.Load() != prevProfile || getBalanceCalls.Load() != prevBalance {
		t.Fatalf("redundant detail RPCs fired for steady signed-in session: profile %d->%d balance %d->%d",
			prevProfile, getProfileCalls.Load(), prevBalance, getBalanceCalls.Load())
	}
	if statsCalls.Load() != 0 || runningTaskCalls.Load() != 0 || jobListCalls.Load() != 0 {
		t.Fatalf("steady RefreshAccountSession triggered unrelated RPCs: stats=%d tasks=%d jobs=%d",
			statsCalls.Load(), runningTaskCalls.Load(), jobListCalls.Load())
	}
	credMu.Lock()
	if len(credEvents) != 1 {
		t.Fatalf("steady RefreshAccountSession re-fired credentials callback: %v", credEvents)
	}
	credMu.Unlock()

	// 2. Transient account/getState failure must preserve the committed signed-in
	// session and loaded profile details.
	doneFail := make(chan struct{})
	mu.Lock()
	getStateEntered, blockGetState, getStateDone = nil, nil, doneFail
	failGetState = true
	mu.Unlock()
	st.RefreshAccountSession(context.Background())
	<-doneFail
	time.Sleep(25 * time.Millisecond)

	afterFail := st.Snapshot().Value
	if !AccountSignedIn(afterFail) || afterFail.AccountStatus != AccountStatusCredentialStored ||
		afterFail.Name != "Ada" || afterFail.Email != "ada@example.invalid" ||
		afterFail.Details.Profile.Value.AvatarURL == nil || *afterFail.Details.Profile.Value.AvatarURL != avatar {
		t.Fatalf("transient getState failure flipped or wiped signed-in state: %+v", afterFail)
	}

	// 3. Real Host transition to signed-out must flip to signed-out, clear details,
	// and notify credentials listeners.
	doneOut := make(chan struct{})
	mu.Lock()
	failGetState = false
	hostStatus = "signed-out"
	getStateDone = doneOut
	mu.Unlock()
	st.RefreshAccountSession(context.Background())
	<-doneOut

	afterOut := waitUsageSnap(t, st, "signed-out transition", func(v ViewState) bool {
		return v.AccountStatus == "signed-out" && v.Name == "" && v.Email == ""
	})
	if AccountSignedIn(afterOut) || afterOut.Details.Profile.Value.AvatarURL != nil || afterOut.BalanceSummary != "" {
		t.Fatalf("signed-out transition left stale account data: %+v", afterOut)
	}
	credMu.Lock()
	if len(credEvents) != 2 || credEvents[1] != "signed-out" {
		t.Fatalf("signed-out transition credentials events = %v, want [credential-stored signed-out]", credEvents)
	}
	credMu.Unlock()
}

func TestRefreshAccountSessionRetriesFailedBalanceWithoutWipingReadyProfile(t *testing.T) {
	var (
		failBalance     atomic.Bool
		getProfileCalls atomic.Int32
		getBalanceCalls atomic.Int32
	)
	failBalance.Store(true)
	avatar := "https://cdn.example.invalid/ada.png"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		rpcID := body["rpcId"]
		switch {
		case strings.HasSuffix(r.URL.Path, "/api/account/getState"):
			writeSessionTestRPC(w, rpcID, map[string]any{
				"status":  AccountStatusCredentialStored,
				"links":   map[string]any{},
				"attempt": map[string]any{"id": "att-1", "phase": "succeeded"},
			})
		case strings.HasSuffix(r.URL.Path, "/api/account/getProfile"):
			getProfileCalls.Add(1)
			writeSessionTestRPC(w, rpcID, map[string]any{
				"status": "ready",
				"value":  map[string]any{"id": "u1", "name": "Ada", "contact": "ada@example.invalid", "avatarUrl": avatar},
			})
		case strings.HasSuffix(r.URL.Path, "/api/account/getBalance"):
			getBalanceCalls.Add(1)
			if failBalance.Load() {
				http.Error(w, "balance down", http.StatusServiceUnavailable)
				return
			}
			writeSessionTestRPC(w, rpcID, map[string]any{
				"status":       "ready",
				"value":        []map[string]any{{"currency": "CNY", "balance": "9.00"}},
				"bonusWallets": []any{},
			})
		default:
			writeSessionTestRPC(w, rpcID, map[string]any{})
		}
	}))
	defer srv.Close()

	st := New()
	st.Attach(&dsh.Client{Endpoint: dsh.Endpoint{Origin: srv.URL}}, nil)
	defer st.Detach()

	st.RefreshAccountSession(context.Background())
	waitUsageSnap(t, st, "profile ready and balance failed", func(v ViewState) bool {
		return v.Details.Profile.Status == accountdetails.Ready && v.Details.Balance.Status == accountdetails.Failed
	})
	failBalance.Store(false)

	st.RefreshAccountSession(context.Background())
	v := waitUsageSnap(t, st, "balance recovered", func(v ViewState) bool {
		return v.Details.Balance.Status == accountdetails.Ready
	})
	if v.Name != "Ada" || v.Details.Profile.Status != accountdetails.Ready || getProfileCalls.Load() != 1 {
		t.Fatalf("retrying failed balance wiped or re-queried ready profile: profileCalls=%d view=%+v", getProfileCalls.Load(), v)
	}
	if getBalanceCalls.Load() != 2 {
		t.Fatalf("balanceCalls = %d, want 2", getBalanceCalls.Load())
	}
}
