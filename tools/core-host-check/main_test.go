package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"whaleisle/internal/dsh"
	"whaleisle/internal/harness"
)

func TestDigestDeterministicSHA256(t *testing.T) {
	got := digest([]byte("core-host-check"))
	if len(got) != 64 {
		t.Fatalf("digest length = %d, want 64 hex chars", len(got))
	}
	if again := digest([]byte("core-host-check")); again != got {
		t.Fatalf("digest not deterministic: %q != %q", again, got)
	}
	if other := digest([]byte("core-host-check-2")); other == got {
		t.Fatal("distinct inputs produced identical digest")
	}
}

func TestFailureClassification(t *testing.T) {
	cases := []struct {
		name      string
		err       error
		wantClass string
	}{
		{
			name:      "generic operation error",
			err:       errors.New("disk write failed"),
			wantClass: "operation-error",
		},
		{
			name:      "dsh rpc error",
			err:       fmt.Errorf("wrapped: %w", &dsh.Error{Code: "session/not-found", Message: "missing"}),
			wantClass: "rpc-error:session/not-found",
		},
		{
			name:      "context deadline exceeded",
			err:       fmt.Errorf("wait: %w", context.DeadlineExceeded),
			wantClass: "deadline-exceeded",
		},
		{
			name:      "host ready timeout",
			err:       errors.New("host did not become ready within 30s"),
			wantClass: "host-ready-timeout",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			gotClass, gotHash := failure(tc.err)
			if gotClass != tc.wantClass {
				t.Fatalf("failure(%v) class = %q, want %q", tc.err, gotClass, tc.wantClass)
			}
			if wantHash := digest([]byte(tc.err.Error())); gotHash != wantHash {
				t.Fatalf("failure(%v) hash = %q, want %q", tc.err, gotHash, wantHash)
			}
		})
	}
}

func TestSafeRealFailureRedactsUncontrolledErrors(t *testing.T) {
	controlled := fmt.Errorf("outer: %w", realFlowFailure("ledger-locked-or-unreadable-no-automatic-recovery"))
	if got := safeRealFailure(controlled); got != "ledger-locked-or-unreadable-no-automatic-recovery" {
		t.Fatalf("safeRealFailure(controlled) = %q", got)
	}
	raw := errors.New("provider key sk-secret leaked in error body")
	if got := safeRealFailure(raw); got != "operation-stopped-without-recording-provider-or-user-content" {
		t.Fatalf("safeRealFailure(raw) = %q, expected redacted message", got)
	}
}

func TestRunRealModelFlowLedgerPrechecks(t *testing.T) {
	stage := t.TempDir()
	base := t.TempDir()
	secret := filepath.Join(t.TempDir(), "secret.txt")
	if err := os.WriteFile(secret, []byte("unused"), 0o600); err != nil {
		t.Fatal(err)
	}

	t.Run("ledger lock present", func(t *testing.T) {
		ledger := filepath.Join(t.TempDir(), "ledger.json")
		if err := os.WriteFile(ledger+".lock", []byte("1"), 0o600); err != nil {
			t.Fatal(err)
		}
		var r report
		err := runRealModelFlow(stage, base, secret, ledger, true, false, &r)
		if got := safeRealFailure(err); got != "ledger-locked-or-unreadable-no-automatic-recovery" {
			t.Fatalf("lock precheck error = %v (safe=%q)", err, got)
		}
	})

	t.Run("existing ledger with attempts", func(t *testing.T) {
		ledger := filepath.Join(t.TempDir(), "ledger.json")
		if err := os.WriteFile(ledger, []byte(`{"attempts":[{"id":"a1"}]}`), 0o600); err != nil {
			t.Fatal(err)
		}
		var r report
		err := runRealModelFlow(stage, base, secret, ledger, true, false, &r)
		if got := safeRealFailure(err); got != "existing-ledger-has-attempts-or-is-invalid-no-batch-replay" {
			t.Fatalf("existing attempts precheck error = %v (safe=%q)", err, got)
		}
	})

	t.Run("invalid ledger json", func(t *testing.T) {
		ledger := filepath.Join(t.TempDir(), "ledger.json")
		if err := os.WriteFile(ledger, []byte(`{not-json`), 0o600); err != nil {
			t.Fatal(err)
		}
		var r report
		err := runRealModelFlow(stage, base, secret, ledger, true, false, &r)
		if got := safeRealFailure(err); got != "existing-ledger-has-attempts-or-is-invalid-no-batch-replay" {
			t.Fatalf("invalid json precheck error = %v (safe=%q)", err, got)
		}
	})

	t.Run("unreadable ledger directory", func(t *testing.T) {
		ledgerDir := filepath.Join(t.TempDir(), "ledger-dir")
		if err := os.Mkdir(ledgerDir, 0o700); err != nil {
			t.Fatal(err)
		}
		var r report
		err := runRealModelFlow(stage, base, secret, ledgerDir, true, false, &r)
		if got := safeRealFailure(err); got != "ledger-unreadable" {
			t.Fatalf("unreadable ledger precheck error = %v (safe=%q)", err, got)
		}
	})
}

func stubContributionGraphJSON(includeIDs []string) string {
	type entry struct {
		ID  string `json:"id"`
		URL string `json:"url"`
		Rev string `json:"rev"`
	}
	type batch struct {
		Phase   string   `json:"phase"`
		URL     string   `json:"url"`
		Rev     string   `json:"rev"`
		Entries []string `json:"entries"`
	}
	entries := make([]entry, 0, len(includeIDs))
	for _, id := range includeIDs {
		entries = append(entries, entry{
			ID:  id,
			URL: "https://bundles.invalid/not-fetched",
			Rev: "rev-1",
		})
	}
	payload := map[string]any{
		"type": "graph",
		"graph": map[string]any{
			"rev":     "graph-rev-1",
			"release": map[string]string{"version": "test-release", "commit": "test-commit"},
			"entries": entries,
			"batches": []batch{{
				Phase:   "application",
				URL:     "/opaque-combo.js",
				Rev:     "graph-rev-1",
				Entries: includeIDs,
			}},
		},
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		panic(err)
	}
	return "data: " + string(raw) + "\n\n"
}

func fullNativeContributionIDs() []string {
	return []string{
		"@deepseek-ai/dsh-client-ui-conversation",
		"@deepseek-ai/dsh-client-ui-commands",
		"@deepseek-ai/dsh-client-ui-model-selection",
		"@deepseek-ai/dsh-client-ui-permission-presets",
		"@deepseek-ai/dsh-client-ui-message-feedback",
		"@deepseek-ai/dsh-client-ui-deepseek-model-label-1017",
		"@deepseek-ai/dsh-client-connection",
		"@deepseek-ai/dsh-api-session-controller",
		"@deepseek-ai/dsh-client-file-upload",
		"@deepseek-ai/dsh-client-locale",
		"@deepseek-ai/dsh-client-ui-layout",
		"@deepseek-ai/dsh-client-ui-renderer",
		"@deepseek-ai/dsh-client-ui-session",
		"@deepseek-ai/dsh-client-ui-settings",
		"@deepseek-ai/dsh-client-ui-workspace",
		"@deepseek-ai/dsh-api-remotes",
		"@deepseek-ai/dsh-client-ui-input-trigger",
	}
}

func TestCheckNativeContributionsFullGraphAndCleanCancel(t *testing.T) {
	var seenCookie atomic.Value
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/plugins/events" {
			http.NotFound(w, r)
			return
		}
		seenCookie.Store(r.Header.Get("Cookie"))
		w.Header().Set("Content-Type", "text/event-stream")
		flusher, ok := w.(http.Flusher)
		if !ok {
			http.Error(w, "no flusher", http.StatusInternalServerError)
			return
		}
		_, _ = fmt.Fprint(w, stubContributionGraphJSON(fullNativeContributionIDs()))
		flusher.Flush()
		<-r.Context().Done()
	}))
	defer srv.Close()

	var r report
	err := checkNativeContributions(harness.Endpoint{Origin: srv.URL, Cookie: "dsh_session=test-cookie"}, &r)
	if err != nil {
		t.Fatalf("checkNativeContributions failed: %v (checks=%+v)", err, r.Checks)
	}
	if got, _ := seenCookie.Load().(string); got != "dsh_session=test-cookie" {
		t.Fatalf("Cookie header = %q, want %q", got, "dsh_session=test-cookie")
	}
	wantNames := []string{
		"native-graph-known",
		"native-file-registration",
		"native-model-registration",
		"native-permission-decoration",
		"native-feedback-decoration",
		"native-1017-label-registration",
		"native-graph-identity",
		"native-stream-cancel",
	}
	if len(r.Checks) != len(wantNames) {
		t.Fatalf("len(checks) = %d, want %d (%+v)", len(r.Checks), len(wantNames), r.Checks)
	}
	for i, name := range wantNames {
		if r.Checks[i].Name != name || !r.Checks[i].Pass {
			t.Fatalf("check[%d] = %+v, want %q pass=true", i, r.Checks[i], name)
		}
	}
}

func TestCheckNativeContributionsMissingAdapterFailsAfterCancel(t *testing.T) {
	ids := fullNativeContributionIDs()
	partial := make([]string, 0, len(ids)-1)
	for _, id := range ids {
		if id == "@deepseek-ai/dsh-client-ui-deepseek-model-label-1017" {
			continue
		}
		partial = append(partial, id)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprint(w, stubContributionGraphJSON(partial))
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		<-r.Context().Done()
	}))
	defer srv.Close()

	var r report
	err := checkNativeContributions(harness.Endpoint{Origin: srv.URL}, &r)
	if err == nil || !strings.Contains(err.Error(), "did not admit every fixed native contribution") {
		t.Fatalf("expected missing contribution error, got: %v", err)
	}
	foundLabelFail := false
	foundCancelPass := false
	for _, c := range r.Checks {
		if c.Name == "native-1017-label-registration" && !c.Pass {
			foundLabelFail = true
		}
		if c.Name == "native-stream-cancel" && c.Pass {
			foundCancelPass = true
		}
	}
	if !foundLabelFail || !foundCancelPass {
		t.Fatalf("unexpected checks for partial graph: %+v", r.Checks)
	}
}

func TestCheckNativeContributionsHTTPErrorReturnsEarly(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
	}))
	defer srv.Close()

	var r report
	if err := checkNativeContributions(harness.Endpoint{Origin: srv.URL}, &r); err == nil {
		t.Fatal("expected error when SSE endpoint rejects connection")
	}
}
